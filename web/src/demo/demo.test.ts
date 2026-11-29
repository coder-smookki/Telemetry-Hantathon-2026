import { describe, expect, it, vi } from 'vitest';
import { evaluate } from './control';
import { Line } from './geo';
import { DEFAULT_CONFIG, type DemoConfig } from './handle';
import { ATTRIBUTION, PATTERNS, ROUTE_NUMBERS, routePatterns } from './network';
import { DemoServer, demoFetcher } from './server';
import { apportion, launches, World, type WorldTrip } from './world';

const policy = { combine: 'OR' as const, checkpointEnabled: true, stopEnabled: true, earlyS: 600, lateS: 900, stopMinPct: 50, radiusM: 200, thresholdM: 100, holdS: 15, minPoints: 2, gapS: 60 };

const quiet = { delayPct: 0, gpsLossPct: 0, outagePct: 0, spikePct: 0, deviationPct: 0, dwellPct: 0 };

const now = Date.UTC(2026, 10, 29, 10, 0, 0);

/** Решение завершённого рейса trip по его точкам из мира w. */
function verdictOf(w: World, trip: WorldTrip) {
  const obs = w.pending.filter((o) => o.trip === trip.id).sort((x, y) => x.t - y.t);
  return evaluate({ pattern: trip.pattern, plannedStart: trip.plannedStart, plannedEnd: trip.plannedEnd, stopTimes: trip.stopTimes, obs, finished: true, asOf: now, policy, zones: [] });
}

/** Рейсы мира w, закончившиеся не позже чем за 5 мин до now. */
function finished(w: World): WorldTrip[] {
  return [...w.trips.values()].filter((t) => t.actualEnd < now - 5 * 60 * 1000);
}

describe('demo network', () => {
  it('has every route in both directions with ordered stops on the path', () => {
    expect(ATTRIBUTION).toContain('OpenStreetMap');
    expect(ROUTE_NUMBERS.length).toBeGreaterThan(0);
    expect(new Set(PATTERNS.map((p) => p.id)).size).toBe(PATTERNS.length);
    expect(PATTERNS).toHaveLength(ROUTE_NUMBERS.length * 2);
    for (const number of ROUTE_NUMBERS) {
      expect(routePatterns(number)).not.toBeNull();
    }
    for (const p of PATTERNS) {
      const first = p.stops[0];
      const last = p.stops.at(-1);
      expect(p.stops.length).toBeGreaterThanOrEqual(2);
      expect(first?.dist).toBe(0);
      expect(Math.abs((last?.dist ?? 0) - p.line.length)).toBeLessThan(1);
      expect(first?.checkpoint).toBe(true);
      expect(last?.checkpoint).toBe(true);
      expect(p.stops.filter((s) => s.checkpoint).length).toBeLessThanOrEqual(3);
      p.stops.forEach((s, i) => {
        expect(s.seq).toBe(i + 1);
        expect(s.id).toMatch(/^OSM-N\d+$/);
        expect(s.name).not.toBe('');
        expect(s.dist).toBeGreaterThanOrEqual(p.stops[i - 1]?.dist ?? 0);
        expect(p.line.project(s.pos).dist).toBeLessThanOrEqual(50);
      });
    }
    expect(DEFAULT_CONFIG.routes).toEqual(ROUTE_NUMBERS);
  });

  it('binds a point to the part of the path near the progress made', () => {
    const line = new Line([
      { lat: 55.79, lon: 49.1 },
      { lat: 55.79, lon: 49.12 },
      { lat: 55.7901, lon: 49.12 },
      { lat: 55.7901, lon: 49.1 },
    ]);
    const p = { lat: 55.79002, lon: 49.105 };
    const global = line.project(p);
    const back = line.projectWithin(p, line.length - 1500, line.length);
    expect(global.along).toBeLessThan(1500);
    expect(back.along).toBeGreaterThan(line.length - 1500);
    expect(back.dist).toBeLessThan(15);
    expect(line.projectWithin(p, 0, line.length)).toEqual(global);
  });
});

describe('demo fleet', () => {
  it('apportions vehicles by weight with at least one per route', () => {
    expect(apportion(10, [1, 1, 2])).toEqual([3, 2, 5]);
    expect(apportion(2, [1, 5, 3])).toEqual([0, 1, 1]);
    expect(apportion(5, [100, 1, 1])).toEqual([3, 1, 1]);
    const parts = apportion(100, [3076, 7711, 9581, 6910, 5333, 9192]);
    expect(parts.reduce((s, n) => s + n, 0)).toBe(100);
  });

  it('launches vehicles with an even headway in both directions', () => {
    const tf = 2400;
    const tr = 1900;
    for (const n of [1, 2, 3, 4, 5, 6, 7, 12]) {
      const runs = launches(n, tf, tr);
      const forward = runs.map((x) => (x.dir === 0 ? x.offsetS : x.offsetS + tr)).sort((a, b) => a - b);
      const reverse = runs.map((x) => (x.dir === 1 ? x.offsetS : x.offsetS + tf)).sort((a, b) => a - b);
      for (const deps of [forward, reverse]) {
        deps.slice(1).forEach((d, i) => {
          expect(d - (deps[i] ?? 0)).toBeCloseTo((tf + tr) / n, 6);
        });
      }
      for (const x of runs) {
        expect(x.offsetS).toBeGreaterThanOrEqual(0);
        expect(x.offsetS).toBeLessThan(tf + tr);
      }
    }
  });

  it('splits the park across routes in proportion to round-trip time', () => {
    const w = new World(DEFAULT_CONFIG, now);
    const speed = DEFAULT_CONFIG.planSpeedKmh / 3.6;
    const cycles = ROUTE_NUMBERS.map((r) => (routePatterns(r) ?? []).reduce((s, p) => s + p.line.length / speed + DEFAULT_CONFIG.layoverMin * 60, 0));
    const total = cycles.reduce((s, c) => s + c, 0);
    expect(w.vehicles).toHaveLength(DEFAULT_CONFIG.vehicles);
    ROUTE_NUMBERS.forEach((r, i) => {
      const count = w.vehicles.filter((v) => v.route === r).length;
      expect(count).toBeGreaterThanOrEqual(1);
      expect(Math.abs(count - (DEFAULT_CONFIG.vehicles * (cycles[i] ?? 0)) / total)).toBeLessThan(1);
    });
    expect(new Set(w.vehicles.map((v) => v.id)).size).toBe(w.vehicles.length);
  });

  it('plans trips at the average planned speed including dwell', () => {
    const cfg: DemoConfig = { ...DEFAULT_CONFIG, vehicles: 30, historyMin: 90 };
    const w = new World(cfg, now);
    w.extendUntil(now);
    const speed = cfg.planSpeedKmh / 3.6;
    expect(w.trips.size).toBeGreaterThan(cfg.vehicles);
    for (const trip of w.trips.values()) {
      trip.pattern.stops.forEach((s, i) => {
        expect(trip.stopTimes[i]).toBe(trip.plannedStart + Math.round(s.dist / speed) * 1000);
      });
      expect(trip.plannedEnd).toBe(trip.stopTimes.at(-1));
    }
    for (const v of w.vehicles) {
      v.trips.slice(1).forEach((t, i) => {
        expect(t.plannedStart).toBe((v.trips[i]?.plannedEnd ?? 0) + cfg.layoverMin * 60 * 1000);
        expect(t.pattern.direction).not.toBe(v.trips[i]?.pattern.direction);
      });
    }
    const onLine = w.vehicles.filter((v) => v.trips.some((t) => t.plannedStart < now - 60 * 1000));
    expect(onLine).toHaveLength(w.vehicles.length);
  });
});

describe('demo world', () => {
  it('credits every finished trip of a park without injected events', () => {
    const w = new World({ ...DEFAULT_CONFIG, vehicles: 40, historyMin: 150, seed: 7, scenario: quiet }, now);
    w.extendUntil(now);
    const trips = finished(w);
    expect(trips.length).toBeGreaterThan(40);
    for (const trip of trips) {
      expect(trip.truth).toEqual([]);
      const res = verdictOf(w, trip);
      expect({ trip: trip.id, result: res.result, reasons: res.reasons }).toEqual({ trip: trip.id, result: 'PASS', reasons: [] });
      const insidePrevRadius = (seq: number) => (trip.pattern.stops[seq - 1]?.dist ?? 0) - (trip.pattern.stops[seq - 2]?.dist ?? -Infinity) <= policy.radiusM;
      expect(res.stops.filter((s) => s.status !== 'ON_TIME' && !insidePrevRadius(s.seq))).toEqual([]);
    }
  });

  it('generates a reproducible park and detects injected deviations', () => {
    const cfg = { ...DEFAULT_CONFIG, vehicles: 24, historyMin: 120, scenario: { ...DEFAULT_CONFIG.scenario, deviationPct: 30 } };
    const a = new World(cfg, now);
    const b = new World(cfg, now);
    a.extendUntil(now);
    b.extendUntil(now);
    expect(a.generated).toBe(b.generated);
    expect(a.generated).toBeGreaterThan(1000);
    expect(a.pending.map((o) => o.pos)).toEqual(b.pending.map((o) => o.pos));
    let injected = 0;
    let found = 0;
    for (const trip of finished(a)) {
      if (!trip.truth.some((e) => e.kind === 'deviation')) {
        continue;
      }
      injected += 1;
      const res = verdictOf(a, trip);
      if (res.violations.some((v) => v.confirmed) && res.result === 'FAIL') {
        found += 1;
      }
    }
    expect(injected).toBeGreaterThan(3);
    expect(found / injected).toBeGreaterThan(0.8);
  });

  it('injects every kind of event and fails late trips', () => {
    const w = new World({ ...DEFAULT_CONFIG, vehicles: 40, historyMin: 150, seed: 11, scenario: { delayPct: 15, gpsLossPct: 15, outagePct: 15, spikePct: 15, deviationPct: 15, dwellPct: 15 } }, now);
    w.extendUntil(now);
    const trips = finished(w);
    const kinds = new Set(trips.flatMap((t) => t.truth.map((e) => e.kind)));
    expect([...kinds].sort()).toEqual(['delay', 'deviation', 'dwell', 'gps_loss', 'outage', 'spike']);
    const late = trips.filter((t) => t.truth.some((e) => e.kind === 'delay'));
    expect(late.length).toBeGreaterThan(3);
    const failed = late.filter((t) => {
      const res = verdictOf(w, t);
      return res.result === 'FAIL' && res.stops.some((s) => s.status === 'LATE');
    });
    expect(failed.length / late.length).toBeGreaterThan(0.9);
    const dwells = trips.filter((t) => t.truth.some((e) => e.kind === 'dwell'));
    expect(dwells.length).toBeGreaterThan(0);
    expect(dwells.filter((t) => verdictOf(w, t).dwells.length > 0).length / dwells.length).toBeGreaterThan(0.8);
  });

  it('serves the network and agrees with the generator truth', async () => {
    vi.useFakeTimers({ now });
    try {
      const server = new DemoServer({ ...DEFAULT_CONFIG, vehicles: 30, historyMin: 90 }, now);
      const stats = server.stats();
      expect(stats.vehicles).toBe(30);
      expect(stats.routes).toBe(Math.min(30, ROUTE_NUMBERS.length));
      expect(stats.inProgress).toBeGreaterThan(0);
      expect(server.routes()).toEqual(ROUTE_NUMBERS);
      const qa = server.qa();
      expect(qa.verdictTotal).toBeGreaterThan(10);
      expect(qa.verdictAgree / qa.verdictTotal).toBeGreaterThan(0.9);
      const pattern = PATTERNS[0];
      const res = await demoFetcher(server)(`/api/v1/patterns/${pattern?.id ?? ''}`, { headers: { 'X-API-Key': 'demo:dispatcher' } });
      expect(res.status).toBe(200);
      const body = (await res.json()) as { route_number: string; stops: { stop_id: string; name: string }[] };
      expect(body.route_number).toBe(pattern?.route);
      expect(body.stops.map((s) => s.stop_id)).toEqual(pattern?.stops.map((s) => s.id));
    } finally {
      vi.useRealTimers();
    }
  });
});
