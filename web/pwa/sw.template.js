/**
 * Service worker Transit Lab: хранит оболочку приложения для работы без
 * сети. Ответы API, проверки здоровья и тайлы карты никогда не кэшируются:
 * данные рейсов всегда берутся с сервера, а при отсутствии сети приложение
 * показывает состояние "нет сети" и время последних данных.
 */
const PRECACHE = __PRECACHE_MANIFEST__;
const BUILD_ID = __BUILD_ID__;
const CACHE_NAME = `transitlab-shell-${BUILD_ID}`;

/**
 * Сообщает, относится ли адрес к API или проверкам здоровья, которые
 * обслуживаются только сетью.
 */
function isLiveData(url) {
  return url.pathname.includes('/api/') || url.pathname.endsWith('/healthz') || url.pathname.endsWith('/readyz');
}

self.addEventListener('install', (event) => {
  event.waitUntil(
    caches
      .open(CACHE_NAME)
      .then((cache) => cache.addAll(PRECACHE))
      .then(() => self.skipWaiting()),
  );
});

self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches
      .keys()
      .then((keys) => Promise.all(keys.filter((key) => key.startsWith('transitlab-shell-') && key !== CACHE_NAME).map((key) => caches.delete(key))))
      .then(() => self.clients.claim()),
  );
});

self.addEventListener('fetch', (event) => {
  const request = event.request;
  if (request.method !== 'GET') {
    return;
  }
  const url = new URL(request.url);
  if (url.origin !== self.location.origin || isLiveData(url)) {
    return;
  }
  if (request.mode === 'navigate') {
    event.respondWith(
      fetch(request).catch(() => caches.match('./', { ignoreSearch: true }).then((cached) => cached ?? Response.error())),
    );
    return;
  }
  event.respondWith(caches.match(request).then((cached) => cached ?? fetch(request)));
});
