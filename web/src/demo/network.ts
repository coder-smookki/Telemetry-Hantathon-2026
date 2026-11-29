/**
 * Маршрутная сеть демо-режима (сборка - scripts/build-demo-network.mjs):
 * Сургут (город по умолчанию), остальные города ХМАО-Югры, Москва и
 * Санкт-Петербург. Москва и Санкт-Петербург - действующие автобусные
 * маршруты OpenStreetMap (© OpenStreetMap contributors, ODbL); маршруты
 * заказчика - линия CTRL-RZV в Ханты-Мансийске с плановыми смещениями и
 * отстоями из его расписания, кольцевой маршрут 5 в Мегионе и маршрут 2 в
 * Приобье; в Ханты-Мансийске ещё действующий маршрут 1 по остановкам его
 * отношения OSM. Остальные линии городов Югры - наши: путь OSRM по улицам
 * OSM между реальными остановками и остановки OSM вдоль него (источник
 * маршрута - поле source). У каждого варианта - трасса, остановки в
 * порядке маршрута и контрольные пункты. По сети движется
 * смоделированный парк.
 */
import type { LatLon } from '../api/types';
import { distM, Line } from './geo';
import raw from './network.json';

/** Остановка варианта маршрута: идентификатор, название, положение, расстояние от начала трассы и плановое смещение по расписанию заказчика, с (null - нет расписания). */
export interface NetStop {
  seq: number;
  id: string;
  name: string;
  pos: LatLon;
  dist: number;
  checkpoint: boolean;
  offset: number | null;
}

/** Вариант маршрута: город, трасса с привязкой, остановки, отношение OSM и отстой после рейса по расписанию заказчика, с (null - нет расписания). */
export interface NetPattern {
  id: string;
  route: string;
  city: string;
  direction: 'forward' | 'reverse';
  loop: boolean;
  relation: number | null;
  layover: number | null;
  line: Line;
  stops: NetStop[];
}

/** Город сети: код, название, часовой пояс, источник данных и центр охвата маршрутов. */
export interface NetCity {
  code: string;
  name: string;
  tz: string;
  source: string;
  centre: LatLon;
}

/** Формат файла сети. */
interface RawNetwork {
  attribution: string;
  source: string;
  default_city: string;
  osm_base: Record<string, string>;
  cities: { code: string; name: string; tz: string; source: string; centre: { lat: number; lon: number } }[];
  routes: {
    number: string;
    city: string;
    source: string;
    patterns: {
      id: string;
      direction: string;
      loop: boolean;
      relation?: number;
      layover?: number;
      from: string;
      to: string;
      length: number;
      shape: number[][];
      stops: { seq: number; id: string; name: string; lat: number; lon: number; dist: number; checkpoint: boolean; offset?: number }[];
    }[];
  }[];
}

const data: RawNetwork = raw;

/** Атрибуция данных сети. */
export const ATTRIBUTION = data.attribution;

/** Город по умолчанию: Сургут. */
export const DEFAULT_CITY = data.default_city;

/** Города сети в порядке файла. */
export const CITIES: NetCity[] = data.cities.map((c) => ({ code: c.code, name: c.name, tz: c.tz, source: c.source, centre: c.centre }));

/** Варианты маршрутов сети. */
export const PATTERNS: NetPattern[] = data.routes.flatMap((r) =>
  r.patterns.map((p) => ({
    id: p.id,
    route: r.number,
    city: r.city,
    direction: p.direction === 'forward' ? ('forward' as const) : ('reverse' as const),
    loop: p.loop,
    relation: p.relation ?? null,
    layover: p.layover ?? null,
    line: new Line(p.shape.map(([lat = 0, lon = 0]) => ({ lat, lon }))),
    stops: p.stops.map((s) => ({ seq: s.seq, id: s.id, name: s.name, pos: { lat: s.lat, lon: s.lon }, dist: s.dist, checkpoint: s.checkpoint, offset: s.offset ?? null })),
  })),
);

/** Номера маршрутов сети в порядке файла. */
export const ROUTE_NUMBERS: string[] = data.routes.map((r) => r.number);

/** Источник маршрута number: данные заказчика, OpenStreetMap или построен по улицам OSM; пусто, если маршрута нет в сети. */
export function routeSource(number: string): string {
  return data.routes.find((r) => r.number === number)?.source ?? '';
}

/** Город маршрута number; undefined, если маршрута нет в сети. */
export function routeCity(number: string): NetCity | undefined {
  const code = data.routes.find((r) => r.number === number)?.city;
  return CITIES.find((c) => c.code === code);
}

/** Вариант маршрута по идентификатору. */
export function patternById(id: string): NetPattern | undefined {
  return PATTERNS.find((p) => p.id === id);
}

/** Наибольшее расстояние между концом рейса и началом следующего в круге вариантов, м. */
const RING_GAP_M = 300;

/**
 * Круг вариантов маршрута number, по которому ездят его ТС: от первого
 * варианта каждый следующий - ближайший по списку, который начинается не
 * дальше RING_GAP_M от конца предыдущего (прямое и обратное направления
 * чередуются; на кольцевом маршруте чередуются кольца от одной остановки).
 * Пустой список, если маршрута нет в сети.
 */
export function routeRing(number: string): NetPattern[] {
  const own = PATTERNS.filter((p) => p.route === number);
  const first = own[0];
  if (!first) {
    return [];
  }
  const ring = [first];
  for (;;) {
    const last = ring[ring.length - 1] ?? first;
    const k = own.indexOf(last);
    const end = last.line.pointAt(last.line.length);
    const next = own.map((_, j) => own[(k + 1 + j) % own.length]).find((p) => p !== undefined && distM(end, p.line.pointAt(0)) <= RING_GAP_M);
    if (!next || ring.includes(next)) {
      return ring;
    }
    ring.push(next);
  }
}
