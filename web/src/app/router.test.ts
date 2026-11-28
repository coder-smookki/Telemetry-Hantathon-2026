import { describe, expect, it } from 'vitest';
import { emptyTripsQuery, formatRoute, parseRoute } from './router';

describe('router', () => {
  it('parses known routes', () => {
    expect(parseRoute('')).toEqual({ name: 'overview' });
    expect(parseRoute('#/')).toEqual({ name: 'overview' });
    expect(parseRoute('#/events')).toEqual({ name: 'events' });
    expect(parseRoute('#/board')).toEqual({ name: 'board' });
    expect(parseRoute('#/trips')).toEqual({ name: 'trips', query: emptyTripsQuery });
    expect(parseRoute('#/trips?lifecycle=FINISHED&result=FAIL')).toEqual({
      name: 'trips',
      query: { ...emptyTripsQuery, lifecycle: 'FINISHED', result: 'FAIL' },
    });
    expect(parseRoute('#/nowhere')).toEqual({ name: 'not-found', path: '/nowhere' });
  });

  it('round-trips trip ids with slashes and spaces', () => {
    const id = 'DEMO-12/2026-11-24/1F';
    const hash = formatRoute({ name: 'trip', tripId: id });
    expect(hash).toBe('#/trips/DEMO-12%2F2026-11-24%2F1F');
    expect(parseRoute(hash)).toEqual({ name: 'trip', tripId: id });
    expect(parseRoute(formatRoute({ name: 'trip', tripId: 'a b' }))).toEqual({ name: 'trip', tripId: 'a b' });
  });

  it('rejects malformed percent-encoding', () => {
    expect(parseRoute('#/trips/%E0%A4%A')).toEqual({ name: 'not-found', path: '/trips/%E0%A4%A' });
  });

  it('formats trip filters without empty values', () => {
    expect(formatRoute({ name: 'trips', query: emptyTripsQuery })).toBe('#/trips');
    expect(formatRoute({ name: 'trips', query: { ...emptyTripsQuery, status: 'FINAL', q: 'SYN' } })).toBe('#/trips?status=FINAL&q=SYN');
  });
});
