/**
 * Данные виджетов табло из того, что клиент уже получил: сводки рейсов из
 * потока изменений, live-положения ТС, варианты маршрутов и карточки
 * рейсов. Сервер для табло не нужен отдельно, поэтому виджеты работают у
 * любой роли, которая читает поток, и в демо-режиме, и с настоящим API.
 * Функции чистые: часовой пояс передаётся явно (по умолчанию - пояс
 * браузера), поэтому результат проверяется в тестах.
 */
import type { LivePosition, RoutePattern, TripCard, TripSummary } from '../api/types';
import { routeNumber } from '../domain/trip';
import { needsAttention } from '../domain/verdict';
import { isPositionStale } from '../live/freshness';
import { needsDecision } from '../live/notify';

/** Форматы даты и часа по часовым поясам: создание Intl.DateTimeFormat дорогое, а рейсов в дне сотни. */
const formats = new Map<string, { day: Intl.DateTimeFormat; hour: Intl.DateTimeFormat }>();

/** Форматы даты "ГГГГ-ММ-ДД" и часа "0-23" для пояса timeZone. */
function formatsFor(timeZone?: string): { day: Intl.DateTimeFormat; hour: Intl.DateTimeFormat } {
  const key = timeZone ?? '';
  let f = formats.get(key);
  if (!f) {
    f = {
      day: new Intl.DateTimeFormat('en-CA', { year: 'numeric', month: '2-digit', day: '2-digit', timeZone }),
      hour: new Intl.DateTimeFormat('en-GB', { hour: 'numeric', hourCycle: 'h23', timeZone }),
    };
    formats.set(key, f);
  }
  return f;
}

/** Местная дата момента ms "ГГГГ-ММ-ДД" в поясе timeZone. */
export function dayKey(ms: number, timeZone?: string): string {
  return formatsFor(timeZone).day.format(new Date(ms));
}

/** Местный час (0-23) момента ms в поясе timeZone. */
export function hourOf(ms: number, timeZone?: string): number {
  return Number(formatsFor(timeZone).hour.format(new Date(ms))) % 24;
}

/**
 * Рейсы табло: рейсы дня day по плановому началу; если в этот день рейсов
 * нет, то все рейсы плана (так же поступает обзор с периодом «Сегодня»).
 * today = false означает, что показаны все дни плана.
 */
export function boardTrips(trips: TripSummary[], day: string, timeZone?: string): { trips: TripSummary[]; today: boolean } {
  const todays = trips.filter((t) => {
    const ms = Date.parse(t.planned_start);
    return !Number.isNaN(ms) && dayKey(ms, timeZone) === day;
  });
  return todays.length > 0 ? { trips: todays, today: true } : { trips, today: false };
}

/** Рейсы часа: час планового начала и число рейсов по состоянию выполнения. */
export interface HourBucket {
  hour: number;
  finished: number;
  inProgress: number;
  scheduled: number;
}

/** Всего рейсов в часе b. */
export function bucketTotal(b: HourBucket): number {
  return b.finished + b.inProgress + b.scheduled;
}

/**
 * Рейсы по часу планового начала (местное время): завершено, в пути и
 * запланировано. Часы идут подряд от первого до последнего часа с рейсами,
 * пустые часы внутри остаются с нулями.
 */
export function tripsByHour(trips: TripSummary[], timeZone?: string): HourBucket[] {
  const byHour = new Map<number, HourBucket>();
  for (const t of trips) {
    const ms = Date.parse(t.planned_start);
    if (Number.isNaN(ms)) {
      continue;
    }
    const hour = hourOf(ms, timeZone);
    const b = byHour.get(hour) ?? { hour, finished: 0, inProgress: 0, scheduled: 0 };
    if (t.lifecycle === 'FINISHED') {
      b.finished += 1;
    } else if (t.lifecycle === 'IN_PROGRESS') {
      b.inProgress += 1;
    } else {
      b.scheduled += 1;
    }
    byHour.set(hour, b);
  }
  if (byHour.size === 0) {
    return [];
  }
  const hours = [...byHour.keys()];
  const first = Math.min(...hours);
  const last = Math.max(...hours);
  return Array.from({ length: last - first + 1 }, (_, i) => byHour.get(first + i) ?? { hour: first + i, finished: 0, inProgress: 0, scheduled: 0 });
}

/** Маршрут рейса: номер из варианта маршрута или идентификатор варианта, пока номер неизвестен. */
export function routeOf(t: Pick<TripSummary, 'pattern_id'>, patterns: Record<string, RoutePattern>): string {
  return routeNumber(patterns[t.pattern_id], t.pattern_id);
}

/** Порядок подписей маршрутов: числа по значению ("2" раньше "10"), затем по алфавиту. */
export function compareRoutes(a: string, b: string): number {
  return a.localeCompare(b, 'ru', { numeric: true });
}

/** Решения по маршруту среди начатых рейсов: зачёт, незачёт и не определено. */
export interface DecisionRow {
  route: string;
  pass: number;
  fail: number;
  unknown: number;
}

/** Всего рейсов в строке решений r. */
export function decisionTotal(r: DecisionRow): number {
  return r.pass + r.fail + r.unknown;
}

/**
 * Решения по маршрутам среди начатых рейсов: у рейса в пути итог
 * предварительный, у завершённого - окончательный (с ручным решением
 * диспетчера, если оно есть). Запланированные рейсы решения не имеют и не
 * считаются. Маршруты по порядку номеров.
 */
export function decisionsByRoute(trips: TripSummary[], patterns: Record<string, RoutePattern>): DecisionRow[] {
  const rows = new Map<string, DecisionRow>();
  for (const t of trips) {
    if (t.lifecycle === 'SCHEDULED') {
      continue;
    }
    const route = routeOf(t, patterns);
    const r = rows.get(route) ?? { route, pass: 0, fail: 0, unknown: 0 };
    if (t.result === 'PASS') {
      r.pass += 1;
    } else if (t.result === 'FAIL') {
      r.fail += 1;
    } else {
      r.unknown += 1;
    }
    rows.set(route, r);
  }
  return [...rows.values()].sort((a, b) => compareRoutes(a.route, b.route));
}

/**
 * Оставляет не больше max строк решений: последние по порядку маршруты
 * складываются в одну строку «Остальные N», чтобы график поместился в
 * виджет и ни один рейс не пропал из счёта.
 */
export function foldDecisions(rows: DecisionRow[], max: number): DecisionRow[] {
  if (rows.length <= max || max < 2) {
    return rows;
  }
  const kept = rows.slice(0, max - 1);
  const rest = rows.slice(max - 1);
  const other = rest.reduce((sum, r) => ({ ...sum, pass: sum.pass + r.pass, fail: sum.fail + r.fail, unknown: sum.unknown + r.unknown }), { route: `Остальные ${String(rest.length)}`, pass: 0, fail: 0, unknown: 0 });
  return [...kept, other];
}

/** Коды причин и типы подтверждённых нарушений, которые сводка дня считает сходами (как сервер: OFF_ROUTE и ODOMETER_DETOUR). */
const DEVIATION_TYPES: readonly string[] = ['OFF_ROUTE', 'ODOMETER_DETOUR'];

/** У рейса есть сход с маршрута или объезд по одометру (по кодам причин сводки). */
export function hasDeviation(t: Pick<TripSummary, 'reason_codes'>): boolean {
  return t.reason_codes.some((c) => DEVIATION_TYPES.includes(c));
}

/**
 * Число сходов рейса: подтверждённые нарушения OFF_ROUTE и ODOMETER_DETOUR
 * по его карточке. Пока карточка не загружена, рейс с кодом схода
 * считается за один сход: код причины уже говорит, что сход есть.
 */
export function tripDeviations(t: Pick<TripSummary, 'reason_codes'>, card: TripCard | undefined): number {
  if (!hasDeviation(t)) {
    return 0;
  }
  const confirmed = (card?.verdict.violations ?? []).filter((e) => e.confirmed && DEVIATION_TYPES.includes(e.type)).length;
  return Math.max(1, confirmed);
}

/** Сходы дня: всего, на скольких рейсах и для скольких рейсов карточка ещё не загружена. */
export function dayDeviations(trips: TripSummary[], cards: Record<string, TripCard>): { count: number; trips: number; pending: number } {
  const hit = trips.filter(hasDeviation);
  return {
    count: hit.reduce((n, t) => n + tripDeviations(t, cards[t.trip_id]), 0),
    trips: hit.length,
    pending: hit.filter((t) => !(t.trip_id in cards)).length,
  };
}

/** Сходы маршрута: число сходов и рейсов со сходом. */
export interface DeviationRow {
  route: string;
  count: number;
  trips: number;
}

/** Сходы по маршрутам: только маршруты со сходами, сначала с наибольшим числом, при равенстве - по номеру. */
export function deviationsByRoute(trips: TripSummary[], cards: Record<string, TripCard>, patterns: Record<string, RoutePattern>): DeviationRow[] {
  const rows = new Map<string, DeviationRow>();
  for (const t of trips) {
    const n = tripDeviations(t, cards[t.trip_id]);
    if (n === 0) {
      continue;
    }
    const route = routeOf(t, patterns);
    const r = rows.get(route) ?? { route, count: 0, trips: 0 };
    r.count += n;
    r.trips += 1;
    rows.set(route, r);
  }
  return [...rows.values()].sort((a, b) => b.count - a.count || compareRoutes(a.route, b.route));
}

/** Оставляет не больше max строк сходов: маршруты после первых max - 1 складываются в строку «Остальные N». */
export function foldDeviations(rows: DeviationRow[], max: number): DeviationRow[] {
  if (rows.length <= max || max < 2) {
    return rows;
  }
  const rest = rows.slice(max - 1);
  return [...rows.slice(0, max - 1), rest.reduce((sum, r) => ({ ...sum, count: sum.count + r.count, trips: sum.trips + r.trips }), { route: `Остальные ${String(rest.length)}`, count: 0, trips: 0 })];
}

/** Коды причин, которые означают прохождение остановки или контрольного пункта вне окна допуска. */
const WINDOW_CODES: readonly string[] = ['STOP_OUT_OF_WINDOW', 'CHECKPOINT_OUT_OF_WINDOW'];

/** У рейса остановка или контрольный пункт пройдены вне окна допуска (по кодам причин сводки). */
export function hasWindowMiss(t: Pick<TripSummary, 'reason_codes'>): boolean {
  return t.reason_codes.some((c) => WINDOW_CODES.includes(c));
}

/** Опоздания маршрута: рейсы позже окна, раньше окна, ещё не уточнённые по карточке, и наибольшее опоздание, с. */
export interface DelayRow {
  route: string;
  late: number;
  early: number;
  pending: number;
  worstS: number;
}

/** Всего рейсов в строке опозданий r. */
export function delayTotal(r: DelayRow): number {
  return r.late + r.early + r.pending;
}

/**
 * Опоздания по маршрутам: рейсы с остановкой или контрольным пунктом вне
 * окна допуска (коды STOP_OUT_OF_WINDOW и CHECKPOINT_OUT_OF_WINDOW; ядро
 * пишет причины всех критериев, поэтому код есть и у зачтённого рейса).
 * По карточке рейс относится к «позже окна», если хоть одно прохождение
 * позже окна, иначе к «раньше окна»; пока карточки нет - к «уточняется».
 * Сначала маршруты с наибольшим числом таких рейсов.
 */
export function delaysByRoute(trips: TripSummary[], cards: Record<string, TripCard>, patterns: Record<string, RoutePattern>): DelayRow[] {
  const rows = new Map<string, DelayRow>();
  for (const t of trips) {
    if (!hasWindowMiss(t)) {
      continue;
    }
    const route = routeOf(t, patterns);
    const r = rows.get(route) ?? { route, late: 0, early: 0, pending: 0, worstS: 0 };
    const stops = cards[t.trip_id]?.verdict.stops ?? null;
    const late = (stops ?? []).filter((s) => s.status === 'LATE');
    if (late.length > 0) {
      r.late += 1;
      r.worstS = Math.max(r.worstS, ...late.map((s) => s.delta_s ?? 0));
    } else if ((stops ?? []).some((s) => s.status === 'EARLY')) {
      r.early += 1;
    } else {
      r.pending += 1;
    }
    rows.set(route, r);
  }
  return [...rows.values()].sort((a, b) => delayTotal(b) - delayTotal(a) || compareRoutes(a.route, b.route));
}

/** Оставляет не больше max строк опозданий: маршруты после первых max - 1 складываются в строку «Остальные N». */
export function foldDelays(rows: DelayRow[], max: number): DelayRow[] {
  if (rows.length <= max || max < 2) {
    return rows;
  }
  const rest = rows.slice(max - 1);
  const other = rest.reduce((sum, r) => ({ ...sum, late: sum.late + r.late, early: sum.early + r.early, pending: sum.pending + r.pending, worstS: Math.max(sum.worstS, r.worstS) }), { route: `Остальные ${String(rest.length)}`, late: 0, early: 0, pending: 0, worstS: 0 });
  return [...rows.slice(0, max - 1), other];
}

/** Окно графика «Сходы за 2 часа», мс. */
export const RECENT_WINDOW_MS = 2 * 3600_000;

/** Шаг графика «Сходы за 2 часа» - четверть часа, мс. */
export const RECENT_STEP_MS = 15 * 60_000;

/** Запас окна рейса для поздних точек: начало раньше на 10 мин, конец позже на 15 мин (как у ядра), мс. */
const TRIP_MARGIN_MS = { before: 600_000, after: 900_000 };

/** Рейсы с кодом схода, окно которых (с запасом) пересекает последние два часа до now. */
export function recentDeviationTrips(trips: TripSummary[], now: number): TripSummary[] {
  return trips.filter((t) => {
    const start = Date.parse(t.planned_start);
    const end = Date.parse(t.planned_end);
    return hasDeviation(t) && !Number.isNaN(start) && !Number.isNaN(end) && start - TRIP_MARGIN_MS.before <= now && end + TRIP_MARGIN_MS.after >= now - RECENT_WINDOW_MS;
  });
}

/** Четверть часа графика «Сходы за 2 часа»: начало (мс эпохи) и число сходов, начавшихся в ней. */
export interface RecentBucket {
  start: number;
  count: number;
}

/** Сходы за два часа: четверти часа, всего, рейсы без загруженной карточки и последний сход. */
export interface RecentDeviations {
  buckets: RecentBucket[];
  total: number;
  pending: number;
  last: { at: number; trip: TripSummary } | null;
}

/**
 * Сходы за последние два часа по четвертям часа: подтверждённые нарушения
 * OFF_ROUTE и ODOMETER_DETOUR из карточек рейсов trips по наиболее позднему
 * началу. Последняя четверть - текущая: она заканчивается на ближайшей
 * границе 15 минут после now. Рейсы с кодом схода без загруженной
 * карточки считаются в pending: их сходы ещё не размещены по времени.
 */
export function recentDeviations(trips: TripSummary[], cards: Record<string, TripCard>, now: number): RecentDeviations {
  const end = Math.ceil((now + 1) / RECENT_STEP_MS) * RECENT_STEP_MS;
  const start = end - RECENT_WINDOW_MS;
  const buckets: RecentBucket[] = Array.from({ length: RECENT_WINDOW_MS / RECENT_STEP_MS }, (_, i) => ({ start: start + i * RECENT_STEP_MS, count: 0 }));
  let pending = 0;
  let last: RecentDeviations['last'] = null;
  for (const t of trips) {
    const card = cards[t.trip_id];
    if (!hasDeviation(t)) {
      continue;
    }
    if (!card) {
      pending += 1;
      continue;
    }
    for (const e of card.verdict.violations ?? []) {
      const at = Date.parse(e.start.latest);
      const bucket = buckets[Math.floor((at - start) / RECENT_STEP_MS)];
      if (!e.confirmed || !DEVIATION_TYPES.includes(e.type) || Number.isNaN(at) || at > now || !bucket) {
        continue;
      }
      bucket.count += 1;
      if (!last || at > last.at) {
        last = { at, trip: t };
      }
    }
  }
  return { buckets, total: buckets.reduce((n, b) => n + b.count, 0), pending, last };
}

/** Связь с ТС: на связи, данные устарели и ТС плана дня без единой точки. */
export interface LinkStatus {
  online: number;
  stale: number;
  noData: number;
}

/**
 * Связь с ТС в момент serverNow по часам сервера: ТС с данными делятся на
 * «на связи» и «данные устарели» (правило isPositionStale), а ТС,
 * назначенные на рейсы дня trips, но без положений, - «нет данных».
 */
export function linkStatus(fleet: LivePosition[], trips: TripSummary[], serverNow: number): LinkStatus {
  const known = new Set(fleet.map((p) => p.device_id));
  const stale = fleet.filter((p) => isPositionStale(p, serverNow)).length;
  const missing = new Set(trips.map((t) => t.vehicle_id).filter((v) => v !== '' && !known.has(v)));
  return { online: fleet.length - stale, stale, noData: missing.size };
}

/**
 * Доля зачёта среди завершённых рейсов с решением «Зачёт» или «Незачёт».
 * Процент не округляется до 100, пока есть незачёт, и до 0, пока есть
 * зачёт; без решённых рейсов - null.
 */
export function passShare(trips: TripSummary[]): { passed: number; failed: number; decided: number; pct: number | null } {
  const finished = trips.filter((t) => t.lifecycle === 'FINISHED');
  const passed = finished.filter((t) => t.result === 'PASS').length;
  const failed = finished.filter((t) => t.result === 'FAIL').length;
  const decided = passed + failed;
  if (decided === 0) {
    return { passed, failed, decided, pct: null };
  }
  const raw = Math.round((passed / decided) * 100);
  const pct = failed === 0 ? 100 : passed === 0 ? 0 : Math.min(99, Math.max(1, raw));
  return { passed, failed, decided, pct };
}

/** Потеря связи на рейсе в пути: рейс и последнее положение его ТС. */
export interface LinkEntry {
  kind: 'link';
  trip: TripSummary;
  position: LivePosition;
}

/** Строка очереди внимания табло: потеря связи на рейсе в пути или рейс, требующий внимания. */
export type AttentionEntry = LinkEntry | { kind: 'trip'; trip: TripSummary };

/**
 * Очередь «Требуют внимания» табло в порядке обзора: первые linkLimit
 * потерь связи на рейсах в пути, затем рейсы, требующие внимания
 * (незачёт в пути, ждут решения диспетчера, остальные; внутри группы -
 * позже начатые выше), затем остальные потери связи. Ничего не теряется:
 * виджет показывает начало списка и число оставшихся строк.
 */
export function attentionEntries(trips: TripSummary[], fleet: LivePosition[], serverNow: number, linkLimit = 3): AttentionEntry[] {
  const positions = new Map(fleet.map((p) => [p.device_id, p]));
  const links: LinkEntry[] = [];
  for (const t of trips) {
    const p = positions.get(t.vehicle_id);
    if (t.lifecycle === 'IN_PROGRESS' && p && isPositionStale(p, serverNow)) {
      links.push({ kind: 'link', trip: t, position: p });
    }
  }
  links.sort((a, b) => a.position.received_at.localeCompare(b.position.received_at));
  const rank = (t: TripSummary) => (t.lifecycle === 'IN_PROGRESS' && t.result === 'FAIL' ? 0 : needsDecision(t) ? 1 : 2);
  const attention: AttentionEntry[] = trips
    .filter(needsAttention)
    .sort((a, b) => rank(a) - rank(b) || b.planned_start.localeCompare(a.planned_start) || a.trip_id.localeCompare(b.trip_id))
    .map((trip) => ({ kind: 'trip', trip }));
  return [...links.slice(0, linkLimit), ...attention, ...links.slice(linkLimit)];
}

/**
 * Деления оси для значений от 0 до max: шаг 1, 2 или 5, умноженный на
 * степень десяти, не меньше 1 (счётчики целые), не больше count шагов.
 */
export function axisTicks(max: number, count = 4): number[] {
  if (!Number.isFinite(max) || max <= 0) {
    return [0, 1];
  }
  const raw = max / Math.max(1, count);
  const pow = 10 ** Math.floor(Math.log10(raw));
  const step = Math.max(1, [1, 2, 5, 10].map((m) => m * pow).find((s) => s >= raw) ?? 10 * pow);
  const top = Math.ceil(max / step) * step;
  return Array.from({ length: Math.round(top / step) + 1 }, (_, i) => i * step);
}
