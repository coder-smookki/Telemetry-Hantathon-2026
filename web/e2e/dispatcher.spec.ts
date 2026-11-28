/**
 * Сквозная проверка веб-клиента диспетчера против настоящего
 * transitlab-api с синтетическим планом и потоком симулятора (сценарий
 * two-deviations: рейс SYN-V1-01F получает два подтверждённых схода и
 * окончательный незачёт, остальные три рейса зачтены). Тайлы
 * OpenStreetMap в проверке подменяются пустым изображением, чтобы не
 * нагружать сервер тайлов.
 */
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { expect, test, type Page } from '@playwright/test';

/** Прозрачный PNG 1x1 вместо тайла подложки. */
const EMPTY_PNG = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII=', 'base64');

/** Значение переменной окружения, заданной global-setup. */
function env(name: string): string {
  const v = process.env[name];
  if (!v) {
    throw new Error(`${name} is not set by global setup`);
  }
  return v;
}

/** Ошибки страницы: исключения и сообщения консоли уровня error, кроме неудачных загрузок ресурсов (их проверяют сами тесты). */
function trackErrors(page: Page): string[] {
  const errors: string[] = [];
  page.on('pageerror', (err) => errors.push(`pageerror: ${err.message}`));
  page.on('console', (msg) => {
    if (msg.type() === 'error' && !msg.text().startsWith('Failed to load resource')) {
      errors.push(`console: ${msg.text()}`);
    }
  });
  return errors;
}

/** Сохраняет снимок страницы в каталог E2E_SCREENSHOTS, если он задан (для визуальной проверки). */
async function snapshot(page: Page, name: string): Promise<void> {
  const dir = process.env.E2E_SCREENSHOTS;
  if (dir) {
    await page.screenshot({ path: join(dir, `${name}.png`), fullPage: true });
  }
}

/** Вход с ключом key на стартовой странице. */
async function signIn(page: Page, key: string): Promise<void> {
  await page.goto('/');
  await page.getByLabel('Ключ доступа').fill(key);
  await page.getByRole('button', { name: 'Войти' }).click();
}

test.beforeEach(async ({ page }) => {
  await page.route('https://tile.openstreetmap.org/**', (route) => route.fulfill({ status: 200, contentType: 'image/png', body: EMPTY_PNG }));
});

test('sign-in rejects unknown keys and keys without read access', async ({ page }) => {
  const errors = trackErrors(page);
  await signIn(page, 'unknown-key-0123456789abcdef');
  await expect(page.getByRole('alert')).toContainText('Ключ не принят');
  await page.getByLabel('Ключ доступа').fill(env('E2E_INGEST_KEY'));
  await page.getByRole('button', { name: 'Войти' }).click();
  await expect(page.getByRole('alert')).toContainText('роль не даёт права');
  expect(errors).toEqual([]);
});

test('overview shows live counters, vehicles and trips that need attention', async ({ page }) => {
  const errors = trackErrors(page);
  await signIn(page, env('E2E_DISPATCHER_KEY'));
  await expect(page.getByRole('heading', { level: 1, name: 'Город в движении' })).toBeVisible();
  await expect(page.getByTestId('role-badge')).toHaveText('Диспетчер');
  await expect(page.locator('.freshness__label')).toHaveText('В реальном времени');
  const metrics = page.getByRole('group', { name: 'Сводка' });
  await expect(metrics.locator('.metric').filter({ hasText: 'Завершено' }).locator('.metric__value')).toHaveText('4');
  await expect(metrics.locator('.metric').filter({ hasText: 'Требуют внимания' }).locator('.metric__value')).toHaveText('1');
  await expect(page.getByTestId('vehicle-SYN-V1')).toBeVisible();
  await expect(page.getByTestId('vehicle-SYN-V2')).toBeVisible();
  const attention = page.getByRole('region', { name: 'Нужно внимание' });
  await expect(attention.getByRole('link', { name: /SYN-V1-01F/ })).toBeVisible();
  await expect(attention).toContainText('Незачёт');
  await expect(page.getByRole('region', { name: 'Карта положения ТС' })).toBeVisible();
  await expect(page.locator('.maplibregl-ctrl-attrib')).toContainText('OpenStreetMap contributors');
  await snapshot(page, 'overview-desktop');
  await page.setViewportSize({ width: 390, height: 844 });
  await snapshot(page, 'overview-phone');
  expect(errors).toEqual([]);
});

test('trip list filters by state and the trip card explains the verdict', async ({ page }) => {
  const errors = trackErrors(page);
  await signIn(page, env('E2E_DISPATCHER_KEY'));
  await expect(page.getByTestId('role-badge')).toHaveText('Диспетчер');
  await page.getByRole('navigation', { name: 'Основная навигация' }).getByRole('link', { name: 'Рейсы' }).click();
  await page.getByRole('button', { name: 'Завершены' }).click();
  const rows = page.locator('table.table--trips tbody tr');
  await expect(rows).toHaveCount(4);
  await page.getByLabel('Решение').selectOption('FAIL');
  await expect(rows).toHaveCount(1);
  await expect(rows.first()).toContainText('Незачёт');
  await expect(rows.first()).toContainText('Окончательный');
  await rows.first().getByRole('link', { name: 'SYN-V1-01F' }).click();

  await expect(page.getByRole('heading', { level: 1, name: 'Рейс SYN-V1-01F' })).toBeVisible();
  const verdict = page.getByRole('region', { name: 'Решение по рейсу' });
  await expect(verdict.locator('.verdict__label')).toHaveText('Незачёт');
  await expect(verdict).toContainText('Окончательное решение');
  const criteria = verdict.locator('.criteria__item');
  await expect(criteria.filter({ hasText: 'Контрольные пункты' })).toContainText('выполнен');
  await expect(criteria.filter({ hasText: 'Трасса' })).toContainText('не выполнен');
  await expect(verdict).toContainText('2 подтверждённых схода с маршрута');
  const deviations = page.getByRole('region', { name: 'Сходы с маршрута' });
  await expect(deviations.locator('tbody tr')).toHaveCount(2);
  const stops = page.getByRole('region', { name: 'Остановки и контрольные пункты' });
  await expect(stops.locator('tbody tr')).toHaveCount(16);
  await expect(stops).toContainText('В графике');
  const revisions = page.getByRole('region', { name: 'История ревизий' });
  await expect(revisions.locator('.revisions__item--current')).toContainText('текущая');
  await expect(revisions.locator('.revisions__item').first()).toContainText('Повод');
  await expect(revisions.locator('.revisions__item')).toHaveCount(5);
  await revisions.getByRole('button', { name: /Показать все ревизии/ }).click();
  await expect(revisions.locator('.revisions__item').nth(5)).toBeVisible();
  const evidence = page.getByRole('region', { name: 'Карта доказательств' });
  await expect(evidence.getByText(/геометрию маршрута|На карте \d+ из 2 участков схода/).first()).toBeVisible();
  await snapshot(page, 'trip-card-desktop');
  expect(errors).toEqual([]);
});

test('live position update arrives over the WebSocket stream', async ({ page, request }) => {
  const errors = trackErrors(page);
  await signIn(page, env('E2E_DISPATCHER_KEY'));
  const row = page.getByTestId('vehicle-SYN-V1');
  await expect(row).toBeVisible();
  const plan = JSON.parse(readFileSync(join(env('E2E_WORK_DIR'), 'plan.json'), 'utf8')) as { patterns: { shape: { lat: number; lon: number }[] }[] };
  const origin = plan.patterns[0]?.shape[0];
  if (!origin) {
    throw new Error('synthetic plan has no shape');
  }
  const at = new Date(Math.floor(Date.now() / 1000) * 1000);
  const res = await request.post(`${env('E2E_API_URL')}/api/v1/telemetry?source_id=sim`, {
    headers: { 'X-API-Key': env('E2E_INGEST_KEY') },
    data: [{ vehicle_id: 'SYN-V1', timestamp: at.toISOString(), latitude: origin.lat, longitude: origin.lon, speed_kmh: 20, course: 90 }],
  });
  expect(res.status()).toBe(202);
  const expected = new Intl.DateTimeFormat('ru-RU', { hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false, timeZone: 'Asia/Yekaterinburg' }).format(at);
  await expect(row).toContainText(expected);
  await expect(row).toContainText('На связи');
  expect(errors).toEqual([]);
});

test('overview opens full screen, read-only with large counters', async ({ page }) => {
  const errors = trackErrors(page);
  await signIn(page, env('E2E_DISPATCHER_KEY'));
  await expect(page.locator('.freshness__label')).toHaveText('В реальном времени');
  await expect(page.getByRole('navigation', { name: 'Основная навигация' }).getByRole('link', { name: 'Табло' })).toHaveCount(0);
  await page.getByRole('button', { name: 'Во весь экран' }).click();
  const board = page.getByRole('main', { name: 'Обзор во весь экран' });
  await expect(board).toBeVisible();
  await expect(board.locator('.board__metric--fail .board__value')).toHaveText('1');
  await expect(board.locator('.board__row')).toContainText(['SYN-V1-01F']);
  await expect(page.getByRole('navigation')).toHaveCount(0);
  await expect(board.getByRole('button')).toHaveCount(0);
  await snapshot(page, 'wallboard');
  expect(errors).toEqual([]);
});

test('offline state is shown and cleared, keyboard reaches the content', async ({ page, context }) => {
  const errors = trackErrors(page);
  await signIn(page, env('E2E_DISPATCHER_KEY'));
  await expect(page.locator('.freshness__label')).toHaveText('В реальном времени');
  await context.setOffline(true);
  await expect(page.locator('.freshness__label')).toHaveText('Нет сети');
  await context.setOffline(false);
  await expect(page.locator('.freshness__label')).toHaveText('В реальном времени');
  await page.keyboard.press('Tab');
  await expect(page.getByRole('link', { name: 'К содержимому' })).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page.locator('main#main')).toBeFocused();
  expect(errors).toEqual([]);
});
