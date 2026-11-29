import { describe, expect, it } from 'vitest';
import { ApiError } from '../api/client';
import type { AuditRecord, DaySummary, ServerDaySummary } from '../api/types';
import {
  aggregatePeriod,
  auditActionLabel,
  auditEntries,
  auditReasonText,
  breakdown,
  csvText,
  daysCsv,
  decidedShare,
  emptyCounts,
  fromServerSummary,
  loadPeriodSummary,
  localDate,
  percent,
  routesCsv,
  settleLimited,
  type SummaryCounts,
} from './summary';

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

  it('explains access denials in Russian and keeps unknown reasons', () => {
    expect(auditReasonText('access.denied', 'GET /api/v1/summary: role engineer lacks permission summary')).toBe('GET /api/v1/summary: у роли «инженер данных» нет права «сводка за день»');
    expect(auditReasonText('access.denied', 'POST /api/v1/telemetry: device is not registered to source sim')).toBe('POST /api/v1/telemetry: устройство не закреплено за источником sim');
    expect(auditReasonText('access.denied', 'POST /api/v1/telemetry: key is bound to source sim')).toBe('POST /api/v1/telemetry: ключ закреплён за источником sim');
    expect(auditReasonText('access.denied', 'GET /api/v1/x: something else')).toBe('GET /api/v1/x: something else');
    expect(auditReasonText('decision.set', 'Объезд согласован')).toBe('Объезд согласован');
  });
});

/** Сводка дня date с нулями, кроме заданных счётчиков c, и строками маршрутов routes. */
function day(date: string, c: Partial<SummaryCounts>, routes: [string, Partial<SummaryCounts>][] = []): DaySummary {
  return { date, ...emptyCounts(), ...c, routes: routes.map(([route, rc]) => ({ route, ...emptyCounts(), ...rc })) };
}

/** Сводки дней периода 27-29.11: за 28.11 сервер не ответил. */
function twoDays(): Map<string, DaySummary> {
  return new Map([
    ['2026-11-27', day('2026-11-27', { trips_total: 10, passed: 7, failed: 3, final: 10, deviations: 2 }, [['12', { trips_total: 6, passed: 4, failed: 2, final: 6, deviations: 2 }], ['3', { trips_total: 4, passed: 3, failed: 1, final: 4 }]])],
    ['2026-11-29', day('2026-11-29', { trips_total: 8, passed: 1, failed: 1, unknown: 6, scheduled: 4, provisional: 4, manual_decisions: 1 }, [['12', { trips_total: 8, passed: 1, failed: 1, unknown: 6, scheduled: 4, provisional: 4, manual_decisions: 1 }]])],
  ]);
}

describe('summary over a period', () => {
  it('does not count trips that have not started as undetermined', () => {
    const live = fromServerSummary({ tenant_id: 'default', date: '2026-11-29', generated_at: '2026-11-29T05:00:00Z', ...counts({ trips: 526, passed: 1, unknown: 525, scheduled: 520, provisional: 6 }), routes: [] });
    expect(live).toMatchObject({ trips_total: 526, unknown: 525, scheduled: 520, provisional: 6, final: 0 });
    const b = breakdown(live);
    expect(b).toEqual({ passed: 1, failed: 0, undetermined: 5, notStarted: 520, decided: 1 });
    expect(b.passed + b.failed + b.undetermined + b.notStarted).toBe(live.trips_total);
    expect(decidedShare(1, b.decided)).toBe('100 % от 1 рейса с решением');
    expect(decidedShare(3, 22)).toBe('14 % от 22 рейсов с решением');
    expect(decidedShare(0, 0)).toBe('решений пока нет');
  });

  it('sums days and routes and recomputes shares, listing days without an answer', () => {
    const s = aggregatePeriod({ from: '2026-11-27', to: '2026-11-29' }, twoDays());
    expect(s.days.map((d) => [d.day, d.counts?.trips_total ?? null])).toEqual([
      ['2026-11-27', 10],
      ['2026-11-28', null],
      ['2026-11-29', 8],
    ]);
    expect(s.missing).toEqual(['2026-11-28']);
    expect(s.totals).toEqual({ trips_total: 18, passed: 8, failed: 4, unknown: 6, scheduled: 4, provisional: 4, final: 10, deviations: 2, manual_decisions: 1, failed_proven: 0, failed_data: 0, failed_config: 0, failed_manual: 0 });
    expect(s.routes.map((r) => [r.route, r.trips_total, r.passed, r.failed, r.scheduled])).toEqual([
      ['3', 4, 3, 1, 0],
      ['12', 14, 5, 3, 4],
    ]);
    const b = breakdown(s.totals);
    expect(b).toEqual({ passed: 8, failed: 4, undetermined: 2, notStarted: 4, decided: 12 });
    expect(percent(b.passed, b.decided)).toBe('67 %');
  });

  it('runs at most four day requests at a time and keeps the order of the days', async () => {
    let active = 0;
    let peak = 0;
    const res = await settleLimited([1, 2, 3, 4, 5, 6, 7, 8, 9], 4, async (n) => {
      active += 1;
      peak = Math.max(peak, active);
      await new Promise((r) => setTimeout(r, 2 * (n % 3)));
      active -= 1;
      if (n === 5) {
        throw new Error('boom');
      }
      return n * 10;
    });
    expect(peak).toBe(4);
    expect(res.map((r) => (r.status === 'fulfilled' ? r.value : 'error'))).toEqual([10, 20, 30, 40, 'error', 60, 70, 80, 90]);
    const ctrl = new AbortController();
    const started: number[] = [];
    const aborted = settleLimited(
      [1, 2, 3, 4, 5, 6],
      2,
      async (n) => {
        started.push(n);
        if (n === 2) {
          ctrl.abort();
        }
        await new Promise((r) => setTimeout(r, 1));
        return n;
      },
      ctrl.signal,
    );
    await expect(aborted).rejects.toMatchObject({ name: 'AbortError' });
    expect(started).toEqual([1, 2]);
  });

  it('loads a period day by day, keeps the days that answered and fails only when none did', async () => {
    const days = twoDays();
    const done: number[] = [];
    const fetchDay = (d: string) => {
      const s = days.get(d);
      return s ? Promise.resolve(s) : Promise.reject(new ApiError('server', 500, 'INTERNAL', 'down'));
    };
    const s = await loadPeriodSummary({ from: '2026-11-27', to: '2026-11-29' }, fetchDay, undefined, (n) => done.push(n));
    expect(done).toEqual([1, 2, 3]);
    expect(s.missing).toEqual(['2026-11-28']);
    expect(s.totals.trips_total).toBe(18);
    const denied = new ApiError('forbidden', 403, 'FORBIDDEN', 'no summary');
    await expect(loadPeriodSummary({ from: '2026-11-27', to: '2026-11-29' }, () => Promise.reject(denied))).rejects.toBe(denied);
  });

  it('exports routes and days to CSV for Excel', () => {
    const s = aggregatePeriod({ from: '2026-11-27', to: '2026-11-29' }, twoDays());
    const routes = routesCsv(s).split('\r\n');
    expect(routes[0]).toBe('"Маршрут";"Рейсов";"Зачтено";"Не зачтено";"Доля зачёта, %";"Незачёт доказан";"Незачёт: недостаточно данных";"Не определено";"Не начались";"Сходов";"Ручных решений"');
    expect(routes[1]).toBe('"3";"4";"3";"1";"75";"0";"0";"0";"0";"0";"0"');
    expect(routes[3]).toBe('"Итого";"18";"8";"4";"66,7";"0";"0";"2";"4";"2";"1"');
    expect(routes.at(-1)).toBe('');
    const days = daysCsv(s).split('\r\n');
    expect(days[0]?.endsWith('"Ручных решений";"Данные"')).toBe(true);
    expect(days[1]).toBe('"27.11.2026";"10";"7";"3";"70";"0";"0";"0";"0";"2";"0";"есть"');
    expect(days[2]).toBe('"28.11.2026";"";"";"";"";"";"";"";"";"";"";"нет ответа сервера"');
    expect(days[4]).toBe('"Итого";"18";"8";"4";"66,7";"0";"0";"2";"4";"2";"1";"нет ответа за 1 день"');
    expect(csvText([['=SUM(A1)', '-5', 'Маршрут "А"', 7]])).toBe(`"'=SUM(A1)";"'-5";"Маршрут ""А""";"7"\r\n`);
    const empty = aggregatePeriod({ from: '2026-11-28', to: '2026-11-28' }, new Map([['2026-11-28', day('2026-11-28', {})]]));
    expect(routesCsv(empty)).toBe(`${routes[0] ?? ''}\r\n"Итого";"0";"0";"0";"";"0";"0";"0";"0";"0";"0"\r\n`);
    expect(csvText([[-1.5, 0.25]])).toBe('"-1,5";"0,25"\r\n');
  });
});
