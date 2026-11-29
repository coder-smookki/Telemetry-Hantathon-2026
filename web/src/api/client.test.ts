import { describe, expect, it } from 'vitest';
import { ApiClient, ApiError, actionErrorMessage, errorMessage, isMissingEndpoint, kindForStatus, listItems, validLatLon, type ApiFailure, type Fetcher } from './client';

interface Call {
  url: string;
  init: RequestInit | undefined;
}

/** Тело запроса как текст JSON (клиент всегда отправляет строку). */
function bodyOf(c: Call | undefined): unknown {
  const b = c?.init?.body;
  return typeof b === 'string' ? JSON.parse(b) : undefined;
}

function fakeFetch(status: number, body: unknown, calls: Call[] = []): Fetcher {
  return (url, init) => {
    calls.push({ url, init });
    return Promise.resolve(new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } }));
  };
}

describe('api client', () => {
  it('sends the key header and builds trip filters', async () => {
    const calls: Call[] = [];
    const c = new ApiClient('k'.repeat(24), '', fakeFetch(200, { items: [] }, calls));
    await c.trips({ lifecycle: ['IN_PROGRESS', 'FINISHED'], result: ['FAIL'] }, 'cur', 50);
    expect(calls[0]?.url).toBe('/api/v1/trips?lifecycle=IN_PROGRESS%2CFINISHED&result=FAIL&limit=50&cursor=cur');
    expect(new Headers(calls[0]?.init?.headers).get('X-API-Key')).toBe('k'.repeat(24));
  });

  it('escapes trip ids with slashes', async () => {
    const calls: Call[] = [];
    const c = new ApiClient('key', '', fakeFetch(200, {}, calls));
    await c.trip('R/2026-11-24/1F');
    await c.revisions('R/2026-11-24/1F');
    expect(calls.map((x) => x.url)).toEqual(['/api/v1/trips/R%2F2026-11-24%2F1F', '/api/v1/trips/R%2F2026-11-24%2F1F/revisions']);
  });

  it('maps error responses to kinds and codes', async () => {
    const c = new ApiClient('key', '', fakeFetch(403, { code: 'FORBIDDEN', message: 'role "ingest" is not allowed to read' }));
    const err = await c.vehicles().catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect(err).toMatchObject({ kind: 'forbidden', status: 403, code: 'FORBIDDEN' });
    expect(errorMessage(err)).toBe('У этого ключа нет прав на просмотр рейсов и ТС.');
  });

  it('treats network failures as offline', async () => {
    const c = new ApiClient('key', '', () => Promise.reject(new TypeError('Failed to fetch')));
    await expect(c.vehicles()).rejects.toMatchObject({ kind: 'offline', status: 0 });
  });

  it('keeps a non-JSON error body readable', async () => {
    const c = new ApiClient('key', '', () => Promise.resolve(new Response('upstream down', { status: 502, statusText: 'Bad Gateway' })));
    await expect(c.vehicles()).rejects.toMatchObject({ kind: 'server', code: 'HTTP_502' });
  });

  it('recognises a missing contract extension', async () => {
    const c = new ApiClient('key', '', fakeFetch(404, { code: 'NOT_FOUND', message: 'route not found' }));
    const err = await c.pattern('SYN-F').catch((e: unknown) => e);
    expect(isMissingEndpoint(err)).toBe(true);
    const trip = new ApiClient('key', '', fakeFetch(404, { code: 'TRIP_NOT_FOUND', message: 'trip not found' }));
    expect(isMissingEndpoint(await trip.trip('x').catch((e: unknown) => e))).toBe(false);
  });

  it('asks an unserved contract extension once per session', async () => {
    const calls: Call[] = [];
    const c = new ApiClient('key', '', fakeFetch(404, { code: 'NOT_FOUND', message: 'no route' }, calls));
    await expect(c.policy()).rejects.toSatisfy(isMissingEndpoint);
    await expect(c.policy()).rejects.toSatisfy(isMissingEndpoint);
    await expect(c.events('')).rejects.toSatisfy(isMissingEndpoint);
    await expect(c.events('new')).rejects.toSatisfy(isMissingEndpoint);
    expect(calls.map((x) => x.url)).toEqual(['/api/v1/policy', '/api/v1/events']);
    await expect(c.trip('T1')).rejects.toBeInstanceOf(ApiError);
    await expect(c.trip('T1')).rejects.toBeInstanceOf(ApiError);
    expect(calls).toHaveLength(4);
  });

  it('builds the stream address with key and cursor', () => {
    const c = new ApiClient('secret-key-value', '');
    expect(c.streamUrl({ protocol: 'https:', host: 'example.test' }, 'e1.5')).toBe('wss://example.test/api/v1/ws?api_key=secret-key-value&cursor=e1.5');
    expect(c.streamUrl({ protocol: 'http:', host: '127.0.0.1:4173' })).toBe('ws://127.0.0.1:4173/api/v1/ws?api_key=secret-key-value');
  });

  it('classifies statuses and coordinates', () => {
    expect([401, 403, 404, 400, 429, 503, 500].map(kindForStatus)).toEqual(['unauthenticated', 'forbidden', 'not-found', 'bad-request', 'rate-limited', 'unavailable', 'server']);
    expect(errorMessage(new ApiError('rate-limited', 429, 'RATE_LIMITED', 'too many requests'))).toBe('Слишком много запросов с этим ключом. Повторите через несколько секунд.');
    expect(validLatLon({ lat: 56, lon: 38 })).toBe(true);
    expect(validLatLon({ lat: 0, lon: 0 })).toBe(false);
    expect(validLatLon({ lat: 91, lon: 38 })).toBe(false);
    expect(validLatLon(null)).toBe(false);
  });

  it('posts a manual decision with the reason as JSON and the key header', async () => {
    const calls: Call[] = [];
    const c = new ApiClient('k'.repeat(24), '', fakeFetch(200, { revision: 4 }, calls));
    await c.decide('R/1F', 'PASS', 'Погрешность у канала');
    expect(calls[0]?.url).toBe('/api/v1/trips/R%2F1F/decision');
    expect(calls[0]?.init?.method).toBe('POST');
    expect(bodyOf(calls[0])).toEqual({ result: 'PASS', reason: 'Погрешность у канала' });
    const h = new Headers(calls[0]?.init?.headers);
    expect(h.get('X-API-Key')).toBe('k'.repeat(24));
    expect(h.get('Content-Type')).toBe('application/json');
  });

  it('revokes a decision with DELETE on the revision the dispatcher sees and accepts an empty 204 answer', async () => {
    const calls: Call[] = [];
    const c = new ApiClient('key', '', (url, init) => {
      calls.push({ url, init });
      return Promise.resolve(new Response(null, { status: 204 }));
    });
    await expect(c.revokeDecision('T1')).resolves.toBeNull();
    expect(calls[0]).toMatchObject({ url: '/api/v1/trips/T1/decision', init: { method: 'DELETE' } });
    await expect(c.deleteZone('z 1')).resolves.toBeUndefined();
    expect(calls[1]?.url).toBe('/api/v1/zones/z%201');
    await c.revokeDecision('T 2', 7);
    expect(calls[2]).toMatchObject({ url: '/api/v1/trips/T%202/decision?expected_revision=7', init: { method: 'DELETE' } });
  });

  it('sends recompute, zone and summary requests to the contract paths', async () => {
    const calls: Call[] = [];
    const c = new ApiClient('key', '', fakeFetch(200, { items: [{ id: 'z1' }] }, calls));
    await c.recomputeTrip('T1');
    await c.recomputeRange('2026-11-28T00:00:00Z', '2026-11-29T00:00:00Z');
    await c.summary('2026-11-28');
    expect(await c.zones()).toEqual({ items: [{ id: 'z1' }], suggestions: [] });
    await c.createZone({ center: { lat: 61, lon: 69 }, radius_m: 500, from: 'a', to: 'b', reason: 'r' });
    expect(calls.map((x) => `${x.init?.method ?? ''} ${x.url}`)).toEqual([
      'POST /api/v1/trips/T1/recompute',
      'POST /api/v1/recompute',
      'GET /api/v1/summary?date=2026-11-28',
      'GET /api/v1/zones',
      'POST /api/v1/zones',
    ]);
    expect(bodyOf(calls[1])).toEqual({ from: '2026-11-28T00:00:00Z', to: '2026-11-29T00:00:00Z' });
    expect(calls[0]?.init?.body).toBeUndefined();
  });

  it('reads the newest audit records first', async () => {
    const calls: Call[] = [];
    const rec = { seq: 9, tenant_id: 'default', at: '2026-11-28T05:00:00Z', actor: 'disp-1', role: 'dispatcher', action: 'zone.add' };
    const items = await new ApiClient('key', '', fakeFetch(200, { items: [rec], next_cursor: 'c' }, calls)).audit(5);
    expect(calls.map((x) => x.url)).toEqual(['/api/v1/audit?order=desc&limit=5']);
    expect(items).toEqual([rec]);
  });

  it('explains action errors to the dispatcher', async () => {
    const forbidden = await new ApiClient('key', '', fakeFetch(403, { code: 'FORBIDDEN', message: 'no' })).decide('T1', 'FAIL', 'x').catch((e: unknown) => e);
    expect(actionErrorMessage(forbidden)).toBe('Роль вашего ключа не позволяет выполнить это действие.');
    const missing = await new ApiClient('key', '', fakeFetch(404, { code: 'TRIP_NOT_FOUND', message: 'trip not found' })).decide('T1', 'FAIL', 'x').catch((e: unknown) => e);
    expect(actionErrorMessage(missing)).not.toMatch(/[A-Za-z]{3,}/);
    const bus = await new ApiClient('key', '', fakeFetch(409, { code: 'NOT_SUPPORTED', message: 'zones are not supported in bus mode' })).createZone({ center: { lat: 61, lon: 69 }, radius_m: 100, from: '2026-11-28T00:00:00Z', to: '2026-11-28T01:00:00Z', reason: 'x' }).catch((e: unknown) => e);
    expect(bus).toMatchObject({ kind: 'conflict' });
    expect(actionErrorMessage(bus)).toContain('рабочий процесс приёма');
    const fresh = await new ApiClient('key', '', fakeFetch(409, { code: 'TRIP_NOT_EVALUATED', message: 'trip has no revision' })).decide('T1', 'PASS', 'маяки').catch((e: unknown) => e);
    expect(actionErrorMessage(fresh)).toContain('нет оценки');
    const other = await new ApiClient('key', '', fakeFetch(409, { code: 'CONFLICT', message: 'changed' })).revokeDecision('T1').catch((e: unknown) => e);
    expect(actionErrorMessage(other)).not.toContain('уже изменилось');
    const bad = await new ApiClient('key', '', fakeFetch(400, { code: 'INVALID_PARAMETER', message: 'reason must be 1-500 printable characters' })).decide('T1', 'FAIL', '').catch((e: unknown) => e);
    expect(actionErrorMessage(bad)).toContain('причину');
    expect(actionErrorMessage(bad)).not.toMatch(/[A-Za-z]{3,}/);
  });

  it('reports requests without an answer and 5xx answers to failure subscribers', async () => {
    const failures: ApiFailure[] = [];
    let status = 503;
    let mode: 'answer' | 'network' | 'timeout' | 'abort' = 'answer';
    const c = new ApiClient('key', '', (url) => {
      if (mode === 'network') {
        return Promise.reject(new TypeError('Failed to fetch'));
      }
      if (mode === 'timeout') {
        return Promise.reject(new DOMException('signal timed out', 'TimeoutError'));
      }
      if (mode === 'abort') {
        return Promise.reject(new DOMException('aborted', 'AbortError'));
      }
      return Promise.resolve(new Response(JSON.stringify({ code: 'X', message: url }), { status }));
    });
    const off = c.onFailure((f) => failures.push(f));
    await c.vehicles().catch(() => undefined);
    status = 404;
    await c.trip('T1').catch(() => undefined);
    mode = 'network';
    await c.summary('2026-11-29').catch(() => undefined);
    mode = 'timeout';
    await c.me().catch(() => undefined);
    mode = 'abort';
    await c.me().catch(() => undefined);
    await c.health().catch(() => undefined);
    off();
    mode = 'network';
    await c.vehicles().catch(() => undefined);
    expect(failures).toEqual([
      { kind: 'server', status: 503, method: 'GET', path: '/api/v1/vehicles' },
      { kind: 'network', status: 0, method: 'GET', path: '/api/v1/summary?date=2026-11-29' },
      { kind: 'timeout', status: 0, method: 'GET', path: '/api/v1/me' },
    ]);
  });

  it('checks the connection on /healthz without the key and without cache', async () => {
    const calls: Call[] = [];
    const ok = new ApiClient('secret-key-value', '', fakeFetch(200, { status: 'ok' }, calls));
    await expect(ok.health()).resolves.toBeUndefined();
    expect(calls[0]?.url).toBe('/healthz');
    expect(calls[0]?.init?.cache).toBe('no-store');
    expect(new Headers(calls[0]?.init?.headers).has('X-API-Key')).toBe(false);
    await expect(new ApiClient('k', '', fakeFetch(502, {})).health()).rejects.toMatchObject({ kind: 'server', status: 502 });
    await expect(new ApiClient('k', '', () => Promise.reject(new TypeError('Failed to fetch'))).health()).rejects.toMatchObject({ kind: 'offline', status: 0 });
    await expect(new ApiClient('k', '', () => Promise.reject(new DOMException('aborted', 'AbortError'))).health()).rejects.toMatchObject({ name: 'AbortError' });
  });

  it('reads lists given as arrays or as items objects', () => {
    expect(listItems([1, 2])).toEqual([1, 2]);
    expect(listItems({ items: [3] })).toEqual([3]);
    expect(listItems({ other: 1 })).toEqual([]);
    expect(listItems(null)).toEqual([]);
  });
});
