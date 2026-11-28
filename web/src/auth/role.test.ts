import { describe, expect, it } from 'vitest';
import { ApiClient, type Fetcher } from '../api/client';
import { capabilitiesFor, detectRole, homeRoute, uiRole } from './role';

/** Сервер-заглушка: ответ по пути запроса; неизвестный путь - 404 NOT_FOUND (маршрута нет). */
function server(routes: Record<string, number | { status: number; body: unknown }>): { fetcher: Fetcher; paths: string[] } {
  const paths: string[] = [];
  const fetcher: Fetcher = (url) => {
    const path = url.split('?')[0] ?? url;
    paths.push(path);
    const r = routes[path];
    if (r === undefined) {
      return Promise.resolve(new Response(JSON.stringify({ code: 'NOT_FOUND', message: 'route not found' }), { status: 404 }));
    }
    const { status, body } = typeof r === 'number' ? { status: r, body: status200(r) } : r;
    return Promise.resolve(new Response(JSON.stringify(body), { status }));
  };
  return { fetcher, paths };
}

/** Тело ответа по статусу: пустой список при 200, иначе ошибка FORBIDDEN. */
function status200(status: number): unknown {
  return status === 200 ? { items: [] } : { code: status === 401 ? 'UNAUTHENTICATED' : 'FORBIDDEN', message: 'denied' };
}

const client = (f: Fetcher) => new ApiClient('key-value-123456', '', f);

describe('role and capabilities', () => {
  it('maps server roles to interface roles, viewer is the manager alias', () => {
    expect(uiRole('dispatcher')).toBe('dispatcher');
    expect(uiRole('engineer')).toBe('engineer');
    expect(uiRole('manager')).toBe('manager');
    expect(uiRole('viewer')).toBe('manager');
    expect(uiRole('something-new')).toBe('manager');
  });

  it('gives manual decisions and zones only to the dispatcher and recompute only to the engineer', () => {
    const d = capabilitiesFor('dispatcher');
    const m = capabilitiesFor('manager');
    const e = capabilitiesFor('engineer');
    expect([d.decide, m.decide, e.decide]).toEqual([true, false, false]);
    expect([d.zones, m.zones, e.zones]).toEqual([true, false, false]);
    expect([d.recompute, m.recompute, e.recompute]).toEqual([false, false, true]);
    expect([d.summary, m.summary, e.summary]).toEqual([true, true, false]);
    expect([d.audit, m.audit, e.audit]).toEqual([true, false, true]);
    expect(m.label).toBe('Руководитель');
    expect(homeRoute('manager')).toBe('summary');
    expect(homeRoute('dispatcher')).toBe('overview');
  });

  it('uses GET /api/v1/me when the server has it', async () => {
    const s = server({ '/api/v1/me': { status: 200, body: { role: 'engineer', tenant_id: 'default' } } });
    await expect(detectRole(client(s.fetcher))).resolves.toBe('engineer');
    expect(s.paths).toEqual(['/api/v1/me']);
  });

  it('maps ingest and roles the server does not have to read-only access', async () => {
    expect(uiRole('ingest')).toBe('manager');
    expect(uiRole('controller')).toBe('manager');
    expect(uiRole('admin')).toBe('manager');
    const s = server({ '/api/v1/me': { status: 200, body: { role: 'dispatcher', tenant_id: 'default' } } });
    await expect(detectRole(client(s.fetcher))).resolves.toBe('dispatcher');
    expect(s.paths).toEqual(['/api/v1/me']);
  });

  it('does not guess a role when the key is rejected or the network is down', async () => {
    await expect(detectRole(client(server({ '/api/v1/me': 401 }).fetcher))).rejects.toMatchObject({ kind: 'unauthenticated' });
    await expect(detectRole(client(() => Promise.reject(new TypeError('Failed to fetch'))))).rejects.toMatchObject({ kind: 'offline' });
  });
});
