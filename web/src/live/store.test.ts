import { describe, expect, it } from 'vitest';
import type { StreamMessage } from '../api/types';
import { makePosition, makeTrip } from '../testing/fixtures';
import { initialLiveState, liveReducer, parseStreamMessage, reconnectDelayMs, sortedTrips, type LiveState } from './store';

const snapshot = (over: Partial<Extract<StreamMessage, { type: 'snapshot' }>> = {}): StreamMessage => ({
  type: 'snapshot',
  cursor: 'e1.10',
  resync: false,
  server_time: '2026-11-28T04:05:10Z',
  fleet: [makePosition({ version: 3 })],
  trips: [makeTrip({ revision: 2 })],
  ...over,
});

const apply = (s: LiveState, m: StreamMessage, at = 1000): LiveState => liveReducer(s, { type: 'message', message: m, receivedAt: at });

describe('live store', () => {
  it('replaces state on snapshot and records the server clock offset', () => {
    const at = Date.parse('2026-11-28T04:05:00Z');
    const s = apply(initialLiveState, snapshot(), at);
    expect(s.hasSnapshot).toBe(true);
    expect(s.cursor).toBe('e1.10');
    expect(Object.keys(s.fleet)).toEqual(['SIM-1']);
    expect(s.trips['SYN-V1-01F']?.revision).toBe(2);
    expect(s.serverOffsetMs).toBe(10_000);
    expect(s.resyncCount).toBe(0);
  });

  it('drops trips and vehicles missing from a resync snapshot', () => {
    let s = apply(initialLiveState, snapshot());
    s = apply(s, snapshot({ resync: true, cursor: 'e2.1', fleet: [], trips: [] }));
    expect(s.fleet).toEqual({});
    expect(s.trips).toEqual({});
    expect(s.resyncCount).toBe(1);
  });

  it('applies only newer position versions', () => {
    let s = apply(initialLiveState, snapshot());
    s = apply(s, { type: 'position.delta', cursor: 'e1.11', device_id: 'SIM-1', version: 2, position: makePosition({ version: 2, event_id: 'old' }) });
    expect(s.fleet['SIM-1']?.version).toBe(3);
    expect(s.cursor).toBe('e1.11');
    s = apply(s, { type: 'position.delta', cursor: 'e1.12', device_id: 'SIM-1', version: 4, position: makePosition({ version: 4, event_id: 'new' }) });
    expect(s.fleet['SIM-1']?.event_id).toBe('new');
    s = apply(s, { type: 'position.delta', cursor: 'e1.13', device_id: 'SIM-2', version: 1, position: makePosition({ device_id: 'SIM-2' }) });
    expect(Object.keys(s.fleet).sort()).toEqual(['SIM-1', 'SIM-2']);
  });

  it('applies only newer trip revisions and keeps planned fields', () => {
    let s = apply(initialLiveState, snapshot());
    const revised = (revision: number, result: 'PASS' | 'FAIL'): StreamMessage => ({
      type: 'trip.revised',
      cursor: `e1.${20 + revision}`,
      trip_id: 'SYN-V1-01F',
      version: revision,
      trip: { trip_id: 'SYN-V1-01F', revision, lifecycle: 'IN_PROGRESS', status: 'PROVISIONAL', result, reason_codes: result === 'FAIL' ? ['OFF_ROUTE'] : [] },
    });
    s = apply(s, revised(2, 'FAIL'));
    expect(s.trips['SYN-V1-01F']?.result).toBe('UNKNOWN');
    s = apply(s, revised(3, 'FAIL'));
    const t = s.trips['SYN-V1-01F'];
    expect(t?.result).toBe('FAIL');
    expect(t?.reason_codes).toEqual(['OFF_ROUTE']);
    expect(t?.planned_start).toBe('2026-11-28T04:00:00Z');
    expect(t?.vehicle_id).toBe('SIM-1');
    expect(s.incompleteTrips).toEqual([]);
  });

  it('marks trips first seen in a delta as incomplete', () => {
    let s = apply(initialLiveState, snapshot({ trips: [] }));
    s = apply(s, {
      type: 'trip.revised',
      cursor: 'e1.30',
      trip_id: 'NEW',
      version: 1,
      trip: { trip_id: 'NEW', revision: 1, lifecycle: 'IN_PROGRESS', status: 'PROVISIONAL', result: 'UNKNOWN', reason_codes: [] },
    });
    expect(s.incompleteTrips).toEqual(['NEW']);
    expect(s.trips['NEW']?.planned_start).toBe('');
  });

  it('moves the cursor on resumed and tracks disconnection time', () => {
    let s = apply(initialLiveState, snapshot());
    s = apply(s, { type: 'resumed', cursor: 'e1.99' });
    expect(s.cursor).toBe('e1.99');
    s = liveReducer(s, { type: 'connection', state: 'reconnecting', at: 5000 });
    expect(s.disconnectedAt).toBe(5000);
    s = liveReducer(s, { type: 'connection', state: 'reconnecting', at: 9000 });
    expect(s.disconnectedAt).toBe(5000);
    s = liveReducer(s, { type: 'connection', state: 'open', at: 9500 });
    expect(s.disconnectedAt).toBeNull();
    expect(liveReducer(s, { type: 'reset' })).toBe(initialLiveState);
  });

  it('parses only known stream messages', () => {
    expect(parseStreamMessage('{"type":"resumed","cursor":"e.1"}')).toEqual({ type: 'resumed', cursor: 'e.1' });
    expect(parseStreamMessage('{"type":"other","cursor":"e.1"}')).toBeNull();
    expect(parseStreamMessage('{"type":"resumed"}')).toBeNull();
    expect(parseStreamMessage('not json')).toBeNull();
    expect(parseStreamMessage('null')).toBeNull();
  });

  it('backs off reconnects up to 30 s and sorts trips by plan', () => {
    expect([0, 1, 2, 3, 4, 5, 9].map(reconnectDelayMs)).toEqual([1000, 2000, 5000, 10_000, 20_000, 30_000, 30_000]);
    const trips = { b: makeTrip({ trip_id: 'b', planned_start: '2026-11-28T05:00:00Z' }), a: makeTrip({ trip_id: 'a', planned_start: '2026-11-28T05:00:00Z' }), c: makeTrip({ trip_id: 'c', planned_start: '2026-11-28T04:00:00Z' }) };
    expect(sortedTrips(trips).map((t) => t.trip_id)).toEqual(['c', 'a', 'b']);
  });
});
