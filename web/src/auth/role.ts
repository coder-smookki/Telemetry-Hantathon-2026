/**
 * Роль ключа доступа и права интерфейса. Роли по решению заказчика:
 * диспетчер (он же контролёр) - главный пользователь с ручным решением,
 * зонами помех и уведомлениями; руководитель (и представитель
 * администрации) - только просмотр сводки и рейсов; инженер данных -
 * пересчёт. Интерфейс лишь скрывает недоступные действия: права проверяет
 * сервер, и запрет с его стороны показывается сообщением.
 */
import type { ApiClient } from '../api/client';

/** Роль интерфейса. */
export type UiRole = 'dispatcher' | 'manager' | 'engineer';

/** Права интерфейса для роли. */
export interface Capabilities {
  role: UiRole;
  label: string;
  live: boolean;
  decide: boolean;
  recompute: boolean;
  zones: boolean;
  summary: boolean;
  audit: boolean;
  contact: boolean;
}

/** Права ролей интерфейса. */
const CAPABILITIES: Record<UiRole, Capabilities> = {
  dispatcher: { role: 'dispatcher', label: 'Диспетчер', live: true, decide: true, recompute: false, zones: true, summary: true, audit: true, contact: true },
  manager: { role: 'manager', label: 'Руководитель', live: true, decide: false, recompute: false, zones: false, summary: true, audit: false, contact: false },
  engineer: { role: 'engineer', label: 'Инженер данных', live: true, decide: false, recompute: true, zones: false, summary: false, audit: true, contact: false },
};

/**
 * Роль интерфейса по имени роли сервера (GET /api/v1/me): viewer - прежнее
 * имя роли руководителя; ingest и неизвестная роль получают права только на
 * просмотр.
 */
export function uiRole(role: string): UiRole {
  switch (role) {
    case 'dispatcher':
      return 'dispatcher';
    case 'engineer':
      return 'engineer';
    default:
      return 'manager';
  }
}

/** Права интерфейса для роли role. */
export function capabilitiesFor(role: UiRole): Capabilities {
  return CAPABILITIES[role];
}

/** Определяет роль ключа по GET /api/v1/me (без побочных действий). */
export async function detectRole(client: ApiClient, signal?: AbortSignal): Promise<UiRole> {
  const me = await client.me(signal);
  return uiRole(me.role);
}

/** Первый экран роли: руководитель начинает со сводки, остальные - с обзора. */
export function homeRoute(role: UiRole): 'overview' | 'summary' {
  return role === 'manager' ? 'summary' : 'overview';
}
