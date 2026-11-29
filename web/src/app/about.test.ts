import { describe, expect, it } from 'vitest';
import { buildInfo, checkHealth, type HealthFetcher } from './about';

/** Часы проверки: каждый вызов на 25 мс позже предыдущего. */
function ticking(): () => number {
  let t = 0;
  return () => (t += 25);
}

describe('about the application', () => {
  it('reports a healthy server with its response time', async () => {
    const paths: string[] = [];
    const fetcher: HealthFetcher = (url) => {
      paths.push(url);
      return Promise.resolve(new Response(JSON.stringify({ status: 'ok' }), { status: 200 }));
    };
    await expect(checkHealth(fetcher, ticking())).resolves.toMatchObject({ ok: true, ms: 25, detail: 'работает' });
    expect(paths).toEqual(['/healthz']);
  });

  it('reports error codes, unexpected bodies and no answer', async () => {
    const status = (code: number, body = '{}'): HealthFetcher => () => Promise.resolve(new Response(body, { status: code }));
    await expect(checkHealth(status(503), ticking())).resolves.toMatchObject({ ok: false, detail: 'сервер ответил кодом 503' });
    await expect(checkHealth(status(200, '<html>'), ticking())).resolves.toMatchObject({ ok: false, detail: 'неожиданный ответ сервера' });
    await expect(checkHealth(() => Promise.reject(new TypeError('Failed to fetch')), ticking())).resolves.toMatchObject({ ok: false, ms: 25 });
  });

  it('has no build constant outside a Vite build', () => {
    expect(buildInfo()).toEqual({ version: '', commit: '', builtAt: '' });
  });
});
