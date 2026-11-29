/**
 * Типы API Transit Lab. Основа - схема, сгенерированная openapi-typescript
 * из product/api/openapi.yaml (src/api/schema.d.ts, команда npm run gen:api).
 * Здесь заданы короткие имена, а также поля и маршруты общего контракта
 * волны 4 (ручное решение, пересчёт, сводка, зоны помех, журнал действий,
 * альтернативная навигация), которые OpenAPI ещё не описывает: они
 * записаны вручную по контракту и необязательны, чтобы клиент работал и
 * с сервером без них.
 */
import type { components } from './schema';

type Schemas = components['schemas'];

/** Трёхзначная оценка критерия или итога: PASS, FAIL, UNKNOWN. */
export type Tri = Schemas['Tri'];
/** Состояние выполнения рейса: SCHEDULED, IN_PROGRESS, FINISHED. */
export type Lifecycle = Schemas['Lifecycle'];
/** Статус решения: PROVISIONAL во время движения, FINAL после завершения. */
export type VerdictStatus = Schemas['VerdictStatus'];
/**
 * Сводка рейса в списках и в потоке изменений. Поле tenant_id ядро
 * передаёт, но клиент его не требует: сводка, впервые пришедшая дельтой
 * trip.revised, не содержит арендатора.
 */
export type TripSummary = Omit<Schemas['TripSummary'], 'tenant_id'> & { tenant_id?: string };
/** Страница списка рейсов с курсором следующей страницы. */
export type TripPage = Schemas['TripPage'];
/** Live-положение ТС. */
export type LivePosition = Schemas['LivePosition'];
/** Список live-положений и время сервера. */
export type VehicleList = Schemas['VehicleList'];
/** Событие контроля с интервалами неопределённости начала и конца. */
export type ControlEvent = Schemas['Event'];
/** Тип события контроля. */
export type EventType = ControlEvent['type'];
/** Статус вхождения остановки. */
export type StopStatus = Schemas['StopVisit']['status'];
/** Состояние одного критерия зачёта. */
export type Criterion = Schemas['Criterion'];
/** Полнота наблюдений рейса. */
export type Coverage = Schemas['Coverage'];
/** Счётчики критерия B. */
export type StopCounts = Schemas['StopCounts'];
/** Тело ответа об ошибке. */
export type ApiErrorBody = Schemas['Error'];
/** Изменяемые поля рейса в сообщении trip.revised. */
export type TripDelta = Schemas['TripDelta'];
/** Сообщение потока WebSocket. */
export type StreamMessage = Schemas['StreamMessage'];
/** Снимок состояния в потоке WebSocket. */
export type StreamSnapshot = Schemas['StreamSnapshot'];

/** Итог ручного решения диспетчера: только зачёт или незачёт. */
export type ManualResult = Schemas['ManualDecision']['result'];

/**
 * Ручное решение диспетчера по рейсу (domain.ManualDecision): итог,
 * обязательная причина, кто (имя ключа) и когда решил. Решение - новая
 * ревизия; оно сохраняется при автоматических пересчётах, пока его не
 * отменят.
 */
export type ManualDecision = Schemas['ManualDecision'];

/**
 * Вхождение остановки. method = "beacon" - посещение доказано
 * Bluetooth-маяком остановки (время посещения - время связи с маяком).
 * Предлагаемые поля: beacon_id и beacon_time - маяк и момент связи;
 * leg_odometer_m - пробег по одометру от предыдущей остановки, leg_route_m
 * - длина трассы между ними по плану.
 */
export type StopVisit = Schemas['StopVisit'] & {
  beacon_id?: string | null;
  beacon_time?: string | null;
  leg_odometer_m?: number | null;
  leg_route_m?: number | null;
};

/**
 * Ревизия вердикта: поля контракта OpenAPI, в том числе арендатор, ТС,
 * доказательная часть карточки (разрывы наблюдений, длительные стоянки,
 * события качества ГЛОНАСС/GPS), ручное решение manual и автоматический
 * итог auto_result рядом с ним. Необязательные поля в ответе могут
 * отсутствовать или быть null.
 */
export type Verdict = Omit<Schemas['Verdict'], 'tenant_id' | 'vehicle_id' | 'gaps' | 'dwells' | 'quality_events' | 'stops' | 'manual' | 'auto_result'> & {
  tenant_id?: string;
  vehicle_id?: string;
  stops?: StopVisit[] | null;
  gaps?: ControlEvent[] | null;
  dwells?: ControlEvent[] | null;
  quality_events?: ControlEvent[] | null;
  manual?: ManualDecision | null;
  auto_result?: Tri | null;
};

/** Контакт водителя рейса из плана (предлагаемое поле карточки driver). */
export interface DriverContact {
  name?: string | null;
  phone?: string | null;
}

/** Карточка рейса по последней ревизии с расширенным вердиктом и контактом водителя. */
export type TripCard = Omit<Schemas['TripView'], 'verdict'> & { verdict: Verdict; driver?: DriverContact | null };

/** Все ревизии вердикта рейса по возрастанию номера. */
export type RevisionList = { trip_id: string; items: Verdict[] };

/** Координата WGS84. */
export type LatLon = Schemas['LatLon'];

/**
 * Остановка варианта маршрута (domain.StopOccurrence). Предлагаемое
 * расширение контракта: GET /api/v1/patterns/{patternId}.
 */
export interface PatternStop {
  seq: number;
  stop_id: string;
  name: string;
  pos: LatLon;
  is_checkpoint: boolean;
  dist_along_m?: number;
}

/**
 * Вариант маршрута с геометрией трассы (domain.RoutePattern). Предлагаемое
 * расширение контракта: GET /api/v1/patterns/{patternId}.
 */
export interface RoutePattern {
  pattern_id: string;
  route_number?: string;
  direction?: string;
  shape: LatLon[];
  stops: PatternStop[];
}

/** Источник координаты: спутники, счисление пути по колёсам и гироскопу или Wi-Fi. */
export type SourceKind = 'gnss' | 'dead_reckoning' | 'wifi';

/**
 * Точка трека рейса. Предлагаемое расширение контракта:
 * GET /api/v1/trips/{tripId}/track. usable - точка использована как
 * доказательство положения; flags - признаки качества (в том числе помехи
 * и подмена ГЛОНАСС/GPS); source_kind, accuracy_m и odometer_m - поля
 * наблюдения из контракта волны 4 (пустой source_kind - спутники).
 */
export interface TrackPoint {
  event_id: string;
  event_time: string;
  received_at?: string | null;
  pos: LatLon | null;
  usable: boolean;
  flags?: string[];
  source_kind?: SourceKind | '' | null;
  accuracy_m?: number | null;
  odometer_m?: number | null;
}

/** Трек рейса (предлагаемое расширение контракта). */
export interface Track {
  trip_id: string;
  items: TrackPoint[];
}

/** Роль ключа доступа; viewer - прежнее имя роли руководителя. */
export type Role = 'dispatcher' | 'manager' | 'engineer' | 'viewer' | 'ingest';

/** Ответ GET /api/v1/me: роль, арендатор, имя ключа и его права. */
export type WhoAmI = Schemas['KeyInfo'];

/**
 * Зона помех ГЛОНАСС/GPS (domain.InterferenceZone): круг center/radius_m,
 * действующий с from по to, с причиной и автором ("auto" - предложение
 * системы).
 */
export type InterferenceZone = Schemas['InterferenceZone'];

/** Тело POST /api/v1/zones. */
export type ZoneInput = Schemas['ZoneRequest'];

/** Предложенная системой зона групповой подмены: ТС, число точек и пояснение. */
export type ZoneSuggestion = Schemas['ZoneSuggestion'];

/** Зоны арендатора и предложения системы. */
export type ZoneList = Schemas['ZoneList'];

/** Ответ на создание или удаление зоны: зона и пересчитанные рейсы. */
export type ZoneChange = Schemas['ZoneChange'];

/** Ответ пересчёта рейса: создана ли новая ревизия и карточка рейса. */
export type TripRecomputeResult = Schemas['TripRecomputeResult'];

/** Ответ пересчёта за период: рейсы, чьи окна пересекают период, и рейсы с новой ревизией. */
export type RangeRecomputeResult = Schemas['RangeRecomputeResult'];

/** Ответ GET /api/v1/summary: счётчики за дату и по маршрутам. */
export type ServerDaySummary = Schemas['DaySummary'];

/** Запись журнала аудита сервера. */
export type AuditRecord = Schemas['AuditRecord'];

/** Страница журнала аудита сервера. */
export type AuditPage = Schemas['AuditPage'];

/**
 * Строка сводки по маршруту. Как в контракте, unknown включает рейсы без
 * ревизии, а scheduled - это рейсы без ревизии (ещё не начались); passed и
 * failed - последние решения, в том числе предварительные.
 */
export interface RouteSummary {
  route: string;
  trips_total: number;
  passed: number;
  failed: number;
  unknown: number;
  scheduled: number;
  provisional: number;
  final: number;
  deviations: number;
  manual_decisions: number;
  /** «Незачёт», доказанный наблюдениями (корзина failed_proven). */
  failed_proven: number;
  /** «Незачёт: недостаточно данных» (корзина failed_data). */
  failed_data: number;
  /** «Незачёт» из-за ошибки плана или настройки (корзина failed_config). */
  failed_config: number;
  /** «Незачёт» ручным решением диспетчера (корзина failed_manual). */
  failed_manual: number;
}

/**
 * Сводка за дату для руководителя: рейсы, зачтено, не зачтено, итог
 * UNKNOWN (вместе с не начавшимися), не начались, предварительные и
 * окончательные, сходы (OFF_ROUTE и ODOMETER_DETOUR), ручные решения и
 * разбивка по маршрутам.
 */
export interface DaySummary {
  date: string;
  trips_total: number;
  passed: number;
  failed: number;
  unknown: number;
  scheduled: number;
  provisional: number;
  final: number;
  deviations: number;
  manual_decisions: number;
  failed_proven: number;
  failed_data: number;
  failed_config: number;
  failed_manual: number;
  routes: RouteSummary[];
}

/** Запись журнала действий: кто, что и когда сделал с решением, зоной или пересчётом. */
export interface AuditEntry {
  id: string;
  seq: number;
  at: string;
  actor: string;
  role: string;
  action: string;
  trip_id: string;
  zone_id: string;
  result: string;
  reason: string;
}

/** Состояние версии правил зачёта: действует, черновик, на согласовании, в архиве. */
export type PolicyState = 'active' | 'draft' | 'review' | 'archived';

/**
 * Версия правил зачёта (domain.Policy) с автором и согласованием.
 * Предлагаемое расширение контракта: GET /api/v1/policy. Интервалы в
 * секундах, расстояния в метрах, доли в процентах.
 */
export interface PolicyVersion {
  policy_id: string;
  version: number;
  state: PolicyState;
  author: string;
  created_at: string;
  approved_by?: string | null;
  approved_at?: string | null;
  effective_from?: string | null;
  combine: 'OR' | 'AND';
  checkpoint_enabled: boolean;
  stop_enabled: boolean;
  early_tolerance_s: number;
  late_tolerance_s: number;
  stop_min_pct: number;
  stop_radius_m: number;
  trace_threshold_m: number;
  trace_hold_s: number;
  trace_min_points: number;
  observation_gap_s: number;
  profile: string;
}

/** Правила зачёта арендатора: действующая версия, черновик и история версий. */
export interface PolicyBook {
  active: PolicyVersion;
  draft: PolicyVersion | null;
  versions: PolicyVersion[];
}

/** Изменяемые поля черновика правил. */
export type PolicyDraftInput = Pick<
  PolicyVersion,
  'combine' | 'checkpoint_enabled' | 'stop_enabled' | 'early_tolerance_s' | 'late_tolerance_s' | 'stop_min_pct' | 'stop_radius_m' | 'trace_threshold_m' | 'trace_hold_s' | 'trace_min_points' | 'profile'
>;

/** Решение рейса, которое изменится по черновику правил. */
export interface PolicyChange {
  trip_id: string;
  vehicle_id: string;
  pattern_id: string;
  before: Tri;
  after: Tri;
  reason: string;
}

/** Предпросмотр черновика на завершённых рейсах даты date. */
export interface PolicyPreview {
  date: string;
  total: number;
  changed: PolicyChange[];
}

/** Состояние обработки события диспетчером: новое, в работе, закрыто. */
export type EventState = 'new' | 'in_progress' | 'closed';

/**
 * Событие очереди диспетчера с состоянием обработки. Предлагаемое
 * расширение контракта: GET /api/v1/events. Обработка не меняет трек и
 * автоматическое решение рейса.
 */
export interface QueueEvent {
  id: string;
  trip_id: string;
  vehicle_id: string;
  pattern_id: string;
  event: ControlEvent;
  state: EventState;
  assignee?: string | null;
  note?: string | null;
  updated_at: string;
}

/** Очередь событий и число событий по состояниям. */
export interface EventQueue {
  items: QueueEvent[];
  counts: Record<EventState, number>;
}
