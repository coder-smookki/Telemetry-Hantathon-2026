/**
 * Геометрия для карты доказательств: расстояния по сфере, накопленная
 * длина ломаной и вырезание участка трассы по линейной привязке
 * (route_from_m, route_to_m событий). Точность достаточна для отображения;
 * доказательные расстояния считает сервер.
 */
import type { LatLon } from '../api/types';

/** Средний радиус Земли, м. */
const EARTH_RADIUS_M = 6_371_008.8;

/** Расстояние между точками a и b по большому кругу, м. */
export function distanceM(a: LatLon, b: LatLon): number {
  const toRad = Math.PI / 180;
  const dLat = (b.lat - a.lat) * toRad;
  const dLon = (b.lon - a.lon) * toRad;
  const h = Math.sin(dLat / 2) ** 2 + Math.cos(a.lat * toRad) * Math.cos(b.lat * toRad) * Math.sin(dLon / 2) ** 2;
  return 2 * EARTH_RADIUS_M * Math.asin(Math.min(1, Math.sqrt(h)));
}

/** Накопленная длина ломаной до каждой вершины, м; первая вершина - 0. */
export function cumulativeM(shape: LatLon[]): number[] {
  const out: number[] = [];
  let total = 0;
  shape.forEach((p, i) => {
    const prev = shape[i - 1];
    if (prev) {
      total += distanceM(prev, p);
    }
    out.push(total);
  });
  return out;
}

/** Точка на отрезке a-b в доле t от a. */
function lerp(a: LatLon, b: LatLon, t: number): LatLon {
  return { lat: a.lat + (b.lat - a.lat) * t, lon: a.lon + (b.lon - a.lon) * t };
}

/** Точка ломаной на расстоянии along от начала по накопленным длинам cum. */
function pointAt(shape: LatLon[], cum: number[], along: number): LatLon | null {
  for (let i = 1; i < shape.length; i++) {
    const c0 = cum[i - 1] ?? 0;
    const c1 = cum[i] ?? 0;
    const a = shape[i - 1];
    const b = shape[i];
    if (a && b && along <= c1) {
      const len = c1 - c0;
      return lerp(a, b, len > 0 ? (along - c0) / len : 0);
    }
  }
  return shape[shape.length - 1] ?? null;
}

/**
 * Участок ломаной shape между расстояниями fromM и toM от начала (порядок
 * не важен). Значения ограничиваются длиной линии; пустой результат - у
 * линии меньше двух вершин или участок вырожден.
 */
export function sliceByDistance(shape: LatLon[], fromM: number, toM: number): LatLon[] {
  if (shape.length < 2 || !Number.isFinite(fromM) || !Number.isFinite(toM)) {
    return [];
  }
  const cum = cumulativeM(shape);
  const total = cum[cum.length - 1] ?? 0;
  const lo = Math.max(0, Math.min(fromM, toM));
  const hi = Math.min(total, Math.max(fromM, toM));
  if (hi <= lo) {
    return [];
  }
  const start = pointAt(shape, cum, lo);
  const end = pointAt(shape, cum, hi);
  if (!start || !end) {
    return [];
  }
  const inner = shape.filter((_, i) => (cum[i] ?? 0) > lo && (cum[i] ?? 0) < hi);
  return [start, ...inner, end];
}

/** Границы набора точек [[запад, юг], [восток, север]]; null для пустого набора. */
export function boundsOf(points: LatLon[]): [[number, number], [number, number]] | null {
  if (points.length === 0) {
    return null;
  }
  let west = Infinity;
  let south = Infinity;
  let east = -Infinity;
  let north = -Infinity;
  for (const p of points) {
    west = Math.min(west, p.lon);
    east = Math.max(east, p.lon);
    south = Math.min(south, p.lat);
    north = Math.max(north, p.lat);
  }
  return [
    [west, south],
    [east, north],
  ];
}

/** Координаты GeoJSON [долгота, широта] для точки p. */
export function toLngLat(p: LatLon): [number, number] {
  return [p.lon, p.lat];
}
