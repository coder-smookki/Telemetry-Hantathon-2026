/**
 * HTTP-клиент API Transit Lab. Каждый запрос несёт ключ в заголовке
 * X-API-Key; ответы с ошибкой превращаются в ApiError с HTTP-статусом и
 * машинным кодом из тела {code, message}. Отсутствие сети - ApiError с
 * видом "offline", чтобы интерфейс показал отдельное состояние.
 */
import type { ApiErrorBody, LatLon, RevisionList, RoutePattern, Track, TripCard, TripPage, VehicleList } from './types';

/** Вид ошибки для выбора состояния экрана. */
export type ApiErrorKind = 'unauthenticated' | 'forbidden' | 'not-found' | 'offline' | 'unavailable' | 'bad-request' | 'server';

/** Ошибка вызова API: вид, HTTP-статус (0 без ответа), код и сообщение сервера. */
export class ApiError extends Error {
  readonly kind: ApiErrorKind;
  readonly status: number;
  readonly code: string;

  constructor(kind: ApiErrorKind, status: number, code: string, message: string) {
    super(message);
    this.name = 'ApiError';
    this.kind = kind;
    this.status = status;
    this.code = code;
  }
}

/** Вид ошибки по HTTP-статусу ответа. */
export function kindForStatus(status: number): ApiErrorKind {
  if (status === 401) {
    return 'unauthenticated';
  }
  if (status === 403) {
    return 'forbidden';
  }
  if (status === 404) {
    return 'not-found';
  }
  if (status === 503) {
    return 'unavailable';
  }
  if (status >= 400 && status < 500) {
    return 'bad-request';
  }
  return 'server';
}

/** Сообщение для человека по ошибке API. */
export function errorMessage(err: unknown): string {
  if (!(err instanceof ApiError)) {
    return 'Непредвиденная ошибка приложения.';
  }
  switch (err.kind) {
    case 'unauthenticated':
      return 'Ключ доступа не принят: он неизвестен серверу или отозван. Войдите заново.';
    case 'forbidden':
      return 'У этого ключа нет прав на просмотр рейсов и ТС.';
    case 'not-found':
      return 'Запрошенные данные не найдены.';
    case 'offline':
      return 'Нет связи с сервером. Проверьте подключение к сети.';
    case 'unavailable':
      return 'Сервер временно не отвечает. Повторите позже.';
    case 'bad-request':
      return `Сервер отклонил запрос (${err.code}).`;
    default:
      return 'Ошибка на сервере. Повторите позже.';
  }
}

/** Признак кода, который сервер возвращает для неизвестного маршрута API. */
const ROUTE_NOT_FOUND = 'NOT_FOUND';

/** Ответ сервера означает, что такого маршрута API нет (расширение контракта не реализовано). */
export function isMissingEndpoint(err: unknown): boolean {
  return err instanceof ApiError && err.status === 404 && err.code === ROUTE_NOT_FOUND;
}

/** Функция HTTP-запроса; в тестах подменяется. */
export type Fetcher = (input: string, init?: RequestInit) => Promise<Response>;

/** Фильтры списка рейсов: значения через запятую, как в контракте. */
export interface TripFilter {
  lifecycle?: string[];
  result?: string[];
  status?: string[];
  reasonCode?: string[];
}

/** Клиент API с ключом доступа apiKey и базовым адресом baseUrl ("" - тот же источник). */
export class ApiClient {
  private readonly apiKey: string;
  private readonly baseUrl: string;
  private readonly fetcher: Fetcher;

  constructor(apiKey: string, baseUrl = '', fetcher: Fetcher = (input, init) => fetch(input, init)) {
    this.apiKey = apiKey;
    this.baseUrl = baseUrl;
    this.fetcher = fetcher;
  }

  /** Выполняет GET path и возвращает JSON ответа; ошибки - ApiError. */
  async get<T>(path: string, signal?: AbortSignal): Promise<T> {
    let res: Response;
    try {
      res = await this.fetcher(`${this.baseUrl}${path}`, {
        method: 'GET',
        headers: { 'X-API-Key': this.apiKey, Accept: 'application/json' },
        cache: 'no-store',
        signal,
      });
    } catch (err) {
      if (err instanceof DOMException && err.name === 'AbortError') {
        throw err;
      }
      throw new ApiError('offline', 0, 'NETWORK', 'network request failed');
    }
    if (!res.ok) {
      const body = await res.json().then(
        (b: unknown) => (typeof b === 'object' && b !== null ? (b as Partial<ApiErrorBody>) : {}),
        (): Partial<ApiErrorBody> => ({}),
      );
      throw new ApiError(kindForStatus(res.status), res.status, body.code ?? `HTTP_${res.status}`, body.message ?? res.statusText);
    }
    return (await res.json()) as T;
  }

  /** Страница списка рейсов по фильтру f после курсора cursor. */
  trips(f: TripFilter, cursor?: string, limit = 200, signal?: AbortSignal): Promise<TripPage> {
    const q = new URLSearchParams();
    const add = (name: string, values?: string[]) => {
      if (values && values.length > 0) {
        q.set(name, values.join(','));
      }
    };
    add('lifecycle', f.lifecycle);
    add('result', f.result);
    add('status', f.status);
    add('reason_code', f.reasonCode);
    q.set('limit', String(limit));
    if (cursor) {
      q.set('cursor', cursor);
    }
    return this.get<TripPage>(`/api/v1/trips?${q.toString()}`, signal);
  }

  /** Карточка рейса по последней ревизии. */
  trip(tripId: string, signal?: AbortSignal): Promise<TripCard> {
    return this.get<TripCard>(`/api/v1/trips/${encodeURIComponent(tripId)}`, signal);
  }

  /** Все ревизии вердикта рейса. */
  revisions(tripId: string, signal?: AbortSignal): Promise<RevisionList> {
    return this.get<RevisionList>(`/api/v1/trips/${encodeURIComponent(tripId)}/revisions`, signal);
  }

  /** Live-положения ТС арендатора ключа. */
  vehicles(signal?: AbortSignal): Promise<VehicleList> {
    return this.get<VehicleList>('/api/v1/vehicles', signal);
  }

  /** Геометрия варианта маршрута (предлагаемое расширение контракта). */
  pattern(patternId: string, signal?: AbortSignal): Promise<RoutePattern> {
    return this.get<RoutePattern>(`/api/v1/patterns/${encodeURIComponent(patternId)}`, signal);
  }

  /** Трек рейса (предлагаемое расширение контракта). */
  track(tripId: string, signal?: AbortSignal): Promise<Track> {
    return this.get<Track>(`/api/v1/trips/${encodeURIComponent(tripId)}/track`, signal);
  }

  /** Адрес потока изменений WebSocket с ключом в параметре api_key и курсором cursor. */
  streamUrl(location: { protocol: string; host: string }, cursor?: string): string {
    const scheme = location.protocol === 'https:' ? 'wss:' : 'ws:';
    const q = new URLSearchParams({ api_key: this.apiKey });
    if (cursor) {
      q.set('cursor', cursor);
    }
    const base = this.baseUrl === '' ? `${scheme}//${location.host}` : this.baseUrl.replace(/^http/, 'ws');
    return `${base}/api/v1/ws?${q.toString()}`;
  }
}

/** Проверяет ключ запросом первой страницы рейсов: успех - ключ даёт право чтения. */
export async function verifyKey(client: ApiClient, signal?: AbortSignal): Promise<void> {
  await client.trips({}, undefined, 1, signal);
}

/** Точка WGS84 считается валидной, если широта и долгота в допустимых пределах и это не (0, 0). */
export function validLatLon(p: LatLon | null | undefined): p is LatLon {
  if (!p) {
    return false;
  }
  const ok = Number.isFinite(p.lat) && Number.isFinite(p.lon) && Math.abs(p.lat) <= 90 && Math.abs(p.lon) <= 180;
  return ok && !(p.lat === 0 && p.lon === 0);
}
