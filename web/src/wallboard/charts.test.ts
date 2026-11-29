import { describe, expect, it } from 'vitest';
import type { RoutePattern, TripCard } from '../api/types';
import { makeEvent, makePosition, makeTrip, makeVerdict } from '../testing/fixtures';
import {
  attentionEntries,
  axisTicks,
  boardTrips,
  bucketTotal,
  dayDeviations,
  dayKey,
  decisionsByRoute,
  decisionTotal,
  delaysByRoute,
  delayTotal,
  deviationsByRoute,
  foldDecisions,
  foldDelays,
  foldDeviations,
  hourOf,
  linkStatus,
  passShare,
  recentDeviations,
  recentDeviationTrips,
  tripDeviations,
  tripsByHour,
} from './charts';

/** Вариант маршрута с номером route. */
function pattern(id: string, route: string): RoutePattern {
  return { pattern_id: id, route_number: route, shape: [], stops: [] };
}

/** Варианты маршрутов 7 и 12 (по два направления у седьмого). */
const PATTERNS: Record<string, RoutePattern> = {
  '7-F': pattern('7-F', '7'),
  '7-R': pattern('7-R', '7'),
  '12-F': pattern('12-F', '12'),
};

/** Карточка рейса tripId с нарушениями violations. */
function card(tripId: string, violations: ReturnType<typeof makeEvent>[]): TripCard {
  const verdict = makeVerdict({ trip_id: tripId, violations });
  return {
    trip_id: tripId,
    pattern_id: verdict.pattern_id,
    vehicle_id: 'SIM-1',
    lifecycle: verdict.lifecycle,
    status: verdict.status,
    result: verdict.result,
    revision: verdict.revision,
    supersedes: verdict.supersedes ?? null,
    evaluated_at: verdict.evaluated_at,
    input_revision: verdict.input_revision,
    input_watermark: verdict.input_watermark,
    coverage: verdict.coverage,
    reason_codes: verdict.reason_codes ?? [],
    last_event_time: null,
    last_received_at: null,
    verdict,
  };
}

describe('wallboard day and hours', () => {
  it('takes the trips of the local day and falls back to the whole plan without trips today', () => {
    const trips = [makeTrip({ trip_id: 'a', planned_start: '2026-11-28T20:30:00Z' }), makeTrip({ trip_id: 'b', planned_start: '2026-11-28T10:00:00Z' })];
    expect(dayKey(Date.parse('2026-11-28T20:30:00Z'), 'Asia/Yekaterinburg')).toBe('2026-11-29');
    expect(boardTrips(trips, '2026-11-29', 'Asia/Yekaterinburg')).toEqual({ trips: [trips[0]], today: true });
    expect(boardTrips(trips, '2026-11-28', 'UTC').trips.map((t) => t.trip_id)).toEqual(['a', 'b']);
    expect(boardTrips(trips, '2026-12-01', 'UTC')).toEqual({ trips, today: false });
  });

  it('counts trips by the hour of planned start and state without gaps between hours', () => {
    const trips = [
      makeTrip({ trip_id: 'a', planned_start: '2026-11-28T06:10:00Z', lifecycle: 'FINISHED' }),
      makeTrip({ trip_id: 'b', planned_start: '2026-11-28T06:50:00Z', lifecycle: 'IN_PROGRESS' }),
      makeTrip({ trip_id: 'c', planned_start: '2026-11-28T09:00:00Z', lifecycle: 'SCHEDULED' }),
      makeTrip({ trip_id: 'd', planned_start: '2026-11-28T09:59:59Z', lifecycle: 'SCHEDULED' }),
      makeTrip({ trip_id: 'e', planned_start: 'not a time', lifecycle: 'SCHEDULED' }),
    ];
    const hours = tripsByHour(trips, 'UTC');
    expect(hours).toEqual([
      { hour: 6, finished: 1, inProgress: 1, scheduled: 0 },
      { hour: 7, finished: 0, inProgress: 0, scheduled: 0 },
      { hour: 8, finished: 0, inProgress: 0, scheduled: 0 },
      { hour: 9, finished: 0, inProgress: 0, scheduled: 2 },
    ]);
    expect(hours.map(bucketTotal)).toEqual([2, 0, 0, 2]);
    expect(tripsByHour(trips, 'Asia/Yekaterinburg').map((b) => b.hour)).toEqual([11, 12, 13, 14]);
    expect(hourOf(Date.parse('2026-11-28T23:30:00Z'), 'UTC')).toBe(23);
    expect(hourOf(Date.parse('2026-11-28T00:30:00Z'), 'UTC')).toBe(0);
    expect(tripsByHour([], 'UTC')).toEqual([]);
  });
});

describe('wallboard decisions and deviations by route', () => {
  it('groups started trips by route number and keeps the variant id while the number is unknown', () => {
    const trips = [
      makeTrip({ trip_id: 'a', pattern_id: '7-F', lifecycle: 'FINISHED', result: 'PASS' }),
      makeTrip({ trip_id: 'b', pattern_id: '7-R', lifecycle: 'FINISHED', result: 'FAIL' }),
      makeTrip({ trip_id: 'c', pattern_id: '7-R', lifecycle: 'IN_PROGRESS', result: 'UNKNOWN' }),
      makeTrip({ trip_id: 'd', pattern_id: '12-F', lifecycle: 'IN_PROGRESS', result: 'PASS' }),
      makeTrip({ trip_id: 'e', pattern_id: '12-F', lifecycle: 'SCHEDULED', result: 'UNKNOWN' }),
      makeTrip({ trip_id: 'f', pattern_id: 'X-9', lifecycle: 'FINISHED', result: 'FAIL' }),
    ];
    const rows = decisionsByRoute(trips, PATTERNS);
    expect(rows).toEqual([
      { route: '7', pass: 1, fail: 1, unknown: 1 },
      { route: '12', pass: 1, fail: 0, unknown: 0 },
      { route: 'X-9', pass: 0, fail: 1, unknown: 0 },
    ]);
    expect(rows.map(decisionTotal)).toEqual([3, 1, 1]);
    expect(decisionsByRoute(trips, {}).map((r) => r.route)).toEqual(['7-F', '7-R', '12-F', 'X-9']);
  });

  it('folds the tail of routes into one row without losing trips', () => {
    const rows = ['1', '2', '3', '4', '5'].map((route) => ({ route, pass: 1, fail: 1, unknown: 0 }));
    const folded = foldDecisions(rows, 3);
    expect(folded.map((r) => r.route)).toEqual(['1', '2', 'Остальные 3']);
    expect(folded[2]).toMatchObject({ pass: 3, fail: 3, unknown: 0 });
    expect(foldDecisions(rows, 5)).toBe(rows);
  });

  it('counts confirmed deviations and odometer detours from the trip card, one per trip until it loads', () => {
    const offRoute = makeTrip({ trip_id: 'a', pattern_id: '7-F', reason_codes: ['OFF_ROUTE'] });
    const detour = makeTrip({ trip_id: 'b', pattern_id: '12-F', reason_codes: ['MANUAL_CREDIT', 'ODOMETER_DETOUR'] });
    const pending = makeTrip({ trip_id: 'c', pattern_id: '7-R', reason_codes: ['OFF_ROUTE'] });
    const clean = makeTrip({ trip_id: 'd', pattern_id: '7-F', reason_codes: ['ROUTE_NOT_COMPLETED'] });
    const cards = {
      a: card('a', [makeEvent({ id: '1' }), makeEvent({ id: '2' }), makeEvent({ id: '3', confirmed: false }), makeEvent({ id: '4', type: 'LONG_DWELL' })]),
      b: card('b', [makeEvent({ id: '5', type: 'ODOMETER_DETOUR' })]),
      d: card('d', [makeEvent({ id: '6', type: 'ROUTE_NOT_COMPLETED' })]),
    };
    expect(tripDeviations(offRoute, cards.a)).toBe(2);
    expect(tripDeviations(pending, undefined)).toBe(1);
    expect(tripDeviations(clean, cards.d)).toBe(0);
    const trips = [offRoute, detour, pending, clean];
    expect(dayDeviations(trips, cards)).toEqual({ count: 4, trips: 3, pending: 1 });
    expect(deviationsByRoute(trips, cards, PATTERNS)).toEqual([
      { route: '7', count: 3, trips: 2 },
      { route: '12', count: 1, trips: 1 },
    ]);
    expect(deviationsByRoute([clean], cards, PATTERNS)).toEqual([]);
  });

  it('folds routes with fewer deviations into one row', () => {
    const rows = [
      { route: '7', count: 5, trips: 3 },
      { route: '12', count: 2, trips: 2 },
      { route: '3', count: 1, trips: 1 },
      { route: '44', count: 1, trips: 1 },
    ];
    expect(foldDeviations(rows, 2)).toEqual([
      { route: '7', count: 5, trips: 3 },
      { route: 'Остальные 3', count: 4, trips: 4 },
    ]);
    expect(foldDeviations(rows, 4)).toBe(rows);
  });
});

describe('wallboard delays and recent deviations', () => {
  /** Карточка рейса tripId с вхождениями остановок stops. */
  function stopsCard(tripId: string, stops: { status: 'LATE' | 'EARLY' | 'ON_TIME'; delta_s: number }[]): TripCard {
    const base = card(tripId, []);
    return { ...base, verdict: { ...base.verdict, stops: stops.map((s, i) => ({ seq: i + 1, stop_id: `s${String(i)}`, name: `Ост. ${String(i)}`, is_checkpoint: false, planned_time: '2026-11-28T04:00:00Z', actual_time: '2026-11-28T04:10:00Z', ...s })) } };
  }

  it('splits trips with a stop out of the tolerance window into late, early and not yet checked, by route', () => {
    const trips = [
      makeTrip({ trip_id: 'a', pattern_id: '7-F', result: 'PASS', reason_codes: ['CHECKPOINT_OUT_OF_WINDOW'] }),
      makeTrip({ trip_id: 'b', pattern_id: '7-R', result: 'FAIL', reason_codes: ['STOP_OUT_OF_WINDOW'] }),
      makeTrip({ trip_id: 'c', pattern_id: '7-F', reason_codes: ['STOP_OUT_OF_WINDOW'] }),
      makeTrip({ trip_id: 'd', pattern_id: '12-F', reason_codes: ['STOP_OUT_OF_WINDOW'] }),
      makeTrip({ trip_id: 'e', pattern_id: '12-F', reason_codes: ['OFF_ROUTE'] }),
    ];
    const cards = {
      a: stopsCard('a', [{ status: 'ON_TIME', delta_s: 0 }, { status: 'LATE', delta_s: 1020 }]),
      b: stopsCard('b', [{ status: 'EARLY', delta_s: -720 }, { status: 'LATE', delta_s: 960 }]),
      d: stopsCard('d', [{ status: 'EARLY', delta_s: -700 }]),
    };
    const rows = delaysByRoute(trips, cards, PATTERNS);
    expect(rows).toEqual([
      { route: '7', late: 2, early: 0, pending: 1, worstS: 1020 },
      { route: '12', late: 0, early: 1, pending: 0, worstS: 0 },
    ]);
    expect(rows.map(delayTotal)).toEqual([3, 1]);
    expect(foldDelays([...rows, { route: '3', late: 1, early: 0, pending: 0, worstS: 2000 }], 2)).toEqual([rows[0], { route: 'Остальные 2', late: 1, early: 1, pending: 0, worstS: 2000 }]);
  });

  it('counts confirmed deviations of the last two hours by quarter of an hour', () => {
    const now = Date.parse('2026-11-28T10:07:00Z');
    const trip = makeTrip({ trip_id: 'a', reason_codes: ['OFF_ROUTE'], planned_start: '2026-11-28T09:00:00Z', planned_end: '2026-11-28T09:40:00Z' });
    const pending = makeTrip({ trip_id: 'b', reason_codes: ['ODOMETER_DETOUR'], planned_start: '2026-11-28T09:30:00Z', planned_end: '2026-11-28T10:20:00Z' });
    const at = (iso: string) => ({ earliest: iso, latest: iso });
    const cards = {
      a: card('a', [
        makeEvent({ id: '1', start: at('2026-11-28T10:01:00Z') }),
        makeEvent({ id: '2', start: at('2026-11-28T09:14:59Z') }),
        makeEvent({ id: '3', start: at('2026-11-28T09:16:00Z'), type: 'ODOMETER_DETOUR' }),
        makeEvent({ id: '4', start: at('2026-11-28T09:20:00Z'), confirmed: false }),
        makeEvent({ id: '5', start: at('2026-11-28T08:10:00Z') }),
        makeEvent({ id: '6', start: at('2026-11-28T09:50:00Z'), type: 'LONG_DWELL' }),
      ]),
    };
    const r = recentDeviations([trip, pending], cards, now);
    expect(r.buckets).toHaveLength(8);
    expect(new Date(r.buckets[0]?.start ?? 0).toISOString()).toBe('2026-11-28T08:15:00.000Z');
    expect(new Date(r.buckets.at(-1)?.start ?? 0).toISOString()).toBe('2026-11-28T10:00:00.000Z');
    expect(r.buckets.map((b) => b.count)).toEqual([0, 0, 0, 1, 1, 0, 0, 1]);
    expect(r).toMatchObject({ total: 3, pending: 1 });
    expect(r.last?.trip.trip_id).toBe('a');
    expect(new Date(r.last?.at ?? 0).toISOString()).toBe('2026-11-28T10:01:00.000Z');
  });

  it('takes only trips with a deviation whose window touches the last two hours', () => {
    const now = Date.parse('2026-11-28T10:00:00Z');
    const trips = [
      makeTrip({ trip_id: 'old', reason_codes: ['OFF_ROUTE'], planned_start: '2026-11-28T06:00:00Z', planned_end: '2026-11-28T07:40:00Z' }),
      makeTrip({ trip_id: 'edge', reason_codes: ['OFF_ROUTE'], planned_start: '2026-11-28T07:00:00Z', planned_end: '2026-11-28T07:46:00Z' }),
      makeTrip({ trip_id: 'live', reason_codes: ['OFF_ROUTE'], planned_start: '2026-11-28T09:30:00Z', planned_end: '2026-11-28T10:30:00Z' }),
      makeTrip({ trip_id: 'soon', reason_codes: ['OFF_ROUTE'], planned_start: '2026-11-28T10:09:00Z', planned_end: '2026-11-28T10:50:00Z' }),
      makeTrip({ trip_id: 'later', reason_codes: ['OFF_ROUTE'], planned_start: '2026-11-28T10:11:00Z', planned_end: '2026-11-28T10:50:00Z' }),
      makeTrip({ trip_id: 'clean', planned_start: '2026-11-28T09:30:00Z', planned_end: '2026-11-28T10:30:00Z' }),
    ];
    expect(recentDeviationTrips(trips, now).map((t) => t.trip_id)).toEqual(['edge', 'live', 'soon']);
  });
});

describe('wallboard link, pass share and attention', () => {
  const serverNow = Date.parse('2026-11-28T04:10:00Z');

  it('splits vehicles into online, stale and planned vehicles without any data', () => {
    const fleet = [
      makePosition({ device_id: 'A', received_at: '2026-11-28T04:09:50Z' }),
      makePosition({ device_id: 'B', received_at: '2026-11-28T04:05:00Z' }),
      makePosition({ device_id: 'C', received_at: '2026-11-28T04:09:59Z', stale: true }),
    ];
    const trips = [makeTrip({ vehicle_id: 'A' }), makeTrip({ trip_id: 'x', vehicle_id: 'D' }), makeTrip({ trip_id: 'y', vehicle_id: 'D' }), makeTrip({ trip_id: 'z', vehicle_id: '' })];
    expect(linkStatus(fleet, trips, serverNow)).toEqual({ online: 1, stale: 2, noData: 1 });
    expect(linkStatus([], [], serverNow)).toEqual({ online: 0, stale: 0, noData: 0 });
  });

  it('shares credited trips among finished trips with a decision without rounding to 100 or 0 falsely', () => {
    const finished = (result: 'PASS' | 'FAIL' | 'UNKNOWN', n: number) => Array.from({ length: n }, (_, i) => makeTrip({ trip_id: `${result}-${String(i)}`, lifecycle: 'FINISHED', result }));
    expect(passShare([...finished('PASS', 3), ...finished('FAIL', 1), ...finished('UNKNOWN', 2), makeTrip({ result: 'PASS' })])).toEqual({ passed: 3, failed: 1, decided: 4, pct: 75 });
    expect(passShare([...finished('PASS', 199), ...finished('FAIL', 1)]).pct).toBe(99);
    expect(passShare([...finished('PASS', 1), ...finished('FAIL', 300)]).pct).toBe(1);
    expect(passShare(finished('PASS', 5)).pct).toBe(100);
    expect(passShare(finished('FAIL', 5)).pct).toBe(0);
    expect(passShare([makeTrip()])).toEqual({ passed: 0, failed: 0, decided: 0, pct: null });
  });

  it('orders the attention queue like the overview: lost links, failing in progress, decisions, the rest', () => {
    const fleet = [makePosition({ device_id: 'L1', received_at: '2026-11-28T04:00:00Z' }), makePosition({ device_id: 'L2', received_at: '2026-11-28T04:01:00Z' }), makePosition({ device_id: 'OK', received_at: '2026-11-28T04:09:58Z' })];
    const trips = [
      makeTrip({ trip_id: 'lost-1', vehicle_id: 'L1', lifecycle: 'IN_PROGRESS', result: 'PASS' }),
      makeTrip({ trip_id: 'lost-2', vehicle_id: 'L2', lifecycle: 'IN_PROGRESS', result: 'PASS' }),
      makeTrip({ trip_id: 'final-fail', vehicle_id: 'OK', lifecycle: 'FINISHED', status: 'FINAL', result: 'FAIL', reason_codes: ['OFF_ROUTE'], planned_start: '2026-11-28T03:00:00Z' }),
      makeTrip({ trip_id: 'decide', vehicle_id: 'OK', lifecycle: 'FINISHED', status: 'FINAL', result: 'FAIL', reason_codes: ['INSUFFICIENT_EVIDENCE'], planned_start: '2026-11-28T02:00:00Z' }),
      makeTrip({ trip_id: 'live-fail', vehicle_id: 'OK', lifecycle: 'IN_PROGRESS', result: 'FAIL', reason_codes: ['OFF_ROUTE'], planned_start: '2026-11-28T01:00:00Z' }),
      makeTrip({ trip_id: 'manual', vehicle_id: 'OK', lifecycle: 'FINISHED', result: 'PASS', reason_codes: ['MANUAL_CREDIT', 'OFF_ROUTE'] }),
      makeTrip({ trip_id: 'fine', vehicle_id: 'OK', lifecycle: 'FINISHED', result: 'PASS' }),
    ];
    const entries = attentionEntries(trips, fleet, serverNow, 1);
    expect(entries.map((e) => `${e.kind}:${e.trip.trip_id}`)).toEqual(['link:lost-1', 'trip:live-fail', 'trip:decide', 'trip:final-fail', 'link:lost-2']);
    expect(attentionEntries([], fleet, serverNow)).toEqual([]);
  });
});

describe('wallboard axis ticks', () => {
  it('uses steps of 1, 2 or 5 times a power of ten and integer counts', () => {
    expect(axisTicks(3)).toEqual([0, 1, 2, 3]);
    expect(axisTicks(7)).toEqual([0, 2, 4, 6, 8]);
    expect(axisTicks(45)).toEqual([0, 20, 40, 60]);
    expect(axisTicks(100)).toEqual([0, 50, 100]);
    expect(axisTicks(1)).toEqual([0, 1]);
    expect(axisTicks(0)).toEqual([0, 1]);
    expect(axisTicks(Number.NaN)).toEqual([0, 1]);
  });
});
