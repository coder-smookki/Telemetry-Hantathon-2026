/**
 * Города парка для фильтра «Город»: название, центр и радиус охвата. Город
 * варианта маршрута, рейса или ТС определяется по координатам - ближайший
 * центр не дальше радиуса, поэтому фильтр работает и с сервером, и с
 * демо-режимом без отдельного поля в контракте API. Порядок списка -
 * порядок в выборе: сначала города Югры, затем Москва и Санкт-Петербург.
 */
import type { LatLon, RoutePattern } from '../api/types';
import { distanceM } from './geometry';

/** Город парка: код, название, центр и радиус охвата, км. */
export interface City {
  id: string;
  name: string;
  centre: LatLon;
  radiusKm: number;
}

/** Известные города парка. */
export const CITIES: City[] = [
  { id: 'HMS', name: 'Ханты-Мансийск', centre: { lat: 61.0042, lon: 69.0019 }, radiusKm: 40 },
  { id: 'MGN', name: 'Мегион', centre: { lat: 61.0318, lon: 76.1025 }, radiusKm: 40 },
  { id: 'PRB', name: 'Приобье', centre: { lat: 62.5264, lon: 65.6084 }, radiusKm: 30 },
  { id: 'MSK', name: 'Москва', centre: { lat: 55.7558, lon: 37.6176 }, radiusKm: 60 },
  { id: 'SPB', name: 'Санкт-Петербург', centre: { lat: 59.9386, lon: 30.3141 }, radiusKm: 60 },
];

/** Город, который экраны показывают, пока пользователь не выбрал другой: Ханты-Мансийск (город демонстрации). */
export const DEFAULT_CITY = 'HMS';

/** Город точки p: ближайший центр не дальше радиуса; null - точка вне известных городов или неизвестна. */
export function cityOf(p: LatLon | null | undefined): City | null {
  if (!p || !Number.isFinite(p.lat) || !Number.isFinite(p.lon)) {
    return null;
  }
  let best: City | null = null;
  let bestM = Infinity;
  for (const c of CITIES) {
    const d = distanceM(p, c.centre);
    if (d <= c.radiusKm * 1000 && d < bestM) {
      best = c;
      bestM = d;
    }
  }
  return best;
}

/** Город варианта маршрута p по первой остановке (без остановок - по началу трассы). */
export function patternCity(p: Pick<RoutePattern, 'stops' | 'shape'> | null | undefined): City | null {
  return cityOf(p?.stops[0]?.pos ?? p?.shape[0]);
}
