/**
 * Маршрутная сеть демо-режима: действующие автобусные маршруты Казани из
 * OpenStreetMap (© OpenStreetMap contributors, ODbL) с трассами прямого и
 * обратного направления, остановками в порядке маршрута и контрольными
 * пунктами (сборка - scripts/build-demo-network.mjs). По сети движется
 * смоделированный парк; данные заказчика не используются.
 */
import type { LatLon } from '../api/types';
import { Line } from './geo';
import raw from './network.json';

/** Остановка варианта маршрута: идентификатор узла OSM, название, положение и расстояние от начала трассы. */
export interface NetStop {
  seq: number;
  id: string;
  name: string;
  pos: LatLon;
  dist: number;
  checkpoint: boolean;
}

/** Вариант маршрута: трасса с привязкой, остановки и отношение OSM, из которого он построен. */
export interface NetPattern {
  id: string;
  route: string;
  direction: 'forward' | 'reverse';
  relation: number;
  line: Line;
  stops: NetStop[];
}

/** Формат файла сети. */
interface RawNetwork {
  attribution: string;
  city: string;
  source: string;
  osm_base: string;
  routes: {
    number: string;
    patterns: {
      direction: string;
      relation: number;
      from: string;
      to: string;
      length: number;
      shape: number[][];
      stops: { seq: number; id: string; name: string; lat: number; lon: number; dist: number; checkpoint: boolean }[];
    }[];
  }[];
}

const data: RawNetwork = raw;

/** Город сети. */
export const CITY = data.city;

/** Атрибуция данных сети. */
export const ATTRIBUTION = data.attribution;

/** Варианты маршрутов сети. */
export const PATTERNS: NetPattern[] = data.routes.flatMap((r) =>
  r.patterns.map((p) => ({
    id: `R${r.number}-${p.direction === 'forward' ? 'F' : 'R'}`,
    route: r.number,
    direction: p.direction === 'forward' ? ('forward' as const) : ('reverse' as const),
    relation: p.relation,
    line: new Line(p.shape.map(([lat = 0, lon = 0]) => ({ lat, lon }))),
    stops: p.stops.map((s) => ({ seq: s.seq, id: s.id, name: s.name, pos: { lat: s.lat, lon: s.lon }, dist: s.dist, checkpoint: s.checkpoint })),
  })),
);

/** Номера маршрутов сети в порядке файла. */
export const ROUTE_NUMBERS: string[] = data.routes.map((r) => r.number);

/** Вариант маршрута по идентификатору. */
export function patternById(id: string): NetPattern | undefined {
  return PATTERNS.find((p) => p.id === id);
}

/** Прямое и обратное направления маршрута number; null, если маршрута нет в сети. */
export function routePatterns(number: string): [NetPattern, NetPattern] | null {
  const fwd = PATTERNS.find((p) => p.route === number && p.direction === 'forward');
  const rev = PATTERNS.find((p) => p.route === number && p.direction === 'reverse');
  return fwd && rev ? [fwd, rev] : null;
}
