/**
 * Синтетические данные для модульных тестов: вердикт, сводка рейса и
 * live-положение. Значения придуманы и не связаны с данными заказчика.
 */
import type { ControlEvent, LivePosition, TripSummary, Verdict } from '../api/types';

/** Событие контроля с заданными полями поверх значений по умолчанию. */
export function makeEvent(over: Partial<ControlEvent> = {}): ControlEvent {
  return {
    id: 'ev-1',
    type: 'OFF_ROUTE',
    trip_id: 'SYN-V1-01F',
    start: { earliest: '2026-11-28T04:10:00Z', latest: '2026-11-28T04:10:05Z' },
    end: { earliest: '2026-11-28T04:11:20Z', latest: '2026-11-28T04:11:30Z' },
    observed_duration_s: 80,
    max_duration_s: 90,
    max_distance_m: 186,
    route_from_m: 1200,
    route_to_m: 1650,
    confirmed: true,
    ...over,
  };
}

/** Вердикт рейса с заданными полями поверх значений по умолчанию (окончательный незачёт по сходу). */
export function makeVerdict(over: Partial<Verdict> = {}): Verdict {
  return {
    trip_id: 'SYN-V1-01F',
    pattern_id: 'SYN-F',
    plan_version: 'syn-1',
    policy_id: 'default',
    policy_version: 1,
    algorithm_version: 'rc-1',
    revision: 3,
    supersedes: 2,
    change_reason: 'late data: PASS->FAIL; C PASS->FAIL; reasons []->[OFF_ROUTE]',
    lifecycle: 'FINISHED',
    status: 'FINAL',
    result: 'FAIL',
    reason_codes: ['OFF_ROUTE'],
    criterion_a: { enabled: true, state: 'PASS' },
    criterion_b: { enabled: true, state: 'PASS' },
    criterion_c: { enabled: true, state: 'FAIL', reasons: ['OFF_ROUTE'] },
    combined: 'PASS',
    stop_counts: { total: 4, visited: 4, on_time: 4, required: 2 },
    stops: [
      { seq: 1, stop_id: 's1', name: 'Первая', is_checkpoint: true, status: 'ON_TIME', planned_time: '2026-11-28T04:00:00Z', actual_time: '2026-11-28T04:00:30Z', delta_s: 30 },
      { seq: 2, stop_id: 's2', name: 'Вторая', is_checkpoint: false, status: 'ON_TIME', planned_time: '2026-11-28T04:05:00Z', actual_time: '2026-11-28T04:06:00Z', delta_s: 60 },
      { seq: 3, stop_id: 's3', name: 'Третья', is_checkpoint: false, status: 'ON_TIME', planned_time: '2026-11-28T04:10:00Z', actual_time: '2026-11-28T04:12:00Z', delta_s: 120 },
      { seq: 4, stop_id: 's4', name: 'Четвёртая', is_checkpoint: true, status: 'ON_TIME', planned_time: '2026-11-28T04:15:00Z', actual_time: '2026-11-28T04:16:00Z', delta_s: 60 },
    ],
    violations: [makeEvent()],
    coverage: {
      total_points: 120,
      usable_points: 118,
      observed_s: 1700,
      unknown_s: 0,
      gap_count: 0,
      first_event_time: '2026-11-28T04:00:05Z',
      last_event_time: '2026-11-28T04:16:10Z',
      last_received_at: '2026-11-28T04:16:11Z',
    },
    evidence_complete: true,
    input_revision: 120,
    input_watermark: '2026-11-28T04:16:10Z',
    evaluated_at: '2026-11-28T04:31:00Z',
    ...over,
  };
}

/** Сводка рейса арендатора default с заданными полями поверх значений по умолчанию. */
export function makeTrip(over: Partial<TripSummary> = {}): TripSummary & { tenant_id: string } {
  return {
    tenant_id: 'default',
    trip_id: 'SYN-V1-01F',
    pattern_id: 'SYN-F',
    vehicle_id: 'SIM-1',
    planned_start: '2026-11-28T04:00:00Z',
    planned_end: '2026-11-28T04:16:00Z',
    lifecycle: 'IN_PROGRESS',
    status: 'PROVISIONAL',
    result: 'UNKNOWN',
    revision: 1,
    reason_codes: [],
    ...over,
  };
}

/** Live-положение ТС с заданными полями поверх значений по умолчанию. */
export function makePosition(over: Partial<LivePosition> = {}): LivePosition {
  return {
    tenant_id: 'default',
    device_id: 'SIM-1',
    event_id: 'e-1',
    event_time: '2026-11-28T04:05:00Z',
    received_at: '2026-11-28T04:05:01Z',
    pos: { lat: 56, lon: 38 },
    version: 1,
    stale: false,
    ...over,
  };
}
