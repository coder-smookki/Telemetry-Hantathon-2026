import { describe, expect, it } from 'vitest';
import type { StreamMessage, TripSummary } from '../api/types';
import { makePosition, makeTrip } from '../testing/fixtures';
import { NOTICE_LIMIT, mergeNotices, needsDecision, noticesFor, unreadCount, visibleToasts, type AppNotice } from './notify';
import { initialLiveState, liveReducer, type LiveState } from './store';

const revised = (trip: Partial<TripSummary> & { revision: number }, tripId = 'SYN-V1-01F'): StreamMessage => ({
  type: 'trip.revised',
  cursor: `e1.${String(trip.revision)}`,
  trip_id: tripId,
  version: trip.revision,
  trip: { trip_id: tripId, lifecycle: 'IN_PROGRESS', status: 'PROVISIONAL', result: 'UNKNOWN', reason_codes: [], ...trip },
});

const ctx = (trips: TripSummary[] = [makeTrip()], fleet = [makePosition()]) => ({
  trips: Object.fromEntries(trips.map((t) => [t.trip_id, t])),
  fleet: Object.fromEntries(fleet.map((p) => [p.device_id, p])),
});

const notice = (id: string, at: number, kind: AppNotice['kind'] = 'deviation'): AppNotice => ({ id, kind, title: id, text: '', tripId: null, deviceId: null, at });

describe('dispatcher notifications', () => {
  it('reports a new deviation once, with the vehicle and revision', () => {
    const n = noticesFor(ctx(), revised({ revision: 2, result: 'FAIL', reason_codes: ['OFF_ROUTE'] }), 5000);
    expect(n).toHaveLength(1);
    expect(n[0]).toMatchObject({ kind: 'deviation', title: 'Сход с маршрута', tripId: 'SYN-V1-01F', deviceId: 'SIM-1', at: 5000 });
    expect(n[0]?.text).toBe('Рейс SYN-V1-01F, ТС SIM-1, ревизия 2');
    const known = ctx([makeTrip({ revision: 2, result: 'FAIL', reason_codes: ['OFF_ROUTE'] })]);
    expect(noticesFor(known, revised({ revision: 3, result: 'FAIL', reason_codes: ['OFF_ROUTE'] }), 6000)).toEqual([]);
  });

  it('reports an odometer detour as a deviation', () => {
    const n = noticesFor(ctx(), revised({ revision: 2, reason_codes: ['ODOMETER_DETOUR'] }), 1);
    expect(n.map((x) => x.title)).toEqual(['Объезд по одометру']);
  });

  it('ignores stale or repeated revisions and snapshots', () => {
    const known = ctx([makeTrip({ revision: 5 })]);
    expect(noticesFor(known, revised({ revision: 4, reason_codes: ['OFF_ROUTE'] }), 1)).toEqual([]);
    const snapshot: StreamMessage = { type: 'snapshot', cursor: 'e2.1', resync: true, server_time: '2026-11-28T05:00:00Z', fleet: [], trips: [makeTrip({ result: 'FAIL', reason_codes: ['OFF_ROUTE'] })] };
    expect(noticesFor(ctx(), snapshot, 1)).toEqual([]);
  });

  it('asks for a dispatcher decision when a finished trip lacks proof', () => {
    const n = noticesFor(ctx(), revised({ revision: 2, lifecycle: 'FINISHED', status: 'FINAL', result: 'FAIL', reason_codes: ['INSUFFICIENT_EVIDENCE'] }), 1);
    expect(n.map((x) => x.kind)).toEqual(['decision']);
    expect(n[0]?.text).toContain('не доказано данными ГЛОНАСС/GPS');
    const unknown = noticesFor(ctx(), revised({ revision: 2, lifecycle: 'FINISHED', status: 'FINAL', result: 'UNKNOWN', reason_codes: ['GNSS_INTERFERENCE'] }), 1);
    expect(unknown.map((x) => x.kind)).toEqual(['decision']);
    expect(unknown[0]?.text).toContain('итог не определён');
  });

  it('does not ask again after a manual decision or for running trips', () => {
    expect(needsDecision({ lifecycle: 'FINISHED', result: 'PASS', reason_codes: ['INSUFFICIENT_EVIDENCE', 'MANUAL_CREDIT'] })).toBe(false);
    expect(needsDecision({ lifecycle: 'IN_PROGRESS', result: 'UNKNOWN', reason_codes: ['GNSS_INTERFERENCE'] })).toBe(false);
    expect(needsDecision({ lifecycle: 'FINISHED', result: 'FAIL', reason_codes: ['OFF_ROUTE'] })).toBe(false);
    const waiting = ctx([makeTrip({ revision: 2, lifecycle: 'FINISHED', status: 'FINAL', result: 'FAIL', reason_codes: ['INSUFFICIENT_EVIDENCE'] })]);
    expect(noticesFor(waiting, revised({ revision: 3, lifecycle: 'FINISHED', status: 'FINAL', result: 'FAIL', reason_codes: ['INSUFFICIENT_EVIDENCE'] }), 1)).toEqual([]);
  });

  it('reports link loss when a vehicle becomes stale, linked to its running trip', () => {
    const stale: StreamMessage = { type: 'position.delta', cursor: 'e1.9', device_id: 'SIM-1', version: 2, position: makePosition({ version: 2, stale: true }) };
    const n = noticesFor(ctx(), stale, 7);
    expect(n).toHaveLength(1);
    expect(n[0]).toMatchObject({ kind: 'link-lost', title: 'Потеря связи с ТС', deviceId: 'SIM-1', tripId: 'SYN-V1-01F' });
    expect(noticesFor(ctx([], [makePosition({ stale: true })]), { ...stale, version: 3 }, 8)).toEqual([]);
    const fresh: StreamMessage = { ...stale, version: 3, position: makePosition({ version: 3, stale: false }) };
    expect(noticesFor(ctx(), fresh, 9)).toEqual([]);
  });

  it('keeps the newest notices first without repeats and counts unread ones', () => {
    const list = mergeNotices([notice('a', 1)], [notice('b', 2), notice('a', 3), notice('c', 4)]);
    expect(list.map((n) => n.id)).toEqual(['c', 'b', 'a']);
    expect(unreadCount(list, 2)).toBe(1);
    const many = mergeNotices([], Array.from({ length: NOTICE_LIMIT + 10 }, (_, i) => notice(`n${String(i)}`, i)));
    expect(many).toHaveLength(NOTICE_LIMIT);
    expect(many[0]?.id).toBe(`n${String(NOTICE_LIMIT + 9)}`);
  });

  it('shows toasts for a limited time unless closed', () => {
    const list = [notice('d', 0, 'decision'), notice('x', 0, 'deviation')];
    expect(visibleToasts(list, new Set(), 5000).map((n) => n.id)).toEqual(['d', 'x']);
    expect(visibleToasts(list, new Set(), 15_000).map((n) => n.id)).toEqual(['d']);
    expect(visibleToasts(list, new Set(['d']), 5000).map((n) => n.id)).toEqual(['x']);
  });

  it('collects notices in the live reducer and marks them read', () => {
    const snap: StreamMessage = { type: 'snapshot', cursor: 'e1.1', resync: false, server_time: '2026-11-28T04:05:00Z', fleet: [makePosition()], trips: [makeTrip()] };
    let s: LiveState = liveReducer(initialLiveState, { type: 'message', message: snap, receivedAt: 1000 });
    expect(s.notices).toEqual([]);
    s = liveReducer(s, { type: 'message', message: revised({ revision: 2, result: 'FAIL', reason_codes: ['OFF_ROUTE'] }), receivedAt: 2000 });
    expect(s.notices.map((n) => n.kind)).toEqual(['deviation']);
    expect(unreadCount(s.notices, s.noticesReadAt)).toBe(1);
    s = liveReducer(s, { type: 'notices-read', at: 2500 });
    expect(unreadCount(s.notices, s.noticesReadAt)).toBe(0);
    s = liveReducer(s, { type: 'message', message: { ...snap, resync: true, cursor: 'e2.1' }, receivedAt: 3000 });
    expect(s.notices).toHaveLength(1);
  });
});
