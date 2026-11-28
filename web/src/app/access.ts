/**
 * Навигация и доступ к разделам по правам роли: какие пункты меню видит
 * роль и какие маршруты ей открыты. Руководитель видит сводку, рейсы и
 * обзор без действий; зоны помех - только диспетчер; журнал действий -
 * диспетчер и инженер данных. Права проверяет сервер, здесь только
 * подача.
 */
import type { Capabilities } from '../auth/role';
import type { IconName } from '../components/Icon';
import { emptyTripsQuery, type Route } from './router';

/** Пункт навигации. */
export interface NavItem {
  route: Route;
  label: string;
  icon: IconName;
  match: Route['name'][];
}

/** Пункты навигации по правам caps: руководитель начинает со сводки. */
export function navItems(caps: Capabilities): NavItem[] {
  const overview: NavItem = { route: { name: 'overview' }, label: 'Обзор', icon: 'overview', match: ['overview', 'board'] };
  const trips: NavItem = { route: { name: 'trips', query: emptyTripsQuery }, label: 'Рейсы', icon: 'trips', match: ['trips', 'trip'] };
  const events: NavItem = { route: { name: 'events' }, label: 'События', icon: 'events', match: ['events'] };
  const zones: NavItem = { route: { name: 'zones' }, label: 'Помехи', icon: 'zone', match: ['zones'] };
  const summary: NavItem = { route: { name: 'summary', date: '' }, label: 'Сводка', icon: 'chart', match: ['summary'] };
  const audit: NavItem = { route: { name: 'audit' }, label: 'Журнал', icon: 'list', match: ['audit'] };
  if (caps.role === 'manager') {
    return [summary, trips, overview];
  }
  return [overview, trips, events, ...(caps.zones ? [zones] : []), ...(caps.summary ? [summary] : []), ...(caps.audit ? [audit] : [])];
}

/** Маршрут route доступен правам caps. */
export function routeAllowed(route: Route, caps: Capabilities): boolean {
  switch (route.name) {
    case 'zones':
      return caps.zones;
    case 'summary':
      return caps.summary;
    case 'audit':
      return caps.audit;
    case 'events':
      return caps.role !== 'manager';
    default:
      return true;
  }
}
