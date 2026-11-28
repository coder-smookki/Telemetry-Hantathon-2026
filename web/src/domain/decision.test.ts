import { describe, expect, it } from 'vitest';
import type { TripCard } from '../api/types';
import { capabilitiesFor } from '../auth/role';
import { makeVerdict } from '../testing/fixtures';
import { REASON_MAX, REASON_PRESETS, cardNeedsDecision, decisionNote, decisionSubmitLabel, decisionTitle, driverContact, rangeError, rangeResultText, reasonError, telHref, tripActions } from './decision';

/** Карточка рейса по вердикту v. */
function card(over: Partial<TripCard> = {}, verdict = makeVerdict()): TripCard {
  return {
    trip_id: verdict.trip_id,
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
    ...over,
  };
}

const manual = { trip_id: 'SYN-V1-01F', tenant_id: 'default', result: 'PASS' as const, reason: 'Погрешность у канала', decided_by: 'dispatcher-1', decided_at: '2026-11-28T05:00:00Z' };

describe('manual decision actions', () => {
  it('offers manual credit and fail only to the dispatcher of a started trip', () => {
    const c = card();
    expect(tripActions(capabilitiesFor('dispatcher'), c)).toEqual({ credit: true, fail: true, revoke: false, recompute: false, contact: true, check: true });
    expect(tripActions(capabilitiesFor('manager'), c)).toEqual({ credit: false, fail: false, revoke: false, recompute: false, contact: false, check: true });
    expect(tripActions(capabilitiesFor('engineer'), c)).toEqual({ credit: false, fail: false, revoke: false, recompute: true, contact: false, check: true });
    const scheduled = card({ lifecycle: 'SCHEDULED' }, makeVerdict({ lifecycle: 'SCHEDULED', status: 'PROVISIONAL', result: 'UNKNOWN' }));
    expect(tripActions(capabilitiesFor('dispatcher'), scheduled).credit).toBe(false);
  });

  it('offers revoke instead of a second decision when a manual decision exists', () => {
    const c = card({ result: 'PASS' }, makeVerdict({ result: 'PASS', manual, auto_result: 'FAIL', reason_codes: ['MANUAL_CREDIT'] }));
    const a = tripActions(capabilitiesFor('dispatcher'), c);
    expect([a.credit, a.fail, a.revoke]).toEqual([false, false, true]);
    expect(tripActions(capabilitiesFor('manager'), c).revoke).toBe(false);
  });

  it('requires a reason of sensible length', () => {
    expect(reasonError('')).toContain('Укажите причину');
    expect(reasonError('   ')).toContain('Укажите причину');
    expect(reasonError('ok')).toContain('короткая');
    expect(reasonError('ДТП')).toBeNull();
    expect(reasonError('x'.repeat(REASON_MAX + 1))).toContain('длинная');
    expect(reasonError('Объезд согласован\nДТП на перекрёстке')).toBeNull();
    expect(reasonError('Объезд\u0007 согласован')).toContain('служебные символы');
    for (const p of [...REASON_PRESETS.PASS, ...REASON_PRESETS.FAIL]) {
      expect(reasonError(p)).toBeNull();
      expect(p).not.toMatch(/(^|[^/])GPS/);
    }
  });

  it('names the dialog and warns when the trip is still running', () => {
    expect(decisionTitle('PASS', 'T1')).toBe('Ручной зачёт рейса T1');
    expect(decisionTitle('FAIL', 'T1')).toBe('Ручной незачёт рейса T1');
    expect(decisionSubmitLabel('PASS')).toBe('Зачесть рейс');
    expect(decisionNote('IN_PROGRESS')).toMatch(/^Рейс ещё в пути\./);
    expect(decisionNote('FINISHED')).toContain('новой ревизией');
  });

  it('flags finished trips without proof as waiting for the dispatcher', () => {
    const insufficient = makeVerdict({ result: 'FAIL', reason_codes: ['INSUFFICIENT_EVIDENCE'] });
    expect(cardNeedsDecision(card({ reason_codes: ['INSUFFICIENT_EVIDENCE'] }, insufficient))).toBe(true);
    expect(cardNeedsDecision(card({ reason_codes: ['GNSS_INTERFERENCE'] }, makeVerdict({ reason_codes: ['GNSS_INTERFERENCE'] })))).toBe(true);
    expect(cardNeedsDecision(card())).toBe(false);
    expect(cardNeedsDecision(card({ reason_codes: ['INSUFFICIENT_EVIDENCE'] }, makeVerdict({ manual, reason_codes: ['INSUFFICIENT_EVIDENCE'] })))).toBe(false);
  });

  it('shows the driver contact from the plan or nothing', () => {
    expect(driverContact(card())).toBeNull();
    expect(driverContact(card({ driver: { name: ' ', phone: '' } }))).toBeNull();
    expect(driverContact(card({ driver: { name: 'Водитель 1', phone: '+7 900 000-00-00' } }))).toEqual({ name: 'Водитель 1', phone: '+7 900 000-00-00' });
    expect(telHref('+7 900 000-00-00')).toBe('tel:+79000000000');
    expect(telHref('нет')).toBeNull();
  });

  it('checks the recompute period and summarises its result', () => {
    expect(rangeError('2026-11-27T00:00', '2026-11-28T00:00')).toBeNull();
    expect(rangeError('', '2026-11-28T00:00')).toContain('Укажите');
    expect(rangeError('2026-11-28T00:00', '2026-11-27T00:00')).toContain('позже начала');
    expect(rangeError('2026-11-01T00:00', '2026-11-28T00:00')).toContain('7 суток');
    expect(rangeResultText({ trips: ['a', 'b'], revised: [] })).toBe('Пересчитано рейсов: 2; решения не изменились.');
    expect(rangeResultText({ trips: ['a', 'b', 'c', 'd', 'e', 'f', 'g'], revised: ['a', 'b', 'c', 'd', 'e', 'f'] })).toBe(
      'Пересчитано рейсов: 7; новая ревизия у 6: a, b, c, d, e и ещё 1.',
    );
    expect(rangeResultText(null)).toBe('Пересчёт выполнен.');
  });
});
