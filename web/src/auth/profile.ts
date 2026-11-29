/**
 * Профиль ключа доступа для экранов профиля, «Ещё» и рейла: имя для
 * показа, организация, инициалы аватара, права и рабочее место роли.
 * На сервере ключи часто названы по роли ("dispatcher", "dispatcher-2"):
 * такое имя не принадлежит человеку, и вместо него показывается название
 * роли. Арендатор "default" получает понятное название организации.
 */
import { emptyTripsQuery, type Route } from '../app/router';
import { emptyPeriodQuery } from '../domain/period';
import type { UiRole } from './role';

/** Роли сервера, по которым называют ключи без имени человека (viewer - прежнее имя руководителя). */
const SERVER_ROLES = ['dispatcher', 'manager', 'viewer', 'engineer', 'ingest'] as const;

/** Имя ключа из роли сервера с необязательным суффиксом: "dispatcher", "dispatcher-2", "engineer_e2e". */
const ROLE_NAME = new RegExp(`^(${SERVER_ROLES.join('|')})([-_.][\\p{L}\\p{N}]+)*$`, 'iu');

/** Названия прав ключа (GET /api/v1/me, поле permissions). */
const PERMISSIONS: Record<string, string> = {
  read: 'Просмотр рейсов и ТС',
  decide: 'Ручное решение',
  zones: 'Зоны помех',
  summary: 'Сводка',
  audit: 'Журнал действий',
  review: 'Очередь событий',
  recompute: 'Пересчёт решений',
  advance: 'Завершение рейсов',
  ingest: 'Приём телематики',
};

/** Имя ключа name образовано от роли сервера, а не от имени человека. */
export function isRoleName(name: string): boolean {
  return ROLE_NAME.test(name.trim());
}

/** Имя для показа: имя человека из ключа или, если ключ назван по роли или без имени, название роли roleLabel. */
export function displayName(name: string | null | undefined, roleLabel: string): string {
  const n = (name ?? '').trim();
  return n === '' || isRoleName(n) ? roleLabel : n;
}

/** Название организации по арендатору tenantId: "default" - «Демо-парк» в демо-режиме и «Основной парк» на сервере. */
export function organizationTitle(tenantId: string | null | undefined, demo: boolean): string {
  const t = (tenantId ?? '').trim();
  if (t === '') {
    return 'нет данных';
  }
  if (t === 'default') {
    return demo ? 'Демо-парк' : 'Основной парк';
  }
  return t;
}

/** Инициалы для аватара по имени: первые буквы двух первых слов. */
export function initials(name: string): string {
  const parts = name
    .split(/[\s._-]+/)
    .map((p) => p.trim())
    .filter((p) => p !== '' && /\p{L}/u.test(p));
  const letters = parts.slice(0, 2).map((p) => p.charAt(0));
  return letters.join('').toUpperCase() || '?';
}

/** Названия прав perms в порядке ответа сервера; право на свой профиль (self) не показывается. */
export function permissionLabels(perms: readonly string[]): string[] {
  return perms.filter((p) => p !== 'self').map((p) => PERMISSIONS[p] ?? p);
}

/** Рабочее место роли: кнопка «Доступные рабочие места» и её маршрут. */
export function workplace(role: UiRole): { label: string; route: Route } {
  switch (role) {
    case 'dispatcher':
      return { label: 'Диспетчерская', route: { name: 'overview' } };
    case 'manager':
      return { label: 'Сводка', route: { name: 'summary', query: emptyPeriodQuery } };
    case 'engineer':
      return { label: 'Рейсы', route: { name: 'trips', query: emptyTripsQuery } };
  }
}
