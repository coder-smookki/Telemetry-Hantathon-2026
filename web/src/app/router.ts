/**
 * Маршруты приложения в hash-части адреса: "#/", "#/trips?lifecycle=...",
 * "#/trips/<id>", "#/events", "#/zones", "#/summary?date=...", "#/audit",
 * "#/board" (обзор во весь экран). Hash-маршрутизация работает на
 * статическом хостинге и в service worker без правил перезаписи на сервере.
 */

/** Фильтр списка рейсов из адреса. */
export interface TripsQuery {
  lifecycle: string;
  result: string;
  status: string;
  q: string;
}

/** Маршрут приложения. */
export type Route =
  | { name: 'overview' }
  | { name: 'trips'; query: TripsQuery }
  | { name: 'trip'; tripId: string }
  | { name: 'events' }
  | { name: 'zones' }
  | { name: 'summary'; date: string }
  | { name: 'audit' }
  | { name: 'board' }
  | { name: 'not-found'; path: string };

/** Пустой фильтр списка рейсов. */
export const emptyTripsQuery: TripsQuery = { lifecycle: '', result: '', status: '', q: '' };

/** Разбирает hash адреса (с "#" или без) в маршрут. */
export function parseRoute(hash: string): Route {
  const raw = hash.startsWith('#') ? hash.slice(1) : hash;
  const [pathPart = '', queryPart = ''] = raw.split('?', 2);
  const path = pathPart === '' ? '/' : pathPart;
  if (path === '/' || path === '/overview') {
    return { name: 'overview' };
  }
  if (path === '/trips') {
    const q = new URLSearchParams(queryPart);
    return {
      name: 'trips',
      query: { lifecycle: q.get('lifecycle') ?? '', result: q.get('result') ?? '', status: q.get('status') ?? '', q: q.get('q') ?? '' },
    };
  }
  if (path.startsWith('/trips/')) {
    const encoded = path.slice('/trips/'.length);
    try {
      const tripId = decodeURIComponent(encoded);
      if (tripId !== '') {
        return { name: 'trip', tripId };
      }
    } catch {
      return { name: 'not-found', path };
    }
  }
  if (path === '/events') {
    return { name: 'events' };
  }
  if (path === '/zones') {
    return { name: 'zones' };
  }
  if (path === '/summary') {
    const date = new URLSearchParams(queryPart).get('date') ?? '';
    return { name: 'summary', date: /^\d{4}-\d{2}-\d{2}$/.test(date) ? date : '' };
  }
  if (path === '/audit') {
    return { name: 'audit' };
  }
  if (path === '/board') {
    return { name: 'board' };
  }
  return { name: 'not-found', path };
}

/** Строит hash адреса для маршрута r. */
export function formatRoute(r: Route): string {
  switch (r.name) {
    case 'overview':
      return '#/';
    case 'trips': {
      const q = new URLSearchParams();
      for (const k of ['lifecycle', 'result', 'status', 'q'] as const) {
        const v = r.query[k];
        if (v !== '') {
          q.set(k, v);
        }
      }
      const s = q.toString();
      return s === '' ? '#/trips' : `#/trips?${s}`;
    }
    case 'trip':
      return `#/trips/${encodeURIComponent(r.tripId)}`;
    case 'events':
      return '#/events';
    case 'zones':
      return '#/zones';
    case 'summary':
      return r.date === '' ? '#/summary' : `#/summary?date=${r.date}`;
    case 'audit':
      return '#/audit';
    case 'board':
      return '#/board';
    case 'not-found':
      return `#${r.path}`;
  }
}

/** Переходит на маршрут r через hash-адрес. */
export function navigate(r: Route): void {
  window.location.hash = formatRoute(r);
}
