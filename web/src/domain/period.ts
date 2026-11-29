/**
 * Период просмотра рейсов и сводки. День - местная календарная дата
 * "ГГГГ-ММ-ДД"; период - диапазон дней включительно. Предустановки
 * отсчитываются от сегодняшнего дня: сегодня, вчера, последние 7 и 30 дней
 * (вместе с сегодняшним); свой период задаётся датами начала и конца; все
 * дни плана - без отбора по дате (только список рейсов). Дни считаются по
 * календарю без часов, поэтому переход на летнее время и смена месяца не
 * сдвигают границы. «Сегодня» - дата момента now в поясе браузера (в
 * тестах пояс передаётся явно). День рейса - service_date, если сервер его
 * передаёт, иначе местная дата планового начала: GET /api/v1/trips по
 * контракту 1.3.0 даты обслуживания не отдаёт.
 */
import { plural } from './format';

/** Миллисекунд в сутках. */
const DAY_MS = 86_400_000;

/** Предустановка периода; all - все дни плана. */
export type PeriodPreset = 'today' | 'yesterday' | '7d' | '30d' | 'custom' | 'all';

/** Период в адресе: предустановка period и даты from, to своего периода (пусто - не заданы). */
export interface PeriodQuery {
  period: string;
  from: string;
  to: string;
}

/** Диапазон дней включительно: from не позже to. */
export interface DayRange {
  from: string;
  to: string;
}

/** Действующий период: предустановка и диапазон дней (null - все дни плана). */
export interface Period {
  preset: PeriodPreset;
  range: DayRange | null;
}

/** Период адреса по умолчанию: сегодня. */
export const emptyPeriodQuery: PeriodQuery = { period: '', from: '', to: '' };

/** Предустановки периода в порядке списка. */
export const PERIOD_PRESETS: { id: PeriodPreset; label: string }[] = [
  { id: 'today', label: 'Сегодня' },
  { id: 'yesterday', label: 'Вчера' },
  { id: '7d', label: 'Последние 7 дней' },
  { id: '30d', label: 'Последние 30 дней' },
  { id: 'custom', label: 'Свой период' },
];

/** Подпись периода «все дни плана». */
export const ALL_DAYS_LABEL = 'Все дни плана';

/** Форматтеры даты по поясу: создание Intl.DateTimeFormat дорогое, а дата нужна каждому рейсу списка. */
const dayFormats = new Map<string, Intl.DateTimeFormat>();

/** Дата "ГГГГ-ММ-ДД" момента ms в поясе timeZone (по умолчанию - пояс браузера). */
export function localDate(ms: number, timeZone?: string): string {
  const key = timeZone ?? '';
  let f = dayFormats.get(key);
  if (!f) {
    f = new Intl.DateTimeFormat('en-CA', { year: 'numeric', month: '2-digit', day: '2-digit', timeZone });
    dayFormats.set(key, f);
  }
  const parts = f.formatToParts(new Date(ms));
  const part = (type: Intl.DateTimeFormatPartTypes) => parts.find((p) => p.type === type)?.value ?? '';
  return `${part('year')}-${part('month')}-${part('day')}`;
}

/** Признак строки дня "ГГГГ-ММ-ДД" с существующей датой и годом не раньше 1000. */
export function isDay(s: string): boolean {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(s);
  if (!m) {
    return false;
  }
  const [y, mo, d] = [Number(m[1]), Number(m[2]), Number(m[3])];
  const t = new Date(Date.UTC(y, mo - 1, d));
  return y >= 1000 && t.getUTCFullYear() === y && t.getUTCMonth() === mo - 1 && t.getUTCDate() === d;
}

/** Номер дня day от 1970-01-01. */
function dayNumber(day: string): number {
  const [y = Number.NaN, m = Number.NaN, d = Number.NaN] = day.split('-').map(Number);
  return Math.round(Date.UTC(y, m - 1, d) / DAY_MS);
}

/** День с номером n от 1970-01-01. */
function dayAt(n: number): string {
  return new Date(n * DAY_MS).toISOString().slice(0, 10);
}

/** День, отстоящий от day на n дней (n < 0 - раньше). */
export function addDays(day: string, n: number): string {
  return dayAt(dayNumber(day) + n);
}

/** Число дней диапазона r включительно. */
export function dayCount(r: DayRange): number {
  return dayNumber(r.to) - dayNumber(r.from) + 1;
}

/** Дни диапазона r по порядку, обе границы включительно; r должен пройти проверку rangeError. */
export function enumerateDays(r: DayRange): string[] {
  const out: string[] = [];
  for (let n = dayNumber(r.from), end = dayNumber(r.to); n <= end; n += 1) {
    out.push(dayAt(n));
  }
  return out;
}

/** Диапазон предустановки preset от сегодняшнего дня today; null для своего периода и всех дней плана. */
export function presetRange(preset: PeriodPreset, today: string): DayRange | null {
  switch (preset) {
    case 'today':
      return { from: today, to: today };
    case 'yesterday': {
      const day = addDays(today, -1);
      return { from: day, to: day };
    }
    case '7d':
      return { from: addDays(today, -6), to: today };
    case '30d':
      return { from: addDays(today, -29), to: today };
    default:
      return null;
  }
}

/**
 * Действующий период по адресу q на день today. Пустая и неизвестная
 * предустановка - сегодня; свой период с неверными датами - сегодня, даты
 * в обратном порядке меняются местами; all - все дни плана, если allowAll,
 * иначе сегодня.
 */
export function resolvePeriod(q: PeriodQuery, today: string, allowAll = false): Period {
  if (q.period === 'all' && allowAll) {
    return { preset: 'all', range: null };
  }
  if (q.period === 'custom' && isDay(q.from) && isDay(q.to)) {
    return { preset: 'custom', range: q.from <= q.to ? { from: q.from, to: q.to } : { from: q.to, to: q.from } };
  }
  const preset = PERIOD_PRESETS.find((p) => p.id === q.period && p.id !== 'custom')?.id ?? 'today';
  return { preset, range: presetRange(preset, today) };
}

/**
 * Период списка рейсов по адресу q на день today при днях рейсов плана
 * days: как resolvePeriod с вариантом «все дни плана», но период по
 * умолчанию (пустой period) при плане без рейсов на сегодня - все дни
 * плана с признаком fallback, чтобы экран сказал об этом.
 */
export function tripsPeriod(q: PeriodQuery, today: string, days: Iterable<string>): { period: Period; fallback: boolean } {
  if (q.period === '') {
    let any = false;
    for (const d of days) {
      if (d === today) {
        return { period: resolvePeriod(q, today), fallback: false };
      }
      any = any || d !== '';
    }
    if (any) {
      return { period: { preset: 'all', range: null }, fallback: true };
    }
  }
  return { period: resolvePeriod(q, today, true), fallback: false };
}

/** Адрес периода p: предустановка без дат, свой период с датами, сегодня - пустой. */
export function periodQuery(p: Period): PeriodQuery {
  if (p.preset === 'custom' && p.range) {
    return { period: 'custom', from: p.range.from, to: p.range.to };
  }
  return { period: p.preset === 'today' ? '' : p.preset, from: '', to: '' };
}

/** Дата дня "ДД.ММ.ГГГГ". */
export function formatDay(day: string): string {
  return day.split('-').reverse().join('.');
}

/** Короткая дата дня "ДД.ММ". */
export function formatDayShort(day: string): string {
  return formatDay(day).slice(0, 5);
}

/** Подпись диапазона: "29.11.2026", "23.11-29.11.2026", через год - "28.12.2026-03.01.2027". */
export function rangeLabel(r: DayRange): string {
  if (r.from === r.to) {
    return formatDay(r.from);
  }
  return r.from.slice(0, 4) === r.to.slice(0, 4) ? `${formatDayShort(r.from)}-${formatDay(r.to)}` : `${formatDay(r.from)}-${formatDay(r.to)}`;
}

/** Подпись периода p с датами: "Сегодня, 29.11.2026", "Последние 7 дней, 23.11-29.11.2026", "23.11-29.11.2026", "Все дни плана". */
export function periodLabel(p: Period): string {
  if (!p.range) {
    return ALL_DAYS_LABEL;
  }
  const dates = rangeLabel(p.range);
  const preset = PERIOD_PRESETS.find((x) => x.id === p.preset);
  return p.preset === 'custom' || !preset ? dates : `${preset.label}, ${dates}`;
}

/** Длина диапазона словами: "1 день", "7 дней", "31 день". */
export function daysText(n: number): string {
  return `${String(n)} ${plural(n, 'день', 'дня', 'дней')}`;
}

/**
 * Ошибка своего периода r для подписи у полей; null - период верен.
 * maxDays - наибольшая длина периода, max - последний допустимый день.
 */
export function rangeError(r: DayRange, opts: { maxDays?: number; max?: string } = {}): string | null {
  if (!isDay(r.from) || !isDay(r.to)) {
    return 'Укажите обе даты периода.';
  }
  if (r.from > r.to) {
    return 'Дата начала позже даты конца.';
  }
  if (opts.max !== undefined && r.to > opts.max) {
    return `Дата конца - не позже ${formatDay(opts.max)}.`;
  }
  if (opts.maxDays !== undefined && dayCount(r) > opts.maxDays) {
    return `Период - не больше ${String(opts.maxDays)} ${plural(opts.maxDays, 'дня', 'дней', 'дней')}.`;
  }
  return null;
}

/**
 * День обслуживания рейса: service_date, если сервер его передал, иначе
 * местная дата планового начала в поясе timeZone; пусто, если планового
 * начала нет (рейс пришёл дельтой без снимка).
 */
export function tripDay(t: { planned_start: string; service_date?: string | null }, timeZone?: string): string {
  if (t.service_date && isDay(t.service_date)) {
    return t.service_date;
  }
  const ms = Date.parse(t.planned_start);
  return Number.isNaN(ms) ? '' : localDate(ms, timeZone);
}

/** День day входит в диапазон r включительно; r = null - все дни плана. */
export function inRange(day: string, r: DayRange | null): boolean {
  return r === null || (day !== '' && day >= r.from && day <= r.to);
}

/** Диапазон от первого до последнего непустого дня days; null, если дней нет. */
export function daySpan(days: Iterable<string>): DayRange | null {
  let from = '';
  let to = '';
  for (const d of days) {
    if (d === '') {
      continue;
    }
    if (from === '' || d < from) {
      from = d;
    }
    if (to === '' || d > to) {
      to = d;
    }
  }
  return from === '' ? null : { from, to };
}
