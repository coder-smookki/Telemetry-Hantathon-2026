import { describe, expect, it } from 'vitest';
import { formatRoute } from '../app/router';
import { displayName, initials, isRoleName, organizationTitle, permissionLabels, workplace } from './profile';

describe('profile', () => {
  it('shows the role title instead of key names made from a role', () => {
    expect(['dispatcher', 'Dispatcher', 'manager', 'viewer', 'engineer', 'ingest', 'dispatcher-2', 'dispatcher-e2e', 'engineer_kazan', 'manager-1a2b3c4d'].every(isRoleName)).toBe(true);
    expect(['Анна Кузнецова', 'ivanov', 'dispatchers', 'chief-dispatcher', ''].some(isRoleName)).toBe(false);
    expect(displayName('dispatcher', 'Диспетчер')).toBe('Диспетчер');
    expect(displayName('engineer-e2e', 'Инженер данных')).toBe('Инженер данных');
    expect(displayName('  ', 'Руководитель')).toBe('Руководитель');
    expect(displayName(undefined, 'Руководитель')).toBe('Руководитель');
    expect(displayName(' Анна Кузнецова ', 'Диспетчер')).toBe('Анна Кузнецова');
  });

  it('names the default tenant and keeps other tenant ids', () => {
    expect(organizationTitle('default', true)).toBe('Демо-парк');
    expect(organizationTitle('default', false)).toBe('Основной парк');
    expect(organizationTitle('Демо-парк', true)).toBe('Демо-парк');
    expect(organizationTitle('kazan-atp-2', false)).toBe('kazan-atp-2');
    expect(organizationTitle('', false)).toBe('нет данных');
    expect(organizationTitle(null, true)).toBe('нет данных');
  });

  it('builds avatar initials from the first two words', () => {
    expect(initials('Анна Кузнецова')).toBe('АК');
    expect(initials('Диспетчер')).toBe('Д');
    expect(initials('инженер данных смены')).toBe('ИД');
    expect(initials('42 - 7')).toBe('?');
  });

  it('lists permissions in Russian without the own-profile right', () => {
    expect(permissionLabels(['read', 'decide', 'zones', 'self', 'future'])).toEqual(['Просмотр рейсов и ТС', 'Ручное решение', 'Зоны помех', 'future']);
  });

  it('opens the workplace of each role', () => {
    expect(workplace('dispatcher')).toMatchObject({ label: 'Диспетчерская' });
    expect(formatRoute(workplace('dispatcher').route)).toBe('#/');
    expect(workplace('manager').label).toBe('Сводка');
    expect(formatRoute(workplace('manager').route)).toBe('#/summary');
    expect(formatRoute(workplace('engineer').route)).toBe('#/trips');
  });
});
