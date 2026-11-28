/**
 * Сквозная проверка ролей против настоящего transitlab-api с
 * синтетическим планом: ручной зачёт диспетчера с обязательной причиной,
 * история решения (кто, когда, почему) и отмена; журнал действий; зона
 * помех ГЛОНАСС/GPS; руководитель видит сводку за день без кнопок
 * решения; инженер данных пересчитывает рейс. Запускается после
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

  await actions.getByRole('button', { name: 'Ручной зачёт' }).click();
  const dialog = page.getByRole('dialog', { name: `Ручной зачёт рейса ${FAILED_TRIP}` });
  await expect(dialog).toBeVisible();
  await expect(dialog).toContainText('автоматический итог: Незачёт');
  await dialog.getByRole('button', { name: 'Зачесть рейс' }).click();
  await expect(dialog).toContainText('Укажите причину');
  const reason = 'Объезд согласован: дорожные работы на участке';
  await dialog.getByLabel('Причина (обязательно)').fill(reason);
  await expect(dialog).toContainText(`${String(reason.length)} / 500`);
  await snapshot(page, 'manual-decision-dialog');
  await dialog.getByRole('button', { name: 'Зачесть рейс' }).click();
  await expect(dialog).toBeHidden();
  await expect(actions.getByRole('status')).toContainText('Ручной зачёт сохранён');

  await expect(verdict.locator('.verdict__label')).toHaveText('Ручной зачёт');
  const manual = verdict.getByLabel('Ручное решение диспетчера');
  await expect(manual).toContainText(reason);
  await expect(manual).toContainText('dispatcher-e2e');
  await expect(manual).toContainText('Автоматическое решение: Незачёт');
  const revisions = page.getByRole('region', { name: 'История ревизий' });
  const current = revisions.locator('.revisions__item--current');
  await expect(current).toContainText('Ручной зачёт');
  await expect(current).toContainText('Ручное решение:');
  await expect(current).toContainText(reason);
  await expect(actions.getByRole('button', { name: 'Ручной зачёт' })).toHaveCount(0);
  await snapshot(page, 'manual-decision-card');

  await actions.getByRole('button', { name: 'Отменить ручное решение' }).click();
  const revoke = page.getByRole('dialog', { name: 'Отменить ручное решение?' });
  await revoke.getByRole('button', { name: 'Отменить решение' }).click();
  await expect(revoke).toBeHidden();
  await expect(verdict.locator('.verdict__label')).toHaveText('Незачёт');
  await expect(actions.getByRole('button', { name: 'Ручной зачёт' })).toBeVisible();
  await expect(revisions.locator('.revisions__item--manual').first()).toContainText(reason);

  await page.getByRole('navigation', { name: 'Основная навигация' }).getByRole('link', { name: 'Журнал' }).click();
  const log = page.getByRole('region', { name: 'Последние действия' });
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
  await expect(form.getByRole('status')).toContainText('Зона помех создана');
  const list = page.getByRole('region', { name: 'Зоны', exact: true });
  const row = list.locator('tbody tr').filter({ hasText: 'Глушение ГЛОНАСС/GPS в районе аэропорта' });
  await expect(row).toHaveCount(1);
  await expect(row).toContainText('dispatcher-e2e');
  await snapshot(page, 'zones');
  await row.getByRole('button', { name: 'Удалить' }).click();
  await page.getByRole('dialog', { name: 'Удалить зону помех?' }).getByRole('button', { name: 'Удалить зону' }).click();
  await expect(row).toHaveCount(0);
  expect(errors).toEqual([]);
});

test('manager sees the day summary and trips without decision buttons', async ({ page }) => {
  const errors = trackErrors(page);
  await signIn(page, env('E2E_MANAGER_KEY'));
  await expect(page.getByTestId('role-badge')).toHaveText('Руководитель');
  await expect(page.getByRole('heading', { level: 1, name: 'Сводка за день' })).toBeVisible();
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
  await expect(actions.getByRole('button', { name: 'Проверить' })).toBeVisible();
  await expect(actions.getByRole('button', { name: /Ручной/ })).toHaveCount(0);
  await expect(actions.getByRole('button', { name: 'Пересчитать' })).toHaveCount(0);
  await page.goto('/#/zones');
  await expect(page.getByText('Раздел недоступен')).toBeVisible();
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
  await expect(actions.getByRole('status')).toContainText('Пересчёт выполнен');
  await actions.getByRole('button', { name: 'Проверить' }).click();
  await expect(page.locator('#evidence')).toBeFocused();
  await page.getByRole('navigation', { name: 'Основная навигация' }).getByRole('link', { name: 'Рейсы' }).click();
  await page.getByRole('button', { name: 'Пересчитать период' }).click();
  const dialog = page.getByRole('dialog', { name: 'Пересчитать решения за период' });
  await dialog.getByRole('button', { name: 'Пересчитать', exact: true }).click();
  await expect(dialog).toBeHidden();
  await expect(page.getByRole('status').filter({ hasText: 'Пересчитано рейсов' })).toContainText(/Пересчитано рейсов: \d+/);
  await page.getByRole('navigation', { name: 'Основная навигация' }).getByRole('link', { name: 'Журнал' }).click();
  const log = page.getByRole('region', { name: 'Последние действия' });
  await expect(log.locator('tbody tr').filter({ hasText: 'Пересчёт за период' })).toHaveCount(1);
  await expect(log.locator('tbody tr').filter({ hasText: 'engineer-e2e' }).first()).toBeVisible();
  expect(errors).toEqual([]);
});

test('dispatcher gets a toast and a badge when a vehicle stops sending data', async ({ page, request }) => {
  test.setTimeout(150_000);
  const errors = trackErrors(page);
  await signIn(page, env('E2E_DISPATCHER_KEY'));
  await expect(page.locator('.freshness__label')).toHaveText('В реальном времени');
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
  await expect(page.getByTestId('vehicle-SYN-V2')).toContainText('На связи');
  const toast = page.getByRole('region', { name: 'Новые уведомления' }).locator('.toast').filter({ hasText: 'ТС SYN-V2' });
  await expect(toast).toContainText('Потеря связи с ТС', { timeout: 90_000 });
  const bell = page.getByRole('button', { name: /^Уведомления: новых \d+$/ });
  await expect(bell).toBeVisible();
  await snapshot(page, 'notification-toast');
  await bell.click();
  const panel = page.getByRole('region', { name: 'Уведомления', exact: true });
  await expect(panel.locator('.notice').filter({ hasText: 'ТС SYN-V2' })).toContainText('Потеря связи с ТС');
  await expect(page.getByRole('button', { name: 'Уведомления', exact: true })).toBeVisible();
  await toast.getByRole('button', { name: /Закрыть уведомление/ }).click();
  await expect(toast).toHaveCount(0);
  expect(errors).toEqual([]);
});
