/**
 * Демо-сервер Transit Lab в браузере: тот же контракт REST и потока
 * изменений, что у transitlab-api, поверх генератора движения ТС по
 * маршрутам городов Югры, Москвы и Петербурга и модуля контроля. Точки
 * доставляются по времени приёма (досланные после потери связи - пачкой), решения
 * рейсов пересчитываются по новым данным и становятся ревизиями с причиной
 * пересмотра, поток рассылает снимок, положения ТС и новые ревизии.
 * Реализованы и предлагаемые расширения контракта: варианты маршрутов,
 * трек рейса, правила зачёта с согласованием, очередь событий с
 * обработкой. Маршруты и остановки Москвы и Санкт-Петербурга взяты из
 * OpenStreetMap, маршруты Югры - из данных заказчика; движение ТС и
 * события смоделированы и помечены в интерфейсе как демо.
 */
import type { Fetcher } from '../api/client';
import type {
  AuditRecord,
  ControlEvent,
  EventQueue,
  EventState,
  InterferenceZone,
  LivePosition,
  ManualDecision,
  PolicyBook,
  PolicyChange,
  PolicyDraftInput,
  PolicyVersion,
  QueueEvent,
  RoutePattern,
  ServerDaySummary,
  Track,
  Tri,
  TripCard,
  TripSummary,
  Verdict,
  WhoAmI,
} from '../api/types';
import type { Transport } from '../app/transport';
import { isDay, localDate } from '../domain/period';
import type { SocketLike } from '../live/stream';
import { evaluate, type ControlPolicy, type ControlResult, type ControlZone } from './control';
import { DEFAULT_CONFIG, type DemoConfig, type DemoHandle, type DemoStats, type QaReport, type QaRow, type TruthKind, type TruthTrip } from './handle';
import { CITIES, patternById, routeCity, ROUTE_NUMBERS } from './network';
import { TRUTH_THRESHOLD_M, World, type Obs, type WorldTrip } from './world';

/** Миллисекунд в секунде. */
const S = 1000;

/** Арендатор демо-парка. */
const TENANT = 'default';

/** Через сколько секунд без новых точек положение ТС считается устаревшим. */
const STALE_AFTER_S = 45;

/** Допуск завершения рейса после планового окончания, мс. */
const FINALIZE_GRACE = 30 * 60 * S;

/** Шаг расчёта истории при запуске, мс. */
const HISTORY_STEP = 90 * S;

/** Наименьший интервал между пересчётами рейса в реальном времени, мс. */
const RECOMPUTE_EVERY = 3 * S;

/** Имя записи с параметрами и моментом запуска генератора. */
const STORAGE_KEY = 'transitlab.demo';

/** Наибольшая доля рейса без точек, при которой эталон ждёт доказанный итог (правило покрытия 80 %). */
const TRUTH_UNSEEN_MAX = 0.2;

/** Пользователь демо-ключа: имя, роль и права. */
interface DemoUser {
  name: string;
  role: 'dispatcher' | 'manager' | 'engineer';
  permissions: WhoAmI['permissions'];
}

/** Пользователи демо-ключей по роли. */
const USERS: Record<string, DemoUser> = {
  'demo:dispatcher': { name: 'Анна Кузнецова', role: 'dispatcher', permissions: ['read', 'decide', 'zones', 'summary', 'audit', 'review', 'self'] },
  'demo:manager': { name: 'Олег Ким', role: 'manager', permissions: ['read', 'summary', 'self'] },
  'demo:engineer': { name: 'Илья Волков', role: 'engineer', permissions: ['read', 'recompute', 'audit', 'review', 'self', 'advance'] },
};

/** Момент в формате RFC 3339. */
function iso(ms: number): string {
  return new Date(ms).toISOString();
}

/** Ошибка API демо-сервера с HTTP-статусом и машинным кодом. */
class DemoError extends Error {
  readonly status: number;
  readonly code: string;

  constructor(status: number, code: string, message: string) {
    super(message);
    this.status = status;
    this.code = code;
  }
}

/** Действующие правила по умолчанию (v3): как в подтверждённых правилах заказчика. */
function basePolicy(start: number): PolicyVersion {
  return {
    policy_id: 'demo-park',
    version: 3,
    state: 'active',
    author: 'Илья Волков',
    created_at: iso(start - 3 * 86400 * S),
    approved_by: 'Олег Ким',
    approved_at: iso(start - 2 * 86400 * S),
    effective_from: iso(start - 2 * 86400 * S),
    combine: 'OR',
    checkpoint_enabled: true,
    stop_enabled: true,
    early_tolerance_s: 600,
    late_tolerance_s: 900,
    stop_min_pct: 50,
    stop_radius_m: 200,
    trace_threshold_m: 100,
    trace_hold_s: 15,
    trace_min_points: 2,
    observation_gap_s: 60,
    profile: 'CTRL-RZV',
  };
}

/** Правила для модуля контроля по версии v. */
function controlPolicy(v: PolicyVersion): ControlPolicy {
  return {
    combine: v.combine,
    checkpointEnabled: v.checkpoint_enabled,
    stopEnabled: v.stop_enabled,
    earlyS: v.early_tolerance_s,
    lateS: v.late_tolerance_s,
    stopMinPct: v.stop_min_pct,
    radiusM: v.stop_radius_m,
    thresholdM: v.trace_threshold_m,
    holdS: v.trace_hold_s,
    minPoints: v.trace_min_points,
    gapS: v.observation_gap_s,
  };
}

/** Состояние рейса на демо-сервере. */
interface TripState {
  trip: WorldTrip;
  lifecycle: 'SCHEDULED' | 'IN_PROGRESS' | 'FINISHED';
  revisions: Verdict[];
  flags: Map<string, string[]>;
  dirty: boolean;
  late: boolean;
  lastEval: number;
  manual: ManualDecision | null;
  policy: PolicyVersion | null;
  auto: Tri | null;
}

/** Live-запись ТС. */
interface LiveRecord {
  obs: Obs;
  version: number;
  stale: boolean;
}

/** Обработка события диспетчером. */
interface EventWork {
  state: EventState;
  assignee: string | null;
  note: string | null;
  at: number;
}

/** Каноническое содержание решения: смена любой части - новая ревизия. */
function canonical(v: Verdict): string {
  return JSON.stringify([
    v.lifecycle,
    v.status,
    v.result,
    v.reason_codes,
    v.criterion_a.state,
    v.criterion_b.state,
    v.criterion_c.state,
    (v.stops ?? []).map((s) => s.status),
    (v.violations ?? []).map((e) => `${e.id}:${String(e.confirmed)}:${e.end.latest}`),
    (v.gaps ?? []).map((e) => `${e.start.earliest}:${e.end.latest}`),
    (v.dwells ?? []).map((e) => e.start.earliest),
    v.evidence_complete,
    v.manual?.result ?? '',
    v.auto_result ?? '',
  ]);
}

/** Изменения между ревизиями в формате причины пересмотра ядра. */
function changes(prev: Verdict | undefined, next: Verdict): string[] {
  if (!prev) {
    return ['initial evaluation'];
  }
  const out: string[] = [];
  if (prev.result !== next.result) {
    out.push(`${prev.result}->${next.result}`);
  }
  if (prev.status !== next.status) {
    out.push(`${prev.status}->${next.status}`);
  }
  if (prev.lifecycle !== next.lifecycle) {
    out.push(`${prev.lifecycle}->${next.lifecycle}`);
  }
  for (const [k, a, b] of [
    ['A', prev.criterion_a.state, next.criterion_a.state],
    ['B', prev.criterion_b.state, next.criterion_b.state],
    ['C', prev.criterion_c.state, next.criterion_c.state],
  ] as const) {
    if (a !== b) {
      out.push(`${k} ${a}->${b}`);
    }
  }
  const pr = (prev.reason_codes ?? []).join(',');
  const nr = (next.reason_codes ?? []).join(',');
  if (pr !== nr) {
    out.push(`reasons [${pr}]->[${nr}]`);
  }
  const before = new Set((prev.violations ?? []).filter((e) => e.confirmed).map((e) => e.id));
  for (const e of next.violations ?? []) {
    if (e.confirmed && !before.has(e.id)) {
      out.push(`${e.type} added`);
    }
  }
  if ((prev.stops ?? []).map((s) => s.status).join() !== (next.stops ?? []).map((s) => s.status).join()) {
    out.push('stop statuses changed');
  }
  if (prev.evidence_complete !== next.evidence_complete) {
    out.push(`evidence complete ${String(prev.evidence_complete)}->${String(next.evidence_complete)}`);
  }
  return out.length > 0 ? out : ['evidence bounds changed'];
}

/** Демо-сервер: мир генератора, решения рейсов, поток и рабочие процессы. */
export class DemoServer implements DemoHandle {
  private cfg: DemoConfig;
  private world: World;
  private states = new Map<string, TripState>();
  private live = new Map<string, LiveRecord>();
  private listeners = new Set<(m: unknown) => void>();
  private seq = 0;
  private revisionCount = 0;
  private timer: ReturnType<typeof setInterval> | null = null;
  private delivered = 0;
  private book: PolicyBook;
  private zones: InterferenceZone[] = [];
  private audits: AuditRecord[] = [];
  private work = new Map<string, EventWork>();
  private startedAt: number;

  constructor(config: DemoConfig, startedAt: number) {
    this.cfg = config;
    this.startedAt = startedAt;
    this.world = new World(config, startedAt);
    this.book = { active: basePolicy(this.world.start), draft: null, versions: [] };
    this.book.versions = [
      { ...basePolicy(this.world.start), version: 1, state: 'archived', trace_threshold_m: 150, profile: 'SIM-RNIS', created_at: iso(this.world.start - 20 * 86400 * S) },
      { ...basePolicy(this.world.start), version: 2, state: 'archived', late_tolerance_s: 600, created_at: iso(this.world.start - 9 * 86400 * S) },
      this.book.active,
    ];
    this.boot(Date.now());
  }

  /** Строит мир от начала истории до момента now без рассылки уведомлений. */
  private boot(now: number): void {
    this.world.extendUntil(now + 60 * 60 * S);
    for (let t = this.world.start; t < now; t += HISTORY_STEP) {
      this.tick(t, true);
    }
    this.tick(now, true);
  }

  /** Запускает расчёт в реальном времени. */
  run(): void {
    if (this.timer === null) {
      this.timer = setInterval(() => {
        const now = Date.now();
        if (now > this.world.generatedUntil - 30 * 60 * S) {
          this.world.extendUntil(now + 60 * 60 * S);
        }
        this.tick(now, false);
      }, S);
    }
  }

  /** Останавливает расчёт в реальном времени. */
  stop(): void {
    if (this.timer !== null) {
      clearInterval(this.timer);
      this.timer = null;
    }
  }

  /** Состояние рейса trip (создаётся при первом обращении). */
  private stateOf(trip: WorldTrip): TripState {
    let st = this.states.get(trip.id);
    if (!st) {
      st = { trip, lifecycle: 'SCHEDULED', revisions: [], flags: new Map(), dirty: false, late: false, lastEval: 0, manual: null, policy: null, auto: null };
      this.states.set(trip.id, st);
    }
    return st;
  }

  /** Рассылает сообщение потока подписчикам. */
  private publish(m: Record<string, unknown>, silent: boolean): void {
    this.seq += 1;
    if (silent) {
      return;
    }
    const msg = { ...m, cursor: String(this.seq), seq: this.seq };
    for (const fn of this.listeners) {
      fn(msg);
    }
  }

  /** Продвигает мир к моменту asOf: доставка точек, жизненный цикл, свежесть ТС, пересчёт. */
  private tick(asOf: number, silent: boolean): void {
    const pending = this.world.pending;
    let i = 0;
    while (i < pending.length && (pending[i]?.rx ?? Infinity) <= asOf) {
      i += 1;
    }
    const batch = pending.splice(0, i);
    this.delivered += batch.length;
    for (const o of batch) {
      if (o.trip) {
        const trip = this.world.trips.get(o.trip);
        if (trip) {
          const list = trip.delivered;
          let k = list.length;
          while (k > 0 && (list[k - 1]?.t ?? 0) > o.t) {
            k -= 1;
          }
          list.splice(k, 0, o);
          const st = this.stateOf(trip);
          st.dirty = true;
          st.late = st.late || o.rx - o.t > 60 * S;
        }
      }
      const rec = this.live.get(o.device);
      if (!rec || rec.obs.t < o.t) {
        const next = { obs: o, version: (rec?.version ?? 0) + 1, stale: false };
        this.live.set(o.device, next);
        this.publish({ type: 'position.delta', device_id: o.device, version: next.version, position: this.position(o.device, next) }, silent);
      }
    }
    for (const [device, rec] of this.live) {
      if (!rec.stale && asOf - rec.obs.rx > STALE_AFTER_S * S) {
        rec.stale = true;
        rec.version += 1;
        this.publish({ type: 'position.delta', device_id: device, version: rec.version, position: this.position(device, rec) }, silent);
      }
    }
    for (const trip of this.world.trips.values()) {
      if (trip.plannedStart > asOf + 10 * 60 * S) {
        continue;
      }
      const st = this.stateOf(trip);
      if (st.lifecycle === 'FINISHED') {
        if (st.dirty && (silent || asOf - st.lastEval >= RECOMPUTE_EVERY)) {
          this.recompute(st, asOf, st.late ? 'late data' : 'new data', silent);
        }
        continue;
      }
      const arrived = trip.delivered.some((o) => o.t > trip.plannedStart && o.dist < 150 && o.along >= trip.pattern.line.length - 150);
      const finish = (arrived && trip.delivered.some((o) => o.t > trip.actualEnd)) || asOf > trip.plannedEnd + FINALIZE_GRACE;
      const started = trip.delivered.length > 0 || asOf >= trip.plannedStart;
      if (finish && started) {
        st.lifecycle = 'FINISHED';
        this.recompute(st, asOf, 'trip finished', silent);
      } else if (started && st.lifecycle === 'SCHEDULED') {
        st.lifecycle = 'IN_PROGRESS';
        this.recompute(st, asOf, 'new data', silent);
      } else if (st.dirty && (silent || asOf - st.lastEval >= RECOMPUTE_EVERY)) {
        this.recompute(st, asOf, st.late ? 'late data' : 'new data', silent);
      }
    }
  }

  /** Live-положение ТС по записи rec. */
  private position(device: string, rec: LiveRecord): LivePosition {
    return {
      tenant_id: TENANT,
      device_id: device,
      event_id: rec.obs.id,
      event_time: iso(rec.obs.t),
      received_at: iso(rec.obs.rx),
      pos: rec.obs.pos,
      speed_mps: rec.obs.speed / 3.6,
      bearing_deg: rec.obs.course,
      version: rec.version,
      stale: rec.stale,
    };
  }

  /** Зоны помех в форме модуля контроля. */
  private controlZones(): ControlZone[] {
    return this.zones.map((z) => ({ center: z.center, radiusM: z.radius_m, from: Date.parse(z.from), to: Date.parse(z.to) }));
  }

  /** Расчёт рейса st по правилам policy без сохранения. */
  private compute(st: TripState, asOf: number, policy: PolicyVersion): ControlResult {
    const trip = st.trip;
    return evaluate({
      pattern: trip.pattern,
      plannedStart: trip.plannedStart,
      plannedEnd: trip.plannedEnd,
      stopTimes: trip.stopTimes,
      obs: trip.delivered,
      finished: st.lifecycle === 'FINISHED',
      asOf,
      policy: controlPolicy(policy),
      zones: this.controlZones(),
    });
  }

  /** Пересчитывает рейс st к моменту asOf; новое решение становится ревизией с поводом trigger. */
  private recompute(st: TripState, asOf: number, trigger: string, silent: boolean): boolean {
    st.dirty = false;
    st.late = false;
    st.lastEval = asOf;
    if (!st.policy) {
      st.policy = this.book.active;
    }
    const res = this.compute(st, asOf, st.policy);
    st.flags = res.flags;
    st.auto = res.result;
    return this.commit(st, res, asOf, trigger, silent);
  }

  /** Фиксирует ревизию рейса st по расчёту res, если решение изменилось. */
  private commit(st: TripState, res: ControlResult, asOf: number, trigger: string, silent: boolean, force = false): boolean {
    const trip = st.trip;
    const prev = st.revisions.at(-1);
    const tag = (list: ControlEvent[]) => list.map((e) => ({ ...e, trip_id: trip.id }));
    const manual = st.manual;
    const v: Verdict = {
      trip_id: trip.id,
      tenant_id: TENANT,
      vehicle_id: trip.vehicle,
      pattern_id: trip.pattern.id,
      plan_version: 'demo-2026-11',
      policy_id: st.policy?.policy_id ?? 'demo-park',
      policy_version: st.policy?.version ?? 3,
      algorithm_version: 'demo-control-1',
      revision: (prev?.revision ?? 0) + 1,
      ...(prev ? { supersedes: prev.revision } : {}),
      change_reason: '',
      lifecycle: st.lifecycle,
      status: st.lifecycle === 'FINISHED' ? 'FINAL' : 'PROVISIONAL',
      result: manual ? manual.result : res.result,
      reason_codes: manual ? [manual.result === 'PASS' ? 'MANUAL_CREDIT' : 'MANUAL_FAIL'] : res.reasons,
      criterion_a: res.criterionA,
      criterion_b: res.criterionB,
      criterion_c: res.criterionC,
      combined: res.combined,
      stop_counts: res.stopCounts,
      stops: res.stops,
      violations: tag(res.violations),
      gaps: tag(res.gaps),
      dwells: tag(res.dwells),
      quality_events: tag(res.quality),
      coverage: res.coverage,
      evidence_complete: res.evidenceComplete,
      input_revision: trip.delivered.length,
      input_watermark: iso(trip.delivered.at(-1)?.t ?? trip.plannedStart),
      evaluated_at: iso(asOf),
      ...(manual ? { manual, auto_result: res.result } : {}),
    };
    if (!force && prev && canonical(prev) === canonical(v)) {
      return false;
    }
    v.change_reason = trigger.includes(':') ? trigger : `${trigger}: ${changes(prev, v).join('; ')}`;
    st.revisions.push(v);
    this.revisionCount += 1;
    this.publish(
      {
        type: 'trip.revised',
        trip_id: trip.id,
        version: v.revision,
        trip: { trip_id: trip.id, pattern_id: trip.pattern.id, revision: v.revision, lifecycle: v.lifecycle, status: v.status, result: v.result, reason_codes: v.reason_codes ?? [], evaluated_at: v.evaluated_at },
      },
      silent,
    );
    return true;
  }

  /** Сводка рейса для списков и снимка. */
  private summary(st: TripState): TripSummary {
    const v = st.revisions.at(-1);
    const t = st.trip;
    return {
      trip_id: t.id,
      tenant_id: TENANT,
      pattern_id: t.pattern.id,
      vehicle_id: t.vehicle,
      planned_start: iso(t.plannedStart),
      planned_end: iso(t.plannedEnd),
      lifecycle: v?.lifecycle ?? st.lifecycle,
      status: v?.status ?? 'PROVISIONAL',
      result: v?.result ?? 'UNKNOWN',
      revision: v?.revision ?? 0,
      reason_codes: v?.reason_codes ?? [],
    };
  }

  /** Рейсы мира, плановое начало которых не позже горизонта показа. */
  private visibleTrips(): TripState[] {
    const horizon = Date.now() + 60 * 60 * S;
    return [...this.world.trips.values()].filter((t) => t.plannedStart <= horizon).map((t) => this.stateOf(t));
  }

  /** Подписка на сообщения потока. */
  subscribe(fn: (m: unknown) => void): () => void {
    this.listeners.add(fn);
    return () => {
      this.listeners.delete(fn);
    };
  }

  /** Снимок потока: все положения ТС и сводки рейсов. */
  snapshot(resync: boolean): unknown {
    return {
      type: 'snapshot',
      cursor: String(this.seq),
      resync,
      server_time: iso(Date.now()),
      fleet: [...this.live.entries()].map(([d, r]) => this.position(d, r)),
      trips: this.visibleTrips().map((st) => this.summary(st)),
    };
  }

  /** Пишет запись журнала действий. */
  private audit(user: DemoUser, rec: Omit<AuditRecord, 'seq' | 'tenant_id' | 'at' | 'actor' | 'role'>): void {
    this.audits.push({ seq: this.audits.length + 1, tenant_id: TENANT, at: iso(Date.now()), actor: user.name, role: user.role, ...rec });
  }

  /** Состояние рейса по идентификатору; 404 для неизвестного. */
  private tripState(id: string): TripState {
    const trip = this.world.trips.get(id);
    if (!trip) {
      throw new DemoError(404, 'NOT_FOUND', 'trip not found');
    }
    return this.stateOf(trip);
  }

  /** Карточка рейса по последней ревизии; у рейса без расчёта - предварительная пустая. */
  private card(st: TripState): TripCard {
    const v = st.revisions.at(-1) ?? this.placeholder(st);
    const vehicle = this.world.vehicles.find((x) => x.id === st.trip.vehicle);
    return {
      trip_id: st.trip.id,
      pattern_id: st.trip.pattern.id,
      vehicle_id: st.trip.vehicle,
      lifecycle: v.lifecycle,
      status: v.status,
      result: v.result,
      revision: v.revision,
      supersedes: v.supersedes ?? null,
      change_reason: v.change_reason ?? '',
      evaluated_at: v.revision > 0 ? v.evaluated_at : null,
      input_revision: v.input_revision,
      input_watermark: v.revision > 0 ? v.input_watermark : null,
      coverage: v.coverage,
      reason_codes: v.reason_codes ?? [],
      last_event_time: st.trip.delivered.length > 0 ? v.coverage.last_event_time : null,
      last_received_at: st.trip.delivered.length > 0 ? v.coverage.last_received_at : null,
      verdict: v,
      driver: { name: vehicle?.driver ?? null, phone: null },
    };
  }

  /** Решение рейса без расчёта: все остановки ожидаются. */
  private placeholder(st: TripState): Verdict {
    const res = this.compute(st, Date.now(), st.policy ?? this.book.active);
    return {
      trip_id: st.trip.id,
      tenant_id: TENANT,
      vehicle_id: st.trip.vehicle,
      pattern_id: st.trip.pattern.id,
      plan_version: 'demo-2026-11',
      policy_id: this.book.active.policy_id,
      policy_version: this.book.active.version,
      algorithm_version: 'demo-control-1',
      revision: 0,
      lifecycle: 'SCHEDULED',
      status: 'PROVISIONAL',
      result: 'UNKNOWN',
      reason_codes: [],
      criterion_a: { enabled: true, state: 'UNKNOWN', reasons: [] },
      criterion_b: { enabled: true, state: 'UNKNOWN', reasons: [] },
      criterion_c: { enabled: true, state: 'UNKNOWN', reasons: [] },
      combined: 'UNKNOWN',
      stop_counts: res.stopCounts,
      stops: res.stops,
      violations: [],
      gaps: [],
      dwells: [],
      quality_events: [],
      coverage: res.coverage,
      evidence_complete: false,
      input_revision: 0,
      input_watermark: iso(st.trip.plannedStart),
      evaluated_at: iso(Date.now()),
    };
  }

  /** Вариант маршрута в форме контракта. */
  private pattern(id: string): RoutePattern {
    const p = patternById(id);
    if (!p) {
      throw new DemoError(404, 'NOT_FOUND', 'pattern not found');
    }
    return {
      pattern_id: p.id,
      route_number: p.route,
      direction: p.direction,
      shape: p.line.shape,
      stops: p.stops.map((s) => ({ seq: s.seq, stop_id: s.id, name: s.name, pos: s.pos, is_checkpoint: s.checkpoint, dist_along_m: s.dist })),
    };
  }

  /** Трек рейса: доставленные точки с признаками качества. */
  private track(st: TripState): Track {
    return {
      trip_id: st.trip.id,
      items: st.trip.delivered.map((o) => ({ event_id: o.id, event_time: iso(o.t), received_at: iso(o.rx), pos: o.pos, usable: !st.flags.has(o.id), flags: st.flags.get(o.id) ?? [], source_kind: 'gnss' })),
    };
  }

  /**
   * Сводка за дату date по местному времени, как у ядра (Engine.Summary и
   * countTrip): последние ревизии, passed и failed - и предварительные, и
   * окончательные; unknown - итог UNKNOWN вместе с рейсами без ревизии,
   * scheduled - рейсы без ревизии; день без рейсов - нули. Неверная дата -
   * 400 INVALID_PARAMETER.
   */
  private daySummary(date: string): ServerDaySummary {
    /**
     * Корзины «Незачёта» по последним ревизиям v, как ports.BucketOf в
     * упрощённом виде: ручное решение, рейс в пути (не входит ни в одну),
     * недостаточно данных (INSUFFICIENT_EVIDENCE или ASSIGNMENT_UNRESOLVED),
     * иначе - доказан наблюдениями.
     */
    const failBuckets = (v: (Verdict | undefined)[]) => {
      const fails = v.filter((x): x is Verdict => x?.result === 'FAIL');
      const done = fails.filter((x) => !x.manual && x.status === 'FINAL');
      const data = done.filter((x) => (x.reason_codes ?? []).some((c) => c === 'INSUFFICIENT_EVIDENCE' || c === 'ASSIGNMENT_UNRESOLVED'));
      return { failed_manual: fails.filter((x) => x.manual).length, failed_data: data.length, failed_proven: done.length - data.length, failed_config: 0 };
    };
    if (date !== '' && !isDay(date)) {
      throw new DemoError(400, 'INVALID_PARAMETER', 'date must be YYYY-MM-DD');
    }
    const day = date || localDate(Date.now());
    const trips = this.visibleTrips().filter((st) => localDate(st.trip.plannedStart) === day);
    const count = (list: TripState[]) => {
      const v = list.map((st) => st.revisions.at(-1));
      return {
        trips: list.length,
        passed: v.filter((x) => x?.result === 'PASS').length,
        failed: v.filter((x) => x?.result === 'FAIL').length,
        unknown: v.filter((x) => !x || x.result === 'UNKNOWN').length,
        scheduled: v.filter((x) => !x).length,
        provisional: v.filter((x) => x?.status === 'PROVISIONAL').length,
        final: v.filter((x) => x?.status === 'FINAL').length,
        deviations: v.reduce((n, x) => n + (x?.violations ?? []).filter((e) => e.confirmed && (e.type === 'OFF_ROUTE' || e.type === 'ODOMETER_DETOUR')).length, 0),
        manual_decisions: v.filter((x) => x?.manual).length,
        ...failBuckets(v),
      };
    };
    const routes = [...new Set(trips.map((st) => st.trip.pattern.route))].sort((a, b) => a.localeCompare(b, 'ru', { numeric: true }));
    return { tenant_id: TENANT, date: day, generated_at: iso(Date.now()), ...count(trips), routes: routes.map((r) => ({ route_number: r, ...count(trips.filter((st) => st.trip.pattern.route === r)) })) };
  }

  /** Очередь событий по последним ревизиям и потерям связи. */
  private queue(): QueueEvent[] {
    const out: QueueEvent[] = [];
    for (const st of this.states.values()) {
      const v = st.revisions.at(-1);
      if (!v) {
        continue;
      }
      const events = [...(v.violations ?? []).filter((e) => e.confirmed), ...(v.gaps ?? []).filter((e) => e.observed_duration_s >= 120), ...(v.quality_events ?? []), ...(v.dwells ?? [])];
      for (const e of events) {
        const id = `${st.trip.id}:${e.id}`;
        const w = this.work.get(id);
        out.push({ id, trip_id: st.trip.id, vehicle_id: st.trip.vehicle, pattern_id: st.trip.pattern.id, event: e, state: w?.state ?? 'new', assignee: w?.assignee ?? null, note: w?.note ?? null, updated_at: iso(w?.at ?? Date.parse(e.end.latest)) });
      }
      const rec = this.live.get(st.trip.vehicle);
      if (st.lifecycle === 'IN_PROGRESS' && rec?.stale) {
        const id = `${st.trip.id}:link-${rec.obs.id}`;
        const w = this.work.get(id);
        const e: ControlEvent = {
          id: `link-${rec.obs.id}`,
          type: 'LINK_OUTAGE',
          trip_id: st.trip.id,
          start: { earliest: iso(rec.obs.rx), latest: iso(rec.obs.rx) },
          end: { earliest: iso(Date.now()), latest: iso(Date.now()) },
          observed_duration_s: Math.round((Date.now() - rec.obs.rx) / S),
          max_duration_s: Math.round((Date.now() - rec.obs.rx) / S),
          confirmed: true,
          note: 'нет новых точек от ТС',
        };
        out.push({ id, trip_id: st.trip.id, vehicle_id: st.trip.vehicle, pattern_id: st.trip.pattern.id, event: e, state: w?.state ?? 'new', assignee: w?.assignee ?? null, note: w?.note ?? null, updated_at: iso(w?.at ?? rec.obs.rx) });
      }
    }
    return out;
  }

  /** Предпросмотр черновика правил на завершённых рейсах даты date. */
  private preview(date: string): { date: string; total: number; changed: PolicyChange[] } {
    const draft = this.book.draft;
    if (!draft) {
      throw new DemoError(404, 'NO_DRAFT', 'no draft');
    }
    const day = date || new Date().toLocaleDateString('sv');
    const now = Date.now();
    const finished = [...this.states.values()].filter((st) => st.lifecycle === 'FINISHED' && new Date(st.trip.plannedStart).toLocaleDateString('sv') === day);
    const changed: PolicyChange[] = [];
    for (const st of finished) {
      const before = st.auto ?? 'UNKNOWN';
      const after = this.compute(st, now, draft);
      if (after.result !== before) {
        const dev = after.violations.find((e) => e.max_distance_m !== undefined);
        changed.push({ trip_id: st.trip.id, vehicle_id: st.trip.vehicle, pattern_id: st.trip.pattern.id, before, after: after.result, reason: dev?.max_distance_m ? `отклонение ${String(dev.max_distance_m)} м` : after.reasons.join(', ') });
      }
    }
    return { date: day, total: finished.length, changed };
  }

  /** Обрабатывает запрос API method path с телом body от пользователя user. */
  handle(method: string, path: string, query: URLSearchParams, body: unknown, user: DemoUser): unknown {
    const can = (perm: WhoAmI['permissions'][number]) => {
      if (!user.permissions.includes(perm)) {
        throw new DemoError(403, 'FORBIDDEN', 'role does not allow this action');
      }
    };
    const m = (re: RegExp) => re.exec(path);
    const b = (typeof body === 'object' && body !== null ? body : {}) as Record<string, unknown>;
    let r: RegExpExecArray | null;
    if (method === 'GET' && path === '/api/v1/me') {
      return { role: user.role, tenant_id: TENANT, name: user.name, permissions: user.permissions };
    }
    can('read');
    if (method === 'GET' && path === '/api/v1/trips') {
      const lifecycle = (query.get('lifecycle') ?? '').split(',').filter(Boolean);
      const result = (query.get('result') ?? '').split(',').filter(Boolean);
      const status = (query.get('status') ?? '').split(',').filter(Boolean);
      const reason = (query.get('reason_code') ?? '').split(',').filter(Boolean);
      const items = this.visibleTrips()
        .map((st) => this.summary(st))
        .filter((t) => (lifecycle.length === 0 || lifecycle.includes(t.lifecycle)) && (result.length === 0 || result.includes(t.result)) && (status.length === 0 || status.includes(t.status)) && (reason.length === 0 || t.reason_codes.some((c) => reason.includes(c))))
        .sort((x, y) => x.planned_start.localeCompare(y.planned_start) || x.trip_id.localeCompare(y.trip_id));
      const offset = Number(query.get('cursor') ?? '0') || 0;
      const limit = Math.min(500, Number(query.get('limit') ?? '200') || 200);
      const page = items.slice(offset, offset + limit);
      return offset + limit < items.length ? { items: page, next_cursor: String(offset + limit) } : { items: page };
    }
    if (method === 'GET' && (r = m(/^\/api\/v1\/trips\/([^/]+)$/))) {
      return this.card(this.tripState(decodeURIComponent(r[1] ?? '')));
    }
    if (method === 'GET' && (r = m(/^\/api\/v1\/trips\/([^/]+)\/revisions$/))) {
      const st = this.tripState(decodeURIComponent(r[1] ?? ''));
      return { trip_id: st.trip.id, items: st.revisions };
    }
    if (method === 'GET' && (r = m(/^\/api\/v1\/trips\/([^/]+)\/track$/))) {
      return this.track(this.tripState(decodeURIComponent(r[1] ?? '')));
    }
    if (method === 'GET' && (r = m(/^\/api\/v1\/patterns\/([^/]+)$/))) {
      return this.pattern(decodeURIComponent(r[1] ?? ''));
    }
    if (method === 'GET' && path === '/api/v1/vehicles') {
      return { items: [...this.live.entries()].map(([d, rec]) => this.position(d, rec)), server_time: iso(Date.now()) };
    }
    if ((r = m(/^\/api\/v1\/trips\/([^/]+)\/decision$/))) {
      can('decide');
      const st = this.tripState(decodeURIComponent(r[1] ?? ''));
      if (st.revisions.length === 0) {
        throw new DemoError(409, 'TRIP_NOT_EVALUATED', 'trip has no evaluation');
      }
      const now = Date.now();
      const res = this.compute(st, now, st.policy ?? this.book.active);
      if (method === 'POST') {
        const result = b.result === 'PASS' ? 'PASS' : 'FAIL';
        const reason = typeof b.reason === 'string' ? b.reason.trim() : '';
        if (reason === '' || reason.length > 500) {
          throw new DemoError(400, 'INVALID_PARAMETER', 'reason');
        }
        st.manual = { trip_id: st.trip.id, tenant_id: TENANT, result, reason, decided_by: user.name, decided_at: iso(now) };
        this.commit(st, res, now, `${result === 'PASS' ? 'ручной зачёт' : 'ручной незачёт'}: ${reason}`, false, true);
        this.audit(user, { action: 'decision.set', trip_id: st.trip.id, result, reason, revision: st.revisions.at(-1)?.revision ?? 0 });
        return this.card(st);
      }
      if (method === 'DELETE') {
        if (!st.manual) {
          throw new DemoError(409, 'NO_DECISION', 'no manual decision');
        }
        st.manual = null;
        this.commit(st, res, now, `ручное решение отменено: ${changes(st.revisions.at(-1), { ...(st.revisions.at(-1) as Verdict), result: res.result }).join('; ')}`, false, true);
        this.audit(user, { action: 'decision.revoke', trip_id: st.trip.id, revision: st.revisions.at(-1)?.revision ?? 0 });
        return null;
      }
    }
    if (method === 'POST' && (r = m(/^\/api\/v1\/trips\/([^/]+)\/recompute$/))) {
      can('recompute');
      const st = this.tripState(decodeURIComponent(r[1] ?? ''));
      const revised = this.recompute(st, Date.now(), 'recompute', false);
      this.audit(user, { action: 'recompute.trip', trip_id: st.trip.id, revision: st.revisions.at(-1)?.revision ?? 0 });
      return { trip_id: st.trip.id, revised, trip: this.card(st) };
    }
    if (method === 'POST' && path === '/api/v1/recompute') {
      can('recompute');
      const from = Date.parse(typeof b.from === 'string' ? b.from : '');
      const to = Date.parse(typeof b.to === 'string' ? b.to : '');
      if (Number.isNaN(from) || Number.isNaN(to) || to <= from) {
        throw new DemoError(400, 'INVALID_PARAMETER', 'range');
      }
      const hit = [...this.states.values()].filter((st) => st.revisions.length > 0 && st.trip.plannedStart < to && st.trip.plannedEnd > from);
      const revised = hit.filter((st) => this.recompute(st, Date.now(), 'recompute', false)).map((st) => st.trip.id);
      this.audit(user, { action: 'recompute.range', from: iso(from), to: iso(to), revised });
      return { from: iso(from), to: iso(to), trips: hit.map((st) => st.trip.id), revised };
    }
    if (method === 'GET' && path === '/api/v1/summary') {
      can('summary');
      return this.daySummary(query.get('date') ?? '');
    }
    if (path === '/api/v1/zones' || path.startsWith('/api/v1/zones/')) {
      can('zones');
      return this.zoneRequest(method, path, b, user);
    }
    if (method === 'GET' && path === '/api/v1/audit') {
      can('audit');
      const limit = Number(query.get('limit') ?? '200') || 200;
      return { items: [...this.audits].reverse().slice(0, limit) };
    }
    if (path === '/api/v1/policy' || path.startsWith('/api/v1/policy/')) {
      return this.policyRequest(method, path, query, b, user);
    }
    if (method === 'GET' && path === '/api/v1/events') {
      const state = query.get('state') ?? '';
      const all = this.queue();
      const counts: Record<EventState, number> = { new: 0, in_progress: 0, closed: 0 };
      for (const e of all) {
        counts[e.state] += 1;
      }
      const result: EventQueue = { items: all.filter((e) => state === '' || e.state === state), counts };
      return result;
    }
    if (method === 'POST' && (r = m(/^\/api\/v1\/events\/(.+)\/(take|close)$/))) {
      can('decide');
      const id = decodeURIComponent(r[1] ?? '');
      const item = this.queue().find((e) => e.id === id);
      if (!item) {
        throw new DemoError(404, 'NOT_FOUND', 'event not found');
      }
      const assignee = typeof b.assignee === 'string' && b.assignee.trim() !== '' ? b.assignee.trim() : user.name;
      const note = typeof b.note === 'string' ? b.note.trim() : typeof b.resolution === 'string' ? b.resolution.trim() : '';
      this.work.set(id, r[2] === 'take' ? { state: 'in_progress', assignee, note: note || null, at: Date.now() } : { state: 'closed', assignee: item.assignee ?? user.name, note: note || null, at: Date.now() });
      return this.queue().find((e) => e.id === id) ?? item;
    }
    if (method === 'POST' && path === '/api/v1/lifecycle/advance') {
      can('advance');
      return { as_of: iso(Date.now()), revised: [] };
    }
    if (method === 'GET' && path === '/api/v1/review') {
      can('review');
      return { items: [], total: 0 };
    }
    throw new DemoError(404, 'NOT_FOUND', 'route not found');
  }

  /** Запросы зон помех: список, создание и удаление с пересчётом затронутых рейсов. */
  private zoneRequest(method: string, path: string, b: Record<string, unknown>, user: DemoUser): unknown {
    if (method === 'GET' && path === '/api/v1/zones') {
      return { items: this.zones, suggestions: [] };
    }
    const affected = (z: InterferenceZone) => [...this.states.values()].filter((st) => st.revisions.length > 0 && st.trip.plannedStart < Date.parse(z.to) && st.trip.plannedEnd + FINALIZE_GRACE > Date.parse(z.from));
    if (method === 'POST' && path === '/api/v1/zones') {
      const center = b.center as { lat?: unknown; lon?: unknown } | undefined;
      const lat = Number(center?.lat);
      const lon = Number(center?.lon);
      const radius = Number(b.radius_m);
      const from = Date.parse(typeof b.from === 'string' ? b.from : '');
      const to = Date.parse(typeof b.to === 'string' ? b.to : '');
      const reason = typeof b.reason === 'string' ? b.reason.trim() : '';
      if (!Number.isFinite(lat) || !Number.isFinite(lon) || !(radius >= 10 && radius <= 100000) || Number.isNaN(from) || Number.isNaN(to) || to <= from || reason === '') {
        throw new DemoError(400, 'INVALID_PARAMETER', 'zone');
      }
      const zone: InterferenceZone = { id: `zone-${String(this.zones.length + 1)}-${String(Date.now())}`, tenant_id: TENANT, kind: b.kind === 'group_spoof' ? 'group_spoof' : 'interference', center: { lat, lon }, radius_m: radius, from: iso(from), to: iso(to), reason, created_by: user.name, created_at: iso(Date.now()) };
      this.zones.push(zone);
      const revised = affected(zone).filter((st) => this.recompute(st, Date.now(), 'interference zone changed', false)).map((st) => st.trip.id);
      this.audit(user, { action: 'zone.add', zone_id: zone.id, reason, revised });
      return { zone, revised };
    }
    const r = /^\/api\/v1\/zones\/(.+)$/.exec(path);
    if (method === 'DELETE' && r) {
      const id = decodeURIComponent(r[1] ?? '');
      const zone = this.zones.find((z) => z.id === id);
      if (!zone) {
        throw new DemoError(404, 'NOT_FOUND', 'zone not found');
      }
      this.zones = this.zones.filter((z) => z.id !== id);
      const revised = affected(zone).filter((st) => this.recompute(st, Date.now(), 'interference zone changed', false)).map((st) => st.trip.id);
      this.audit(user, { action: 'zone.remove', zone_id: id, revised });
      return null;
    }
    throw new DemoError(404, 'NOT_FOUND', 'route not found');
  }

  /** Запросы правил зачёта: чтение, черновик, согласование и предпросмотр. */
  private policyRequest(method: string, path: string, query: URLSearchParams, b: Record<string, unknown>, user: DemoUser): unknown {
    if (method === 'GET' && path === '/api/v1/policy') {
      return this.book;
    }
    if (method === 'GET' && path === '/api/v1/policy/draft/preview') {
      return this.preview(query.get('date') ?? '');
    }
    if (user.role !== 'dispatcher') {
      throw new DemoError(403, 'FORBIDDEN', 'only a dispatcher edits the rules');
    }
    const draft = this.book.draft;
    if (method === 'POST' && path === '/api/v1/policy/draft') {
      if (draft?.state === 'review') {
        throw new DemoError(409, 'IN_REVIEW', 'draft is under review');
      }
      const input = b as Partial<PolicyDraftInput>;
      const base = draft ?? { ...this.book.active, version: this.book.active.version + 1, state: 'draft' as const, author: user.name, created_at: iso(Date.now()), approved_by: null, approved_at: null, effective_from: iso(Date.now() + 2 * 86400 * S) };
      const num = (v: unknown, lo: number, hi: number, d: number) => (typeof v === 'number' && Number.isFinite(v) && v >= lo && v <= hi ? v : d);
      this.book.draft = {
        ...base,
        combine: input.combine === 'AND' ? 'AND' : input.combine === 'OR' ? 'OR' : base.combine,
        checkpoint_enabled: typeof input.checkpoint_enabled === 'boolean' ? input.checkpoint_enabled : base.checkpoint_enabled,
        stop_enabled: typeof input.stop_enabled === 'boolean' ? input.stop_enabled : base.stop_enabled,
        early_tolerance_s: num(input.early_tolerance_s, 0, 3600, base.early_tolerance_s),
        late_tolerance_s: num(input.late_tolerance_s, 0, 3600, base.late_tolerance_s),
        stop_min_pct: num(input.stop_min_pct, 1, 100, base.stop_min_pct),
        stop_radius_m: num(input.stop_radius_m, 20, 1000, base.stop_radius_m),
        trace_threshold_m: num(input.trace_threshold_m, 20, 1000, base.trace_threshold_m),
        trace_hold_s: num(input.trace_hold_s, 1, 600, base.trace_hold_s),
        trace_min_points: num(input.trace_min_points, 1, 20, base.trace_min_points),
        profile: typeof input.profile === 'string' && input.profile !== '' ? input.profile : base.profile,
      };
      if (!this.book.draft.checkpoint_enabled && !this.book.draft.stop_enabled) {
        throw new DemoError(400, 'INVALID_PARAMETER', 'both A and B are off');
      }
      return this.book;
    }
    const r = /^\/api\/v1\/policy\/draft\/(submit|withdraw|approve|discard)$/.exec(path);
    if (method === 'POST' && r && draft) {
      switch (r[1]) {
        case 'submit':
          this.book.draft = { ...draft, state: 'review' };
          break;
        case 'withdraw':
          this.book.draft = { ...draft, state: 'draft' };
          break;
        case 'discard':
          this.book.draft = null;
          break;
        case 'approve': {
          if (draft.author === user.name) {
            throw new DemoError(409, 'SAME_AUTHOR', 'the author cannot approve');
          }
          const active: PolicyVersion = { ...draft, state: 'active', approved_by: user.name, approved_at: iso(Date.now()) };
          this.book = { active, draft: null, versions: [...this.book.versions.map((v) => (v.state === 'active' ? { ...v, state: 'archived' as const } : v)), active] };
          break;
        }
      }
      return this.book;
    }
    throw new DemoError(404, 'NOT_FOUND', 'route not found');
  }

  /** Параметры генерации. */
  config(): DemoConfig {
    return this.cfg;
  }

  /** Номера маршрутов демо-сети. */
  routes(): string[] {
    return ROUTE_NUMBERS;
  }

  /** Города демо-сети с номерами их маршрутов. */
  cities(): { code: string; name: string; routes: string[] }[] {
    return CITIES.map((c) => ({ code: c.code, name: c.name, routes: ROUTE_NUMBERS.filter((r) => routeCity(r)?.code === c.code) }));
  }

  /** Перезапускает генерацию с параметрами config: все подписчики получат новый снимок. */
  restart(config: DemoConfig): void {
    this.stop();
    this.cfg = config;
    this.startedAt = Date.now();
    this.world = new World(config, this.startedAt);
    this.states = new Map();
    this.live = new Map();
    this.work = new Map();
    this.zones = [];
    this.delivered = 0;
    this.revisionCount = 0;
    this.boot(Date.now());
    persist(config, this.startedAt);
    const snap = this.snapshot(true);
    for (const fn of this.listeners) {
      fn(snap);
    }
    this.run();
  }

  /** Счётчики генератора. */
  stats(): DemoStats {
    const states = [...this.states.values()];
    return {
      startedAt: this.startedAt,
      now: Date.now(),
      vehicles: this.world.vehicles.length,
      routes: new Set(this.world.vehicles.map((v) => v.route)).size,
      trips: this.visibleTrips().length,
      scheduled: this.visibleTrips().filter((st) => st.revisions.length === 0).length,
      inProgress: states.filter((st) => st.lifecycle === 'IN_PROGRESS').length,
      finished: states.filter((st) => st.lifecycle === 'FINISHED').length,
      pointsGenerated: this.world.generated,
      pointsDelivered: this.delivered,
      revisions: this.revisionCount,
    };
  }

  /** Найденные модулем контроля события рейса st по видам эталона. */
  private detected(st: TripState): { kind: TruthKind; label: string; start: number; end: number }[] {
    const v = st.revisions.at(-1);
    if (!v) {
      return [];
    }
    const span = (e: ControlEvent) => ({ start: Date.parse(e.start.earliest), end: Date.parse(e.end.latest) });
    const out: { kind: TruthKind; label: string; start: number; end: number }[] = [];
    for (const e of v.violations ?? []) {
      if (e.type === 'OFF_ROUTE' && e.confirmed) {
        out.push({ kind: 'deviation', label: `Сход ${String(e.max_distance_m ?? 0)} м, ${String(e.observed_duration_s)} с`, ...span(e) });
      }
    }
    for (const e of v.quality_events ?? []) {
      if (e.type === 'POSITION_SPIKE') {
        out.push({ kind: 'spike', label: 'Выброс координат', ...span(e) });
      }
    }
    for (const e of v.gaps ?? []) {
      if (e.observed_duration_s >= 150) {
        out.push({ kind: 'gps_loss', label: `Разрыв ${String(e.observed_duration_s)} с`, ...span(e) });
      }
    }
    for (const e of v.dwells ?? []) {
      out.push({ kind: 'dwell', label: `Стоянка ${String(Math.round(e.observed_duration_s / 60))} мин`, ...span(e) });
    }
    const late = (v.stops ?? []).filter((s) => s.status === 'LATE');
    if (late.length > 0) {
      out.push({ kind: 'delay', label: `Позже окна: остановок ${String(late.length)}`, start: st.trip.plannedStart, end: st.trip.plannedEnd });
    }
    const backfill = st.trip.delivered.filter((o) => o.rx - o.t > 60 * S);
    const first = backfill[0];
    const last = backfill.at(-1);
    if (first && last) {
      out.push({ kind: 'outage', label: `Досланные точки: ${String(backfill.length)}`, start: first.t, end: last.t });
    }
    return out;
  }

  /**
   * Ожидаемый итог рейса по эталону: сход, срезка дальше порога или
   * опоздание - незачёт; потеря ГЛОНАСС/GPS дольше 300 с или рейс, больше
   * пятой части которого прошло без своих точек (потеря сигнала, позднее
   * начало после опоздания на предыдущем рейсе), - неизвестно; иначе зачёт.
   */
  private expected(trip: WorldTrip): Tri {
    if (trip.truth.some((e) => e.kind === 'deviation' || e.kind === 'delay' || (e.kind === 'shortcut' && e.distanceM > TRUTH_THRESHOLD_M))) {
      return 'FAIL';
    }
    const losses = trip.truth.filter((e) => e.kind === 'gps_loss');
    const unseen = Math.max(0, trip.observedFrom - trip.plannedStart) + losses.reduce((s, e) => s + e.end - e.start, 0);
    return losses.some((e) => e.end - e.start > 300 * S) || unseen > TRUTH_UNSEEN_MAX * (trip.actualEnd - trip.plannedStart) ? 'UNKNOWN' : 'PASS';
  }

  /** Итог рейса для сверки: незачёт только по недостатку данных считается неизвестным. */
  private actual(st: TripState): Tri | null {
    const v = st.revisions.at(-1);
    if (!v || !st.auto) {
      return null;
    }
    const reasons = v.manual ? [] : (v.reason_codes ?? []);
    return st.auto === 'FAIL' && reasons.length > 0 && reasons.every((c) => c === 'INSUFFICIENT_EVIDENCE' || c === 'OBSERVATION_GAP' || c === 'GNSS_INTERFERENCE') ? 'UNKNOWN' : st.auto;
  }

  /** Эталон рейса tripId и найденное модулем контроля. */
  truth(tripId: string): TruthTrip | null {
    const st = this.states.get(tripId);
    if (!st) {
      return null;
    }
    const found = this.detected(st);
    const overlaps = (a: { start: number; end: number }, b: { start: number; end: number }) => a.start <= b.end + 60 * S && b.start <= a.end + 60 * S;
    return {
      tripId,
      events: st.trip.truth,
      expected: this.expected(st.trip),
      actual: this.actual(st),
      detected: found.map((d) => ({ kind: d.kind, label: d.label, matched: st.trip.truth.some((t) => (t.kind === d.kind || (t.kind === 'shortcut' && d.kind === 'deviation')) && overlaps(t, d)) })),
    };
  }

  /** Сверка обнаруженных событий и решений с эталоном по завершённым рейсам. */
  qa(): QaReport {
    const labels: Record<TruthKind, string> = { deviation: 'Сходы с маршрута', shortcut: 'Срезки', delay: 'Опоздания вне окна', gps_loss: 'Потери ГЛОНАСС/GPS', outage: 'Потери связи с досылкой', spike: 'Выбросы координат', dwell: 'Длительные стоянки' };
    const rows = new Map<TruthKind, QaRow>(Object.entries(labels).map(([k, label]) => [k as TruthKind, { kind: k as TruthKind, label, injected: 0, detected: 0, matched: 0, missed: 0, extra: 0 }]));
    const finished = [...this.states.values()].filter((st) => st.lifecycle === 'FINISHED' && st.revisions.length > 0);
    const overlaps = (a: { start: number; end: number }, b: { start: number; end: number }) => a.start <= b.end + 60 * S && b.start <= a.end + 60 * S;
    const expectedCounts: Record<Tri, number> = { PASS: 0, FAIL: 0, UNKNOWN: 0 };
    let agree = 0;
    const mismatches: QaReport['mismatches'] = [];
    for (const st of finished) {
      const found = this.detected(st);
      for (const row of rows.values()) {
        const truth = st.trip.truth.filter((e) => e.kind === row.kind);
        const det = found.filter((d) => d.kind === row.kind || (row.kind === 'shortcut' && d.kind === 'deviation' && truth.some((t) => overlaps(t, d))));
        row.injected += truth.length;
        row.detected += det.length;
        const hit = truth.filter((t) => det.some((d) => overlaps(t, d))).length;
        row.matched += hit;
        row.missed += truth.length - hit;
        row.extra += det.filter((d) => !truth.some((t) => overlaps(t, d)) && !(d.kind === 'deviation' && st.trip.truth.some((t) => t.kind === 'shortcut' && overlaps(t, d)))).length;
      }
      const expected = this.expected(st.trip);
      const actual = this.actual(st) ?? 'UNKNOWN';
      expectedCounts[expected] += 1;
      if (expected === actual) {
        agree += 1;
      } else {
        mismatches.push({ tripId: st.trip.id, vehicleId: st.trip.vehicle, expected, actual });
      }
    }
    return { trips: finished.length, rows: [...rows.values()], verdictAgree: agree, verdictTotal: finished.length, expected: expectedCounts, mismatches: mismatches.slice(0, 50) };
  }
}

/** Сохраняет параметры и момент запуска генератора на устройстве. */
function persist(config: DemoConfig, startedAt: number): void {
  try {
    window.localStorage.setItem(STORAGE_KEY, JSON.stringify({ config, startedAt }));
  } catch {
    return;
  }
}

/**
 * Параметры и момент запуска из хранилища. Запуск старше 4 ч или с
 * маршрутами, которых нет в текущей сети (сохранён до её смены),
 * начинается заново.
 */
function restore(): { config: DemoConfig; startedAt: number } {
  try {
    const raw = window.localStorage.getItem(STORAGE_KEY);
    if (raw) {
      const saved = JSON.parse(raw) as { config?: DemoConfig; startedAt?: number };
      const routes: unknown = saved.config?.routes;
      const current = Array.isArray(routes) && routes.length > 0 && routes.every((r: unknown) => typeof r === 'string' && ROUTE_NUMBERS.includes(r));
      if (saved.config && current && typeof saved.startedAt === 'number' && Date.now() - saved.startedAt < 4 * 3600 * S) {
        return { config: { ...DEFAULT_CONFIG, ...saved.config, scenario: { ...DEFAULT_CONFIG.scenario, ...saved.config.scenario } }, startedAt: saved.startedAt };
      }
    }
  } catch {
    return { config: DEFAULT_CONFIG, startedAt: Date.now() };
  }
  return { config: DEFAULT_CONFIG, startedAt: Date.now() };
}

/** Ответ JSON с кодом status. */
function json(status: number, body: unknown): Response {
  return body === null ? new Response(null, { status: 204 }) : new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
}

/**
 * Функция HTTP-запроса к демо-серверу server. Проверки здоровья /healthz и
 * /readyz, как у transitlab-api, отвечают без ключа доступа: по ним
 * индикатор связи измеряет задержку демо-сервера внутри браузера.
 */
export function demoFetcher(server: DemoServer): Fetcher {
  return (input, init) => {
    const url = new URL(input, 'http://demo.invalid');
    if (url.pathname === '/healthz' || url.pathname === '/readyz') {
      return Promise.resolve(json(200, { status: 'ok' }));
    }
    const headers = new Headers(init?.headers);
    const user = USERS[headers.get('X-API-Key') ?? ''];
    if (!user) {
      return Promise.resolve(json(401, { code: 'UNAUTHENTICATED', message: 'unknown key' }));
    }
    let body: unknown = undefined;
    if (typeof init?.body === 'string' && init.body !== '') {
      try {
        body = JSON.parse(init.body);
      } catch {
        return Promise.resolve(json(400, { code: 'INVALID_JSON', message: 'bad json' }));
      }
    }
    try {
      const out = server.handle(init?.method ?? 'GET', url.pathname, url.searchParams, body, user);
      return Promise.resolve(json(200, out));
    } catch (err) {
      if (err instanceof DemoError) {
        return Promise.resolve(json(err.status, { code: err.code, message: err.message }));
      }
      return Promise.reject(err instanceof Error ? err : new Error(String(err)));
    }
  };
}

/** Сокет потока изменений демо-сервера с интерфейсом WebSocket. */
class DemoSocket implements SocketLike {
  onopen: ((ev: Event) => void) | null = null;
  onmessage: ((ev: MessageEvent) => void) | null = null;
  onclose: ((ev: CloseEvent) => void) | null = null;
  onerror: ((ev: Event) => void) | null = null;
  private unsubscribe: (() => void) | null = null;
  private closed = false;

  constructor(server: DemoServer, resume: boolean) {
    setTimeout(() => {
      if (this.closed) {
        return;
      }
      this.onopen?.(new Event('open'));
      this.send(server.snapshot(resume));
      this.unsubscribe = server.subscribe((m) => {
        this.send(m);
      });
    }, 0);
  }

  /** Передаёт сообщение m подписчику сокета. */
  private send(m: unknown): void {
    if (!this.closed) {
      this.onmessage?.(new MessageEvent('message', { data: JSON.stringify(m) }));
    }
  }

  /** Закрывает сокет и отписывается от потока. */
  close(): void {
    this.closed = true;
    this.unsubscribe?.();
    this.unsubscribe = null;
  }
}

/** Единственный демо-сервер страницы. */
let instance: DemoServer | null = null;

/** Демо-сервер страницы: создаётся при первом обращении и продолжает прежний запуск. */
export function demoServer(): DemoServer {
  if (!instance) {
    const { config, startedAt } = restore();
    instance = new DemoServer(config, startedAt);
    persist(config, startedAt);
    instance.run();
  }
  return instance;
}

/** Транспорт демо-сессии. */
export function demoTransport(): Transport {
  const server = demoServer();
  return {
    fetcher: demoFetcher(server),
    createSocket: (url) => new DemoSocket(server, new URL(url, 'http://demo.invalid').searchParams.has('cursor')),
    demo: server,
  };
}
