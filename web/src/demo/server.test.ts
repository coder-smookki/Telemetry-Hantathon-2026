import { afterEach, describe, expect, it, vi } from 'vitest';
import { ApiClient } from '../api/client';
import type { ServerDaySummary, TripSummary } from '../api/types';
import { tripDay } from '../domain/period';
import { fromServerSummary, loadPeriodSummary } from '../domain/summary';
import { DEFAULT_CONFIG } from './handle';
import { demoFetcher, DemoServer } from './server';

/** Руководитель демо-парка. */
const manager = { name: 'Олег Ким', role: 'manager' as const, permissions: ['read' as const, 'summary' as const, 'self' as const] };

/** Демо-сервер небольшого парка с историей с 22:00 UTC 28.11 по 01:00 UTC 29.11 (часы подменены). */
function server(): DemoServer {
  vi.useFakeTimers({ toFake: ['Date'], now: Date.UTC(2026, 10, 29, 1, 0, 0) });
  return new DemoServer({ ...DEFAULT_CONFIG, vehicles: 8, historyMin: 180 }, Date.now());
}

afterEach(() => {
  vi.useRealTimers();
});

describe('demo summary', () => {
  it('counts trips like the server: provisional verdicts included, not started trips inside unknown', () => {
    const demo = server();
    const trips = (demo.snapshot(false) as { trips: TripSummary[] }).trips;
    for (const date of ['2026-11-28', '2026-11-29']) {
      const s = demo.handle('GET', '/api/v1/summary', new URLSearchParams({ date }), undefined, manager) as ServerDaySummary;
      const own = trips.filter((t) => tripDay(t) === date);
      expect(s.trips).toBeGreaterThan(0);
      expect(s.trips).toBe(own.length);
      expect(s.passed).toBe(own.filter((t) => t.result === 'PASS').length);
      expect(s.failed).toBe(own.filter((t) => t.result === 'FAIL').length);
      expect(s.scheduled).toBe(own.filter((t) => t.revision === 0).length);
      expect(s.trips).toBe(s.passed + s.failed + s.unknown);
      expect(s.unknown).toBeGreaterThanOrEqual(s.scheduled);
      expect(s.provisional + s.final + s.scheduled).toBe(s.trips);
      expect(s.routes.reduce((n, r) => n + r.trips, 0)).toBe(s.trips);
    }
    const today = demo.handle('GET', '/api/v1/summary', new URLSearchParams({ date: '2026-11-29' }), undefined, manager) as ServerDaySummary;
    expect(today.provisional).toBeGreaterThan(0);
    expect(demo.handle('GET', '/api/v1/summary', new URLSearchParams({ date: '2026-11-20' }), undefined, manager)).toMatchObject({ trips: 0, unknown: 0, scheduled: 0, routes: [] });
  });

  it('rejects a malformed date and serves a range of several days through the client', async () => {
    const demo = server();
    const fetcher = demoFetcher(demo);
    const bad = await fetcher('/api/v1/summary?date=2026-13-01', { headers: { 'X-API-Key': 'demo:manager' } });
    expect(bad.status).toBe(400);
    expect(await bad.json()).toMatchObject({ code: 'INVALID_PARAMETER' });
    const client = new ApiClient('demo:manager', '', fetcher);
    const week = await loadPeriodSummary({ from: '2026-11-23', to: '2026-11-29' }, (d, signal) => client.summary(d, signal).then(fromServerSummary));
    expect(week.days).toHaveLength(7);
    expect(week.missing).toEqual([]);
    const withTrips = week.days.filter((d) => (d.counts?.trips_total ?? 0) > 0).map((d) => d.day);
    expect(withTrips).toEqual(['2026-11-28', '2026-11-29']);
    expect(week.totals.trips_total).toBe(week.days.reduce((n, d) => n + (d.counts?.trips_total ?? 0), 0));
    expect(week.routes.reduce((n, r) => n + r.trips_total, 0)).toBe(week.totals.trips_total);
  });

  it('answers the health check without a key, like transitlab-api', async () => {
    const fetcher = demoFetcher(server());
    const res = await fetcher('/healthz', { cache: 'no-store' });
    expect(res.status).toBe(200);
    expect(await res.json()).toEqual({ status: 'ok' });
    await expect(new ApiClient('demo:dispatcher', '', fetcher).health()).resolves.toBeUndefined();
    expect((await fetcher('/api/v1/me')).status).toBe(401);
  });
});
