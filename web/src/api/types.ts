/**
 * Типы API Transit Lab. Основа - схема, сгенерированная openapi-typescript
 * из product/api/openapi.yaml (src/api/schema.d.ts, команда npm run gen:api).
 * Здесь заданы короткие имена и поля, которые ядро уже отдаёт, но контракт
 * OpenAPI ещё не описывает.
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
/** Результат проверки вхождения остановки или КП. */
export type StopVisit = Schemas['StopVisit'];
/** Статус вхождения остановки. */
export type StopStatus = StopVisit['status'];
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

/**
 * Ревизия вердикта. Кроме полей контракта OpenAPI ядро передаёт арендатора,
 * ТС и доказательную часть карточки (разрывы наблюдений, длительные
 * стоянки, события качества GPS); пока ядро их не заполняет, поля
 * отсутствуют или равны null.
 */
export type Verdict = Omit<Schemas['Verdict'], 'tenant_id' | 'vehicle_id' | 'gaps' | 'dwells' | 'quality_events'> & {
  tenant_id?: string;
  vehicle_id?: string;
  gaps?: ControlEvent[] | null;
  dwells?: ControlEvent[] | null;
  quality_events?: ControlEvent[] | null;
};

/** Карточка рейса по последней ревизии с расширенным вердиктом. */
export type TripCard = Omit<Schemas['TripView'], 'verdict'> & { verdict: Verdict };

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

/**
 * Точка трека рейса. Предлагаемое расширение контракта:
 * GET /api/v1/trips/{tripId}/track. usable - точка использована как
 * доказательство положения; flags - признаки качества.
 */
export interface TrackPoint {
  event_id: string;
  event_time: string;
  pos: LatLon | null;
  usable: boolean;
  flags?: string[];
}

/** Трек рейса (предлагаемое расширение контракта). */
export interface Track {
  trip_id: string;
  items: TrackPoint[];
}
