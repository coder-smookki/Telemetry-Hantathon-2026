/**
 * Зоны помех ГЛОНАСС/GPS: круг на карте с интервалом действия и
 * причиной. Здесь построение круга для карты, проверка формы и состояние
 * зоны (действует, запланирована, истекла). Какие точки исключаются из
 * доказательств, решает сервер.
 */
import { validLatLon } from '../api/client';
import type { InterferenceZone, LatLon, ZoneInput, ZoneSuggestion } from '../api/types';
import { formatDistance } from './format';

/** Средний радиус Земли, м. */
const EARTH_RADIUS_M = 6_371_008.8;

/** Допустимый радиус зоны, м. */
export const ZONE_RADIUS_MIN_M = 50;
export const ZONE_RADIUS_MAX_M = 50_000;

/** Наибольшая длительность зоны: 31 сутки. */
export const ZONE_MAX_DURATION_MS = 31 * 24 * 3600 * 1000;

/**
 * Многоугольник круга радиусом radiusM с центром center из steps вершин
 * (замкнутый, в координатах [долгота, широта]) по формуле точки на
 * заданном расстоянии и азимуте на сфере.
 */
export function circlePolygon(center: LatLon, radiusM: number, steps = 64): [number, number][] {
  const toRad = Math.PI / 180;
  const lat1 = center.lat * toRad;
  const lon1 = center.lon * toRad;
  const d = radiusM / EARTH_RADIUS_M;
  const ring: [number, number][] = [];
  for (let i = 0; i <= steps; i++) {
    const brng = ((i % steps) / steps) * 2 * Math.PI;
    const lat2 = Math.asin(Math.sin(lat1) * Math.cos(d) + Math.cos(lat1) * Math.sin(d) * Math.cos(brng));
    const lon2 = lon1 + Math.atan2(Math.sin(brng) * Math.sin(d) * Math.cos(lat1), Math.cos(d) - Math.sin(lat1) * Math.sin(lat2));
    ring.push([lon2 / toRad, lat2 / toRad]);
  }
  return ring;
}

/** Состояние зоны на момент now. */
export type ZoneState = 'active' | 'upcoming' | 'expired';

/** Состояние зоны z на момент now (мс эпохи). */
export function zoneState(z: Pick<InterferenceZone, 'from' | 'to'>, now: number): ZoneState {
  const from = Date.parse(z.from);
  const to = Date.parse(z.to);
  if (now < from) {
    return 'upcoming';
  }
  if (now > to) {
    return 'expired';
  }
  return 'active';
}

/** Подпись состояния зоны. */
export function zoneStateLabel(state: ZoneState): string {
  switch (state) {
    case 'active':
      return 'действует';
    case 'upcoming':
      return 'запланирована';
    default:
      return 'истекла';
  }
}

/**
 * Поля формы зоны в виде строк ввода: вид зоны (помехи или подтверждённая
 * групповая подмена из предложения системы), координаты центра, радиус,
 * интервал (datetime-local) и причина.
 */
export interface ZoneForm {
  kind: ZoneKind;
  lat: string;
  lon: string;
  radius: string;
  from: string;
  to: string;
  reason: string;
}

/** Вид зоны: помехи (GNSS_INTERFERENCE) или групповая подмена (GNSS_GROUP_SPOOF). */
export type ZoneKind = NonNullable<ZoneInput['kind']>;

/** Подпись вида зоны. */
export function zoneKindLabel(kind: ZoneKind | undefined): string {
  return kind === 'group_spoof' ? 'групповая подмена' : 'помехи';
}

/** Число символов (кодовых точек Unicode) строки s: так длину считает сервер. */
export function codePoints(s: string): number {
  let n = 0;
  for (const ch of s) {
    n += ch === '' ? 0 : 1;
  }
  return n;
}

/**
 * Ошибка текста причины (ручного решения или зоны): переводы строк и
 * табуляция допустимы, другие управляющие символы - нет (их не принимает
 * сервер); null - символы допустимы.
 */
export function reasonCharsError(text: string): string | null {
  for (const ch of text) {
    const c = ch.codePointAt(0) ?? 0;
    if ((c < 0x20 && c !== 0x0a && c !== 0x09 && c !== 0x0d) || (c >= 0x7f && c < 0xa0)) {
      return 'Причина содержит служебные символы: оставьте только текст, переводы строк допустимы.';
    }
  }
  return null;
}

/** Ошибки формы зоны по полям; пустой объект - форма верна. */
export type ZoneErrors = Partial<Record<keyof ZoneForm, string>>;

/** Число из строки ввода с запятой или точкой; NaN для пустой строки. */
function parseNumber(value: string): number {
  const t = value.trim().replace(',', '.');
  return t === '' ? Number.NaN : Number(t);
}

/** Проверяет форму зоны f; время datetime-local читается в поясе браузера. */
export function validateZone(f: ZoneForm): ZoneErrors {
  const errors: ZoneErrors = {};
  const lat = parseNumber(f.lat);
  const lon = parseNumber(f.lon);
  if (!validLatLon({ lat, lon })) {
    errors.lat = 'Укажите центр зоны: щёлкните по карте или введите широту и долготу.';
  }
  const radius = parseNumber(f.radius);
  if (!Number.isFinite(radius) || radius < ZONE_RADIUS_MIN_M || radius > ZONE_RADIUS_MAX_M) {
    errors.radius = `Радиус от ${formatDistance(ZONE_RADIUS_MIN_M)} до ${formatDistance(ZONE_RADIUS_MAX_M)}.`;
  }
  const from = Date.parse(f.from);
  const to = Date.parse(f.to);
  if (Number.isNaN(from)) {
    errors.from = 'Укажите начало действия зоны.';
  }
  if (Number.isNaN(to)) {
    errors.to = 'Укажите конец действия зоны.';
  } else if (!Number.isNaN(from) && to <= from) {
    errors.to = 'Конец должен быть позже начала.';
  } else if (!Number.isNaN(from) && to - from > ZONE_MAX_DURATION_MS) {
    errors.to = 'Зона действует не дольше 31 суток.';
  }
  const reason = f.reason.trim();
  if (reason.length < 3) {
    errors.reason = 'Опишите причину: например, глушение у аэропорта.';
  } else if (codePoints(reason) > 500) {
    errors.reason = 'Причина не длиннее 500 символов.';
  } else {
    const bad = reasonCharsError(reason);
    if (bad) {
      errors.reason = bad;
    }
  }
  return errors;
}

/** Тело запроса создания зоны по проверенной форме f. */
export function zoneInput(f: ZoneForm): ZoneInput {
  return {
    kind: f.kind,
    center: { lat: parseNumber(f.lat), lon: parseNumber(f.lon) },
    radius_m: parseNumber(f.radius),
    from: new Date(f.from).toISOString(),
    to: new Date(f.to).toISOString(),
    reason: f.reason.trim(),
  };
}

/** Значение поля datetime-local (местное время браузера) для момента ms. */
export function localInputValue(ms: number): string {
  const d = new Date(ms);
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${String(d.getFullYear())}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

/** Пустая форма зоны: радиус 1 км, действует с now три часа. */
export function emptyZoneForm(now: number): ZoneForm {
  return { kind: 'interference', lat: '', lon: '', radius: '1000', from: localInputValue(now), to: localInputValue(now + 3 * 3600 * 1000), reason: '' };
}

/** Готовые причины зоны помех. */
export const ZONE_REASONS = [
  'Глушение ГЛОНАСС/GPS в районе аэропорта',
  'Подмена ГЛОНАСС/GPS: ТС «прыгают» в одну точку',
  'Ограничения связи на время мероприятия',
];

/**
 * Поля формы зоны по предложению системы x (групповая подмена): вид
 * group_spoof, центр, радиус, интервал и причина с числом ТС; диспетчер
 * проверяет их и создаёт зону сам.
 */
export function suggestionForm(x: ZoneSuggestion): Partial<ZoneForm> {
  const from = Date.parse(x.zone.from);
  const to = Date.parse(x.zone.to);
  return {
    kind: 'group_spoof',
    lat: x.zone.center.lat.toFixed(5),
    lon: x.zone.center.lon.toFixed(5),
    radius: String(Math.round(x.zone.radius_m)),
    ...(Number.isNaN(from) ? {} : { from: localInputValue(from) }),
    ...(Number.isNaN(to) ? {} : { to: localInputValue(to) }),
    reason: `Групповая подмена ГЛОНАСС/GPS: ${String(x.devices.length)} ТС в одной точке${x.note ? ` (${x.note})` : ''}`,
  };
}
