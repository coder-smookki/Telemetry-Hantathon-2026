/**
 * Транспорт сессии: функция HTTP-запроса для клиента API, фабрика сокетов
 * потока изменений и, в демо-режиме, управление генератором. Обычная
 * сессия ходит в настоящий transitlab-api; демо-сессия (ключ "demo:<роль>")
 * работает в браузере с генератором движения ТС по маршрутам городов
 * Югры, Москвы и Петербурга по тому же контракту API. Модуль генератора
 * загружается только при входе в демо-режим и не попадает в основную
 * сборку.
 */
import type { Fetcher } from '../api/client';
import type { UiRole } from '../auth/role';
import type { DemoHandle } from '../demo/handle';
import type { SocketLike } from '../live/stream';

/** Транспорт сессии. */
export interface Transport {
  fetcher: Fetcher;
  createSocket: (url: string) => SocketLike;
  demo: DemoHandle | null;
}

/** Префикс ключа демо-сессии. */
const DEMO_PREFIX = 'demo:';

/** Демо-режим разрешён сборкой: в режиме разработки или при VITE_DEMO=on. */
export const DEMO_ENABLED: boolean = import.meta.env.DEV || import.meta.env.VITE_DEMO === 'on';

/** Ключ демо-сессии для роли role. */
export function demoKey(role: UiRole): string {
  return `${DEMO_PREFIX}${role}`;
}

/** Ключ key открывает демо-сессию. */
export function isDemoKey(key: string): boolean {
  return key.startsWith(DEMO_PREFIX);
}

/** Транспорт настоящего сервера: fetch и WebSocket браузера. */
export const realTransport: Transport = {
  fetcher: (input, init) => fetch(input, init),
  createSocket: (url) => new WebSocket(url),
  demo: null,
};

/** Транспорт демо-сессии: генератор движения ТС по маршрутной сети в браузере. */
export async function demoTransport(): Promise<Transport> {
  const mod = await import('../demo/server');
  return mod.demoTransport();
}
