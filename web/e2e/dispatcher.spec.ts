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

/** Ждёт работающего потока изменений и измеренной задержки до сервера в индикаторе связи верхней полосы. */
async function expectLive(page: Page): Promise<void> {
  const conn = page.locator('.topbar .conn');
  await expect(conn).toHaveAttribute('data-stream', 'up');
  await expect(conn.getByRole('button', { name: /^Задержка до сервера .+ мс/ })).toBeVisible();
}

test.beforeEach(async ({ page }) => {
  await page.route('https://tile.openstreetmap.org/**', (route) => route.fulfill({ status: 200, contentType: 'image/png', body: EMPTY_PNG }));
});

test('sign-in rejects unknown keys and keys without read access', async ({ page }) => {
  const errors = trackErrors(page);
  await signIn(page, 'unknown-key-0123456789abcdef');
  await expect(page.getByRole('alert')).toContainText('Ключ не найден');
  await page.getByLabel('Ключ доступа').fill(env('E2E_INGEST_KEY'));
  await page.getByRole('button', { name: 'Войти' }).click();
  await expect(page.getByRole('alert')).toContainText('Роль не назначена');
  expect(errors).toEqual([]);
});

test('overview shows live counters, vehicles and trips that need attention', async ({ page }) => {
  const errors = trackErrors(page);
  await signIn(page, env('E2E_DISPATCHER_KEY'));
  await expect(page.getByRole('heading', { level: 1, name: 'Город в движении' })).toBeVisible();
  await expect(page.getByTestId('role-badge')).toHaveText('Диспетчер');
  await expectLive(page);
  const metrics = page.getByRole('group', { name: 'Сводка' });
  await expect(metrics.locator('.metric').filter({ hasText: 'Завершено' }).locator('.metric__value')).toHaveText('4');
  await expect(metrics.locator('.metric').filter({ hasText: 'Требуют внимания' }).locator('.metric__value')).toHaveText('1');
  const attention = page.getByRole('region', { name: 'Требуют внимания' });
  await expect(attention.getByRole('link', { name: /SYN-V1/ }).first()).toBeVisible();
  await expect(attention).toContainText('Сход с маршрута');
  await expect(page.getByRole('region', { name: 'Карта положения ТС' })).toBeVisible();
  await page.getByRole('button', { name: 'Список' }).click();
  await expect(page.getByTestId('vehicle-SYN-V1')).toBeVisible();
  await expect(page.getByTestId('vehicle-SYN-V2')).toBeVisible();
  await page.getByRole('button', { name: 'Карта' }).click();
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
  await page.getByRole('button', { name: /^Завершены/ }).click();
  const rows = page.locator('table.table--trips tbody tr');
  await expect(rows).toHaveCount(4);
  await page.getByLabel('Решение').selectOption('FAIL');
  await expect(rows).toHaveCount(1);
  await expect(rows.first()).toContainText('Незачёт');
  await rows.first().getByRole('link', { name: /SYN-V1-01F/ }).first().click();

  await expect(page.getByRole('heading', { level: 1, name: /^Рейс / })).toBeVisible();
  await expect(page.locator('.page-head__subtitle')).toContainText('SYN-V1-01F');
  const verdict = page.getByRole('region', { name: 'Решение по рейсу' });
  await expect(verdict.locator('.verdict__label')).toHaveText('Незачёт');
  await expect(verdict).toContainText('окончательный');
  const criteria = verdict.locator('.criteria__item');
  await expect(criteria.filter({ hasText: 'A · КП' })).toContainText('выполнен');
  await expect(criteria.filter({ hasText: 'C · Трасса' })).toContainText('не выполнен');
  await expect(verdict).toContainText('2 подтверждённых схода с маршрута');
  const deviations = page.getByRole('region', { name: /Сходы рейса/ });
  await expect(deviations.locator('.attention__item').filter({ hasText: 'Сход №' })).toHaveCount(2);
  await expect(page.getByRole('region', { name: 'Карта рейса' }).getByText(/трассу маршрута|План/).first()).toBeVisible();
  await verdict.getByRole('button', { name: /История решения/ }).click();
  const history = page.getByRole('dialog', { name: 'История решения' });
  await expect(history.locator('.revisions__item--current')).toContainText('текущая');
  await expect(history.locator('.revisions__item').first()).toContainText('Повод');
  await page.keyboard.press('Escape');
  await snapshot(page, 'trip-card-desktop');
  await page.getByRole('link', { name: 'Остановки и зачёт' }).click();
  const stops = page.getByRole('region', { name: 'Остановки · план и факт' });
  await expect(stops.locator('.stop')).toHaveCount(16);
  await expect(stops).toContainText('Вовремя');
  expect(errors).toEqual([]);
});

test('live position update arrives over the WebSocket stream', async ({ page, request }) => {
  const errors = trackErrors(page);
  await signIn(page, env('E2E_DISPATCHER_KEY'));
  await page.getByRole('button', { name: 'Список' }).click();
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

/** Виды виджетов табло по порядку. */
function boardKinds(page: Page): Promise<string[]> {
  return page.locator('.wb-cell').evaluateAll((els) => els.map((e) => (e instanceof HTMLElement ? (e.dataset.kind ?? '') : '')));
}

/** Страница помещается в окно без прокрутки по обеим осям. */
async function fitsViewport(page: Page): Promise<boolean> {
  return page.evaluate(() => document.documentElement.scrollHeight <= window.innerHeight && document.documentElement.scrollWidth <= window.innerWidth);
}

test('overview opens the full-screen board: read-only widgets with live counters and the attention list', async ({ page }) => {
  const errors = trackErrors(page);
  await signIn(page, env('E2E_DISPATCHER_KEY'));
  await expectLive(page);
  await expect(page.getByRole('navigation', { name: 'Основная навигация' }).getByRole('link', { name: 'Табло' })).toHaveCount(0);
  await page.getByRole('button', { name: 'Во весь экран' }).click();
  const board = page.getByRole('main', { name: 'Обзор во весь экран' });
  await expect(board).toBeVisible();
  await expect(board.locator('[data-kind="kpi-failing"] .wb-kpi__value')).toHaveText('1');
  await expect(board.locator('[data-kind="kpi-passed"] .wb-kpi__value')).toHaveText('3/4');
  await expect(board.locator('[data-kind="clock"]')).toContainText(/\d{2}:\d{2}/);
  const conn = board.locator('.wb-head .conn--dark.conn--compact');
  await expect(conn).toHaveCount(1);
  await expect(conn).toHaveAttribute('data-stream', 'up');
  const boardPill = conn.getByRole('button', { name: /^Задержка до сервера .+ мс, связь в норме\. Открыть статистику связи$/ });
  await expect(boardPill).toHaveText(/^<?\d+(,\d)? мс$/);
  await expect(conn.locator('.conn__dot--ok')).toHaveCount(1);
  await expect(board.locator('.wb-head .wb-fresh')).toHaveCount(0);
  const attention = board.locator('[data-kind="list-attention"]');
  await expect(attention).toContainText('SYN-V1-01F');
  await expect(attention).toContainText(/сход с маршрута/i);
  await expect(board.locator('[data-kind="map"]')).toContainText('Трассы маршрутов');
  await expect(board.locator('[data-kind="map"]')).not.toContainText('сервер не отдаёт');
  await expect(page.getByRole('navigation')).toHaveCount(0);
  await expect(board.getByRole('button', { name: 'Настроить' })).toBeVisible();
  await expect(board.locator('.wb-edit')).toHaveCount(0);
  await expect(board.getByRole('button', { name: /Убрать виджет|Зачесть|Ручной|Пересчитать/ })).toHaveCount(0);
  await expect(attention.getByRole('link')).toHaveCount(0);
  await boardPill.click();
  const panel = page.getByRole('dialog', { name: 'Связь с сервером' });
  await expect(panel).toBeVisible();
  await expect(panel.locator('.conn-bar')).toHaveCount(60);
  expect(await panel.evaluate((el) => el.getBoundingClientRect().left >= 0 && el.getBoundingClientRect().right <= window.innerWidth)).toBe(true);
  await page.keyboard.press('Escape');
  await expect(panel).toBeHidden();
  await expect(board).toBeVisible();
  await expect(boardPill).toBeFocused();
  expect(await fitsViewport(page)).toBe(true);
  await page.setViewportSize({ width: 1920, height: 1080 });
  await expect.poll(() => fitsViewport(page)).toBe(true);
  await snapshot(page, 'wallboard');
  expect(errors).toEqual([]);
});

test('board is configured by keyboard and drag and drop, saved on the device, reset to a preset and left with Esc', async ({ page }) => {
  const errors = trackErrors(page);
  await signIn(page, env('E2E_DISPATCHER_KEY'));
  await expect(page.getByRole('heading', { level: 1, name: 'Город в движении' })).toBeVisible();
  await page.goto('/#/board');
  const board = page.getByRole('main', { name: 'Обзор во весь экран' });
  await expect(board.locator('[data-kind="kpi-failing"] .wb-kpi__value')).toHaveText('1');
  const defaults = await boardKinds(page);
  expect(defaults).toEqual(['clock', 'kpi-in-progress', 'kpi-failing', 'kpi-decisions', 'map', 'list-attention', 'chart-hours', 'kpi-passed', 'kpi-stale']);

  await board.getByRole('button', { name: 'Настроить' }).focus();
  await page.keyboard.press('Enter');
  await expect(board.getByRole('heading', { level: 1, name: 'Настройка табло' })).toBeVisible();
  await expect(board.getByRole('button', { name: 'Добавить виджет' })).toBeFocused();

  const clock = board.locator('[data-kind="clock"]');
  const box = await clock.boundingBox();
  await board.locator('[data-kind="kpi-stale"]').dragTo(clock, { targetPosition: { x: 8, y: (box?.height ?? 100) / 2 } });
  await expect.poll(async () => (await boardKinds(page)).slice(0, 2)).toEqual(['kpi-stale', 'clock']);
  const later = board.getByRole('button', { name: 'Переместить «ТС без свежих данных» позже' });
  await later.focus();
  await page.keyboard.press('Enter');
  await expect.poll(async () => (await boardKinds(page)).slice(0, 2)).toEqual(['clock', 'kpi-stale']);
  await expect(later).toBeFocused();

  const map = board.locator('[data-kind="map"]');
  await map.getByRole('button', { name: 'Размер 1x1' }).click();
  await expect(map).toHaveClass(/wb-cell--1x1/);

  await board.getByRole('button', { name: 'Добавить виджет' }).click();
  const catalog = page.getByRole('dialog', { name: 'Добавить виджет' });
  await catalog.getByRole('button', { name: 'Добавить «Последние события»' }).click();
  await expect(catalog.getByRole('button', { name: '«Последние события» уже на табло' })).toBeVisible();
  await catalog.getByRole('button', { name: 'Добавить «Опоздания по маршрутам»' }).click();
  await catalog.getByRole('button', { name: 'Добавить «Сходы за последние 2 часа»' }).click();
  await page.keyboard.press('Escape');
  await expect(catalog).toBeHidden();
  await expect(board.getByRole('heading', { level: 1, name: 'Настройка табло' })).toBeVisible();

  await board.getByRole('button', { name: 'Убрать виджет «Рейсы по часам»' }).click();
  await expect(board.locator('[data-kind="chart-hours"]')).toHaveCount(0);
  await board.getByRole('button', { name: 'Вернуть' }).click();
  await expect(board.locator('[data-kind="chart-hours"]')).toHaveCount(1);

  await page.keyboard.press('Escape');
  await expect(board.getByRole('button', { name: 'Настроить' })).toBeFocused();
  await expect(board.locator('.wb-edit')).toHaveCount(0);
  await expect(board.locator('[data-kind="list-events"]')).toContainText('Очередь событий недоступна');
  await expect(board.locator('[data-kind="chart-recent"]')).toContainText('Сходы за 2 часа');
  await expect(board.locator('[data-kind="chart-delays"]')).toContainText('Опоздания по маршрутам');
  await snapshot(page, 'wallboard-custom');

  const saved = await boardKinds(page);
  await page.reload();
  await expect(board.locator('.wb-cell')).toHaveCount(saved.length);
  expect(await boardKinds(page)).toEqual(saved);
  await expect(board.locator('[data-kind="map"]')).toHaveClass(/wb-cell--1x1/);

  await board.getByRole('button', { name: 'Настроить' }).click();
  await board.getByRole('button', { name: 'Сбросить' }).click();
  expect(await boardKinds(page)).toEqual(defaults);
  await board.getByLabel('Набор').selectOption('manager');
  await expect(board.locator('[data-kind="chart-decisions"]')).toHaveCount(1);
  await board.getByRole('button', { name: 'Готово' }).click();
  await expect(board.locator('[data-kind="chart-decisions"]')).toContainText('Незачёт');
  await expect(board.locator('[data-kind="chart-deviations"]')).toContainText('Сходы по маршрутам');
  await snapshot(page, 'wallboard-manager');

  await page.evaluate(() => {
    window.localStorage.setItem('transitlab.wallboard.v1', '{"version":1,"preset":"dispatcher","items":"broken"}');
  });
  await page.reload();
  await expect(board.locator('.wb-cell')).toHaveCount(defaults.length);
  expect(await boardKinds(page)).toEqual(defaults);
  await page.keyboard.press('Escape');
  await expect(page.getByRole('heading', { level: 1, name: 'Город в движении' })).toBeVisible();
  expect(errors).toEqual([]);
});

test('offline state is shown and cleared, keyboard reaches the content', async ({ page, context }) => {
  const errors = trackErrors(page);
  await signIn(page, env('E2E_DISPATCHER_KEY'));
  await expectLive(page);
  await context.setOffline(true);
  await expect(page.locator('.topbar .conn').getByRole('button', { name: /^Нет связи с сервером: устройство не в сети/ })).toBeVisible();
  await expect(page.locator('.topbar .conn__pill')).toContainText('нет связи');
  await context.setOffline(false);
  await expectLive(page);
  await page.keyboard.press('Tab');
  await expect(page.getByRole('link', { name: 'К содержимому' })).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page.locator('main#main')).toBeFocused();
  expect(errors).toEqual([]);
});

test('connection status shows the server delay and the history of the last hour', async ({ page }) => {
  const errors = trackErrors(page);
  await signIn(page, env('E2E_DISPATCHER_KEY'));
  await expectLive(page);
  const pill = page.locator('.topbar .conn__pill');
  await expect(pill).toHaveAccessibleName(/^Задержка до сервера .+ мс, связь в норме\. Открыть статистику связи$/);
  await expect(pill).toContainText(/\d мс$/);
  await pill.click();
  const panel = page.getByRole('dialog', { name: 'Связь с сервером' });
  await expect(panel).toBeVisible();
  const bars = panel.locator('.conn-bar');
  await expect(bars).toHaveCount(60);
  await expect(bars.first()).toHaveClass(/conn-bar--empty/);
  await expect(bars.last()).toHaveClass(/conn-bar--ok/);
  await bars.last().focus();
  await expect(panel.locator('.conn-tip')).toContainText(/^\d\d:\d\d-\d\d:\d\d · Всё в порядке, задержка .+ мс$/);
  await page.keyboard.press('ArrowLeft');
  await expect(bars.nth(58)).toBeFocused();
  await page.keyboard.press('End');
  await expect(bars.last()).toBeFocused();
  await snapshot(page, 'connection-panel');
  await page.keyboard.press('Escape');
  await expect(panel).toBeHidden();
  await expect(pill).toBeFocused();
  await page.route('**/healthz', (route) => route.abort());
  await expect(page.locator('.topbar .conn').getByRole('button', { name: /^Нет связи с сервером/ })).toBeVisible();
  await page.unroute('**/healthz');
  await expectLive(page);
  await pill.click();
  await expect(panel.locator('.conn-bar--warn, .conn-bar--bad')).not.toHaveCount(0);
  await page.mouse.click(4, 4);
  await expect(panel).toBeHidden();
  expect(errors).toEqual([]);
});
