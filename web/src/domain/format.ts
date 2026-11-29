/**
 * Форматирование времени, длительностей, расстояний и отклонений от плана
 * для интерфейса на русском языке. Все функции чистые: часовой пояс
 * передаётся явно (по умолчанию - пояс браузера), поэтому результат
 * проверяется в тестах без зависимости от машины.
 */

/** Значение, которое показывается вместо отсутствующего времени или числа. */
export const NO_VALUE = 'нет данных';

/** Разбирает строку RFC 3339 в Date; null для пустого или некорректного значения. */
export function parseTime(value: string | null | undefined): Date | null {
  if (!value) {
    return null;
  }
  const d = new Date(value);
  if (Number.isNaN(d.getTime()) || d.getUTCFullYear() <= 1) {
    return null;
  }
  return d;
}

/** Время "ЧЧ:ММ:СС" в поясе timeZone; NO_VALUE, если времени нет. */
export function formatTime(value: string | null | undefined, timeZone?: string): string {
  const d = parseTime(value);
  if (!d) {
    return NO_VALUE;
  }
  return new Intl.DateTimeFormat('ru-RU', { hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false, timeZone }).format(d);
}

/** Время "ЧЧ:ММ" в поясе timeZone; NO_VALUE, если времени нет. */
export function formatClock(value: string | null | undefined, timeZone?: string): string {
  const d = parseTime(value);
  if (!d) {
    return NO_VALUE;
  }
  return new Intl.DateTimeFormat('ru-RU', { hour: '2-digit', minute: '2-digit', hour12: false, timeZone }).format(d);
}

/** Дата и время "ДД.ММ ЧЧ:ММ:СС" в поясе timeZone; NO_VALUE, если времени нет. */
export function formatDateTime(value: string | null | undefined, timeZone?: string): string {
  const d = parseTime(value);
  if (!d) {
    return NO_VALUE;
  }
  const date = new Intl.DateTimeFormat('ru-RU', { day: '2-digit', month: '2-digit', timeZone }).format(d);
  return `${date} ${formatTime(value, timeZone)}`;
}

/** Плановый интервал "ЧЧ:ММ-ЧЧ:ММ" в поясе timeZone. */
export function formatWindow(start: string | null | undefined, end: string | null | undefined, timeZone?: string): string {
  return `${formatClock(start, timeZone)}-${formatClock(end, timeZone)}`;
}

/**
 * Длительность в секундах словами: "45 с", "1 мин 24 с", "2 ч 05 мин".
 * Отрицательные и нечисловые значения дают NO_VALUE.
 */
export function formatDuration(seconds: number | null | undefined): string {
  if (seconds === null || seconds === undefined || !Number.isFinite(seconds) || seconds < 0) {
    return NO_VALUE;
  }
  const total = Math.round(seconds);
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  if (h > 0) {
    return `${h} ч ${String(m).padStart(2, '0')} мин`;
  }
  if (m > 0) {
    return s > 0 ? `${m} мин ${s} с` : `${m} мин`;
  }
  return `${s} с`;
}

/** Расстояние в метрах: "186 м" до километра, "1,2 км" дальше. */
export function formatDistance(meters: number | null | undefined): string {
  if (meters === null || meters === undefined || !Number.isFinite(meters)) {
    return NO_VALUE;
  }
  if (Math.abs(meters) < 1000) {
    return `${Math.round(meters)} м`;
  }
  return `${(meters / 1000).toFixed(1).replace('.', ',')} км`;
}

/**
 * Отклонение факта от плана в секундах со знаком: "+4 мин 10 с",
 * "-30 с", "0 с". Используется обычный дефис-минус.
 */
export function formatDelta(seconds: number | null | undefined): string {
  if (seconds === null || seconds === undefined || !Number.isFinite(seconds)) {
    return NO_VALUE;
  }
  const rounded = Math.round(seconds);
  if (rounded === 0) {
    return '0 с';
  }
  const sign = rounded > 0 ? '+' : '-';
  return `${sign}${formatDuration(Math.abs(rounded))}`;
}

/** Сколько времени прошло от момента value до now: "только что", "12 с назад", "3 мин назад". */
export function formatAgo(value: string | null | undefined, now: Date): string {
  const d = parseTime(value);
  if (!d) {
    return NO_VALUE;
  }
  const seconds = Math.round((now.getTime() - d.getTime()) / 1000);
  if (seconds < 5) {
    return 'только что';
  }
  return `${formatDuration(seconds)} назад`;
}

/** Подпись часового пояса для момента at в поясе timeZone, например "UTC+5". */
export function timeZoneLabel(at: Date, timeZone?: string): string {
  const parts = new Intl.DateTimeFormat('en-US', { timeZone, timeZoneName: 'shortOffset' }).formatToParts(at);
  const name = parts.find((p) => p.type === 'timeZoneName')?.value ?? 'GMT';
  const offset = name.replace('GMT', '').replace('UTC', '');
  return offset === '' || offset === '+0' || offset === '-0' ? 'UTC' : `UTC${offset}`;
}

/**
 * Текст со строчной первой буквой для середины фразы: "Длинный разрыв в
 * данных ГЛОНАСС/GPS" -> "длинный разрыв в данных ГЛОНАСС/GPS".
 * Аббревиатура в начале (КП, ГЛОНАСС/GPS) не меняется, остальной текст
 * тоже.
 */
export function lowerFirst(text: string): string {
  const first = text.split(/[\s/-]/)[0] ?? '';
  if (first.length < 2 || first.slice(1) !== first.slice(1).toLowerCase()) {
    return text;
  }
  return text.charAt(0).toLowerCase() + text.slice(1);
}

/** Склонение существительного после числа n: plural(5, 'рейс', 'рейса', 'рейсов') = "рейсов". */
export function plural(n: number, one: string, few: string, many: string): string {
  const mod10 = Math.abs(n) % 10;
  const mod100 = Math.abs(n) % 100;
  if (mod10 === 1 && mod100 !== 11) {
    return one;
  }
  if (mod10 >= 2 && mod10 <= 4 && (mod100 < 12 || mod100 > 14)) {
    return few;
  }
  return many;
}

/** Доля v (0..1) по-русски с одним знаком после запятой: 0.682 - "68,2 %". */
export function formatShare(v: number): string {
  return `${(v * 100).toLocaleString('ru-RU', { minimumFractionDigits: 0, maximumFractionDigits: 1 })} %`;
}

/** Целое число по-русски с пробелом между разрядами: 12345 - "12 345". */
export function formatCount(v: number): string {
  return v.toLocaleString('ru-RU');
}
