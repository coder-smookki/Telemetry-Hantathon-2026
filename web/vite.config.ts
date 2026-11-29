import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { readdirSync, readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import react from '@vitejs/plugin-react';
import { defineConfig, type Plugin, type ProxyOptions } from 'vite';

/** Адрес transitlab-api, на который dev- и preview-сервер проксируют /api и проверки здоровья. */
const apiTarget = process.env.TRANSITLAB_API ?? 'http://127.0.0.1:8080';

/**
 * Прокси к API. Заголовок Host не подменяется (changeOrigin: false), поэтому
 * проверка Origin при подключении WebSocket видит тот же хост, что и браузер.
 */
const proxy: Record<string, ProxyOptions> = {
  '/api': { target: apiTarget, changeOrigin: false, ws: true },
  '/healthz': { target: apiTarget, changeOrigin: false },
  '/readyz': { target: apiTarget, changeOrigin: false },
};

/**
 * Коммит сборки для раздела «О приложении»: переменная окружения
 * TRANSITLAB_BUILD_COMMIT или короткий хеш HEAD из git; без git (сборка
 * из копии исходников) - пустая строка.
 */
function buildCommit(): string {
  const fromEnv = process.env.TRANSITLAB_BUILD_COMMIT;
  if (fromEnv) {
    return fromEnv;
  }
  try {
    return execFileSync('git', ['rev-parse', '--short', 'HEAD'], { cwd: fileURLToPath(new URL('.', import.meta.url)), encoding: 'utf8', stdio: ['ignore', 'pipe', 'ignore'] }).trim();
  } catch {
    return '';
  }
}

/** Сведения о сборке для клиента: версия пакета, коммит и время сборки. */
const buildInfo = {
  version: (JSON.parse(readFileSync(new URL('./package.json', import.meta.url), 'utf8')) as { version: string }).version,
  commit: buildCommit(),
  builtAt: new Date().toISOString(),
};

/**
 * Плагин сборки service worker: берёт шаблон pwa/sw.template.js и
 * подставляет список файлов сборки для предварительного кэширования и
 * идентификатор сборки, чтобы браузер видел новую версию воркера после
 * каждого изменения файлов приложения.
 */
function serviceWorker(): Plugin {
  const templatePath = fileURLToPath(new URL('./pwa/sw.template.js', import.meta.url));
  return {
    name: 'transitlab-service-worker',
    apply: 'build',
    generateBundle(_options, bundle) {
      const files = Object.keys(bundle)
        .filter((name) => !name.endsWith('.map') && !name.endsWith('.woff') && name !== 'sw.js')
        .sort();
      const publicFiles = readdirSync(fileURLToPath(new URL('./public', import.meta.url))).sort();
      const precache = ['./', ...publicFiles.map((name) => `./${name}`), ...files.map((name) => `./${name}`)];
      const buildId = createHash('sha256').update(files.join('\n')).digest('hex').slice(0, 16);
      const source = readFileSync(templatePath, 'utf8')
        .replace('__PRECACHE_MANIFEST__', JSON.stringify(precache))
        .replace('__BUILD_ID__', JSON.stringify(buildId));
      this.emitFile({ type: 'asset', fileName: 'sw.js', source });
    },
  };
}

export default defineConfig({
  base: './',
  plugins: [react(), serviceWorker()],
  define: { __TRANSITLAB_BUILD__: JSON.stringify(buildInfo) },
  build: {
    target: 'es2022',
    sourcemap: true,
    chunkSizeWarningLimit: 1500,
  },
  server: { host: '127.0.0.1', port: 5173, strictPort: true, proxy },
  preview: { host: '127.0.0.1', port: 4173, strictPort: true, proxy },
});
