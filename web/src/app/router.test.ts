import { describe, expect, it } from 'vitest';
import { emptyPeriodQuery } from '../domain/period';
import { emptyEventsQuery, emptyTripsQuery, formatRoute, parseRoute, type Route } from './router';

describe('router', () => {
  it('round-trips every route through the hash', () => {
    const routes: Route[] = [
      { name: 'overview' },
      { name: 'trips', query: emptyTripsQuery },
      { name: 'trips', query: { ...emptyTripsQuery, tab: 'finished', result: 'FAIL', q: 'А027' } },
      { name: 'trips', query: { ...emptyTripsQuery, period: '7d', route: '12' } },
      { name: 'trips', query: { ...emptyTripsQuery, tab: 'finished', page: '2', size: '50' } },
      { name: 'trips', query: { ...emptyTripsQuery, period: 'custom', from: '2026-11-01', to: '2026-11-15' } },
      { name: 'trip', tripId: 'TL 1/2', view: 'overview', at: '' },
      { name: 'trip', tripId: 'T1', view: 'stops', at: '' },
      { name: 'trip', tripId: 'T1', view: 'events', at: '' },
      { name: 'trip', tripId: 'T1', view: 'replay', at: '' },
      { name: 'trip', tripId: 'T1', view: 'decision', at: '' },
      { name: 'trip', tripId: 'T1', view: 'eta', at: '' },
      { name: 'trip', tripId: 'T1', view: 'replay', at: '2026-11-28T10:14:00Z' },
      { name: 'evidence', tripId: 'T1', eventId: 'dev/1' },
      { name: 'vehicle', deviceId: 'А041' },
      { name: 'events', query: { ...emptyEventsQuery, state: 'new', id: 'T1:e1' } },
      { name: 'events', query: { ...emptyEventsQuery, state: 'closed', type: 'OFF_ROUTE', page: '3', size: '50', group: 'all' } },
      { name: 'policies' },
      { name: 'park' },
      { name: 'notifications' },
      { name: 'profile' },
      { name: 'settings', section: '' },
      { name: 'settings', section: 'notifications' },
      { name: 'more' },
      { name: 'reports' },
      { name: 'zones' },
      { name: 'summary', query: { period: 'custom', from: '2026-11-28', to: '2026-11-28' } },
      { name: 'summary', query: { period: '30d', from: '', to: '' } },
      { name: 'summary', query: emptyPeriodQuery },
      { name: 'audit' },
      { name: 'board' },
      { name: 'demo' },
    ];
    for (const r of routes) {
      expect(parseRoute(formatRoute(r))).toEqual(r);
    }
  });

  it('parses empty and unknown addresses', () => {
    expect(parseRoute('')).toEqual({ name: 'overview' });
    expect(parseRoute('#/')).toEqual({ name: 'overview' });
    expect(parseRoute('#/nope')).toEqual({ name: 'not-found', path: '/nope' });
    expect(parseRoute('#/trips/T1/unknown')).toEqual({ name: 'not-found', path: '/trips/T1/unknown' });
    expect(parseRoute('#/trips/%E0%A4%A')).toEqual({ name: 'not-found', path: '/trips/%E0%A4%A' });
    expect(parseRoute('#/summary?date=bad')).toEqual({ name: 'summary', query: emptyPeriodQuery });
    expect(parseRoute('#/settings?section=nope')).toEqual({ name: 'settings', section: '' });
  });

  it('keeps the period in the address and reads the old summary link of one day', () => {
    expect(parseRoute('#/summary?date=2026-11-28')).toEqual({ name: 'summary', query: { period: 'custom', from: '2026-11-28', to: '2026-11-28' } });
    expect(formatRoute({ name: 'summary', query: { period: 'custom', from: '2026-11-23', to: '2026-11-29' } })).toBe('#/summary?period=custom&from=2026-11-23&to=2026-11-29');
    expect(formatRoute({ name: 'trips', query: { ...emptyTripsQuery, period: 'yesterday' } })).toBe('#/trips?period=yesterday');
    expect(parseRoute('#/trips?period=custom&from=2026-11-01&to=junk')).toEqual({ name: 'trips', query: { ...emptyTripsQuery, period: 'custom', from: '2026-11-01', to: '' } });
  });
});
