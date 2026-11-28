/**
 * Подготовка сквозной проверки: сборка transitlab-api и transitlab-e2e из
 * product/, встроенный синтетический план симулятора, случайные ключи
 * ролей (диспетчер, руководитель, прежнее имя viewer, инженер данных,
 * приём телематики) во временном каталоге, запуск API на 127.0.0.1 и
 * доставка синтетического потока со сходами (сценарий two-deviations).
 * Телематику симулятор отправляет ключом приёма (-ingest-key), рейсы
 * завершает и читает ключом диспетчера (-key): после разделения ролей ни
 * у одной роли нет обоих прав. Затем подготовка ждёт, пока все рейсы
 * станут FINISHED. Данные заказчика не используются.
 */
import { spawn, execFileSync } from 'node:child_process';
import { createHash, randomBytes } from 'node:crypto';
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

/** Завершает рейсы плана запросом диспетчера и ждёт, пока все trips рейсов станут FINISHED. */
async function finishTrips(apiUrl: string, dispatcherKey: string, trips: number, timeoutMs: number): Promise<void> {
  const headers = { 'X-API-Key': dispatcherKey, 'Content-Type': 'application/json' };
  const deadline = Date.now() + timeoutMs;
  let finished = 0;
  while (Date.now() < deadline) {
    const adv = await fetch(`${apiUrl}/api/v1/lifecycle/advance`, { method: 'POST', headers, body: '{}' });
    if (!adv.ok) {
      throw new Error(`advance failed: HTTP ${String(adv.status)}`);
    }
    const res = await fetch(`${apiUrl}/api/v1/trips?lifecycle=FINISHED`, { headers });
    const page = (await res.json()) as { items?: unknown[] };
    finished = page.items?.length ?? 0;
    if (finished >= trips) {
      return;
    }
    await new Promise((r) => setTimeout(r, 250));
  }
  throw new Error(`only ${String(finished)} of ${String(trips)} trips finished`);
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
    manager: randomBytes(24).toString('hex'),
    dispatcher: randomBytes(24).toString('hex'),
    engineer: randomBytes(24).toString('hex'),
    ingest: randomBytes(24).toString('hex'),
  };
  const keysPath = join(work, 'keys.json');
  writeFileSync(
    keysPath,
    JSON.stringify({
      [keys.viewer]: { role: 'viewer', tenant_id: 'default', name: 'viewer-e2e' },
      [keys.manager]: { role: 'manager', tenant_id: 'default', name: 'manager-e2e' },
      [`sha256:${createHash('sha256').update(keys.dispatcher).digest('hex')}`]: { role: 'dispatcher', tenant_id: 'default', name: 'dispatcher-e2e' },
      [keys.engineer]: { role: 'engineer', tenant_id: 'default', name: 'engineer-e2e' },
      [keys.ingest]: { role: 'ingest', tenant_id: 'default', source_id: 'sim', devices: ['SYN-V*'], name: 'ingest-e2e' },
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
  process.env.E2E_WORK_DIR = work;
  process.env.E2E_API_PID = String(api.pid);
  await waitHealthy(`${apiUrl}/healthz`, 15_000);
  try {
    execFileSync(
      join(bin, 'transitlab-e2e'),
      [
        'sim',
        '-url',
        apiUrl,
        '-key',
        keys.dispatcher,
        '-ingest-key',
        keys.ingest,
        '-plan',
        plan,
        '-scenario',
        'two-deviations',
        '-seed',
        '7',
        '-out',
        join(work, 'sim.json'),
      ],
      { stdio: 'pipe' },
    );
  } catch (err) {
    const text = err instanceof Error && 'stderr' in err ? String((err as { stderr: unknown }).stderr) : String(err);
    throw new Error(`simulator stream failed: ${text}`, { cause: err });
  }
  await finishTrips(apiUrl, keys.dispatcher, 4, 30_000);
  process.env.E2E_API_URL = apiUrl;
  process.env.E2E_VIEWER_KEY = keys.viewer;
  process.env.E2E_MANAGER_KEY = keys.manager;
  process.env.E2E_DISPATCHER_KEY = keys.dispatcher;
  process.env.E2E_ENGINEER_KEY = keys.engineer;
  process.env.E2E_INGEST_KEY = keys.ingest;
}
