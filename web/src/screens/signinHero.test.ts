import { describe, expect, it } from 'vitest';
import { HERO_ROUTE, HERO_VIEW, heroArt, type HeroCubic, type HeroPoint } from './signinHero';

/** Наименьшее расстояние от точки p до трассы route по плотной выборке кривых. */
function distanceToRoute(p: HeroPoint, route: HeroCubic[]): number {
  let best = Infinity;
  for (const [a, b, d, e] of route) {
    for (let i = 0; i <= 4000; i += 1) {
      const t = i / 4000;
      const u = 1 - t;
      const x = u * u * u * a.x + 3 * u * u * t * b.x + 3 * u * t * t * d.x + t * t * t * e.x;
      const y = u * u * u * a.y + 3 * u * u * t * b.y + 3 * u * t * t * d.y + t * t * t * e.y;
      best = Math.min(best, Math.hypot(p.x - x, p.y - y));
    }
  }
  return best;
}

describe('иллюстрация панели входа', () => {
  const art = heroArt();

  it('остановки, автобус и концы схода лежат на трассе', () => {
    for (const s of art.stops) {
      expect(distanceToRoute(s.point, HERO_ROUTE)).toBeLessThan(0.05);
    }
    expect(distanceToRoute(art.bus, HERO_ROUTE)).toBeLessThan(0.05);
    for (const p of art.deviationEnds) {
      expect(distanceToRoute(p, HERO_ROUTE)).toBeLessThan(0.05);
    }
  });

  it('остановки идут через равные отрезки и начинаются и кончаются на конечных', () => {
    const first = HERO_ROUTE[0]?.[0];
    const last = HERO_ROUTE.at(-1)?.[3];
    expect(art.stops[0]?.point.x).toBeCloseTo(first?.x ?? NaN, 6);
    expect(art.stops.at(-1)?.point.y).toBeCloseTo(last?.y ?? NaN, 6);
    const gaps = art.stops.slice(1).map((s, i) => {
      const prev = art.stops[i]?.point ?? s.point;
      return Math.hypot(s.point.x - prev.x, s.point.y - prev.y);
    });
    expect(Math.max(...gaps) - Math.min(...gaps)).toBeLessThan(12);
  });

  it('стыки кривых гладкие, а всё помещается в viewBox', () => {
    HERO_ROUTE.slice(1).forEach((c, i) => {
      const prev = HERO_ROUTE[i] as HeroCubic;
      expect(c[0]).toEqual(prev[3]);
      const inX = prev[3].x - prev[2].x;
      const inY = prev[3].y - prev[2].y;
      const outX = c[1].x - c[0].x;
      const outY = c[1].y - c[0].y;
      expect(inX * outY - inY * outX).toBeCloseTo(0, 6);
    });
    for (const p of [...art.stops.map((s) => s.point), art.bus]) {
      expect(p.x).toBeGreaterThan(0);
      expect(p.x).toBeLessThan(HERO_VIEW.width);
      expect(p.y).toBeGreaterThan(0);
      expect(p.y).toBeLessThan(HERO_VIEW.height);
    }
  });
});
