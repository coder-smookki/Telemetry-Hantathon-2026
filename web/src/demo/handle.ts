/**
 * Управление генератором демо-данных из интерфейса: параметры генерации
 * (число ТС, маршруты действующей сети, расписание, интервалы передачи,
 * шум и сценарии событий), перезапуск, счётчики и сверка обнаруженных
 * событий и решений с эталонной разметкой генератора. Эталон доступен
 * только в демо-режиме и никогда не участвует в решении по рейсу.
 */
import type { Tri } from '../api/types';
import { DEFAULT_CITY, ROUTE_NUMBERS } from './network';

/** Доли рейсов со сценариями событий, проценты. */
export interface DemoScenario {
  delayPct: number;
  gpsLossPct: number;
  outagePct: number;
  spikePct: number;
  deviationPct: number;
  shortcutPct: number;
  dwellPct: number;
}

/**
 * Параметры моделирования движения ТС по маршрутной сети: число ТС,
 * номера маршрутов, отстой на конечной, средняя плановая скорость с
 * учётом стоянок, интервал передачи точек, шум, длина истории, зерно и
 * сценарии событий.
 */
export interface DemoConfig {
  vehicles: number;
  routes: string[];
  layoverMin: number;
  planSpeedKmh: number;
  emissionMinS: number;
  emissionMaxS: number;
  noiseM: number;
  historyMin: number;
  seed: number;
  focus: string;
  scenario: DemoScenario;
}

/** Счётчики генератора. */
export interface DemoStats {
  startedAt: number;
  now: number;
  vehicles: number;
  routes: number;
  trips: number;
  scheduled: number;
  inProgress: number;
  finished: number;
  pointsGenerated: number;
  pointsDelivered: number;
  revisions: number;
}

/** Вид события эталонной разметки. */
export type TruthKind = 'deviation' | 'shortcut' | 'delay' | 'gps_loss' | 'outage' | 'spike' | 'dwell';

/** Событие, заложенное генератором в рейс: вид, интервал (мс эпохи) и параметры. */
export interface TruthEvent {
  kind: TruthKind;
  start: number;
  end: number;
  distanceM: number;
  label: string;
}

/** Эталон рейса: заложенные события, ожидаемый итог и найденное модулем контроля. */
export interface TruthTrip {
  tripId: string;
  events: TruthEvent[];
  expected: Tri;
  actual: Tri | null;
  detected: { kind: TruthKind; label: string; matched: boolean }[];
}

/** Строка сверки по виду события. */
export interface QaRow {
  kind: TruthKind;
  label: string;
  injected: number;
  detected: number;
  matched: number;
  missed: number;
  extra: number;
}

/** Расхождение итога рейса с эталоном. */
export interface QaMismatch {
  tripId: string;
  vehicleId: string;
  expected: Tri;
  actual: Tri;
}

/** Сверка обнаруженных событий и решений с эталоном по завершённым рейсам. */
export interface QaReport {
  trips: number;
  rows: QaRow[];
  verdictAgree: number;
  verdictTotal: number;
  expected: Record<Tri, number>;
  mismatches: QaMismatch[];
}

/** Управление генератором демо-данных. */
export interface DemoHandle {
  config(): DemoConfig;
  routes(): string[];
  cities(): { code: string; name: string; routes: string[] }[];
  restart(config: DemoConfig): void;
  stats(): DemoStats;
  qa(): QaReport;
  truth(tripId: string): TruthTrip | null;
}

/**
 * Параметры генерации по умолчанию: 150 ТС на всех маршрутах сети,
 * половина из них - в городе focus (по умолчанию Сургут), средняя плановая
 * скорость 20 км/ч с учётом стоянок, отстой 6 мин, передача раз в 5-30 с.
 */
export const DEFAULT_CONFIG: DemoConfig = {
  vehicles: 150,
  routes: [...ROUTE_NUMBERS],
  layoverMin: 6,
  planSpeedKmh: 20,
  emissionMinS: 5,
  emissionMaxS: 30,
  noiseM: 6,
  historyMin: 150,
  seed: 20261128,
  focus: DEFAULT_CITY,
  scenario: { delayPct: 3, gpsLossPct: 4, outagePct: 5, spikePct: 8, deviationPct: 6, shortcutPct: 3, dwellPct: 3 },
};
