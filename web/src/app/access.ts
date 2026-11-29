/**
 * Навигация и доступ к разделам по правам роли: какие пункты рейла видит
 * роль и какие маршруты ей открыты. Руководитель начинает с работы парка и
 * смотрит отчёты, рейсы и правила без действий; зоны помех - только
 * диспетчер; журнал действий - диспетчер и инженер данных; генератор
 * демо-данных - только в демо-режиме. На телефоне в нижней панели первые
 * PHONE_TABS разделов и «Ещё» с остальными, профилем и настройками.
 * Права проверяет сервер, здесь только подача.
 */
import type { Capabilities } from '../auth/role';
import type { IconName } from '../components/Icon';
import { emptyEventsQuery, emptyTripsQuery, type Route } from './router';

/** Пункт навигации. */
export interface NavItem {
  route: Route;
  label: string;
  icon: IconName;
  match: Route['name'][];
}

/** Сколько разделов помещается в нижнюю панель телефона рядом с «Ещё». */
export const PHONE_TABS = 3;

/** Пункты навигации по правам caps; demo - открыт демо-режим. */
export function navItems(caps: Capabilities, demo = false): NavItem[] {
  const overview: NavItem = { route: { name: 'overview' }, label: 'Обзор', icon: 'overview', match: ['overview', 'board'] };
  const trips: NavItem = { route: { name: 'trips', query: emptyTripsQuery }, label: 'Рейсы', icon: 'trips', match: ['trips', 'trip', 'evidence'] };
  const events: NavItem = { route: { name: 'events', query: emptyEventsQuery }, label: 'События', icon: 'events', match: ['events', 'vehicle'] };
  const policies: NavItem = { route: { name: 'policies' }, label: 'Правила', icon: 'policy', match: ['policies'] };
  const zones: NavItem = { route: { name: 'zones' }, label: 'Помехи', icon: 'zone', match: ['zones'] };
  const audit: NavItem = { route: { name: 'audit' }, label: 'Журнал', icon: 'list', match: ['audit'] };
  const generator: NavItem = { route: { name: 'demo' }, label: 'Генератор', icon: 'sliders', match: ['demo'] };
  const park: NavItem = { route: { name: 'park' }, label: 'Работа парка', icon: 'gauge', match: ['park', 'summary'] };
  const reports: NavItem = { route: { name: 'reports' }, label: 'Отчёты', icon: 'chart', match: ['reports', 'summary'] };
  const tail = demo ? [generator] : [];
  if (caps.role === 'manager') {
    return [park, reports, trips, policies, ...tail];
  }
  return [overview, trips, events, policies, ...(caps.zones ? [zones] : []), reports, ...(caps.audit ? [audit] : []), ...tail];
}

/** Маршрут route доступен правам caps; demo - открыт демо-режим. */
export function routeAllowed(route: Route, caps: Capabilities, demo = false): boolean {
  switch (route.name) {
    case 'zones':
      return caps.zones;
    case 'summary':
    case 'park':
      return caps.summary;
    case 'audit':
      return caps.audit;
    case 'events':
      return caps.role !== 'manager';
    case 'demo':
      return demo;
    default:
      return true;
  }
}
