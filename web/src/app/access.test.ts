import { describe, expect, it } from 'vitest';
import { capabilitiesFor } from '../auth/role';
import { navItems, routeAllowed } from './access';
import { emptyTripsQuery, type Route } from './router';

const labels = (role: 'dispatcher' | 'manager' | 'engineer') => navItems(capabilitiesFor(role)).map((n) => n.label);

describe('navigation by role', () => {
  it('shows each role only its sections', () => {
    expect(labels('dispatcher')).toEqual(['Обзор', 'Рейсы', 'События', 'Помехи', 'Сводка', 'Журнал']);
    expect(labels('manager')).toEqual(['Сводка', 'Рейсы', 'Обзор']);
    expect(labels('engineer')).toEqual(['Обзор', 'Рейсы', 'События', 'Журнал']);
  });

  it('has no separate wallboard item: full screen is part of the overview', () => {
    for (const role of ['dispatcher', 'manager', 'engineer'] as const) {
      expect(labels(role)).not.toContain('Табло');
      const overview = navItems(capabilitiesFor(role)).find((n) => n.label === 'Обзор');
      expect(overview?.match).toContain('board');
    }
  });

  it('guards routes that a role does not use', () => {
    const zones: Route = { name: 'zones' };
    const summary: Route = { name: 'summary', date: '' };
    const audit: Route = { name: 'audit' };
    const trips: Route = { name: 'trips', query: emptyTripsQuery };
    expect([zones, summary, audit, trips].map((r) => routeAllowed(r, capabilitiesFor('dispatcher')))).toEqual([true, true, true, true]);
    expect([zones, summary, audit, trips].map((r) => routeAllowed(r, capabilitiesFor('manager')))).toEqual([false, true, false, true]);
    expect([zones, summary, audit, trips].map((r) => routeAllowed(r, capabilitiesFor('engineer')))).toEqual([false, false, true, true]);
    expect(routeAllowed({ name: 'events' }, capabilitiesFor('manager'))).toBe(false);
  });
});
