/**
 * Генератор движения ТС по действующей маршрутной сети (src/demo/network.ts).
 * ТС делятся между выбранными маршрутами пропорционально времени оборота
 * (рейсы по кругу вариантов маршрута - туда и обратно или кольца от одной
 * остановки - с отстоем на конечных) и выходят на линию так, что по
 * каждому варианту отправления идут с равным интервалом. Бортовой номер
 * ТС - код города, номер маршрута и порядковый номер (MSK-119-03), рейс -
 * бортовой номер, номер рейса ТС и вариант (MSK-119-03-05F). Расписание
 * рейса - смещения остановок и отстой по расписанию заказчика (линия
 * CTRL-RZV), у остальных - средняя плановая скорость с учётом стоянок и
 * общий отстой. Истинное движение
 * следует расписанию: между остановками ТС идёт с крейсерской скоростью,
 * опережает расписание не больше чем на 2 мин, отстав - нагоняет не
 * быстрее 50 км/ч, на остановках стоит 12-40 с.
 *
 * В рейсы по заданным долям внедряются события эталонной разметки:
 * опоздание, сход в сторону от трассы, потеря ГЛОНАСС/GPS, потеря связи с
 * досылкой накопленных точек, выброс координат и длительная стоянка;
 * опоздание, перешедшее с предыдущего рейса, тоже попадает в эталон. Точки
 * передаются с нерегулярным интервалом и шумом и привязываются к трассе с
 * учётом пройденного пути. Эталон хранится отдельно от наблюдаемых данных
 * и в решение не попадает.
 */
import type { LatLon } from '../api/types';
import { shift, type Line } from './geo';
import type { DemoConfig, TruthEvent, TruthKind } from './handle';
import { ROUTE_NUMBERS, routeRing, type NetPattern } from './network';
import { chance, derive, gauss, int, makeRng, uniform, type Rng } from './rng';

/** Миллисекунд в секунде. */
const S = 1000;

/** Порог эталонного схода, м (как в действующих правилах). */
export const TRUTH_THRESHOLD_M = 100;

/** Допуск опоздания на остановке в эталоне, с (как в действующих правилах). */
const TRUTH_LATE_S = 900;

/** Крейсерская скорость ТС между остановками: от и до, км/ч. */
const CRUISE_KMH: [number, number] = [24, 32];

/** Наибольшая скорость ТС, нагоняющего расписание, м/с. */
const CATCH_UP_MPS = 50 / 3.6;

/** Наибольшее опережение расписания на остановке, с. */
const AHEAD_S = 120;

/** Сколько секунд до отправления и после прибытия точки ТС относятся к рейсу. */
const LINGER_S = 120;

/** Окно привязки точки к трассе вокруг пройденного пути, м. */
const PROGRESS_WINDOW_M = 300;

/** Время плавного ухода с трассы и возврата на неё при сходе, с. */
const RAMP_S = 12;

/** Остановка длительной стоянки не ближе этого расстояния к конечным, м. */
const DWELL_EDGE_M = 400;

/** Наблюдение - точка телематики ТС. */
export interface Obs {
  id: string;
  device: string;
  trip: string | null;
  t: number;
  rx: number;
  pos: LatLon;
  speed: number;
  course: number;
  dist: number;
  along: number;
}

/** Отрезок истинного движения: с t0 по t1 положение вдоль трассы меняется от a0 до a1. */
interface Leg {
  t0: number;
  t1: number;
  a0: number;
  a1: number;
}

/** Сход в сторону: интервал (мс эпохи) и полное смещение от трассы на восток и север, м. */
interface Lateral {
  start: number;
  end: number;
  east: number;
  north: number;
}

/** Срезка: интервал (мс эпохи), за который ТС едет напрямую от точки from до точки to трассы. */
interface Shortcut {
  start: number;
  end: number;
  from: LatLon;
  to: LatLon;
}

/** Выброс координат: момент, смещение на восток и север (м) и сколько точек ещё будет смещено. */
interface Spike {
  t: number;
  east: number;
  north: number;
  left: number;
}

/**
 * Рейс: план, истинное движение, эталонные события и доставленные точки.
 * observedFrom - момент, с которого точки ТС относятся к рейсу: ТС уже
 * закончило предыдущий рейс и стоит на начальной остановке.
 */
export interface WorldTrip {
  id: string;
  vehicle: string;
  pattern: NetPattern;
  plannedStart: number;
  plannedEnd: number;
  stopTimes: number[];
  actualStart: number;
  actualEnd: number;
  observedFrom: number;
  legs: Leg[];
  truth: TruthEvent[];
  lateral: Lateral | null;
  shortcut: Shortcut | null;
  spikes: Spike[];
  loss: { start: number; end: number } | null;
  outage: { start: number; end: number } | null;
  delivered: Obs[];
}

/** ТС с кругом вариантов маршрута, номером следующего варианта, курсором расписания и передачи точек. */
export interface WorldVehicle {
  id: string;
  driver: string;
  route: string;
  ring: NetPattern[];
  next: number;
  nextPlanned: number;
  available: number;
  emitAt: number;
  tripSeq: number;
  trips: WorldTrip[];
  rng: Rng;
}

/** Истинное состояние ТС: рейс-владелец точки, положение, скорость (км/ч), курс и пройденный путь по трассе рейса, м. */
interface VehicleState {
  trip: WorldTrip | null;
  pos: LatLon;
  speed: number;
  course: number;
  along: number;
}

/** Имена водителей (синтетические). */
const DRIVERS = ['И. Петров', 'С. Иванов', 'А. Смирнов', 'Р. Галиев', 'Д. Сафин', 'М. Зайцев', 'Н. Хабибуллин', 'О. Морозов', 'Т. Гарипов', 'В. Николаев', 'Э. Шарипов', 'П. Козлов'];

/**
 * Плановое время прохода остановок варианта p от отправления start: по
 * смещениям расписания заказчика, если они есть у всех остановок, иначе
 * при средней скорости speed м/с с учётом стоянок.
 */
function plannedStops(p: NetPattern, start: number, speed: number): number[] {
  const timed = p.stops.every((s) => s.offset !== null);
  return p.stops.map((s) => start + (timed ? (s.offset ?? 0) : Math.round(s.dist / speed)) * S);
}

/**
 * Делит count ТС между маршрутами пропорционально весам weights методом
 * наибольших остатков; каждому маршруту - не меньше одной ТС, пока ТС
 * хватает (иначе по одной на маршруты с наибольшим весом).
 */
export function apportion(count: number, weights: number[]): number[] {
  const out = weights.map(() => 0);
  const total = weights.reduce((s, w) => s + w, 0);
  if (count <= 0 || total <= 0) {
    return out;
  }
  if (count <= weights.length) {
    const order = weights.map((_, i) => i).sort((a, b) => (weights[b] ?? 0) - (weights[a] ?? 0) || a - b);
    for (const i of order.slice(0, count)) {
      out[i] = 1;
    }
    return out;
  }
  const quota = weights.map((w) => (count * w) / total);
  quota.forEach((q, i) => {
    out[i] = Math.max(1, Math.floor(q));
  });
  const pick = (better: (gap: number, best: number) => boolean, allowed: (i: number) => boolean): number => {
    let best = -1;
    out.forEach((n, i) => {
      const gap = (quota[i] ?? 0) - n;
      if (allowed(i) && (best < 0 || better(gap, (quota[best] ?? 0) - (out[best] ?? 0)))) {
        best = i;
      }
    });
    return best;
  };
  let sum = out.reduce((s, n) => s + n, 0);
  while (sum < count) {
    const i = pick((gap, best) => gap > best, () => true);
    out[i] = (out[i] ?? 0) + 1;
    sum += 1;
  }
  while (sum > count) {
    const i = pick((gap, best) => gap < best, (j) => (out[j] ?? 0) > 1);
    out[i] = (out[i] ?? 0) - 1;
    sum -= 1;
  }
  return out;
}

/**
 * Первые отправления n ТС маршрута, у которого рейс с отстоем по варианту
 * m круга занимает legs[m] секунд: номер первого варианта и сдвиг от
 * общего начала, с. ТС k стоит в цикле оборота на доле k/n: рейсы по
 * варианту m у неё отправляются в моменты (доля + начало варианта m в
 * круге) по модулю оборота, и первым берётся самый ранний из них. Поэтому
 * с самого начала по каждому варианту ТС отправляются через равный
 * интервал (оборот / n).
 */
export function launches(n: number, legs: number[]): { index: number; offsetS: number }[] {
  const cycle = legs.reduce((s, x) => s + x, 0);
  const starts = legs.map((_, m) => legs.slice(0, m).reduce((s, x) => s + x, 0));
  return Array.from({ length: n }, (_, k) => {
    const phase = (cycle * k) / n;
    let best = { index: 0, offsetS: cycle > 0 ? phase % cycle : 0 };
    starts.forEach((start, m) => {
      const t = cycle > 0 ? (phase + start) % cycle : 0;
      if (t < best.offsetS) {
        best = { index: m, offsetS: t };
      }
    });
    return best;
  });
}

/** Положение вдоль трассы в момент t по отрезкам legs. */
function alongAt(legs: Leg[], t: number): number {
  const first = legs[0];
  if (!first || t <= first.t0) {
    return first?.a0 ?? 0;
  }
  for (const l of legs) {
    if (t <= l.t1) {
      return l.t1 === l.t0 ? l.a1 : l.a0 + ((t - l.t0) / (l.t1 - l.t0)) * (l.a1 - l.a0);
    }
  }
  return legs.at(-1)?.a1 ?? 0;
}

/** Скорость истинного движения в момент t, м/с. */
function speedAt(legs: Leg[], t: number): number {
  for (const l of legs) {
    if (t >= l.t0 && t <= l.t1) {
      return l.t1 === l.t0 ? 0 : (l.a1 - l.a0) / ((l.t1 - l.t0) / S);
    }
  }
  return 0;
}

/** Момент, когда истинное движение доходит до положения along. */
function timeAtAlong(legs: Leg[], along: number): number {
  for (const l of legs) {
    if (along <= l.a1 && l.a1 > l.a0) {
      return l.t0 + ((Math.max(along, l.a0) - l.a0) / (l.a1 - l.a0)) * (l.t1 - l.t0);
    }
  }
  return legs.at(-1)?.t1 ?? 0;
}

/** Привязка точки p к трассе line вокруг пройденного пути along. */
function bind(line: Line, p: LatLon, along: number): { dist: number; along: number } {
  return line.projectWithin(p, along - PROGRESS_WINDOW_M, along + PROGRESS_WINDOW_M);
}

/** Участок трассы line от a0 до a1, смещённый на east и north метров, везде дальше порога эталонного схода от трассы с запасом 30 м. */
function clearOf(line: Line, a0: number, a1: number, east: number, north: number): boolean {
  const steps = Math.max(1, Math.ceil((a1 - a0) / 25));
  for (let k = 0; k <= steps; k += 1) {
    const along = a0 + ((a1 - a0) * k) / steps;
    if (bind(line, shift(line.pointAt(along), east, north), along).dist <= TRUTH_THRESHOLD_M + 30) {
      return false;
    }
  }
  return true;
}

/**
 * Сход в сторону для рейса с движением legs по трассе line: смещение
 * задаётся один раз в начале схода поперёк трассы (ТС уходит на соседнюю
 * улицу). Место выбирается так, чтобы смещённый путь всё время был дальше
 * порога от трассы, иначе это не сход; null, если за несколько попыток
 * такого места не нашлось.
 */
function placeLateral(line: Line, legs: Leg[], r: Rng): (Lateral & { dist: number; durS: number }) | null {
  for (let attempt = 0; attempt < 6; attempt += 1) {
    const start = Math.round(timeAtAlong(legs, line.length * uniform(r, 0.25, 0.7)));
    const durS = Math.round(uniform(r, 70, 150));
    const dist = Math.round(uniform(r, 150, 260));
    const a0 = alongAt(legs, start);
    const a1 = alongAt(legs, start + durS * S);
    const [dx, dy] = line.directionAt(a0);
    const first = r() < 0.5 ? -1 : 1;
    for (const side of [first, -first]) {
      const east = -dy * dist * side;
      const north = dx * dist * side;
      if (clearOf(line, a0, a1, east, north)) {
        return { start, end: start + durS * S, east, north, dist, durS };
      }
    }
  }
  return null;
}

/** Виды событий, которые каждый город получает за план хотя бы по разу. */
export const SCENARIO_KINDS: TruthKind[] = ['deviation', 'shortcut', 'spike', 'gps_loss', 'outage', 'delay', 'dwell'];

/**
 * Срезка для рейса с движением legs по трассе line: ТС проезжает участок
 * трассы длиной 700-3000 м по прямой между его концами. Берётся первый
 * участок, где прямая уходит от трассы дальше порога эталонного схода с
 * запасом 30 м; если трасса почти прямая и такого нет, - участок с самым
 * дальним уходом (тогда это срезка без схода). null - трасса короче 600 м.
 */
function placeShortcut(line: Line, legs: Leg[], r: Rng): { start: number; end: number; from: LatLon; to: LatLon; lengthM: number; offM: number } | null {
  let best: { a0: number; a1: number; offM: number } | null = null;
  for (let attempt = 0; attempt < 30; attempt += 1) {
    const a0 = line.length * uniform(r, 0.1, 0.7);
    const a1 = Math.min(line.length - 30, a0 + uniform(r, 700, 3000));
    if (a1 - a0 < 500) {
      continue;
    }
    const from = line.pointAt(a0);
    const to = line.pointAt(a1);
    let offM = 0;
    for (let k = 1; k < 20; k += 1) {
      const q = { lat: from.lat + (k / 20) * (to.lat - from.lat), lon: from.lon + (k / 20) * (to.lon - from.lon) };
      offM = Math.max(offM, line.projectWithin(q, a0 - PROGRESS_WINDOW_M, a1 + PROGRESS_WINDOW_M).dist);
    }
    if (!best || offM > best.offM) {
      best = { a0, a1, offM };
    }
    if (offM > TRUTH_THRESHOLD_M + 30) {
      break;
    }
  }
  if (!best) {
    return null;
  }
  const start = Math.round(timeAtAlong(legs, best.a0));
  const end = Math.round(timeAtAlong(legs, best.a1));
  return end > start ? { start, end, from: line.pointAt(best.a0), to: line.pointAt(best.a1), lengthM: Math.round(best.a1 - best.a0), offM: Math.round(best.offM) } : null;
}

/** Мир демо-режима: ТС, рейсы, очередь точек к доставке и эталон. */
export class World {
  readonly config: DemoConfig;
  readonly start: number;
  readonly vehicles: WorldVehicle[] = [];
  readonly trips = new Map<string, WorldTrip>();
  readonly pending: Obs[] = [];
  generated = 0;
  generatedUntil: number;
  private obsSeq = 0;
  private readonly cityKinds = new Map<string, Set<TruthKind>>();

  /**
   * Мир с параметрами config, история которого начинается за historyMin
   * минут до now. Первые отправления ТС маршрута распределены по одному
   * обороту, который начинается не позже чем за 20 мин до начала истории
   * и не позже чем за оборот до now, так что к моменту now на линии весь
   * выпуск. Маршруты, которых нет в сети, пропускаются; если не осталось
   * ни одного, берутся все маршруты сети.
   */
  constructor(config: DemoConfig, now: number) {
    this.config = config;
    this.start = now - config.historyMin * 60 * S;
    this.generatedUntil = this.start;
    const known = config.routes.filter((r) => routeRing(r).length > 0);
    const chosen = (known.length > 0 ? known : ROUTE_NUMBERS).flatMap((number) => {
      const ring = routeRing(number);
      return ring.length > 0 ? [{ number, ring }] : [];
    });
    const speed = config.planSpeedKmh / 3.6;
    const layover = config.layoverMin * 60;
    const turns = chosen.map(({ ring }) => ring.map((p) => (p.stops.at(-1)?.offset ?? p.line.length / speed) + (p.layover ?? layover)));
    const cycles = turns.map((legs) => legs.reduce((s, x) => s + x, 0));
    const own = cycles.reduce((s, x, j) => s + (chosen[j]?.ring[0]?.city === config.focus ? x : 0), 0);
    const rest = cycles.reduce((s, x) => s + x, 0) - own;
    const scale = own > 0 && rest > 0 ? rest / own : 1;
    const counts = apportion(
      config.vehicles,
      cycles.map((x, j) => (chosen[j]?.ring[0]?.city === config.focus ? x * scale : x)),
    );
    chosen.forEach(({ number, ring }, j) => {
      const legs = turns[j] ?? [];
      const base = Math.min(this.start - 20 * 60 * S, now - Math.ceil(legs.reduce((s, x) => s + x, 0) + 60) * S);
      const head = ring[0]?.id ?? number;
      const prefix = head.slice(0, Math.max(0, head.lastIndexOf('-'))) || head;
      launches(counts[j] ?? 0, legs).forEach(({ index, offsetS }, n) => {
        const i = this.vehicles.length;
        const first = Math.floor((base + offsetS * S) / (60 * S)) * 60 * S;
        this.vehicles.push({
          id: `${prefix}-${String(n + 1).padStart(2, '0')}`,
          driver: DRIVERS[i % DRIVERS.length] ?? 'Водитель',
          route: number,
          ring,
          next: index,
          nextPlanned: first,
          available: first,
          emitAt: first - 60 * S,
          tripSeq: 0,
          trips: [],
          rng: makeRng(derive(config.seed, i)),
        });
      });
    });
  }

  /** Достраивает расписание и точки до момента until. */
  extendUntil(until: number): void {
    if (until <= this.generatedUntil) {
      return;
    }
    const fresh: Obs[] = [];
    for (const v of this.vehicles) {
      while (v.nextPlanned < until + 90 * 60 * S) {
        this.planTrip(v);
      }
      this.emit(v, until, fresh);
    }
    this.generatedUntil = until;
    this.generated += fresh.length;
    this.pending.push(...fresh);
    this.pending.sort((a, b) => a.rx - b.rx || a.t - b.t);
  }

  /**
   * Виды событий, которые следующий рейс города city получает обязательно:
   * до двух видов SCENARIO_KINDS, которых в городе ещё не было, чтобы
   * каждый город за план получил все виды; сход и срезка в один рейс не
   * ставятся. Задано пользователем со всеми долями 0 - ничего.
   */
  private forcedKinds(city: string): Set<TruthKind> {
    const sc = this.config.scenario;
    if (Object.values(sc).every((v) => v === 0)) {
      return new Set();
    }
    const seen = this.cityKinds.get(city) ?? new Set<TruthKind>();
    const out = new Set<TruthKind>();
    for (const k of SCENARIO_KINDS) {
      if (out.size >= 2) {
        break;
      }
      if (!seen.has(k) && !(k === 'deviation' && out.has('shortcut')) && !(k === 'shortcut' && out.has('deviation'))) {
        out.add(k);
      }
    }
    return out;
  }

  /** Планирует следующий рейс ТС v с истинным движением и событиями сценария. */
  private planTrip(v: WorldVehicle): void {
    const c = this.config;
    const r = v.rng;
    const pattern = v.ring[v.next] ?? v.ring[0];
    if (!pattern) {
      v.nextPlanned = Infinity;
      return;
    }
    const stops = pattern.stops;
    const plannedStart = v.nextPlanned;
    const stopTimes = plannedStops(pattern, plannedStart, c.planSpeedKmh / 3.6);
    const plannedEnd = stopTimes.at(-1) ?? plannedStart;
    const forced = this.forcedKinds(pattern.city);
    const late = forced.has('delay') || chance(r, c.scenario.delayPct);
    const delayS = late ? uniform(r, 16, 22) * 60 : uniform(r, -20, 90);
    const actualStart = Math.max(plannedStart + Math.round(delayS) * S, v.available);
    const pace = uniform(r, 0.97, 1.04);
    const cruise = uniform(r, CRUISE_KMH[0], CRUISE_KMH[1]) / 3.6;
    const dwellCandidates = stops.flatMap((s, i) => (i > 0 && i < stops.length - 1 && s.dist >= DWELL_EDGE_M && s.dist <= pattern.line.length - DWELL_EDGE_M ? [i] : []));
    const wantDwell = forced.has('dwell') || chance(r, c.scenario.dwellPct);
    const dwellStop = wantDwell && dwellCandidates.length > 0 ? (dwellCandidates[int(r, 0, dwellCandidates.length - 1)] ?? -1) : -1;
    const dwellMid = wantDwell && dwellCandidates.length === 0 && pattern.line.length >= 2 * DWELL_EDGE_M;
    const legs: Leg[] = [];
    const reached = [actualStart];
    let t = actualStart;
    let dwellTruth: TruthEvent | null = null;
    for (let i = 1; i < stops.length; i += 1) {
      const a0 = stops[i - 1]?.dist ?? 0;
      const a1 = stops[i]?.dist ?? a0;
      const target = actualStart + ((stopTimes[i] ?? plannedEnd) - plannedStart) * pace;
      const natural = t + ((a1 - a0) / cruise) * S;
      const t1 = Math.round(natural > target ? Math.max(t + ((a1 - a0) / CATCH_UP_MPS) * S, target) : Math.max(natural, target - AHEAD_S * S));
      if (dwellMid && i === stops.length - 1) {
        const am = (a0 + a1) / 2;
        const tm = Math.round(t + (t1 - t) / 2);
        const pauseMs = Math.round(uniform(r, 380, 520) * S);
        legs.push({ t0: t, t1: tm, a0, a1: am }, { t0: tm, t1: tm + pauseMs, a0: am, a1: am }, { t0: tm + pauseMs, t1: t1 + pauseMs, a0: am, a1 });
        dwellTruth = { kind: 'dwell', start: tm, end: tm + pauseMs, distanceM: 0, label: `Стоянка ${String(Math.round(pauseMs / 60_000))} мин между остановками` };
        reached.push(t1 + pauseMs);
        t = t1 + pauseMs;
        continue;
      }
      legs.push({ t0: t, t1, a0, a1 });
      reached.push(t1);
      t = t1;
      if (i < stops.length - 1) {
        const dwell = i === dwellStop ? uniform(r, 380, 520) : uniform(r, 12, 40);
        const end = t + Math.round(dwell * S);
        legs.push({ t0: t, t1: end, a0: a1, a1 });
        if (i === dwellStop) {
          dwellTruth = { kind: 'dwell', start: t, end, distanceM: 0, label: `Стоянка ${String(Math.round(dwell / 60))} мин на ост. ${stops[i]?.name ?? ''}` };
        }
        t = end;
      }
    }
    const actualEnd = t;
    const truth: TruthEvent[] = [];
    const worstLateS = Math.max(0, ...stopTimes.map((p, i) => ((reached[i] ?? p) - p) / S));
    if (worstLateS > TRUTH_LATE_S) {
      const label = late ? `Опоздание ${String(Math.round(delayS / 60))} мин` : `Опоздание ${String(Math.round(worstLateS / 60))} мин после предыдущего рейса`;
      truth.push({ kind: 'delay', start: plannedStart, end: Math.max(plannedStart, actualStart), distanceM: 0, label });
    }
    if (dwellTruth) {
      truth.push(dwellTruth);
    }
    const span = actualEnd - actualStart;
    const at = (lo: number, hi: number) => actualStart + Math.round(span * uniform(r, lo, hi));
    let lateral: Lateral | null = null;
    let shortcut: Shortcut | null = null;
    if (forced.has('shortcut') || (!forced.has('deviation') && chance(r, c.scenario.shortcutPct))) {
      const placed = placeShortcut(pattern.line, legs, r);
      if (placed) {
        shortcut = { start: placed.start, end: placed.end, from: placed.from, to: placed.to };
        truth.push({ kind: 'shortcut', start: placed.start, end: placed.end, distanceM: placed.offM, label: `Срезка ${String(placed.lengthM)} м, удаление до ${String(placed.offM)} м` });
      }
    }
    if (!shortcut && (forced.has('deviation') || chance(r, c.scenario.deviationPct))) {
      const placed = placeLateral(pattern.line, legs, r);
      if (placed) {
        lateral = { start: placed.start, end: placed.end, east: placed.east, north: placed.north };
        const ramp = (RAMP_S * TRUTH_THRESHOLD_M) / placed.dist;
        truth.push({ kind: 'deviation', start: placed.start + Math.round(ramp * S), end: placed.end - Math.round(ramp * S), distanceM: placed.dist, label: `Сход ${String(placed.dist)} м, ${String(placed.durS)} с` });
      }
    }
    const spikes: Spike[] = [];
    if (forced.has('spike') || chance(r, c.scenario.spikePct)) {
      const ts = at(0.15, 0.85);
      const angle = uniform(r, 0, 2 * Math.PI);
      const jump = uniform(r, 400, 900);
      const points = r() < 0.7 ? 1 : 2;
      spikes.push({ t: ts, east: Math.cos(angle) * jump, north: Math.sin(angle) * jump, left: points });
      truth.push({ kind: 'spike', start: ts, end: ts + 40 * S, distanceM: Math.round(jump), label: `Выброс ${String(Math.round(jump))} м, точек: ${String(points)}` });
    }
    let loss: WorldTrip['loss'] = null;
    if (forced.has('gps_loss') || chance(r, c.scenario.gpsLossPct)) {
      let start = at(0.2, 0.7);
      const dur = Math.round(uniform(r, 200, 420));
      const hides = lateral !== null && start < lateral.end + 60 * S && start + dur * S > lateral.start - 60 * S;
      if (lateral && hides) {
        start = lateral.end + 60 * S;
      }
      if (!hides || start + dur * S <= actualEnd) {
        loss = { start, end: start + dur * S };
        truth.push({ kind: 'gps_loss', start, end: loss.end, distanceM: 0, label: `Нет ГЛОНАСС/GPS ${String(dur)} с` });
      }
    }
    let outage: WorldTrip['outage'] = null;
    if (forced.has('outage') || chance(r, c.scenario.outagePct)) {
      const start = at(0.15, 0.75);
      const dur = Math.round(uniform(r, 150, 420));
      outage = { start, end: start + dur * S };
      truth.push({ kind: 'outage', start, end: outage.end, distanceM: 0, label: `Нет связи ${String(dur)} с, затем досылка` });
    }
    v.tripSeq += 1;
    const id = `${v.id}-${String(v.tripSeq).padStart(2, '0')}${pattern.id.slice(pattern.id.lastIndexOf('-') + 1)}`;
    const prevEnd = v.trips.at(-1)?.actualEnd ?? -Infinity;
    const observedFrom = Math.max(prevEnd + LINGER_S * S, Math.min(plannedStart, actualStart) - LINGER_S * S);
    const trip: WorldTrip = { id, vehicle: v.id, pattern, plannedStart, plannedEnd, stopTimes, actualStart, actualEnd, observedFrom, legs, truth, lateral, shortcut, spikes, loss, outage, delivered: [] };
    const seen = this.cityKinds.get(pattern.city) ?? new Set<TruthKind>();
    truth.forEach((e) => seen.add(e.kind));
    this.cityKinds.set(pattern.city, seen);
    v.trips.push(trip);
    this.trips.set(id, trip);
    v.available = actualEnd + 2 * 60 * S;
    v.nextPlanned = plannedEnd + (pattern.layover ?? c.layoverMin * 60) * S;
    v.next = (v.next + 1) % v.ring.length;
  }

  /**
   * Истинное состояние ТС v в момент t; null до первого рейса. Между
   * рейсами ТС стоит на конечной прибытия, пока точки относятся к
   * прошедшему рейсу, затем - на начальной остановке следующего; точки
   * относятся к следующему рейсу с его момента observedFrom.
   */
  private stateAt(v: WorldVehicle, t: number): VehicleState | null {
    let prev: WorldTrip | null = null;
    for (const trip of v.trips) {
      if (t < trip.actualStart) {
        if (prev && t <= prev.actualEnd + LINGER_S * S) {
          return { trip: prev, pos: prev.pattern.line.pointAt(prev.pattern.line.length), speed: 0, course: 0, along: prev.pattern.line.length };
        }
        return { trip: t >= trip.observedFrom ? trip : null, pos: trip.pattern.line.pointAt(0), speed: 0, course: 0, along: 0 };
      }
      if (t <= trip.actualEnd) {
        const along = alongAt(trip.legs, t);
        let pos = trip.pattern.line.pointAt(along);
        const [dx, dy] = trip.pattern.line.directionAt(along);
        const cut = trip.shortcut;
        if (cut && t > cut.start && t < cut.end) {
          const k = (t - cut.start) / (cut.end - cut.start);
          pos = { lat: cut.from.lat + k * (cut.to.lat - cut.from.lat), lon: cut.from.lon + k * (cut.to.lon - cut.from.lon) };
        }
        const lat = trip.lateral;
        if (lat && t > lat.start && t < lat.end) {
          const ramp = Math.min(1, (t - lat.start) / (RAMP_S * S), (lat.end - t) / (RAMP_S * S));
          pos = shift(pos, lat.east * ramp, lat.north * ramp);
        }
        const course = (Math.atan2(dx, dy) * 180) / Math.PI;
        return { trip, pos, speed: speedAt(trip.legs, t) * 3.6, course: (course + 360) % 360, along };
      }
      prev = trip;
    }
    return prev ? { trip: t <= prev.actualEnd + LINGER_S * S ? prev : null, pos: prev.pattern.line.pointAt(prev.pattern.line.length), speed: 0, course: 0, along: prev.pattern.line.length } : null;
  }

  /** Передаёт точки ТС v с её курсора до момента until в список out. */
  private emit(v: WorldVehicle, until: number, out: Obs[]): void {
    const c = this.config;
    const r = v.rng;
    while (v.emitAt < until) {
      const t = v.emitAt;
      v.emitAt = t + int(r, c.emissionMinS, c.emissionMaxS) * S;
      const st = this.stateAt(v, t);
      if (!st) {
        continue;
      }
      const trip = st.trip;
      if (trip?.loss && t >= trip.loss.start && t <= trip.loss.end) {
        continue;
      }
      let pos = shift(st.pos, gauss(r) * c.noiseM, gauss(r) * c.noiseM);
      const spike = trip?.spikes.find((sp) => t >= sp.t && sp.left > 0);
      if (spike) {
        pos = shift(pos, spike.east * uniform(r, 0.9, 1.1), spike.north * uniform(r, 0.9, 1.1));
        spike.left -= 1;
      }
      const rx = trip?.outage && t >= trip.outage.start && t <= trip.outage.end ? trip.outage.end + int(r, 2, 15) * S : t + int(r, 1, 4) * S;
      const proj = trip ? bind(trip.pattern.line, pos, st.along) : { dist: Infinity, along: 0 };
      this.obsSeq += 1;
      out.push({
        id: `demo:${v.id}:${String(this.obsSeq)}`,
        device: v.id,
        trip: trip?.id ?? null,
        t,
        rx,
        pos,
        speed: Math.max(0, st.speed + gauss(r) * 1.5),
        course: Math.round(st.course),
        dist: proj.dist,
        along: proj.along,
      });
    }
  }
}
