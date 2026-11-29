/**
 * Метрическая геометрия демо-генератора: локальная равнопромежуточная
 * проекция вокруг центра ломаной, привязка точки к трассе или к её участку
 * (расстояние до линии и положение вдоль неё), точка и направление на
 * заданном расстоянии вдоль трассы, сдвиг точки на метры.
 */
import type { LatLon } from '../api/types';

/** Средний радиус Земли, м. */
const EARTH_R = 6371008.8;

/** Радианы в градусе. */
const RAD = Math.PI / 180;

/** Расстояние между точками по сфере, м. */
export function distM(a: LatLon, b: LatLon): number {
  const dLat = (b.lat - a.lat) * RAD;
  const dLon = (b.lon - a.lon) * RAD;
  const s = Math.sin(dLat / 2) ** 2 + Math.cos(a.lat * RAD) * Math.cos(b.lat * RAD) * Math.sin(dLon / 2) ** 2;
  return 2 * EARTH_R * Math.asin(Math.min(1, Math.sqrt(s)));
}

/** Точка p, сдвинутая на east метров к востоку и north метров к северу. */
export function shift(p: LatLon, east: number, north: number): LatLon {
  return { lat: p.lat + north / (EARTH_R * RAD), lon: p.lon + east / (EARTH_R * RAD * Math.cos(p.lat * RAD)) };
}

/** Привязка точки к трассе: расстояние до линии, положение вдоль неё и номер отрезка. */
export interface Projection {
  dist: number;
  along: number;
  seg: number;
}

/** Ломаная трассы с метрической привязкой. */
export class Line {
  readonly shape: LatLon[];
  readonly cum: number[];
  readonly length: number;
  private readonly kx: number;
  private readonly ky: number;
  private readonly xs: number[];
  private readonly ys: number[];

  constructor(shape: LatLon[]) {
    this.shape = shape;
    const lat0 = shape.reduce((s, p) => s + p.lat, 0) / Math.max(1, shape.length);
    this.kx = EARTH_R * RAD * Math.cos(lat0 * RAD);
    this.ky = EARTH_R * RAD;
    this.xs = shape.map((p) => p.lon * this.kx);
    this.ys = shape.map((p) => p.lat * this.ky);
    this.cum = [0];
    for (let i = 1; i < shape.length; i += 1) {
      this.cum.push((this.cum[i - 1] ?? 0) + Math.hypot((this.xs[i] ?? 0) - (this.xs[i - 1] ?? 0), (this.ys[i] ?? 0) - (this.ys[i - 1] ?? 0)));
    }
    this.length = this.cum[this.cum.length - 1] ?? 0;
  }

  /** Привязка точки p к ближайшему месту всей трассы. */
  project(p: LatLon): Projection {
    return this.projectWithin(p, 0, this.length);
  }

  /**
   * Привязка точки p к ближайшему месту участка трассы [from, to] (метры
   * от начала; участок ограничивается длиной трассы): привязка с учётом
   * пройденного пути на петлях и встречных проходах по одной улице.
   */
  projectWithin(p: LatLon, from: number, to: number): Projection {
    const lo = Math.max(0, Math.min(from, this.length));
    const hi = Math.max(lo, Math.min(to, this.length));
    const px = p.lon * this.kx;
    const py = p.lat * this.ky;
    let best: Projection = { dist: Infinity, along: 0, seg: 0 };
    for (let i = this.segmentAt(lo); i < this.xs.length; i += 1) {
      const c0 = this.cum[i - 1] ?? 0;
      if (c0 > hi) {
        break;
      }
      const ax = this.xs[i - 1] ?? 0;
      const ay = this.ys[i - 1] ?? 0;
      const dx = (this.xs[i] ?? 0) - ax;
      const dy = (this.ys[i] ?? 0) - ay;
      const len2 = dx * dx + dy * dy;
      const len = Math.sqrt(len2);
      const tMin = len === 0 ? 0 : Math.max(0, (lo - c0) / len);
      const tMax = len === 0 ? 0 : Math.min(1, (hi - c0) / len);
      const t = len === 0 ? 0 : Math.max(tMin, Math.min(tMax, ((px - ax) * dx + (py - ay) * dy) / len2));
      const d = Math.hypot(px - (ax + t * dx), py - (ay + t * dy));
      if (d < best.dist) {
        best = { dist: d, along: c0 + t * len, seg: i - 1 };
      }
    }
    return best;
  }

  /** Номер отрезка, на котором лежит положение along. */
  private segmentAt(along: number): number {
    let lo = 1;
    let hi = this.cum.length - 1;
    while (lo < hi) {
      const mid = (lo + hi) >> 1;
      if ((this.cum[mid] ?? 0) < along) {
        lo = mid + 1;
      } else {
        hi = mid;
      }
    }
    return lo;
  }

  /** Точка трассы на расстоянии along от начала. */
  pointAt(along: number): LatLon {
    const a = Math.max(0, Math.min(this.length, along));
    const i = this.segmentAt(a);
    const c0 = this.cum[i - 1] ?? 0;
    const seg = (this.cum[i] ?? 0) - c0;
    const t = seg === 0 ? 0 : (a - c0) / seg;
    const p0 = this.shape[i - 1] ?? this.shape[0] ?? { lat: 0, lon: 0 };
    const p1 = this.shape[i] ?? p0;
    return { lat: p0.lat + t * (p1.lat - p0.lat), lon: p0.lon + t * (p1.lon - p0.lon) };
  }

  /** Единичный вектор направления трассы (восток, север) на расстоянии along. */
  directionAt(along: number): [number, number] {
    const i = this.segmentAt(Math.max(0, Math.min(this.length, along)));
    const dx = (this.xs[i] ?? 0) - (this.xs[i - 1] ?? 0);
    const dy = (this.ys[i] ?? 0) - (this.ys[i - 1] ?? 0);
    const len = Math.hypot(dx, dy) || 1;
    return [dx / len, dy / len];
  }
}
