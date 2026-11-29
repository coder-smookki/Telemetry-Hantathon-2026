/**
 * Сведения раздела «О приложении»: версия и сборка веб-клиента
 * (подставляются Vite при сборке) и проверка сервера API запросом
 * GET /healthz того же адреса со временем ответа.
 */

/** Сборка веб-клиента: версия пакета, короткий хеш коммита и время сборки (ISO 8601). */
export interface BuildInfo {
  version: string;
  commit: string;
  builtAt: string;
}

/** Результат проверки сервера API: работает ли он, время ответа, момент проверки и пояснение. */
export interface Health {
  ok: boolean;
  ms: number;
  at: number;
  detail: string;
}

/** Сборка этого клиента; без константы сборки (модульные тесты) - пустые сведения. */
export function buildInfo(): BuildInfo {
  return typeof __TRANSITLAB_BUILD__ === 'undefined' ? { version: '', commit: '', builtAt: '' } : __TRANSITLAB_BUILD__;
}

/** Функция HTTP-запроса проверки; в тестах подменяется. */
export type HealthFetcher = (input: string, init?: RequestInit) => Promise<Response>;

/** Проверяет сервер API: ответ 200 с телом {"status": "ok"} на GET /healthz означает, что сервер работает. */
export async function checkHealth(fetcher: HealthFetcher = (input, init) => fetch(input, init), clock: () => number = () => performance.now()): Promise<Health> {
  const started = clock();
  const at = Date.now();
  const elapsed = () => Math.max(0, Math.round(clock() - started));
  try {
    const res = await fetcher('/healthz', { cache: 'no-store', headers: { Accept: 'application/json' } });
    const ms = elapsed();
    if (!res.ok) {
      return { ok: false, ms, at, detail: `сервер ответил кодом ${String(res.status)}` };
    }
    const body: unknown = await res.json().catch(() => null);
    const ok = typeof body === 'object' && body !== null && 'status' in body && body.status === 'ok';
    return { ok, ms, at, detail: ok ? 'работает' : 'неожиданный ответ сервера' };
  } catch {
    return { ok: false, ms: elapsed(), at, detail: 'нет ответа: сервер недоступен или нет сети' };
  }
}
