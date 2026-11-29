import { describe, expect, it } from 'vitest';
import type { ControlEvent, RoutePattern, TripCard, TripSummary } from '../api/types';
import { coveragePct, deltaMinutes, deviationNumber, durationRange, eventMeta, legText, reasonShort, revisionNote, routeLabel, terminals, tripMatches, tripSubtitle, tripTitle } from './trip';

const pattern: RoutePattern = {
  pattern_id: 'R12-F',
  route_number: '12',
  direction: 'forward',
  shape: [],
  stops: [
    { seq: 1, stop_id: 's1', name: 'Центральная', pos: { lat: 55.78, lon: 49.1 }, is_checkpoint: true },
    { seq: 2, stop_id: 's2', name: 'Вокзал', pos: { lat: 55.79, lon: 49.12 }, is_checkpoint: true },
  ],
};

const trip: TripSummary = {
  trip_id: 'T1',
  pattern_id: 'R12-F',
  vehicle_id: 'А027',
  planned_start: '2026-11-28T10:00:00Z',
  planned_end: '2026-11-28T10:28:00Z',
  lifecycle: 'FINISHED',
  status: 'FINAL',
  result: 'FAIL',
  revision: 2,
  reason_codes: ['OFF_ROUTE'],
};

const deviation: ControlEvent = {
  id: 'e1',
  type: 'OFF_ROUTE',
  trip_id: 'T1',
  start: { earliest: '2026-11-28T10:13:52Z', latest: '2026-11-28T10:14:00Z' },
  end: { earliest: '2026-11-28T10:15:24Z', latest: '2026-11-28T10:15:41Z' },
  observed_duration_s: 84,
  max_duration_s: 109,
  max_distance_m: 186,
  stop_seq: 1,
  confirmed: true,
};

describe('trip labels', () => {
  it('builds the title, subtitle and route labels from the pattern', () => {
    expect(tripTitle(trip, pattern)).toBe('10:00-10:28 · маршрут 12');
    expect(tripSubtitle(trip, pattern)).toBe('А027 · Центральная -> Вокзал');
    expect(routeLabel(null, 'P9')).toBe('вариант P9');
    expect(terminals(null)).toBe('');
  });

  it('describes deviations, legs and durations', () => {
    expect(deviationNumber(0)).toBe('№01');
    expect(eventMeta(deviation)).toBe('10:14 · 186 м · 1 мин 24 с · подтверждён');
    expect(durationRange(deviation)).toBe('1 мин 24 с (до 1 мин 49 с)');
    const stops = [
      { seq: 1, stop_id: 's1', name: 'А', is_checkpoint: true, status: 'ON_TIME' as const },
      { seq: 2, stop_id: 's2', name: 'Б', is_checkpoint: false, status: 'ON_TIME' as const },
    ];
    expect(legText(deviation, stops)).toBe('участок 01->02');
    expect(deltaMinutes(17 * 60)).toBe('+17 мин');
    expect(coveragePct({ observed_s: 62, unknown_s: 38 })).toBe(62);
  });

  it('gives a short reason from the card and falls back to reason codes', () => {
    const card = {
      trip_id: 'T1',
      revision: 2,
      lifecycle: 'FINISHED',
      coverage: { observed_s: 100, unknown_s: 0 },
      verdict: { violations: [deviation], criterion_a: { enabled: true, state: 'PASS' }, criterion_b: { enabled: true, state: 'PASS' }, criterion_c: { enabled: true, state: 'FAIL' }, stops: [], reason_codes: ['OFF_ROUTE'] },
    } as unknown as TripCard;
    expect(reasonShort(trip, card)).toBe('Сход 186 м (C)');
    expect(reasonShort(trip)).toBe('Сход с маршрута');
    expect(revisionNote(trip)).toBe('2');
    expect(revisionNote({ ...trip, result: 'UNKNOWN', reason_codes: ['INSUFFICIENT_EVIDENCE'] })).toBe('2 · ждёт решения');
  });

  it('matches the search by trip, vehicle, route and terminals', () => {
    expect(tripMatches(trip, pattern, 'а027')).toBe(true);
    expect(tripMatches(trip, pattern, 'маршрут 12')).toBe(true);
    expect(tripMatches(trip, pattern, 'вокзал')).toBe(true);
    expect(tripMatches(trip, pattern, 'нет')).toBe(false);
  });
});
