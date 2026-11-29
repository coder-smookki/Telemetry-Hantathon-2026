/**
 * Маршруты приложения в hash-части адреса: "#/" (обзор), "#/trips?..."
 * (рейсы с фильтрами), "#/trips/<id>" и вкладки рейса "/stops", "/events",
 * "/replay?t=...", ручное решение "/decision", доказательства схода "#/trips/<id>/deviations/<event>",
 * "#/vehicles/<id>" (разрыв наблюдений ТС), "#/events?..." (очередь событий с фильтрами и страницей), "#/policies" (правила зачёта),
 * "#/park" (работа парка), "#/reports" (отчёты), "#/notifications", "#/profile", "#/settings?section=..." (настройки устройства),
 * "#/more" (раздел «Ещё» на телефоне), "#/zones", "#/summary?period=...&from=...&to=..."
 * (сводка за период; прежний адрес "#/summary?date=..." - сводка за этот день), "#/audit", "#/board" (обзор во весь
 * экран) и "#/demo" (генератор демо-данных). Период рейсов и сводки
 * хранится в адресе, поэтому переживает перезагрузку страницы.
 * Hash-маршрутизация работает на статическом хостинге и в service worker
 * без правил перезаписи на сервере.
 */
import type { PeriodQuery } from '../domain/period';

/** Фильтр списка рейсов из адреса: период, остальные фильтры, страница и её размер. */
export interface TripsQuery extends PeriodQuery {
  tab: string;
  route: string;
  result: string;
  reason: string;
  q: string;
  page: string;
  size: string;
}

/** Фильтр очереди событий из адреса: вкладка, фильтры, выбранное событие, страница, её размер и свёртка повторов (group=all - без свёртки). */
export interface EventsQuery {
  state: string;
  type: string;
  route: string;
  sort: string;
  id: string;
  page: string;
  size: string;
  group: string;
}

/** Вкладка карточки рейса. */
export type TripView = 'overview' | 'stops' | 'events' | 'replay' | 'decision' | 'eta';

/** Раздел экрана настроек, к которому ведёт ссылка. */
export type SettingsSection = 'appearance' | 'notifications' | 'map' | 'board' | 'data' | 'about';

/** Разделы экрана настроек. */
export const SETTINGS_SECTIONS: readonly SettingsSection[] = ['appearance', 'notifications', 'map', 'board', 'data', 'about'];

/** Маршрут приложения. */
export type Route =
  | { name: 'overview' }
  | { name: 'trips'; query: TripsQuery }
  | { name: 'trip'; tripId: string; view: TripView; at: string }
  | { name: 'evidence'; tripId: string; eventId: string }
  | { name: 'vehicle'; deviceId: string }
  | { name: 'events'; query: EventsQuery }
  | { name: 'policies' }
  | { name: 'park' }
  | { name: 'notifications' }
  | { name: 'profile' }
  | { name: 'settings'; section: SettingsSection | '' }
  | { name: 'more' }
  | { name: 'reports' }
  | { name: 'zones' }
  | { name: 'summary'; query: PeriodQuery }
  | { name: 'audit' }
  | { name: 'help' }
  | { name: 'board' }
  | { name: 'demo' }
  | { name: 'not-found'; path: string };

/** Пустой фильтр списка рейсов. */
export const emptyTripsQuery: TripsQuery = { tab: '', period: '', from: '', to: '', route: '', result: '', reason: '', q: '', page: '', size: '' };

/** Пустой фильтр очереди событий. */
export const emptyEventsQuery: EventsQuery = { state: '', type: '', route: '', sort: '', id: '', page: '', size: '', group: '' };

/** Ключи фильтра списка рейсов в адресе. */
const TRIPS_KEYS = ['tab', 'period', 'from', 'to', 'route', 'result', 'reason', 'q', 'page', 'size'] as const;

/** Ключи периода в адресе. */
const PERIOD_KEYS = ['period', 'from', 'to'] as const;

/** Формат дня в адресе. */
const DAY_RE = /^\d{4}-\d{2}-\d{2}$/;

/** Ключи фильтра очереди событий в адресе. */
const EVENTS_KEYS = ['state', 'type', 'route', 'sort', 'id', 'page', 'size', 'group'] as const;

/** Вкладки рейса по сегменту адреса. */
const TRIP_VIEWS: Record<string, TripView> = { stops: 'stops', events: 'events', replay: 'replay', decision: 'decision', eta: 'eta' };

/** Декодирует сегмент адреса; null для некорректной последовательности. */
function decode(segment: string): string | null {
  try {
    return decodeURIComponent(segment);
  } catch {
    return null;
  }
}

/** Период из параметров адреса q: даты своего периода - только в формате ГГГГ-ММ-ДД; legacy - прежний параметр date (сводка за день). */
function parsePeriod(q: URLSearchParams, legacy = false): PeriodQuery {
  const day = (name: string) => {
    const v = q.get(name) ?? '';
    return DAY_RE.test(v) ? v : '';
  };
  const date = legacy ? day('date') : '';
  if (date !== '' && !q.has('period')) {
    return { period: 'custom', from: date, to: date };
  }
  return { period: q.get('period') ?? '', from: day('from'), to: day('to') };
}

/** Разбирает маршрут рейса по сегментам после "/trips/"; null - адрес не относится к рейсу. */
function parseTrip(rest: string, query: URLSearchParams): Route | null {
  const parts = rest.split('/');
  const tripId = decode(parts[0] ?? '');
  if (!tripId) {
    return null;
  }
  if (parts.length === 1) {
    return { name: 'trip', tripId, view: 'overview', at: '' };
  }
  if (parts.length === 2) {
    const view = TRIP_VIEWS[parts[1] ?? ''];
    return view ? { name: 'trip', tripId, view, at: view === 'replay' ? (query.get('t') ?? '') : '' } : null;
  }
  if (parts.length === 3 && parts[1] === 'deviations') {
    const eventId = decode(parts[2] ?? '');
    return eventId ? { name: 'evidence', tripId, eventId } : null;
  }
  return null;
}

/** Разбирает hash адреса (с "#" или без) в маршрут. */
export function parseRoute(hash: string): Route {
  const raw = hash.startsWith('#') ? hash.slice(1) : hash;
  const [pathPart = '', queryPart = ''] = raw.split('?', 2);
  const path = pathPart === '' ? '/' : pathPart;
  const q = new URLSearchParams(queryPart);
  switch (path) {
    case '/':
    case '/overview':
      return { name: 'overview' };
    case '/trips': {
      const query = { ...emptyTripsQuery };
      for (const k of TRIPS_KEYS) {
        query[k] = q.get(k) ?? '';
      }
      return { name: 'trips', query: { ...query, ...parsePeriod(q) } };
    }
    case '/events': {
      const query = { ...emptyEventsQuery };
      for (const k of EVENTS_KEYS) {
        query[k] = q.get(k) ?? '';
      }
      return { name: 'events', query };
    }
    case '/policies':
      return { name: 'policies' };
    case '/park':
      return { name: 'park' };
    case '/notifications':
      return { name: 'notifications' };
    case '/profile':
      return { name: 'profile' };
    case '/settings': {
      const section = SETTINGS_SECTIONS.find((x) => x === q.get('section')) ?? '';
      return { name: 'settings', section };
    }
    case '/more':
      return { name: 'more' };
    case '/reports':
      return { name: 'reports' };
    case '/zones':
      return { name: 'zones' };
    case '/summary':
      return { name: 'summary', query: parsePeriod(q, true) };
    case '/audit':
      return { name: 'audit' };
    case '/help':
      return { name: 'help' };
    case '/board':
      return { name: 'board' };
    case '/demo':
      return { name: 'demo' };
  }
  if (path.startsWith('/vehicles/')) {
    const deviceId = decode(path.slice('/vehicles/'.length));
    if (deviceId && !deviceId.includes('/')) {
      return { name: 'vehicle', deviceId };
    }
  }
  if (path.startsWith('/trips/')) {
    const trip = parseTrip(path.slice('/trips/'.length), q);
    if (trip) {
      return trip;
    }
  }
  return { name: 'not-found', path };
}

/** Строка запроса из непустых значений values по ключам keys. */
function queryString<K extends string>(values: Record<K, string>, keys: readonly K[]): string {
  const q = new URLSearchParams();
  for (const k of keys) {
    if (values[k] !== '') {
      q.set(k, values[k]);
    }
  }
  const s = q.toString();
  return s === '' ? '' : `?${s}`;
}

/** Строит hash адреса для маршрута r. */
export function formatRoute(r: Route): string {
  switch (r.name) {
    case 'overview':
      return '#/';
    case 'trips':
      return `#/trips${queryString(r.query, TRIPS_KEYS)}`;
    case 'trip': {
      const base = `#/trips/${encodeURIComponent(r.tripId)}`;
      if (r.view === 'overview') {
        return base;
      }
      return r.view === 'replay' && r.at !== '' ? `${base}/replay?t=${encodeURIComponent(r.at)}` : `${base}/${r.view}`;
    }
    case 'evidence':
      return `#/trips/${encodeURIComponent(r.tripId)}/deviations/${encodeURIComponent(r.eventId)}`;
    case 'events':
      return `#/events${queryString(r.query, EVENTS_KEYS)}`;
    case 'vehicle':
      return `#/vehicles/${encodeURIComponent(r.deviceId)}`;
    case 'policies':
      return '#/policies';
    case 'park':
      return '#/park';
    case 'notifications':
      return '#/notifications';
    case 'profile':
      return '#/profile';
    case 'settings':
      return r.section === '' ? '#/settings' : `#/settings?section=${r.section}`;
    case 'more':
      return '#/more';
    case 'reports':
      return '#/reports';
    case 'zones':
      return '#/zones';
    case 'summary':
      return `#/summary${queryString(r.query, PERIOD_KEYS)}`;
    case 'audit':
      return '#/audit';
    case 'help':
      return '#/help';
    case 'board':
      return '#/board';
    case 'demo':
      return '#/demo';
    case 'not-found':
      return `#${r.path}`;
  }
}

/** Маршрут карточки рейса tripId на вкладке view. */
export function tripRoute(tripId: string, view: TripView = 'overview', at = ''): Route {
  return { name: 'trip', tripId, view, at };
}

/** Переходит на маршрут r через hash-адрес. */
export function navigate(r: Route): void {
  window.location.hash = formatRoute(r);
}
