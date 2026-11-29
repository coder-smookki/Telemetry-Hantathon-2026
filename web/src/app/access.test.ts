import { describe, expect, it } from 'vitest';
import { capabilitiesFor } from '../auth/role';
import { navItems, routeAllowed } from './access';

describe('access', () => {
  it('gives the dispatcher every working section', () => {
    expect(navItems(capabilitiesFor('dispatcher')).map((n) => n.label)).toEqual(['Обзор', 'Рейсы', 'События', 'Правила', 'Помехи', 'Отчёты', 'Журнал']);
  });

  it('starts the manager with the park and hides zones, events and audit', () => {
    const caps = capabilitiesFor('manager');
    expect(navItems(caps).map((n) => n.label)).toEqual(['Работа парка', 'Отчёты', 'Рейсы', 'Правила']);
    expect(routeAllowed({ name: 'zones' }, caps)).toBe(false);
    expect(routeAllowed({ name: 'audit' }, caps)).toBe(false);
    expect(routeAllowed({ name: 'events', query: { state: '', type: '', route: '', sort: '', id: '', page: '', size: '', group: '' } }, caps)).toBe(false);
    expect(routeAllowed({ name: 'park' }, caps)).toBe(true);
    expect(routeAllowed({ name: 'policies' }, caps)).toBe(true);
  });

  it('shows the generator only in demo mode', () => {
    const caps = capabilitiesFor('engineer');
    expect(navItems(caps).map((n) => n.label)).toEqual(['Обзор', 'Рейсы', 'События', 'Правила', 'Отчёты', 'Журнал']);
    expect(navItems(caps, true).at(-1)?.label).toBe('Генератор');
    expect(routeAllowed({ name: 'demo' }, caps)).toBe(false);
    expect(routeAllowed({ name: 'demo' }, caps, true)).toBe(true);
  });
});
