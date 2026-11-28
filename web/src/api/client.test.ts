import { describe, expect, it } from 'vitest';
import { ApiClient, ApiError, errorMessage, isMissingEndpoint, kindForStatus, validLatLon, type Fetcher } from './client';

interface Call {
  url: string;
  init: RequestInit | undefined;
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

  it('builds the stream address with key and cursor', () => {
    const c = new ApiClient('secret-key-value', '');
    expect(c.streamUrl({ protocol: 'https:', host: 'example.test' }, 'e1.5')).toBe('wss://example.test/api/v1/ws?api_key=secret-key-value&cursor=e1.5');
    expect(c.streamUrl({ protocol: 'http:', host: '127.0.0.1:4173' })).toBe('ws://127.0.0.1:4173/api/v1/ws?api_key=secret-key-value');
  });

  it('classifies statuses and coordinates', () => {
    expect([401, 403, 404, 400, 503, 500].map(kindForStatus)).toEqual(['unauthenticated', 'forbidden', 'not-found', 'bad-request', 'unavailable', 'server']);
    expect(validLatLon({ lat: 56, lon: 38 })).toBe(true);
    expect(validLatLon({ lat: 0, lon: 0 })).toBe(false);
    expect(validLatLon({ lat: 91, lon: 38 })).toBe(false);
    expect(validLatLon(null)).toBe(false);
  });
});
