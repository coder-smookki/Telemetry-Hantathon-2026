import { describe, expect, it } from 'vitest';
import type { AuditRecord, ServerDaySummary } from '../api/types';
import { auditActionLabel, auditEntries, fromServerSummary, localDate, percent } from './summary';

/** Счётчики сводки сервера с нулями, кроме заданных. */
function counts(c: Partial<ServerDaySummary>): Omit<ServerDaySummary, 'tenant_id' | 'date' | 'routes' | 'generated_at'> {
  return { trips: 0, passed: 0, failed: 0, unknown: 0, scheduled: 0, provisional: 0, final: 0, deviations: 0, manual_decisions: 0, ...c };
}

describe('manager summary', () => {
  it('reads the server summary with per-route rows', () => {
    const s = fromServerSummary({
      tenant_id: 'default',
      date: '2026-11-28',
      generated_at: '2026-11-28T12:00:00Z',
      ...counts({ trips: 25, passed: 15, failed: 7, unknown: 3, provisional: 2, deviations: 10, manual_decisions: 1 }),
      routes: [{ route_number: '12', ...counts({ trips: 25, passed: 15, failed: 7 }) }, { route_number: '', ...counts({ trips: 1 }) }],
    });
    expect(s).toMatchObject({ date: '2026-11-28', trips_total: 25, passed: 15, failed: 7, deviations: 10, manual_decisions: 1 });
    expect(s.routes.map((r) => [r.route, r.trips_total, r.passed])).toEqual([
      ['12', 25, 15],
      ['без маршрута', 1, 0],
    ]);
  });

  it('dates trips in the given time zone and formats shares', () => {
    expect(localDate(Date.parse('2026-11-28T20:00:00Z'), 'Asia/Yekaterinburg')).toBe('2026-11-29');
    expect(localDate(Date.parse('2026-11-28T20:00:00Z'), 'UTC')).toBe('2026-11-28');
    expect(percent(3, 4)).toBe('75 %');
    expect(percent(0, 0)).toBe('-');
  });

  it('shows the action log newest first and labels the actions the server writes', () => {
    const rec = (seq: number, r: Partial<AuditRecord>): AuditRecord => ({ seq, tenant_id: 'default', at: '2026-11-28T05:00:00Z', actor: 'disp-1', role: 'dispatcher', action: 'decision.set', ...r });
    const log = auditEntries([
      rec(7, { trip_id: 'T1', result: 'PASS', reason: 'маяки' }),
      rec(9, { action: 'zone.add', zone_id: 'z1', reason: 'глушение' }),
      rec(8, { action: 'recompute.range', detail: 'trips=3 revised=1' }),
    ]);
    expect(log.map((e) => e.seq)).toEqual([9, 8, 7]);
    expect(log[0]).toMatchObject({ actor: 'disp-1', zone_id: 'z1', reason: 'глушение', trip_id: '' });
    expect(log[1]?.reason).toBe('trips=3 revised=1');
    expect(log[2]).toMatchObject({ trip_id: 'T1', result: 'PASS' });
    for (const a of ['decision.set', 'decision.revoke', 'zone.add', 'zone.remove', 'recompute.trip', 'recompute.range', 'history.reload', 'access.denied'] as const) {
      expect(auditActionLabel(a)).not.toBe(a);
    }
    expect(auditActionLabel('zone.delete')).toBe('zone.delete');
  });
});
