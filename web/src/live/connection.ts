/**
 * Связь с сервером для индикатора задержки и панели «Связь с сервером»:
 * замеры проверки /healthz, неудачные запросы API (нет ответа, таймаут,
 * ответы 5xx) и перерывы потока изменений за последний час, сведённые в
 * 60 минутных корзин со статусом. Норма - все проверки ответили, медиана
 * задержки меньше 300 мс и поток не прерывался; есть сбои - медиана
 * 300-1000 мс, медленный ответ (от 1 с), проверка без ответа,
 * переподключение потока или ошибка API; серьёзный сбой - нет ответа 15 с
 * и дольше, 3 проверки без ответа и больше, медиана больше 1 с, поток не
 * работал 30 с и дольше или ответы API 5xx; нет данных - минута без
 * наблюдений (например, до открытия страницы). Модуль чистый: время
 * передаётся явно, поэтому правила и тексты проверяются в тестах.
 */
import { formatClock, formatDuration, plural } from '../domain/format';

/** Длина корзины истории, мс. */
export const MINUTE_MS = 60_000;

/** Число минутных корзин истории: последний час. */
export const BUCKET_COUNT = 60;

/** Медиана задержки, с которой минута считается медленной (есть сбои), мс. */
export const SLOW_MEDIAN_MS = 300;

/** Задержка, с которой ответ считается медленным; медиана больше неё - серьёзный сбой, мс. */
export const SLOW_ANSWER_MS = 1000;

/** Перерыв без ответа сервера, с которого минута - серьёзный сбой, с. */
export const NO_ANSWER_BAD_S = 15;

/** Число проверок без ответа за минуту, с которого минута - серьёзный сбой. */
export const FAILED_PROBES_BAD = 3;

/** Перерыв потока изменений, с которого минута - серьёзный сбой, с. */
export const STREAM_DOWN_BAD_S = 30;

/** Сколько индикатор остаётся жёлтым после переподключения потока, мс. */
export const RECENT_RECONNECT_MS = 60_000;

/** Сколько первое подключение потока может длиться без признака сбоя, мс. */
export const STREAM_CONNECT_GRACE_MS = 15_000;

/** Наибольшая правдоподобная задержка в хранилище, мс (проверка ждёт ответа 5 с). */
const MAX_DELAY_MS = 60_000;

/** Наибольшая длина списков истории: защита хранилища от лавины событий. */
const LIMITS = { probes: 1500, api: 600, spans: 300, reconnects: 300 } as const;

/** Версия формата истории в хранилище. */
const STORAGE_VERSION = 1;

/** Вид ошибки API в истории: код ответа 5xx, нет ответа сети или таймаут. */
const API_KIND = /^(5\d\d|network|timeout)$/;

/** Замер проверки связи: момент окончания (мс эпохи) и задержка в мс; null - ответа нет. */
export type ProbeRecord = readonly [at: number, ms: number | null];

/** Неудачный запрос API: момент и вид - код ответа 5xx ('503'), 'network' или 'timeout'. */
export type ApiRecord = readonly [at: number, kind: string];

/** Промежуток [начало, конец] в мс эпохи; конец null - промежуток продолжается. */
export type Span = readonly [from: number, to: number | null];

/**
 * Наблюдения связи за последний час: замеры проверки, неудачные запросы
 * API, перерывы без ответа сервера (outages), перерывы потока изменений
 * (stream) и моменты, когда поток восстановился (reconnects).
 */
export interface ConnectionHistory {
  probes: readonly ProbeRecord[];
  api: readonly ApiRecord[];
  outages: readonly Span[];
  stream: readonly Span[];
  reconnects: readonly number[];
}

/** Пустая история. */
export const emptyHistory: ConnectionHistory = { probes: [], api: [], outages: [], stream: [], reconnects: [] };

/** Итог проверки связи: начало и конец (мс эпохи) и задержка в мс; null - ответа нет. */
export interface ProbeResult {
  start: number;
  end: number;
  ms: number | null;
}

/** Открытый (продолжающийся) последний промежуток списка spans или null. */
function openSpan(spans: readonly Span[]): Span | null {
  const last = spans[spans.length - 1];
  return last && last[1] === null ? last : null;
}

/** Список spans, в котором открытый последний промежуток закрыт моментом at (не раньше своего начала). */
function closeLast(spans: readonly Span[], at: number): readonly Span[] {
  const last = spans[spans.length - 1];
  if (!last || last[1] !== null) {
    return spans;
  }
  return [...spans.slice(0, -1), [last[0], Math.max(last[0], at)]];
}

/** Задержка, округлённая до 0,1 мс (точность таймера браузера). */
function roundMs(ms: number): number {
  return Math.max(0, Math.round(ms * 10) / 10);
}

/**
 * История с проверкой p. Отказ открывает перерыв без ответа с начала
 * проверки, если он ещё не открыт; ответ закрывает перерыв в момент, когда
 * ушла ответившая проверка.
 */
export function addProbe(h: ConnectionHistory, p: ProbeResult): ConnectionHistory {
  const probes: readonly ProbeRecord[] = [...h.probes, [p.end, p.ms === null ? null : roundMs(p.ms)]];
  const open = openSpan(h.outages) !== null;
  if (p.ms === null) {
    return { ...h, probes, outages: open ? h.outages : [...h.outages, [p.start, null]] };
  }
  return { ...h, probes, outages: open ? closeLast(h.outages, p.start) : h.outages };
}

/** Момент окончания последней проверки без ответа или null. */
function lastFailureAt(probes: readonly ProbeRecord[]): number | null {
  for (let i = probes.length - 1; i >= 0; i -= 1) {
    const p = probes[i];
    if (p && p[1] === null) {
      return p[0];
    }
  }
  return null;
}

/**
 * Проверки приостановлены (вкладка скрыта или индикатор снят с экрана):
 * открытый перерыв без ответа закрывается на последнем отказе и не
 * растягивается на время, когда проверок не было.
 */
export function pauseProbes(h: ConnectionHistory): ConnectionHistory {
  const open = openSpan(h.outages);
  if (!open) {
    return h;
  }
  return { ...h, outages: closeLast(h.outages, lastFailureAt(h.probes) ?? open[0]) };
}

/** История с неудачным запросом API вида kind ('503', 'network', 'timeout') в момент at. */
export function addApiError(h: ConnectionHistory, at: number, kind: string): ConnectionHistory {
  return { ...h, api: [...h.api, [at, kind]] };
}

/** Поток изменений перестал работать в момент at: открывается перерыв потока, если он ещё не открыт. */
export function streamDown(h: ConnectionHistory, at: number): ConnectionHistory {
  return openSpan(h.stream) ? h : { ...h, stream: [...h.stream, [at, null]] };
}

/** Поток восстановился в момент at: перерыв закрыт, переподключение засчитано. */
export function streamUp(h: ConnectionHistory, at: number): ConnectionHistory {
  return openSpan(h.stream) ? { ...h, stream: closeLast(h.stream, at), reconnects: [...h.reconnects, at] } : h;
}

/** Наблюдение за потоком прекращено в момент at: открытый перерыв закрывается без переподключения. */
export function streamPause(h: ConnectionHistory, at: number): ConnectionHistory {
  return openSpan(h.stream) ? { ...h, stream: closeLast(h.stream, at) } : h;
}

/** Начало минуты, в которую попадает момент at. */
export function minuteStart(at: number): number {
  return Math.floor(at / MINUTE_MS) * MINUTE_MS;
}

/** Начало самой старой корзины часового окна для момента now. */
export function windowStart(now: number): number {
  return minuteStart(now) - (BUCKET_COUNT - 1) * MINUTE_MS;
}

/** Последние limit элементов списка items. */
function tail<T>(items: readonly T[], limit: number): readonly T[] {
  return items.length > limit ? items.slice(items.length - limit) : items;
}

/** История без наблюдений старше часового окна момента now и с ограниченной длиной списков. */
export function pruneHistory(h: ConnectionHistory, now: number): ConnectionHistory {
  const from = windowStart(now);
  const recent = (s: Span) => (s[1] ?? now) >= from;
  return {
    probes: tail(
      h.probes.filter((p) => p[0] >= from),
      LIMITS.probes,
    ),
    api: tail(
      h.api.filter((a) => a[0] >= from),
      LIMITS.api,
    ),
    outages: tail(h.outages.filter(recent), LIMITS.spans),
    stream: tail(h.stream.filter(recent), LIMITS.spans),
    reconnects: tail(
      h.reconnects.filter((t) => t >= from),
      LIMITS.reconnects,
    ),
  };
}

/** Минутная корзина истории связи. */
export interface MinuteBucket {
  /** Начало минуты, мс эпохи. */
  start: number;
  /** Проверок завершено за минуту. */
  probes: number;
  /** Проверок без ответа. */
  failed: number;
  /** Ответов не быстрее SLOW_ANSWER_MS. */
  slow: number;
  min: number | null;
  median: number | null;
  max: number | null;
  /** Секунд минуты без ответа сервера. */
  noAnswerS: number;
  /** Длина самого долгого перерыва без ответа, задевшего минуту, целиком, с. */
  noAnswerRunS: number;
  /** Число перерывов без ответа, задевших минуту. */
  outages: number;
  /** Секунд минуты, когда поток изменений не работал. */
  streamDownS: number;
  /** Длина самого долгого перерыва потока, задевшего минуту, целиком, с. */
  streamRunS: number;
  /** Число перерывов потока, задевших минуту. */
  streamBreaks: number;
  /** Переподключений потока, завершившихся в эту минуту. */
  reconnects: number;
  /** Ошибки API по виду: код 5xx, 'network' или 'timeout'. */
  api: Record<string, number>;
}

/** Пустая корзина минуты start. */
function emptyBucket(start: number): MinuteBucket {
  return { start, probes: 0, failed: 0, slow: 0, min: null, median: null, max: null, noAnswerS: 0, noAnswerRunS: 0, outages: 0, streamDownS: 0, streamRunS: 0, streamBreaks: 0, reconnects: 0, api: {} };
}

/** Медиана упорядоченного списка sorted; null для пустого. */
function medianOf(sorted: readonly number[]): number | null {
  const n = sorted.length;
  if (n === 0) {
    return null;
  }
  const mid = Math.floor(n / 2);
  const hi = sorted[mid] ?? 0;
  return n % 2 === 1 ? hi : ((sorted[mid - 1] ?? hi) + hi) / 2;
}

/** Процентиль p (0-100) упорядоченного списка sorted по ближайшему рангу; null для пустого. */
function percentileOf(sorted: readonly number[], p: number): number | null {
  if (sorted.length === 0) {
    return null;
  }
  const rank = Math.min(sorted.length, Math.max(1, Math.ceil((p / 100) * sorted.length)));
  return sorted[rank - 1] ?? null;
}

/** Номер корзины момента at при начале окна first; вне окна - -1. */
function bucketIndex(at: number, first: number): number {
  const i = Math.floor((at - first) / MINUTE_MS);
  return i >= 0 && i < BUCKET_COUNT ? i : -1;
}

/**
 * Накладывает промежутки spans на корзины buckets: секунды внутри минуты,
 * длина самого долгого задевшего минуту промежутка (целиком) и число
 * задевших промежутков. Открытый промежуток длится до now.
 */
function paintSpans(buckets: MinuteBucket[], spans: readonly Span[], now: number, kind: 'outage' | 'stream'): void {
  const first = buckets[0]?.start ?? windowStart(now);
  for (const [from, end] of spans) {
    const to = Math.min(end ?? now, now);
    if (from > now || to < from) {
      continue;
    }
    const runS = (to - from) / 1000;
    const lo = Math.max(0, Math.floor((from - first) / MINUTE_MS));
    const hi = Math.min(BUCKET_COUNT - 1, Math.floor((to - first) / MINUTE_MS));
    for (let i = lo; i <= hi; i += 1) {
      const b = buckets[i];
      if (!b) {
        continue;
      }
      const bucketEnd = b.start + MINUTE_MS;
      const overlap = Math.min(to, bucketEnd) - Math.max(from, b.start);
      if (!(overlap > 0 || (from === to && from >= b.start && from < bucketEnd))) {
        continue;
      }
      if (kind === 'outage') {
        b.noAnswerS += Math.max(0, overlap) / 1000;
        b.noAnswerRunS = Math.max(b.noAnswerRunS, runS);
        b.outages += 1;
      } else {
        b.streamDownS += Math.max(0, overlap) / 1000;
        b.streamRunS = Math.max(b.streamRunS, runS);
        b.streamBreaks += 1;
      }
    }
  }
}

/** Минутные корзины часового окна момента now по истории h: от самой старой к текущей минуте. */
export function aggregate(h: ConnectionHistory, now: number): MinuteBucket[] {
  const first = windowStart(now);
  const buckets = Array.from({ length: BUCKET_COUNT }, (_, i) => emptyBucket(first + i * MINUTE_MS));
  const delays: number[][] = buckets.map(() => []);
  for (const [at, ms] of h.probes) {
    const i = bucketIndex(at, first);
    const b = buckets[i];
    if (!b) {
      continue;
    }
    b.probes += 1;
    if (ms === null) {
      b.failed += 1;
    } else {
      delays[i]?.push(ms);
      if (ms >= SLOW_ANSWER_MS) {
        b.slow += 1;
      }
    }
  }
  buckets.forEach((b, i) => {
    const sorted = (delays[i] ?? []).sort((x, y) => x - y);
    b.min = sorted[0] ?? null;
    b.max = sorted[sorted.length - 1] ?? null;
    b.median = medianOf(sorted);
  });
  for (const [at, kind] of h.api) {
    const b = buckets[bucketIndex(at, first)];
    if (b) {
      b.api[kind] = (b.api[kind] ?? 0) + 1;
    }
  }
  for (const at of h.reconnects) {
    const b = buckets[bucketIndex(at, first)];
    if (b) {
      b.reconnects += 1;
    }
  }
  paintSpans(buckets, h.outages, now, 'outage');
  paintSpans(buckets, h.stream, now, 'stream');
  return buckets;
}

/** Статус минуты: норма, есть сбои, серьёзный сбой или нет данных. */
export type BucketStatus = 'ok' | 'warn' | 'bad' | 'empty';

/** Число ошибок API корзины b; serverOnly - только ответы 5xx. */
function apiCount(b: MinuteBucket, serverOnly: boolean): number {
  let n = 0;
  for (const [kind, count] of Object.entries(b.api)) {
    if (!serverOnly || /^5\d\d$/.test(kind)) {
      n += count;
    }
  }
  return n;
}

/**
 * Статус минуты b по правилам модуля. «Нет ответа 15 с» и «поток не
 * работал 30 с» засчитываются и по сумме секунд внутри минуты (частые
 * короткие обрывы), и по одному непрерывному перерыву, задевшему минуту.
 */
export function bucketStatus(b: MinuteBucket): BucketStatus {
  const apiErrors = apiCount(b, false);
  if (b.probes === 0 && apiErrors === 0 && b.outages === 0 && b.streamBreaks === 0 && b.reconnects === 0) {
    return 'empty';
  }
  const slowMedian = b.median !== null && b.median > SLOW_ANSWER_MS;
  const noAnswer = Math.max(b.noAnswerRunS, b.noAnswerS) >= NO_ANSWER_BAD_S;
  const streamDown = Math.max(b.streamRunS, b.streamDownS) >= STREAM_DOWN_BAD_S;
  if (noAnswer || b.failed >= FAILED_PROBES_BAD || slowMedian || streamDown || apiCount(b, true) > 0) {
    return 'bad';
  }
  const middling = b.median !== null && b.median >= SLOW_MEDIAN_MS;
  if (b.failed > 0 || b.outages > 0 || b.slow > 0 || middling || b.reconnects > 0 || b.streamBreaks > 0 || apiErrors > 0) {
    return 'warn';
  }
  return 'ok';
}

/** Задержка для подписи: «0,4 мс», «42 мс», «1200 мс»; меньше 0,1 мс - «<0,1 мс». */
export function formatMs(ms: number): string {
  const r = roundMs(ms);
  if (r < 0.1) {
    return '<0,1 мс';
  }
  if (r < 10) {
    return `${r.toFixed(1).replace('.', ',')} мс`;
  }
  return `${Math.round(ms)} мс`;
}

/** Длительность перерыва через пробел для подписи («20 с», «1 мин 24 с»); меньше секунды - пусто. */
function runText(seconds: number): string {
  return seconds >= 1 ? ` ${formatDuration(seconds)}` : '';
}

/** «раз», «раза» после числа n. */
function times(n: number): string {
  return `${n} ${plural(n, 'раз', 'раза', 'раз')}`;
}

/** Подпись вида ошибки API: код 5xx как есть, «сеть», «таймаут». */
function apiKindText(kind: string): string {
  if (kind === 'network') {
    return 'сеть';
  }
  return kind === 'timeout' ? 'таймаут' : kind;
}

/** Ошибки API для подписи: «ошибка API: 503», «ошибки API: 503 ×3, сеть ×1»; без ошибок - null. */
function apiText(api: Readonly<Record<string, number>>): string | null {
  const items = Object.entries(api)
    .filter(([, n]) => n > 0)
    .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]));
  const total = items.reduce((s, [, n]) => s + n, 0);
  if (total === 0) {
    return null;
  }
  if (total === 1) {
    return `ошибка API: ${apiKindText(items[0]?.[0] ?? '')}`;
  }
  return `ошибки API: ${items.map(([kind, n]) => `${apiKindText(kind)} ×${n}`).join(', ')}`;
}

/** Обычная задержка в скобках, если она заметно меньше value: « (обычно 45 мс)». */
function usualText(value: number, typical: number | null): string {
  return typical !== null && typical < value * 0.8 ? ` (обычно ${formatMs(typical)})` : '';
}

/** Проблемы минуты b словами; typical - обычная задержка за час (медиана). */
export function bucketProblems(b: MinuteBucket, typical: number | null): string[] {
  const out: string[] = [];
  if (b.outages > 1) {
    out.push(`нет ответа сервера ${times(b.outages)}${b.noAnswerRunS >= 1 ? `, до ${formatDuration(b.noAnswerRunS)}` : ''}`);
  } else if (b.outages === 1 || b.failed > 0) {
    out.push(`нет ответа сервера${runText(b.noAnswerRunS)}`);
  }
  if (b.median !== null && b.median >= SLOW_MEDIAN_MS) {
    out.push(`задержка ${formatMs(b.median)}${usualText(b.median, typical)}`);
  } else if (b.slow > 0 && b.max !== null) {
    out.push(`медленный ответ ${formatMs(b.max)}${usualText(b.max, typical)}`);
  }
  if (b.reconnects > 0) {
    let tail = '';
    if (b.streamRunS >= STREAM_DOWN_BAD_S) {
      tail = `, перерыв ${formatDuration(b.streamRunS)}`;
    } else if (b.streamDownS >= STREAM_DOWN_BAD_S) {
      tail = `, всего без потока ${formatDuration(b.streamDownS)}`;
    }
    out.push(`поток событий переподключался ${times(b.reconnects)}${tail}`);
  } else if (b.streamBreaks > 0) {
    out.push(`поток событий не работал${runText(b.streamRunS)}`);
  }
  const api = apiText(b.api);
  if (api) {
    out.push(api);
  }
  return out;
}

/** Время «ЧЧ:ММ» момента at в поясе timeZone. */
function clockAt(at: number, timeZone?: string): string {
  return formatClock(new Date(at).toISOString(), timeZone);
}

/** Интервал минуты, начатой в start: «02:14-02:15» в поясе timeZone. */
export function minuteRange(start: number, timeZone?: string): string {
  return `${clockAt(start, timeZone)}-${clockAt(start + MINUTE_MS, timeZone)}`;
}

/**
 * Подсказка столбика минуты b: время и состояние, например
 * «02:14-02:15 · задержка 640 мс (обычно 45 мс)» или «02:10-02:11 · Всё в
 * порядке, задержка 45 мс»; typical - обычная задержка за час, timeZone -
 * пояс подписи (по умолчанию пояс браузера).
 */
export function bucketTooltip(b: MinuteBucket, typical: number | null, timeZone?: string): string {
  const range = minuteRange(b.start, timeZone);
  const status = bucketStatus(b);
  if (status === 'empty') {
    return `${range} · нет данных`;
  }
  if (status === 'ok') {
    return `${range} · Всё в порядке${b.median !== null ? `, задержка ${formatMs(b.median)}` : ''}`;
  }
  const problems = bucketProblems(b, typical);
  return `${range} · ${problems.length > 0 ? problems.join('; ') : 'есть сбои'}`;
}

/** Сводка за час: медиана и p95 задержки, число минут с проблемами и с серьёзным сбоем, проверки. */
export interface HourStats {
  median: number | null;
  p95: number | null;
  problemMinutes: number;
  badMinutes: number;
  probes: number;
  failed: number;
}

/** Сводка за час по истории h и её корзинам buckets на момент now. */
export function hourStats(h: ConnectionHistory, buckets: readonly MinuteBucket[], now: number): HourStats {
  const from = windowStart(now);
  const delays: number[] = [];
  let probes = 0;
  let failed = 0;
  for (const [at, ms] of h.probes) {
    if (at < from) {
      continue;
    }
    probes += 1;
    if (ms === null) {
      failed += 1;
    } else {
      delays.push(ms);
    }
  }
  delays.sort((x, y) => x - y);
  const statuses = buckets.map(bucketStatus);
  return {
    median: medianOf(delays),
    p95: percentileOf(delays, 95),
    problemMinutes: statuses.filter((s) => s === 'warn' || s === 'bad').length,
    badMinutes: statuses.filter((s) => s === 'bad').length,
    probes,
    failed,
  };
}

/** Задержка последнего ответа; null, если последняя проверка осталась без ответа или проверок не было. */
export function lastDelay(h: ConnectionHistory): number | null {
  const last = h.probes[h.probes.length - 1];
  return last ? last[1] : null;
}

/** Тон индикатора: норма, есть сбои, серьёзный сбой, замера ещё нет. */
export type PillTone = 'ok' | 'warn' | 'bad' | 'idle';

/** Состояние потока изменений в истории связи: не наблюдается, первое подключение, работает, перерыв. */
export type StreamPhase = 'unknown' | 'connecting' | 'up' | 'down';

/** Причина вида индикатора: нет доступа, нет связи, поток не работает, задержка, замера ещё нет. */
export type PillKind = 'denied' | 'no-link' | 'stream' | 'delay' | 'idle';

/** Данные индикатора: история, момент now, поток, отказ в доступе, сеть браузера и демо-режим. */
export interface PillInput {
  history: ConnectionHistory;
  now: number;
  stream: StreamPhase;
  connectingSince: number | null;
  denied: boolean;
  online: boolean;
  demo: boolean;
}

/**
 * Вид индикатора: тон, причина, подпись, короткая подпись (точка и
 * задержка), описание для экранного диктора и короткое объявление смены
 * состояния для области role="status".
 */
export interface PillView {
  tone: PillTone;
  kind: PillKind;
  label: string;
  short: string;
  description: string;
  announce: string;
}

/** Текст с заглавной первой буквой. */
function upperFirst(text: string): string {
  return text.charAt(0).toUpperCase() + text.slice(1);
}

/**
 * Вид индикатора: нет доступа к потоку - красный; проверки без ответа или
 * браузер не в сети (кроме демо-режима, где сервер в браузере) - красный
 * «нет связи»; перерыв потока - жёлтый «переподключение»; иначе
 * задержка последнего ответа: меньше 300 мс - зелёный (жёлтый в течение
 * минуты после переподключения потока), 300-1000 мс - жёлтый, больше 1 с -
 * красный; до первого замера - серый «проверка».
 */
export function pillView(i: PillInput): PillView {
  const target = i.demo ? 'демо-сервера в браузере' : 'сервера';
  const party = i.demo ? 'демо-сервером' : 'сервером';
  if (i.denied) {
    return { tone: 'bad', kind: 'denied', label: 'нет доступа', short: 'нет доступа', description: 'Нет доступа к потоку событий: ключ не даёт права на данные', announce: 'Нет доступа к потоку событий' };
  }
  const outage = openSpan(i.history.outages);
  const offline = !i.online && !i.demo;
  if (offline || outage) {
    const run = outage ? (i.now - outage[0]) / 1000 : 0;
    const detail = offline ? ': устройство не в сети' : run >= 1 ? `: нет ответа ${formatDuration(run)}` : '';
    return { tone: 'bad', kind: 'no-link', label: 'нет связи', short: 'нет связи', description: `Нет связи с ${party}${detail}`, announce: `Нет связи с ${party}` };
  }
  const delay = lastDelay(i.history);
  const delayText = delay === null ? null : formatMs(delay);
  const connectingLong = i.stream === 'connecting' && i.connectingSince !== null && i.now - i.connectingSince >= STREAM_CONNECT_GRACE_MS;
  if (i.stream === 'down' || connectingLong) {
    const label = i.stream === 'down' ? 'переподключение' : 'подключение';
    return {
      tone: 'warn',
      kind: 'stream',
      label,
      short: delayText ?? label,
      description: `${upperFirst(label)} потока событий${delayText ? `, задержка до ${target} ${delayText}` : ''}`,
      announce: i.stream === 'down' ? 'Поток событий переподключается' : 'Поток событий подключается',
    };
  }
  if (delay === null || delayText === null) {
    return { tone: 'idle', kind: 'idle', label: 'проверка', short: 'проверка', description: `Проверка связи с ${party}`, announce: '' };
  }
  const base = `Задержка до ${target} ${delayText}`;
  if (delay > SLOW_ANSWER_MS) {
    return { tone: 'bad', kind: 'delay', label: delayText, short: delayText, description: `${base}, связь очень медленная`, announce: 'Связь с сервером очень медленная' };
  }
  if (delay >= SLOW_MEDIAN_MS) {
    return { tone: 'warn', kind: 'delay', label: delayText, short: delayText, description: `${base}, связь медленная`, announce: 'Связь с сервером медленная' };
  }
  const reconnectedAt = i.history.reconnects[i.history.reconnects.length - 1];
  if (reconnectedAt !== undefined && i.now - reconnectedAt < RECENT_RECONNECT_MS) {
    return { tone: 'warn', kind: 'delay', label: delayText, short: delayText, description: `${base}, поток событий недавно переподключался`, announce: 'Поток событий снова работает' };
  }
  return { tone: 'ok', kind: 'delay', label: delayText, short: delayText, description: `${base}, связь в норме`, announce: 'Связь с сервером в норме' };
}

/** Текст истории h для sessionStorage с моментом сохранения savedAt. */
export function serializeHistory(h: ConnectionHistory, savedAt: number): string {
  return JSON.stringify({ v: STORAGE_VERSION, savedAt, probes: h.probes, api: h.api, outages: h.outages, stream: h.stream, reconnects: h.reconnects });
}

/** Значение - объект JSON (не массив и не null). */
function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null && !Array.isArray(v);
}

/** Элементы массива JSON v; не массив - пустой список. */
function items(v: unknown): unknown[] {
  return Array.isArray(v) ? (v as unknown[]) : [];
}

/**
 * История из текста хранилища text на момент now. Записи неверного вида,
 * из будущего и старше часового окна отбрасываются; промежутки, открытые
 * при сохранении, закрываются моментом сохранения: что было после
 * перезагрузки страницы, неизвестно.
 */
export function parseHistory(text: string | null, now: number): ConnectionHistory {
  if (!text) {
    return emptyHistory;
  }
  let raw: unknown;
  try {
    raw = JSON.parse(text);
  } catch {
    return emptyHistory;
  }
  if (!isRecord(raw) || raw.v !== STORAGE_VERSION) {
    return emptyHistory;
  }
  const latest = now + MINUTE_MS;
  const isTime = (v: unknown): v is number => typeof v === 'number' && Number.isFinite(v) && v > 0 && v <= latest;
  const savedAt = isTime(raw.savedAt) ? Math.min(raw.savedAt, now) : null;
  const pair = (v: unknown): readonly [unknown, unknown] | null => {
    const a = items(v);
    return a.length === 2 ? [a[0], a[1]] : null;
  };
  const probes: ProbeRecord[] = [];
  for (const v of items(raw.probes)) {
    const p = pair(v);
    if (p && isTime(p[0]) && (p[1] === null || (typeof p[1] === 'number' && Number.isFinite(p[1]) && p[1] >= 0 && p[1] <= MAX_DELAY_MS))) {
      probes.push([p[0], p[1]]);
    }
  }
  const api: ApiRecord[] = [];
  for (const v of items(raw.api)) {
    const p = pair(v);
    if (p && isTime(p[0]) && typeof p[1] === 'string' && API_KIND.test(p[1])) {
      api.push([p[0], p[1]]);
    }
  }
  const spans = (v: unknown): Span[] => {
    const out: Span[] = [];
    for (const s of items(v)) {
      const p = pair(s);
      if (!p || !isTime(p[0])) {
        continue;
      }
      const to = p[1] === null ? Math.max(p[0], savedAt ?? p[0]) : p[1];
      if (isTime(to) && to >= p[0]) {
        out.push([p[0], to]);
      }
    }
    return out.sort((a, b) => a[0] - b[0]);
  };
  const reconnects = items(raw.reconnects).filter(isTime);
  return pruneHistory(
    {
      probes: probes.sort((a, b) => a[0] - b[0]),
      api: api.sort((a, b) => a[0] - b[0]),
      outages: spans(raw.outages),
      stream: spans(raw.stream),
      reconnects: reconnects.sort((a, b) => a - b),
    },
    now,
  );
}
