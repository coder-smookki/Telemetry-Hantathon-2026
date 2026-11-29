/**
 * Модуль контроля демо-сервера: по доставленным точкам рейса строит
 * решение так, как его описывает docs/LOGIC.md - отсев выбросов по
 * кинематике и грубой ошибке, разрывы наблюдений, эпизоды схода (строго
 * дальше порога, удержание по времени и не меньше двух точек, гистерезис
 * выхода, разрыв закрывает эпизод), посещение остановок по радиусу в
 * порядке маршрута, критерии A, B, C с трёхзначной логикой и правило
 * «недоказанный итог завершённого рейса - незачёт с причиной недостаточно
 * данных». Эталон генератора сюда не передаётся.
 */
import type { ControlEvent, Coverage, Criterion, LatLon, StopCounts, StopVisit, Tri } from '../api/types';
import { distM } from './geo';
import type { NetPattern } from './network';
import type { Obs } from './world';

/** Миллисекунд в секунде. */
const S = 1000;

/** Правила зачёта, по которым считает модуль контроля. */
export interface ControlPolicy {
  combine: 'OR' | 'AND';
  checkpointEnabled: boolean;
  stopEnabled: boolean;
  earlyS: number;
  lateS: number;
  stopMinPct: number;
  radiusM: number;
  thresholdM: number;
  holdS: number;
  minPoints: number;
  gapS: number;
}

/** Зона помех ГЛОНАСС/GPS: точки внутри круга в интервале не доказывают положение. */
export interface ControlZone {
  center: LatLon;
  radiusM: number;
  from: number;
  to: number;
}

/** Входные данные расчёта рейса. */
export interface ControlInput {
  pattern: NetPattern;
  plannedStart: number;
  plannedEnd: number;
  stopTimes: number[];
  obs: Obs[];
  finished: boolean;
  asOf: number;
  policy: ControlPolicy;
  zones: ControlZone[];
}

/** Результат расчёта рейса. */
export interface ControlResult {
  stops: StopVisit[];
  violations: ControlEvent[];
  gaps: ControlEvent[];
  quality: ControlEvent[];
  dwells: ControlEvent[];
  criterionA: Criterion;
  criterionB: Criterion;
  criterionC: Criterion;
  combined: Tri;
  result: Tri;
  reasons: string[];
  stopCounts: StopCounts;
  coverage: Coverage;
  evidenceComplete: boolean;
  flags: Map<string, string[]>;
}

/** Разрыв, после которого критерий C считается неизвестным, с. */
const UNKNOWN_GAP_S = 300;

/** Наименьшая доля покрытия наблюдениями завершённого рейса, %. */
const COVERAGE_MIN_PCT = 80;

/** Гистерезис выхода из эпизода схода, м. */
const HYSTERESIS_M = 10;

/** Наибольшая правдоподобная скорость автобуса для отсева выбросов, м/с. */
const MAX_SPEED_MPS = 120 / 3.6;

/** Скачок, начиная с которого точка проверяется как выброс, м. */
const SPIKE_JUMP_M = 250;

/** Удаление от трассы, начиная с которого точка - грубая ошибка, м. */
const GROSS_M = 5000;

/** Порог критической стоянки вне конечных, с. */
const DWELL_S = 300;

/** Радиус стоянки на месте, м. */
const DWELL_RADIUS_M = 40;

/** Наибольшее число строк в кэше моментов RFC 3339. */
const ISO_CACHE_MAX = 100_000;

/**
 * Кэш строк RFC 3339: одни и те же моменты (план остановок, посещения,
 * границы событий) повторяются при каждом пересчёте рейса.
 */
const isoCache = new Map<number, string>();

/** Момент в формате RFC 3339. */
function iso(ms: number): string {
  let s = isoCache.get(ms);
  if (s === undefined) {
    if (isoCache.size >= ISO_CACHE_MAX) {
      isoCache.clear();
    }
    s = new Date(ms).toISOString();
    isoCache.set(ms, s);
  }
  return s;
}

/** Трёхзначное ИЛИ. */
function or3(a: Tri, b: Tri): Tri {
  return a === 'PASS' || b === 'PASS' ? 'PASS' : a === 'FAIL' && b === 'FAIL' ? 'FAIL' : 'UNKNOWN';
}

/** Трёхзначное И. */
function and3(a: Tri, b: Tri): Tri {
  return a === 'FAIL' || b === 'FAIL' ? 'FAIL' : a === 'PASS' && b === 'PASS' ? 'PASS' : 'UNKNOWN';
}

/** Точки внутри действующей зоны помех. */
function inZone(o: Obs, zones: ControlZone[]): boolean {
  return zones.some((z) => o.t >= z.from && o.t <= z.to && distM(o.pos, z.center) <= z.radiusM);
}

/** Признаки качества точек: выбросы, грубые ошибки и точки в зоне помех. */
function flagPoints(obs: Obs[], zones: ControlZone[]): Map<string, string[]> {
  const flags = new Map<string, string[]>();
  let prev: Obs | null = null;
  for (let i = 0; i < obs.length; i += 1) {
    const o = obs[i];
    if (!o) {
      continue;
    }
    if (inZone(o, zones)) {
      flags.set(o.id, ['GNSS_INTERFERENCE']);
      continue;
    }
    if (o.dist > GROSS_M) {
      flags.set(o.id, ['GROSS_POSITION_ERROR']);
      continue;
    }
    if (prev) {
      const from = prev;
      const jump = distM(from.pos, o.pos);
      const dt = Math.max(1, (o.t - from.t) / S);
      const back = () => obs.slice(i + 1, i + 4).some((n) => distM(from.pos, n.pos) < 0.6 * jump && distM(o.pos, n.pos) > 0.6 * jump);
      if (jump > SPIKE_JUMP_M && (back() || (jump / dt > MAX_SPEED_MPS && i === obs.length - 1))) {
        flags.set(o.id, ['POSITION_SPIKE']);
        continue;
      }
    }
    prev = o;
  }
  return flags;
}

/** Событие контроля с границами из точек. */
function event(id: string, type: ControlEvent['type'], start: [number, number], end: [number, number], observedS: number, extra: Partial<ControlEvent> = {}): ControlEvent {
  return {
    id,
    type,
    trip_id: '',
    start: { earliest: iso(start[0]), latest: iso(start[1]) },
    end: { earliest: iso(end[0]), latest: iso(end[1]) },
    observed_duration_s: Math.round(observedS),
    max_duration_s: Math.round((end[1] - start[0]) / S),
    confirmed: true,
    ...extra,
  };
}

/** Последняя остановка варианта p не дальше положения along. */
function stopBefore(p: NetPattern, along: number): number {
  let seq = p.stops[0]?.seq ?? 1;
  for (const s of p.stops) {
    if (s.dist <= along) {
      seq = s.seq;
    }
  }
  return seq;
}

/** Рассчитывает решение рейса по входу input. */
export function evaluate(input: ControlInput): ControlResult {
  const { pattern, policy, obs, finished, asOf } = input;
  const flags = flagPoints(obs, input.zones);
  const usable = obs.filter((o) => !flags.has(o.id));
  const quality: ControlEvent[] = [];
  let run: Obs[] = [];
  const flush = () => {
    const first = run[0];
    const last = run.at(-1);
    if (first && last) {
      const type = (flags.get(first.id)?.[0] ?? 'POSITION_SPIKE') as ControlEvent['type'];
      quality.push(event(`${type.toLowerCase()}-${first.id}`, type, [first.t, first.t], [last.t, last.t], (last.t - first.t) / S, { evidence: run.map((o) => o.id), note: `точек: ${String(run.length)}` }));
    }
    run = [];
  };
  for (const o of obs) {
    if (flags.has(o.id)) {
      run.push(o);
    } else {
      flush();
    }
  }
  flush();

  const gaps: ControlEvent[] = [];
  for (let i = 1; i < usable.length; i += 1) {
    const a = usable[i - 1];
    const b = usable[i];
    if (a && b && b.t - a.t > policy.gapS * S) {
      const zone = obs.some((o) => o.t > a.t && o.t < b.t && flags.get(o.id)?.[0] === 'GNSS_INTERFERENCE');
      gaps.push(event(`gap-${a.id}`, 'OBSERVATION_GAP', [a.t, a.t], [b.t, b.t], (b.t - a.t) / S, { route_from_m: a.along, route_to_m: b.along, stop_seq: stopBefore(pattern, a.along), ...(zone ? { note: 'зона помех ГЛОНАСС/GPS' } : {}) }));
    }
  }

  const violations: ControlEvent[] = [];
  let ep: { pts: Obs[]; prevIn: Obs | null } | null = null;
  let lastIn: Obs | null = null;
  let lastT = 0;
  const closeEp = (nextIn: Obs | null) => {
    if (!ep) {
      return;
    }
    const first = ep.pts[0];
    const last = ep.pts.at(-1);
    if (first && last) {
      const observed = (last.t - first.t) / S;
      const confirmed = ep.pts.length >= policy.minPoints && observed >= policy.holdS;
      const from = ep.prevIn?.along ?? Math.min(...ep.pts.map((o) => o.along));
      const to = nextIn?.along ?? Math.max(...ep.pts.map((o) => o.along));
      violations.push(
        event(`dev-${first.id}`, 'OFF_ROUTE', [ep.prevIn?.t ?? first.t, first.t], [last.t, nextIn?.t ?? last.t], observed, {
          max_distance_m: Math.round(Math.max(...ep.pts.map((o) => o.dist))),
          route_from_m: Math.round(from),
          route_to_m: Math.round(Math.max(to, from)),
          stop_seq: stopBefore(pattern, from),
          confirmed,
          evidence: ep.pts.map((o) => o.id),
          note: `за порогом точек: ${String(ep.pts.length)}`,
        }),
      );
    }
    ep = null;
  };
  for (const o of usable) {
    if (ep && o.t - lastT > policy.gapS * S) {
      closeEp(null);
    }
    if (!ep) {
      if (o.dist > policy.thresholdM) {
        ep = { pts: [o], prevIn: lastIn };
      }
    } else if (o.dist > policy.thresholdM - HYSTERESIS_M) {
      ep.pts.push(o);
    } else {
      closeEp(o);
    }
    if (o.dist <= policy.thresholdM) {
      lastIn = o;
    }
    lastT = o.t;
  }
  closeEp(null);

  const covered = (from: number, to: number): boolean => {
    const first = usable[0];
    const last = usable.at(-1);
    if (!first || !last || first.t > from || last.t < to) {
      return false;
    }
    return !gaps.some((g) => Date.parse(g.start.earliest) < to && Date.parse(g.end.latest) > from);
  };
  const stops: StopVisit[] = [];
  let after = -Infinity;
  let cursor = 0;
  let maxAlong = 0;
  for (const o of usable) {
    maxAlong = Math.max(maxAlong, o.along);
  }
  pattern.stops.forEach((s, i) => {
    const planned = input.stopTimes[i] ?? input.plannedStart;
    const near = (o: Obs) => Math.abs(o.along - s.dist) <= policy.radiusM + 150 && distM(o.pos, s.pos) <= policy.radiusM;
    while (cursor < usable.length && (usable[cursor]?.t ?? Infinity) <= after) {
      cursor += 1;
    }
    let firstIdx = -1;
    for (let k = cursor; k < usable.length && firstIdx < 0; k += 1) {
      const o = usable[k];
      if (o && near(o)) {
        firstIdx = k;
      }
    }
    let visit: Obs | null = null;
    let minD = Infinity;
    if (firstIdx >= 0) {
      let j = firstIdx;
      while (j < usable.length) {
        const o = usable[j];
        if (!o || distM(o.pos, s.pos) > policy.radiusM) {
          break;
        }
        minD = Math.min(minD, distM(o.pos, s.pos));
        j += 1;
      }
      const leftRadius = j < usable.length || finished;
      if (i === 0) {
        visit = leftRadius ? (usable[j - 1] ?? null) : null;
      } else {
        visit = usable[firstIdx] ?? null;
      }
    }
    const base = { seq: s.seq, stop_id: s.id, name: s.name, is_checkpoint: s.checkpoint, planned_time: iso(planned) };
    if (visit) {
      after = visit.t;
      const delta = Math.round((visit.t - planned) / S);
      const status: StopVisit['status'] = delta < -policy.earlyS ? 'EARLY' : delta > policy.lateS ? 'LATE' : 'ON_TIME';
      stops.push({ ...base, status, actual_time: iso(visit.t), delta_s: delta, min_distance_m: Math.round(minD), evidence: [visit.id], method: 'radius' });
      return;
    }
    const passed = finished || maxAlong > s.dist + policy.radiusM + 100;
    const windowEnd = planned + policy.lateS * S;
    if (!passed && asOf < windowEnd) {
      stops.push({ ...base, status: 'PENDING' });
      return;
    }
    const from = Math.max(planned - policy.earlyS * S, input.plannedStart);
    stops.push({ ...base, status: covered(from, Math.min(windowEnd, usable.at(-1)?.t ?? windowEnd)) && passed ? 'MISSED' : 'UNKNOWN' });
  });

  const checkpoints = stops.filter((s) => s.is_checkpoint);
  let a: Criterion = { enabled: policy.checkpointEnabled, state: 'UNKNOWN', reasons: [] };
  if (policy.checkpointEnabled) {
    if (checkpoints.length === 0) {
      a = { enabled: true, state: 'UNKNOWN', reasons: ['NO_CHECKPOINTS_CONFIGURED'] };
    } else if (checkpoints.some((s) => s.status === 'MISSED')) {
      a = { enabled: true, state: 'FAIL', reasons: ['CHECKPOINT_MISSED'] };
    } else if (checkpoints.some((s) => s.status === 'EARLY' || s.status === 'LATE')) {
      a = { enabled: true, state: 'FAIL', reasons: ['CHECKPOINT_OUT_OF_WINDOW'] };
    } else if (checkpoints.every((s) => s.status === 'ON_TIME')) {
      a = { enabled: true, state: 'PASS', reasons: [] };
    }
  }
  const total = stops.length;
  const required = Math.ceil((total * policy.stopMinPct) / 100);
  const onTime = stops.filter((s) => s.status === 'ON_TIME').length;
  const visited = stops.filter((s) => s.actual_time).length;
  const open = stops.filter((s) => s.status === 'PENDING' || s.status === 'UNKNOWN').length;
  let b: Criterion = { enabled: policy.stopEnabled, state: 'UNKNOWN', reasons: [] };
  if (policy.stopEnabled) {
    if (stops.some((s) => s.status === 'EARLY' || s.status === 'LATE')) {
      b = { enabled: true, state: 'FAIL', reasons: ['STOP_OUT_OF_WINDOW'] };
    } else if (onTime + open < required) {
      b = { enabled: true, state: 'FAIL', reasons: ['STOP_SHARE_BELOW_MIN'] };
    } else if (onTime >= required) {
      b = { enabled: true, state: 'PASS', reasons: [] };
    }
  }

  const windowStart = input.plannedStart;
  const windowEnd = finished ? Math.max(usable.at(-1)?.t ?? input.plannedEnd, windowStart) : Math.max(windowStart, Math.min(asOf, input.plannedEnd + 30 * 60 * S));
  let observed = 0;
  let prevT = windowStart;
  for (const o of usable) {
    if (o.t < windowStart || o.t > windowEnd) {
      continue;
    }
    const dt = (o.t - prevT) / S;
    if (dt <= policy.gapS) {
      observed += dt;
    }
    prevT = o.t;
  }
  const tail = (windowEnd - prevT) / S;
  if (tail > 0 && tail <= policy.gapS) {
    observed += tail;
  }
  const span = Math.max(0, (windowEnd - windowStart) / S);
  const unknown = Math.max(0, span - observed);
  const coveragePct = span > 0 ? (observed / span) * 100 : 0;
  const bigGap = gaps.find((g) => g.observed_duration_s > UNKNOWN_GAP_S);
  const confirmed = violations.filter((v) => v.confirmed);
  let c: Criterion = { enabled: true, state: 'PASS', reasons: [] };
  if (confirmed.length > 0) {
    c = { enabled: true, state: 'FAIL', reasons: ['OFF_ROUTE'] };
  } else if (bigGap) {
    c = { enabled: true, state: 'UNKNOWN', reasons: [bigGap.note ? 'GNSS_INTERFERENCE' : 'OBSERVATION_GAP'] };
  } else if (finished && coveragePct < COVERAGE_MIN_PCT) {
    c = { enabled: true, state: 'UNKNOWN', reasons: ['OBSERVATION_GAP'] };
  } else if (usable.length === 0) {
    c = { enabled: true, state: 'UNKNOWN', reasons: [] };
  }

  const ab = a.enabled && b.enabled ? (policy.combine === 'OR' ? or3(a.state, b.state) : and3(a.state, b.state)) : a.enabled ? a.state : b.enabled ? b.state : 'UNKNOWN';
  let result = and3(ab, c.state);
  let reasons: string[] = [];
  if (result !== 'PASS') {
    if (c.state !== 'PASS') {
      reasons.push(...(c.reasons ?? []));
    }
    if (ab !== 'PASS') {
      reasons.push(...(a.state !== 'PASS' ? (a.reasons ?? []) : []), ...(b.state !== 'PASS' ? (b.reasons ?? []) : []));
    }
  }
  if (finished && result === 'UNKNOWN') {
    result = 'FAIL';
    reasons.push('INSUFFICIENT_EVIDENCE');
  }
  reasons = [...new Set(reasons)];

  const dwells: ControlEvent[] = [];
  let anchor: Obs | null = null;
  let lastStill: Obs | null = null;
  const closeDwell = () => {
    if (anchor && lastStill && (lastStill.t - anchor.t) / S >= DWELL_S && anchor.along > 300 && anchor.along < pattern.line.length - 300) {
      dwells.push(event(`dwell-${anchor.id}`, 'LONG_DWELL', [anchor.t, anchor.t], [lastStill.t, lastStill.t], (lastStill.t - anchor.t) / S, { stop_seq: stopBefore(pattern, anchor.along), route_from_m: Math.round(anchor.along), route_to_m: Math.round(anchor.along) }));
    }
  };
  for (const o of usable) {
    if (anchor && distM(anchor.pos, o.pos) <= DWELL_RADIUS_M) {
      lastStill = o;
      continue;
    }
    closeDwell();
    anchor = o;
    lastStill = o;
  }
  closeDwell();

  const lastUsable = usable.at(-1);
  const coverage: Coverage = {
    total_points: obs.length,
    usable_points: usable.length,
    observed_s: Math.round(observed),
    unknown_s: Math.round(unknown),
    gap_count: gaps.length,
    first_event_time: usable[0] ? iso(usable[0].t) : iso(windowStart),
    last_event_time: lastUsable ? iso(lastUsable.t) : iso(windowStart),
    last_received_at: obs.length > 0 ? iso(Math.max(...obs.map((o) => o.rx))) : iso(windowStart),
  };
  return {
    stops,
    violations,
    gaps,
    quality,
    dwells,
    criterionA: a,
    criterionB: b,
    criterionC: c,
    combined: ab,
    result,
    reasons,
    stopCounts: { total, visited, on_time: onTime, required },
    coverage,
    evidenceComplete: finished && c.state !== 'UNKNOWN' && open === 0,
    flags,
  };
}
