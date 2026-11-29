/**
 * HTTP-клиент API Transit Lab. Каждый запрос несёт ключ в заголовке
 * X-API-Key; ответы с ошибкой превращаются в ApiError с HTTP-статусом и
 * машинным кодом из тела {code, message}. Отсутствие сети - ApiError с
 * видом "offline", чтобы интерфейс показал отдельное состояние. Запросы
 * без ответа (сеть, таймаут) и ответы 5xx сообщаются подписчикам
 * onFailure для истории связи с сервером; проверка связи health ходит в
 * /healthz без ключа.
 */
import type { ApiErrorBody, AuditPage, AuditRecord, EventQueue, EventState, LatLon, ManualResult, PolicyBook, PolicyDraftInput, PolicyPreview, QueueEvent, RevisionList, RoutePattern, ServerDaySummary, Track, TripCard, TripPage, RangeRecomputeResult, TripRecomputeResult, VehicleList, WhoAmI, ZoneChange, ZoneInput, ZoneList, ZoneSuggestion } from './types';

/** Вид ошибки для выбора состояния экрана. */
export type ApiErrorKind = 'unauthenticated' | 'forbidden' | 'not-found' | 'conflict' | 'offline' | 'unavailable' | 'rate-limited' | 'bad-request' | 'server';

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
  if (status === 409) {
    return 'conflict';
  }
  if (status === 429) {
    return 'rate-limited';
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
    case 'conflict':
      return 'Состояние на сервере уже изменилось. Обновите данные и повторите.';
    case 'offline':
      return 'Нет связи с сервером. Проверьте подключение к сети.';
    case 'unavailable':
      return 'Сервер временно не отвечает. Повторите позже.';
    case 'rate-limited':
      return 'Слишком много запросов с этим ключом. Повторите через несколько секунд.';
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

/**
 * Пути предлагаемых расширений контракта, которые сервер может не обслуживать:
 * после ответа 404 NOT_FOUND клиент до конца сеанса не запрашивает их снова,
 * а сразу возвращает ту же ошибку (экраны показывают отсутствие раздела без
 * повторных запросов и ошибок в консоли браузера).
 */
const OPTIONAL_PATHS: ReadonlySet<string> = new Set(['/api/v1/policy', '/api/v1/events']);

/** Функция HTTP-запроса; в тестах подменяется. */
export type Fetcher = (input: string, init?: RequestInit) => Promise<Response>;

/**
 * Неудачный запрос API для истории связи: нет ответа (network - сеть,
 * timeout - истекло время ожидания) или ответ сервера 5xx (server) с
 * HTTP-статусом status (0 без ответа). Отменённые запросы и ответы 4xx
 * сюда не попадают: это не сбой связи.
 */
export interface ApiFailure {
  kind: 'network' | 'timeout' | 'server';
  status: number;
  method: string;
  path: string;
}

/** Подписчик на неудачные запросы клиента. */
export type ApiFailureListener = (failure: ApiFailure) => void;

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
  private readonly failureListeners = new Set<ApiFailureListener>();
  private readonly missingPaths = new Map<string, ApiError>();

  constructor(apiKey: string, baseUrl = '', fetcher: Fetcher = (input, init) => fetch(input, init)) {
    this.apiKey = apiKey;
    this.baseUrl = baseUrl;
    this.fetcher = fetcher;
  }

  /** Подписка fn на неудачные запросы API этого клиента; возвращает отписку. */
  onFailure(fn: ApiFailureListener): () => void {
    this.failureListeners.add(fn);
    return () => {
      this.failureListeners.delete(fn);
    };
  }

  /** Сообщает подписчикам о неудачном запросе failure. */
  private reportFailure(failure: ApiFailure): void {
    for (const fn of this.failureListeners) {
      fn(failure);
    }
  }

  /**
   * Проверка связи: GET /healthz без ключа доступа и без кэша, тело ответа
   * читается целиком. Ответ не 2xx и отсутствие ответа - ApiError; отмена
   * по signal пробрасывается как AbortError. Подписчикам onFailure проверка
   * не сообщает: её итоги учитывает сама история связи.
   */
  async health(signal?: AbortSignal): Promise<void> {
    let res: Response;
    try {
      res = await this.fetcher(`${this.baseUrl}/healthz`, { method: 'GET', headers: { Accept: 'application/json' }, cache: 'no-store', signal });
      await res.text();
    } catch (err) {
      if (err instanceof DOMException && err.name === 'AbortError') {
        throw err;
      }
      throw new ApiError('offline', 0, 'NETWORK', 'network request failed');
    }
    if (!res.ok) {
      throw new ApiError(kindForStatus(res.status), res.status, `HTTP_${String(res.status)}`, res.statusText);
    }
  }

  /** Выполняет GET path и возвращает JSON ответа; ошибки - ApiError. */
  get<T>(path: string, signal?: AbortSignal): Promise<T> {
    const base = path.split('?')[0] ?? path;
    if (!OPTIONAL_PATHS.has(base)) {
      return this.request<T>('GET', path, undefined, signal);
    }
    const known = this.missingPaths.get(base);
    if (known) {
      return Promise.reject(known);
    }
    return this.request<T>('GET', path, undefined, signal).catch((err: unknown) => {
      if (isMissingEndpoint(err)) {
        this.missingPaths.set(base, err as ApiError);
      }
      throw err;
    });
  }

  /** Выполняет POST path с телом body в JSON; ответ без тела даёт null. */
  post<T>(path: string, body?: unknown, signal?: AbortSignal): Promise<T> {
    return this.request<T>('POST', path, body, signal);
  }

  /** Выполняет DELETE path; ответ без тела даёт null. */
  delete<T>(path: string, signal?: AbortSignal): Promise<T> {
    return this.request<T>('DELETE', path, undefined, signal);
  }

  /** Запрос method к path с необязательным телом body в JSON; ошибки - ApiError. */
  private async request<T>(method: 'GET' | 'POST' | 'DELETE', path: string, body: unknown, signal?: AbortSignal): Promise<T> {
    const headers: Record<string, string> = { 'X-API-Key': this.apiKey, Accept: 'application/json' };
    if (body !== undefined) {
      headers['Content-Type'] = 'application/json';
    }
    let res: Response;
    try {
      res = await this.fetcher(`${this.baseUrl}${path}`, {
        method,
        headers,
        cache: 'no-store',
        signal,
        ...(body !== undefined ? { body: JSON.stringify(body) } : {}),
      });
    } catch (err) {
      if (err instanceof DOMException && err.name === 'AbortError') {
        throw err;
      }
      this.reportFailure({ kind: err instanceof DOMException && err.name === 'TimeoutError' ? 'timeout' : 'network', status: 0, method, path });
      throw new ApiError('offline', 0, 'NETWORK', 'network request failed');
    }
    if (!res.ok) {
      if (res.status >= 500) {
        this.reportFailure({ kind: 'server', status: res.status, method, path });
      }
      const errBody = await res.json().then(
        (b: unknown) => (typeof b === 'object' && b !== null ? (b as Partial<ApiErrorBody>) : {}),
        (): Partial<ApiErrorBody> => ({}),
      );
      throw new ApiError(kindForStatus(res.status), res.status, errBody.code ?? `HTTP_${res.status}`, errBody.message ?? res.statusText);
    }
    if (res.status === 204) {
      return null as T;
    }
    const text = await res.text();
    return (text.trim() === '' ? null : JSON.parse(text)) as T;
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

  /** Роль, арендатор, имя и права ключа (GET /api/v1/me). */
  me(signal?: AbortSignal): Promise<WhoAmI> {
    return this.get<WhoAmI>('/api/v1/me', signal);
  }

  /** Ручное решение диспетчера result с причиной reason: новая ревизия рейса. */
  decide(tripId: string, result: ManualResult, reason: string, signal?: AbortSignal): Promise<unknown> {
    return this.post<unknown>(`/api/v1/trips/${encodeURIComponent(tripId)}/decision`, { result, reason }, signal);
  }

  /**
   * Отмена ручного решения: рейс возвращается к автоматическому итогу.
   * expectedRevision - ревизия, которую видит диспетчер: если последняя
   * ревизия другая (решение уже заменил коллега), сервер отвечает 409
   * REVISION_CHANGED и решение не снимает.
   */
  revokeDecision(tripId: string, expectedRevision?: number, signal?: AbortSignal): Promise<unknown> {
    const q = expectedRevision !== undefined && expectedRevision > 0 ? `?expected_revision=${String(expectedRevision)}` : '';
    return this.delete<unknown>(`/api/v1/trips/${encodeURIComponent(tripId)}/decision${q}`, signal);
  }

  /** Пересчёт решения рейса по всей истории наблюдений (инженер данных). */
  recomputeTrip(tripId: string, signal?: AbortSignal): Promise<TripRecomputeResult | null> {
    return this.post<TripRecomputeResult | null>(`/api/v1/trips/${encodeURIComponent(tripId)}/recompute`, undefined, signal);
  }

  /** Пересчёт решений рейсов в интервале [from, to] (инженер данных), например после загрузки поздней истории. */
  recomputeRange(from: string, to: string, signal?: AbortSignal): Promise<RangeRecomputeResult | null> {
    return this.post<RangeRecomputeResult | null>('/api/v1/recompute', { from, to }, signal);
  }

  /** Сводка за дату date (ГГГГ-ММ-ДД) по последним ревизиям рейсов. */
  summary(date: string, signal?: AbortSignal): Promise<ServerDaySummary> {
    return this.get<ServerDaySummary>(`/api/v1/summary?date=${encodeURIComponent(date)}`, signal);
  }

  /** Зоны помех ГЛОНАСС/GPS арендатора ключа и предложения системы (групповая подмена). */
  async zones(signal?: AbortSignal): Promise<ZoneList> {
    const body = await this.get<unknown>('/api/v1/zones', signal);
    const suggestions = typeof body === 'object' && body !== null && 'suggestions' in body && Array.isArray(body.suggestions) ? (body.suggestions as ZoneSuggestion[]) : [];
    return { items: listItems(body), suggestions };
  }

  /** Создаёт зону помех; ответ - зона и пересчитанные рейсы. */
  createZone(input: ZoneInput, signal?: AbortSignal): Promise<ZoneChange | null> {
    return this.post<ZoneChange | null>('/api/v1/zones', input, signal);
  }

  /** Удаляет зону помех id. */
  async deleteZone(id: string, signal?: AbortSignal): Promise<void> {
    await this.delete<unknown>(`/api/v1/zones/${encodeURIComponent(id)}`, signal);
  }

  /** Последние limit записей журнала действий, от новых к старым (order=desc). */
  async audit(limit = 200, signal?: AbortSignal): Promise<AuditRecord[]> {
    const page = await this.get<AuditPage>(`/api/v1/audit?order=desc&limit=${String(limit)}`, signal);
    return page.items;
  }

  /** Правила зачёта: действующая версия, черновик и история (предлагаемое расширение контракта). */
  policy(signal?: AbortSignal): Promise<PolicyBook> {
    return this.get<PolicyBook>('/api/v1/policy', signal);
  }

  /** Создаёт или изменяет черновик правил зачёта. */
  savePolicyDraft(input: PolicyDraftInput, signal?: AbortSignal): Promise<PolicyBook> {
    return this.post<PolicyBook>('/api/v1/policy/draft', input, signal);
  }

  /** Шаг согласования черновика: отправить, отозвать, утвердить или удалить. */
  policyDraftAction(action: 'submit' | 'withdraw' | 'approve' | 'discard', signal?: AbortSignal): Promise<PolicyBook> {
    return this.post<PolicyBook>(`/api/v1/policy/draft/${action}`, undefined, signal);
  }

  /** Предпросмотр черновика на завершённых рейсах даты date. */
  policyPreview(date: string, signal?: AbortSignal): Promise<PolicyPreview> {
    return this.get<PolicyPreview>(`/api/v1/policy/draft/preview?date=${encodeURIComponent(date)}`, signal);
  }

  /** Очередь событий в состоянии state (предлагаемое расширение контракта). */
  events(state: EventState | '', signal?: AbortSignal): Promise<EventQueue> {
    return this.get<EventQueue>(`/api/v1/events${state ? `?state=${state}` : ''}`, signal);
  }

  /** Берёт событие id в работу; assignee - кому назначен разбор (пусто - себе). */
  takeEvent(id: string, assignee = '', note = '', signal?: AbortSignal): Promise<QueueEvent> {
    return this.post<QueueEvent>(`/api/v1/events/${encodeURIComponent(id)}/take`, { assignee, note }, signal);
  }

  /** Закрывает событие id с итогом разбора resolution. */
  closeEvent(id: string, resolution: string, signal?: AbortSignal): Promise<QueueEvent> {
    return this.post<QueueEvent>(`/api/v1/events/${encodeURIComponent(id)}/close`, { resolution }, signal);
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

/** Элементы списка из ответа: массив или объект с полем items; иначе пустой список. */
export function listItems<T>(body: unknown): T[] {
  if (Array.isArray(body)) {
    return body as T[];
  }
  if (typeof body === 'object' && body !== null && 'items' in body && Array.isArray(body.items)) {
    return body.items as T[];
  }
  return [];
}

/**
 * Сообщение для человека об ошибке действия (решение, пересчёт, зона) по
 * коду ошибки сервера: 409 сервер отдаёт только с кодами NOT_SUPPORTED
 * (режим, в котором пересчёты и зоны выполняет рабочий процесс приёма) и
 * TRIP_NOT_EVALUATED (у рейса ещё нет оценки); отклонённые параметры -
 * русский текст без сообщения сервера.
 */
export function actionErrorMessage(err: unknown): string {
  if (err instanceof ApiError) {
    switch (err.code) {
      case 'NOT_SUPPORTED':
        return 'В этом режиме сервера пересчёты и зоны помех выполняет рабочий процесс приёма данных: действие здесь недоступно.';
      case 'TRIP_NOT_EVALUATED':
        return 'У рейса ещё нет оценки: ручное решение можно принять после первого расчёта.';
      case 'INVALID_PARAMETER':
        return 'Сервер не принял данные формы: проверьте причину (до 500 символов, без служебных символов) и остальные поля.';
    }
    switch (err.kind) {
      case 'forbidden':
        return 'Роль вашего ключа не позволяет выполнить это действие.';
      case 'bad-request':
        return 'Сервер не принял запрос: проверьте поля формы и повторите.';
      case 'conflict':
        return 'Сервер не может выполнить действие в текущем состоянии рейса. Обновите карточку и повторите.';
      default:
        return errorMessage(err);
    }
  }
  return errorMessage(err);
}
