import { defineConfig } from '@playwright/test';

/** Порт transitlab-api для сквозной проверки (только 127.0.0.1). */
const apiPort = process.env.E2E_API_PORT ?? '18091';

/** Порт сервера предпросмотра собранного клиента. */
const webPort = process.env.E2E_WEB_PORT ?? '4180';

export default defineConfig({
  testDir: './e2e',
  timeout: 60_000,
  expect: { timeout: 15_000 },
  fullyParallel: false,
  workers: 1,
  retries: 0,
  reporter: [['list']],
  globalSetup: './e2e/global-setup.ts',
  globalTeardown: './e2e/global-teardown.ts',
  use: {
    baseURL: `http://127.0.0.1:${webPort}`,
    channel: process.env.E2E_BROWSER_CHANNEL ?? 'chrome',
    locale: 'ru-RU',
    timezoneId: 'Asia/Yekaterinburg',
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
  },
  webServer: {
    command: `npx vite build && npx vite preview --host 127.0.0.1 --port ${webPort} --strictPort`,
    url: `http://127.0.0.1:${webPort}`,
    reuseExistingServer: false,
    timeout: 120_000,
    env: { TRANSITLAB_API: `http://127.0.0.1:${apiPort}` },
  },
});
