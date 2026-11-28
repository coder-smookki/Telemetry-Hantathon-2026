/**
 * Подготовка сквозной проверки: сборка transitlab-api и transitlab-e2e из
 * product/, встроенный синтетический план симулятора, случайные ключи
 * ролей viewer, dispatcher и ingest во временном каталоге, запуск API на
 * 127.0.0.1 и доставка синтетического потока со сходами (сценарий
 * two-deviations). Данные заказчика не используются.
 */
import { spawn, execFileSync } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { mkdtempSync, openSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

/** Ждёт ответа 200 по адресу url не дольше timeoutMs. */
async function waitHealthy(url: string, timeoutMs: number): Promise<void> {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    try {
      const res = await fetch(url);
      if (res.ok) {
        return;
      }
    } catch {
      await new Promise((r) => setTimeout(r, 100));
      continue;
    }
    await new Promise((r) => setTimeout(r, 100));
  }
  throw new Error(`transitlab-api did not become healthy at ${url}`);
}

export default async function globalSetup(): Promise<void> {
  const product = resolve(dirname(fileURLToPath(import.meta.url)), '../..');
  const work = mkdtempSync(join(tmpdir(), 'transitlab-web-e2e-'));
  const bin = join(work, 'bin');
  execFileSync('go', ['build', '-o', `${bin}/`, './cmd/transitlab-api', './internal/e2e/cmd/transitlab-e2e'], { cwd: product, stdio: 'inherit' });
  const plan = join(work, 'plan.json');
  execFileSync(join(bin, 'transitlab-e2e'), ['builtin-plan', '-vehicles', '2', '-round-trips', '1', '-out', plan], { stdio: 'inherit' });
  const keys = {
    viewer: randomBytes(24).toString('hex'),
    dispatcher: randomBytes(24).toString('hex'),
    ingest: randomBytes(24).toString('hex'),
  };
  const keysPath = join(work, 'keys.json');
  writeFileSync(
    keysPath,
    JSON.stringify({
      [keys.viewer]: { role: 'viewer', tenant_id: 'default' },
      [keys.dispatcher]: { role: 'dispatcher', tenant_id: 'default' },
      [keys.ingest]: { role: 'ingest', tenant_id: 'default', source_id: 'sim' },
    }),
    { mode: 0o600 },
  );
  const port = process.env.E2E_API_PORT ?? '18091';
  const apiUrl = `http://127.0.0.1:${port}`;
  const log = openSync(join(work, 'api.log'), 'a');
  const api = spawn(join(bin, 'transitlab-api'), ['-listen', `127.0.0.1:${port}`, '-keys', keysPath, '-plan', plan, '-threshold', '100', '-hold', '15'], {
    stdio: ['ignore', log, log],
    detached: false,
  });
  if (api.pid === undefined) {
    throw new Error('transitlab-api did not start');
  }
  await waitHealthy(`${apiUrl}/healthz`, 15_000);
  execFileSync(
    join(bin, 'transitlab-e2e'),
    ['sim', '-url', apiUrl, '-key', keys.dispatcher, '-plan', plan, '-scenario', 'two-deviations', '-seed', '7', '-out', join(work, 'sim.json')],
    { stdio: 'inherit' },
  );
  process.env.E2E_WORK_DIR = work;
  process.env.E2E_API_PID = String(api.pid);
  process.env.E2E_API_URL = apiUrl;
  process.env.E2E_VIEWER_KEY = keys.viewer;
  process.env.E2E_DISPATCHER_KEY = keys.dispatcher;
  process.env.E2E_INGEST_KEY = keys.ingest;
}
