/**
 * Сквозная проверка ролей против настоящего transitlab-api с
 * синтетическим планом: ручной зачёт диспетчера с обязательной причиной,
 * история решения (кто, когда, почему) и отмена; журнал действий; зона
 * помех ГЛОНАСС/GPS с ошибкой удаления во всплывающем уведомлении поверх
 * диалога; руководитель видит сводку за день без кнопок решения, рейсы и
 * сводку за период из нескольких дней; инженер данных пересчитывает рейс;
 * настройки и профиль из рейла и из «Ещё» на телефоне. Запускается после
 * dispatcher.spec.ts: ручное решение отменяется в конце, чтобы рейс
 * вернулся к автоматическому незачёту.
 */
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { expect, test, type Page } from '@playwright/test';

/** Прозрачный PNG 1x1 вместо тайла подложки. */
const EMPTY_PNG = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII=', 'base64');

/** Рейс со сходами в сценарии two-deviations. */
const FAILED_TRIP = 'SYN-V1-01F';

/** Значение переменной окружения, заданной global-setup. */
function env(name: string): string {
  const v = process.env[name];
  if (!v) {
    throw new Error(`${name} is not set by global setup`);
  }
  return v;
}

/** Ошибки страницы: исключения и сообщения консоли уровня error, кроме неудачных загрузок ресурсов. */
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

/** Сохраняет снимок страницы в каталог E2E_SCREENSHOTS, если он задан. */
async function snapshot(page: Page, name: string): Promise<void> {
  const dir = process.env.E2E_SCREENSHOTS;
  if (dir) {
    await page.screenshot({ path: join(dir, `${name}.png`), fullPage: true });
  }
}

/** Вход с ключом key. */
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

/** Дата обслуживания синтетического плана (план в UTC). */
function planDate(): string {
  const plan = JSON.parse(readFileSync(join(env('E2E_WORK_DIR'), 'plan.json'), 'utf8')) as { trips: { planned_start: string }[] };
  const first = plan.trips[0]?.planned_start;
  if (!first) {
    throw new Error('synthetic plan has no trips');
  }
  return first.slice(0, 10);
}

test.beforeEach(async ({ page }) => {
  await page.route('https://tile.openstreetmap.org/**', (route) => route.fulfill({ status: 200, contentType: 'image/png', body: EMPTY_PNG }));
});

test('dispatcher credits a failed trip manually with a reason, sees who decided and revokes it', async ({ page }) => {
  const errors = trackErrors(page);
  await signIn(page, env('E2E_DISPATCHER_KEY'));
  await expect(page.getByTestId('role-badge')).toHaveText('Диспетчер');
  await page.goto(`/#/trips/${FAILED_TRIP}`);
  const verdict = page.getByRole('region', { name: 'Решение по рейсу' });
  await expect(verdict.locator('.verdict__label')).toHaveText('Незачёт');
  const actions = page.getByRole('region', { name: 'Действия по рейсу' });
  await expect(actions.getByRole('button', { name: 'Пересчитать' })).toHaveCount(0);

  await actions.getByRole('button', { name: 'Связаться с водителем' }).click();
  await expect(actions).toContainText('Контакт водителя не задан в плане рейса');

  await actions.getByRole('link', { name: 'Ручной зачёт' }).click();
  await expect(page.getByRole('heading', { level: 1, name: /^Ручной зачёт · рейс/ })).toBeVisible();
  const form = page.getByRole('region', { name: 'Новое решение' });
  await expect(form.getByRole('button', { name: 'Сохранить ручной зачёт' })).toBeDisabled();
  const reason = 'Объезд согласован: ДТП или дорожные работы';
  await form.getByLabel('Причина (обязательно)').selectOption(reason);
  await form.getByLabel('Комментарий').fill('дорожные работы на участке');
  await expect(form).toContainText('/ 500');
  await snapshot(page, 'manual-decision-screen');
  await form.getByRole('button', { name: 'Сохранить ручной зачёт' }).click();
  await expect(page.getByRole('region', { name: 'Решение по рейсу' })).toBeVisible();

  await expect(verdict.locator('.verdict__label')).toHaveText('Ручной зачёт');
  const manual = verdict.getByLabel('Ручное решение диспетчера');
  await expect(manual).toContainText(reason);
  await expect(manual).toContainText('dispatcher-e2e');
  await expect(manual).toContainText('Автоматическое решение: Незачёт');
  await verdict.getByRole('button', { name: /История решения/ }).click();
  const revisions = page.getByRole('dialog', { name: 'История решения' });
  const current = revisions.locator('.revisions__item--current');
  await expect(current).toContainText('Ручной зачёт');
  await expect(current).toContainText('Ручное решение:');
  await expect(current).toContainText(reason);
  await page.keyboard.press('Escape');
  await expect(actions.getByRole('link', { name: 'Ручной зачёт' })).toHaveCount(0);
  await snapshot(page, 'manual-decision-card');

  await actions.getByRole('button', { name: 'Отменить ручное решение' }).click();
  const revoke = page.getByRole('dialog', { name: 'Отменить ручное решение?' });
  await revoke.getByRole('button', { name: 'Отменить решение' }).click();
  await expect(revoke).toBeHidden();
  await expect(verdict.locator('.verdict__label')).toHaveText('Незачёт');
  await expect(actions.getByRole('link', { name: 'Ручной зачёт' })).toBeVisible();
  await verdict.getByRole('button', { name: /История решения/ }).click();
  await expect(revisions.locator('.revisions__item--manual').first()).toContainText(reason);
  await page.keyboard.press('Escape');

  await page.getByRole('navigation', { name: 'Основная навигация' }).getByRole('link', { name: 'Журнал' }).click();
  const log = page.getByRole('region', { name: 'История изменений' });
  await expect(log.locator('tbody tr').filter({ hasText: 'Отмена ручного решения' })).toHaveCount(1);
  await expect(log.locator('tbody tr').filter({ hasText: 'Ручное решение' }).filter({ hasText: reason })).toHaveCount(1);
  expect(errors).toEqual([]);
});

test('dispatcher creates and deletes an interference zone', async ({ page }) => {
  const errors = trackErrors(page);
  await signIn(page, env('E2E_DISPATCHER_KEY'));
  await page.getByRole('navigation', { name: 'Основная навигация' }).getByRole('link', { name: 'Помехи' }).click();
  await expect(page.getByRole('heading', { level: 1, name: 'Зоны помех ГЛОНАСС/GPS' })).toBeVisible();
  const form = page.getByRole('region', { name: 'Новая зона' });
  await form.getByRole('button', { name: 'Создать зону' }).click();
  await expect(form).toContainText('Укажите центр зоны');
  await form.getByLabel('Широта центра').fill('10.5');
  await form.getByLabel('Долгота центра').fill('10.5');
  await form.getByLabel('Радиус, м').fill('800');
  await form.getByRole('button', { name: 'Глушение ГЛОНАСС/GPS в районе аэропорта' }).click();
  await form.getByRole('button', { name: 'Создать зону' }).click();
  await expect(page.getByRole('status').filter({ hasText: 'Зона помех создана' })).toBeVisible();
  const list = page.getByRole('region', { name: 'Зоны', exact: true });
  const row = list.locator('tbody tr').filter({ hasText: 'Глушение ГЛОНАСС/GPS в районе аэропорта' });
  await expect(row).toHaveCount(1);
  await expect(row).toContainText('dispatcher-e2e');
  await snapshot(page, 'zones');
  await row.getByRole('button', { name: 'Удалить' }).click();
  const dialog = page.getByRole('dialog', { name: 'Удалить зону помех?' });
  await page.route('**/api/v1/zones/*', (route) => (route.request().method() === 'DELETE' ? route.fulfill({ status: 503, contentType: 'application/json', body: '{"code":"INTERNAL","message":"test"}' }) : route.fallback()));
  await dialog.getByRole('button', { name: 'Удалить зону' }).click();
  await expect(dialog.getByRole('alert')).toContainText('Зона помех не удалена');
  await expect(dialog).toBeVisible();
  await page.unroute('**/api/v1/zones/*');
  await dialog.getByRole('button', { name: 'Удалить зону' }).click();
  await expect(row).toHaveCount(0);
  await expect(page.getByRole('status').filter({ hasText: 'Зона помех удалена' })).toBeVisible();
  expect(errors).toEqual([]);
});

test('manager sees the day summary and trips without decision buttons', async ({ page }) => {
  const errors = trackErrors(page);
  await signIn(page, env('E2E_MANAGER_KEY'));
  await expect(page.getByTestId('role-badge')).toHaveText('Руководитель');
  await expect(page.getByRole('heading', { level: 1, name: 'Работа парка' })).toBeVisible();
  await page.goto(`/#/summary?date=${planDate()}`);
  const metrics = page.getByRole('group', { name: 'Сводка за день' });
  await expect(metrics.locator('.metric').filter({ hasText: 'Рейсов' }).first().locator('.metric__value')).toHaveText('4');
  await expect(metrics.locator('.metric').filter({ hasText: 'Не зачтено' }).locator('.metric__value')).toHaveText('1');
  await expect(page.getByRole('region', { name: 'По маршрутам' }).locator('tbody tr')).toHaveCount(1);
  await snapshot(page, 'manager-summary');
  const nav = page.getByRole('navigation', { name: 'Основная навигация' });
  await expect(nav.getByRole('link', { name: 'Помехи' })).toHaveCount(0);
  await expect(nav.getByRole('link', { name: 'Журнал' })).toHaveCount(0);
  await page.goto(`/#/trips/${FAILED_TRIP}`);
  await expect(page.getByRole('region', { name: 'Решение по рейсу' }).locator('.verdict__label')).toHaveText('Незачёт');
  const actions = page.getByRole('region', { name: 'Действия по рейсу' });
  await expect(actions.getByRole('button', { name: /Ручной/ })).toHaveCount(0);
  await expect(actions.getByRole('link', { name: /Ручной/ })).toHaveCount(0);
  await expect(actions.getByRole('button', { name: 'Пересчитать' })).toHaveCount(0);
  await page.goto('/#/zones');
  await expect(page.getByText('Раздел недоступен')).toBeVisible();
  expect(errors).toEqual([]);
});

test('trips and the summary follow the chosen period, summing the days of the period', async ({ page }) => {
  const errors = trackErrors(page);
  const day = planDate();
  const shift = (d: string, n: number) => new Date(Date.parse(`${d}T00:00:00Z`) + n * 86_400_000).toISOString().slice(0, 10);
  // Часы браузера - через двое суток после даты плана: на «сегодня» рейсов нет при любой дате запуска.
  await page.clock.setFixedTime(new Date(`${shift(day, 2)}T12:00:00Z`));
  await signIn(page, env('E2E_MANAGER_KEY'));
  await expect(page.getByRole('heading', { level: 1, name: 'Работа парка' })).toBeVisible();
  await page.goto('/#/trips');
  await expect(page.getByText('поэтому показаны все дни плана')).toBeVisible();
  await expect(page.locator('table.table--trips tbody tr')).toHaveCount(4);
  await page.getByLabel('Период', { exact: true }).selectOption('');
  await expect(page).toHaveURL(/period=today/);
  await expect(page.getByText('За период рейсов нет')).toBeVisible();
  await page.goto(`/#/trips?period=custom&from=${shift(day, -1)}&to=${shift(day, 1)}`);
  await expect(page.locator('table.table--trips tbody tr')).toHaveCount(4);
  await expect(page.getByLabel('Начало периода')).toHaveValue(shift(day, -1));
  await page.goto(`/#/trips?period=custom&from=${shift(day, 1)}&to=${shift(day, 2)}`);
  await expect(page.getByText('За период рейсов нет')).toBeVisible();
  await page.goto(`/#/trips?period=custom&from=${shift(day, -1)}&to=${shift(day, 1)}`);
  await page.getByRole('link', { name: 'Сводка за период' }).click();
  const metrics = page.getByRole('group', { name: 'Сводка за период' });
  const value = (label: string) => metrics.locator('.metric').filter({ has: page.locator('.metric__label', { hasText: new RegExp(`^${label}$`) }) }).locator('.metric__value');
  await expect(value('Рейсов')).toHaveText('4');
  await expect(value('Не зачтено')).toHaveText('1');
  await expect(value('Зачтено')).toHaveText('3');
  await expect(value('Доля зачёта')).toHaveText('75 %');
  await expect(page.getByRole('region', { name: 'По маршрутам' }).locator('tbody tr')).toHaveCount(1);
  await expect(page.locator('.day-chart__hit')).toHaveCount(3);
  await page.locator('details.disclosure summary').click();
  await expect(page.locator('details.disclosure tbody tr')).toHaveCount(3);
  const download = page.waitForEvent('download');
  await page.getByRole('button', { name: 'CSV по дням' }).click();
  expect((await download).suggestedFilename()).toBe(`Сводка-по-дням-${shift(day, -1)}-${shift(day, 1)}.csv`);
  const book = page.waitForEvent('download');
  await page.getByRole('button', { name: 'Excel (.xlsx)' }).click();
  expect((await book).suggestedFilename()).toBe(`Сводка-${shift(day, -1)}-${shift(day, 1)}.xlsx`);
  await snapshot(page, 'manager-summary-period');
  expect(errors).toEqual([]);
});

test('manager opens the board without the event queue that the role does not see', async ({ page }) => {
  const errors = trackErrors(page);
  await signIn(page, env('E2E_MANAGER_KEY'));
  await expect(page.getByRole('heading', { level: 1, name: 'Работа парка' })).toBeVisible();
  await page.goto('/#/board');
  const board = page.getByRole('main', { name: 'Обзор во весь экран' });
  await expect(board.locator('[data-kind="kpi-passed"] .wb-kpi__value')).toHaveText('3/4');
  await board.getByRole('button', { name: 'Настроить' }).click();
  await board.getByRole('button', { name: 'Добавить виджет' }).click();
  const catalog = page.getByRole('dialog', { name: 'Добавить виджет' });
  await expect(catalog.getByRole('button', { name: 'Добавить «Последние события»' })).toHaveCount(0);
  await expect(catalog.getByText('Недоступно для роли «Руководитель»')).toHaveCount(1);
  await catalog.getByRole('button', { name: 'Добавить «Решения по маршрутам»' }).click();
  await page.keyboard.press('Escape');
  await expect(catalog).toBeHidden();
  await page.keyboard.press('Escape');
  await expect(board.locator('.wb-edit')).toHaveCount(0);
  await expect(board.locator('[data-kind="chart-decisions"]')).toContainText('Зачёт');
  await page.keyboard.press('Escape');
  await expect(page.getByRole('heading', { level: 1, name: 'Работа парка' })).toBeVisible();
  expect(errors).toEqual([]);
});

test('data engineer recomputes a trip where the dispatcher would decide', async ({ page }) => {
  const errors = trackErrors(page);
  await signIn(page, env('E2E_ENGINEER_KEY'));
  await expect(page.getByTestId('role-badge')).toHaveText('Инженер данных');
  await page.goto(`/#/trips/${FAILED_TRIP}`);
  const actions = page.getByRole('region', { name: 'Действия по рейсу' });
  await expect(actions.getByRole('button', { name: /Ручной/ })).toHaveCount(0);
  await actions.getByRole('button', { name: 'Пересчитать' }).click();
  await expect(page.getByRole('status').filter({ hasText: 'Пересчёт выполнен' })).toBeVisible();
  await page.getByRole('navigation', { name: 'Основная навигация' }).getByRole('link', { name: 'Рейсы' }).click();
  await page.getByRole('button', { name: 'Пересчитать период' }).click();
  const dialog = page.getByRole('dialog', { name: 'Пересчитать решения за период' });
  await dialog.getByRole('button', { name: 'Пересчитать', exact: true }).click();
  await expect(dialog).toBeHidden();
  await expect(page.getByRole('status').filter({ hasText: 'Пересчитано рейсов' })).toContainText(/Пересчитано рейсов: \d+/);
  await page.getByRole('navigation', { name: 'Основная навигация' }).getByRole('link', { name: 'Журнал' }).click();
  const log = page.getByRole('region', { name: 'История изменений' });
  await expect(log.locator('tbody tr').filter({ hasText: 'Пересчёт за период' })).toHaveCount(1);
  await expect(log.locator('tbody tr').filter({ hasText: 'engineer-e2e' }).first()).toBeVisible();
  expect(errors).toEqual([]);
});

test('dispatcher gets a toast and a badge when a vehicle stops sending data', async ({ page, request }) => {
  test.setTimeout(150_000);
  const errors = trackErrors(page);
  await signIn(page, env('E2E_DISPATCHER_KEY'));
  await expectLive(page);
  const plan = JSON.parse(readFileSync(join(env('E2E_WORK_DIR'), 'plan.json'), 'utf8')) as { patterns: { shape: { lat: number; lon: number }[] }[] };
  const origin = plan.patterns[0]?.shape[0];
  if (!origin) {
    throw new Error('synthetic plan has no shape');
  }
  const res = await request.post(`${env('E2E_API_URL')}/api/v1/telemetry?source_id=sim`, {
    headers: { 'X-API-Key': env('E2E_INGEST_KEY') },
    data: [{ vehicle_id: 'SYN-V2', timestamp: new Date().toISOString(), latitude: origin.lat, longitude: origin.lon, speed_kmh: 0, course: 0 }],
  });
  expect(res.status()).toBe(202);
  await page.getByRole('button', { name: 'Список' }).click();
  await expect(page.getByTestId('vehicle-SYN-V2')).toContainText('На связи');
  const toast = page.getByRole('region', { name: 'Всплывающие уведомления' }).locator('.toast').filter({ hasText: 'ТС SYN-V2' });
  await expect(toast).toContainText('Потеря связи с ТС', { timeout: 90_000 });
  await expect(toast.getByRole('alert')).toContainText('Потеря связи с ТС');
  await snapshot(page, 'notification-toast');
  await toast.getByRole('button', { name: /Закрыть уведомление/ }).click();
  await expect(toast).toHaveCount(0);
  const bell = page.getByRole('button', { name: /^Уведомления: новых \d+$/ });
  await expect(bell).toBeVisible();
  await bell.click();
  const panel = page.getByRole('region', { name: 'Уведомления', exact: true });
  await expect(panel.locator('.notice-item').filter({ hasText: 'ТС SYN-V2' })).toContainText('Потеря связи с ТС');
  await expect(page.getByRole('button', { name: 'Уведомления', exact: true })).toBeVisible();
  expect(errors).toEqual([]);
});

test('dispatcher opens settings and profile from the rail and from «Ещё» on a phone', async ({ page }) => {
  const errors = trackErrors(page);
  await signIn(page, env('E2E_DISPATCHER_KEY'));
  await expect(page.getByTestId('role-badge')).toHaveText('Диспетчер');
  const rail = page.getByRole('complementary', { name: 'Разделы' });
  await rail.getByRole('link', { name: 'Настройки', exact: true }).click();
  await expect(page.getByRole('heading', { level: 1, name: 'Настройки' })).toBeVisible();
  await expect(rail.getByRole('link', { name: 'Настройки', exact: true })).toHaveAttribute('aria-current', 'page');
  await expect(page.locator('.menu--rail')).toHaveCount(0);
  await page.getByRole('switch', { name: 'Высокий контраст' }).check();
  await expect(page.locator('html')).toHaveAttribute('data-contrast', 'high');
  await expect(page.getByRole('status').filter({ hasText: 'Высокий контраст включён' })).toBeVisible();
  await expect(page.getByRole('region', { name: 'О приложении' })).toContainText('Работает');
  await snapshot(page, 'settings');
  await page.reload();
  await expect(page.locator('html')).toHaveAttribute('data-contrast', 'high');
  await page.getByRole('switch', { name: 'Высокий контраст' }).uncheck();
  await expect(page.locator('html')).toHaveAttribute('data-contrast', 'normal');

  await rail.getByRole('link', { name: /^Профиль/ }).click();
  await expect(page.getByRole('heading', { level: 1, name: 'Профиль и предпочтения' })).toBeVisible();
  await expect(rail.getByRole('link', { name: /^Профиль/ })).toHaveAttribute('aria-current', 'page');
  const card = page.getByRole('region', { name: 'Диспетчер', exact: true });
  await expect(card).toContainText('Основной парк');
  await expect(card).toContainText('dispatcher-e2e');
  await card.getByLabel('Уведомления').selectOption('critical');
  await card.getByRole('button', { name: 'Сохранить предпочтения' }).click();
  await expect(page.getByRole('status').filter({ hasText: 'Предпочтения сохранены' })).toBeVisible();
  await expect(page.getByRole('region', { name: 'Доступные рабочие места' }).getByRole('link', { name: 'Диспетчерская' })).toHaveAttribute('href', '#/');
  await snapshot(page, 'profile-desktop');

  await page.setViewportSize({ width: 390, height: 844 });
  const tabs = page.getByRole('navigation', { name: 'Основная навигация (телефон)' });
  await expect(tabs.getByRole('link')).toHaveText(['Обзор', 'Рейсы', 'События']);
  await tabs.getByRole('button', { name: 'Ещё' }).click();
  const sheet = page.getByRole('dialog', { name: /^Ещё/ });
  await expect(sheet.getByRole('link', { name: /^Настройки/ })).toHaveAttribute('href', '#/settings');
  await sheet.getByRole('link', { name: /^Профиль/ }).click();
  await expect(page.getByRole('heading', { level: 1, name: 'Профиль' })).toBeVisible();
  await page.evaluate(() => {
    window.location.hash = '#/more';
  });
  await expect(page.getByRole('heading', { level: 1, name: 'Ещё' })).toBeVisible();
  await page.locator('.more-profile').click();
  await expect(page.getByRole('heading', { level: 1, name: 'Профиль' })).toBeVisible();
  await expect(page.getByRole('button', { name: /Уведомления/ }).filter({ hasText: 'Только критические' })).toBeVisible();
  await snapshot(page, 'profile-phone');
  expect(errors).toEqual([]);
});

test('a link to a trip that the plan does not have names the trip once and says it is not found', async ({ page }) => {
  const errors = trackErrors(page);
  await signIn(page, env('E2E_MANAGER_KEY'));
  await expect(page.getByTestId('role-badge')).toHaveText('Руководитель');
  await page.goto('/#/trips/NO-SUCH-TRIP');
  await expect(page.getByRole('heading', { level: 1 })).toHaveText('Рейс NO-SUCH-TRIP');
  await expect(page.getByText('Запрошенные данные не найдены.')).toBeVisible();
  expect(errors).toEqual([]);
});
