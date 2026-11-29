/**
 * Города парка для фильтра «Город»: название, центр и радиус охвата. Город
 * варианта маршрута, рейса или ТС определяется по координатам - ближайший
 * центр не дальше радиуса, поэтому фильтр работает и с сервером, и с
 * демо-режимом без отдельного поля в контракте API. Порядок списка -
 * порядок в выборе: Сургут, остальные города Югры, Москва и Санкт-Петербург.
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

/** Известные города парка: Сургут, остальные города ХМАО-Югры, Москва и Санкт-Петербург. */
export const CITIES: City[] = [
  { id: 'SGT', name: 'Сургут', centre: { lat: 61.2419, lon: 73.3953 }, radiusKm: 25 },
  { id: 'HMS', name: 'Ханты-Мансийск', centre: { lat: 61.0042, lon: 69.0019 }, radiusKm: 40 },
  { id: 'NVR', name: 'Нижневартовск', centre: { lat: 60.9384, lon: 76.5591 }, radiusKm: 20 },
  { id: 'NFT', name: 'Нефтеюганск', centre: { lat: 61.0903, lon: 72.6101 }, radiusKm: 15 },
  { id: 'KGL', name: 'Когалым', centre: { lat: 62.268, lon: 74.4889 }, radiusKm: 15 },
  { id: 'NYA', name: 'Нягань', centre: { lat: 62.1446, lon: 65.4349 }, radiusKm: 20 },
  { id: 'MGN', name: 'Мегион', centre: { lat: 61.0318, lon: 76.1025 }, radiusKm: 20 },
  { id: 'LNG', name: 'Лангепас', centre: { lat: 61.2473, lon: 75.1893 }, radiusKm: 12 },
  { id: 'RDZ', name: 'Радужный', centre: { lat: 62.1353, lon: 77.4626 }, radiusKm: 12 },
  { id: 'PYH', name: 'Пыть-Ях', centre: { lat: 60.7551, lon: 72.84 }, radiusKm: 12 },
  { id: 'URA', name: 'Урай', centre: { lat: 60.1291, lon: 64.8036 }, radiusKm: 12 },
  { id: 'LNT', name: 'Лянтор', centre: { lat: 61.6225, lon: 72.1651 }, radiusKm: 12 },
  { id: 'SOV', name: 'Советский', centre: { lat: 61.3621, lon: 63.5735 }, radiusKm: 12 },
  { id: 'BLR', name: 'Белоярский', centre: { lat: 63.7156, lon: 66.6668 }, radiusKm: 12 },
  { id: 'YGR', name: 'Югорск', centre: { lat: 61.315, lon: 63.3316 }, radiusKm: 12 },
  { id: 'PKC', name: 'Покачи', centre: { lat: 61.7441, lon: 75.5968 }, radiusKm: 12 },
  { id: 'PRB', name: 'Приобье', centre: { lat: 62.5264, lon: 65.6084 }, radiusKm: 30 },
  { id: 'MSK', name: 'Москва', centre: { lat: 55.7558, lon: 37.6176 }, radiusKm: 60 },
  { id: 'SPB', name: 'Санкт-Петербург', centre: { lat: 59.9386, lon: 30.3141 }, radiusKm: 60 },
];

/** Город, который экраны показывают, пока пользователь не выбрал другой: Сургут. */
export const DEFAULT_CITY = 'SGT';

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
