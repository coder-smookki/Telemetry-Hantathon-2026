import { describe, expect, it } from 'vitest';
import {
  addDays,
  dayCount,
  daySpan,
  daysText,
  enumerateDays,
  inRange,
  localDate,
  periodLabel,
  periodQuery,
  presetRange,
  rangeError,
  rangeLabel,
  resolvePeriod,
  tripDay,
  tripsPeriod,
} from './period';

describe('periods of trips and summaries', () => {
  it('counts presets back from today in the local time zone, today included', () => {
    const now = Date.parse('2026-11-28T20:30:00Z');
    const today = localDate(now, 'Asia/Yekaterinburg');
    expect(today).toBe('2026-11-29');
    expect(localDate(now, 'Europe/Moscow')).toBe('2026-11-28');
    expect(localDate(now, 'UTC')).toBe('2026-11-28');
    expect(presetRange('today', today)).toEqual({ from: '2026-11-29', to: '2026-11-29' });
    expect(presetRange('yesterday', today)).toEqual({ from: '2026-11-28', to: '2026-11-28' });
    expect(presetRange('7d', today)).toEqual({ from: '2026-11-23', to: '2026-11-29' });
    expect(presetRange('30d', today)).toEqual({ from: '2026-10-31', to: '2026-11-29' });
    expect(dayCount({ from: '2026-11-23', to: '2026-11-29' })).toBe(7);
    expect(dayCount({ from: '2026-10-31', to: '2026-11-29' })).toBe(30);
    expect(presetRange('custom', today)).toBeNull();
    expect(presetRange('all', today)).toBeNull();
  });

  it('enumerates ranges inclusively across months, years and daylight saving changes', () => {
    const late = Date.parse('2026-11-30T21:30:00Z');
    const local = presetRange('7d', localDate(late, 'Asia/Yekaterinburg'));
    expect(local).toEqual({ from: '2026-11-25', to: '2026-12-01' });
    expect(local ? enumerateDays(local) : []).toEqual(['2026-11-25', '2026-11-26', '2026-11-27', '2026-11-28', '2026-11-29', '2026-11-30', '2026-12-01']);
    expect(presetRange('7d', localDate(late, 'UTC'))).toEqual({ from: '2026-11-24', to: '2026-11-30' });
    expect(enumerateDays({ from: '2026-12-30', to: '2027-01-02' })).toEqual(['2026-12-30', '2026-12-31', '2027-01-01', '2027-01-02']);
    expect(enumerateDays({ from: '2026-11-29', to: '2026-11-29' })).toEqual(['2026-11-29']);
    expect(enumerateDays({ from: '2026-03-28', to: '2026-03-30' })).toEqual(['2026-03-28', '2026-03-29', '2026-03-30']);
    expect(enumerateDays({ from: '2026-10-24', to: '2026-10-26' })).toHaveLength(3);
    expect(localDate(Date.parse('2026-03-28T23:30:00Z'), 'Europe/Berlin')).toBe('2026-03-29');
    expect(localDate(Date.parse('2026-03-29T22:30:00Z'), 'Europe/Berlin')).toBe('2026-03-30');
    expect(addDays('2026-03-29', 1)).toBe('2026-03-30');
    expect(addDays('2026-10-25', -1)).toBe('2026-10-24');
    expect(addDays('2024-02-28', 1)).toBe('2024-02-29');
  });

  it('reads the period from the address and writes it back', () => {
    const today = '2026-11-29';
    expect(resolvePeriod({ period: '', from: '', to: '' }, today)).toEqual({ preset: 'today', range: { from: today, to: today } });
    expect(resolvePeriod({ period: '7d', from: '2026-01-01', to: '2026-01-02' }, today)).toEqual({ preset: '7d', range: { from: '2026-11-23', to: today } });
    expect(resolvePeriod({ period: 'custom', from: '2026-11-15', to: '2026-11-01' }, today)).toEqual({ preset: 'custom', range: { from: '2026-11-01', to: '2026-11-15' } });
    expect(resolvePeriod({ period: 'custom', from: '2026-02-30', to: '2026-11-01' }, today).preset).toBe('today');
    expect(resolvePeriod({ period: 'all', from: '', to: '' }, today).preset).toBe('today');
    expect(resolvePeriod({ period: 'all', from: '', to: '' }, today, true)).toEqual({ preset: 'all', range: null });
    expect(resolvePeriod({ period: 'week', from: '', to: '' }, today).preset).toBe('today');
    expect(periodQuery(resolvePeriod({ period: '30d', from: '', to: '' }, today))).toEqual({ period: '30d', from: '', to: '' });
    expect(periodQuery(resolvePeriod({ period: '', from: '', to: '' }, today))).toEqual({ period: '', from: '', to: '' });
    expect(periodQuery({ preset: 'custom', range: { from: '2026-11-01', to: '2026-11-15' } })).toEqual({ period: 'custom', from: '2026-11-01', to: '2026-11-15' });
  });

  it('explains a wrong custom period', () => {
    expect(rangeError({ from: '', to: '2026-11-29' })).toBe('Укажите обе даты периода.');
    expect(rangeError({ from: '0002-11-29', to: '2026-11-29' })).toBe('Укажите обе даты периода.');
    expect(rangeError({ from: '2026-11-29', to: '2026-11-01' })).toBe('Дата начала позже даты конца.');
    expect(rangeError({ from: '2026-11-01', to: '2026-12-01' }, { maxDays: 31 })).toBeNull();
    expect(rangeError({ from: '2026-10-31', to: '2026-12-01' }, { maxDays: 31 })).toBe('Период - не больше 31 дня.');
    expect(rangeError({ from: '2026-11-01', to: '2026-11-30' }, { max: '2026-11-29' })).toBe('Дата конца - не позже 29.11.2026.');
  });

  it('dates a trip by its service date or by the local date of the planned start', () => {
    const t = { planned_start: '2026-11-28T22:19:00Z' };
    expect(tripDay(t, 'Europe/Moscow')).toBe('2026-11-29');
    expect(tripDay(t, 'UTC')).toBe('2026-11-28');
    expect(tripDay({ ...t, service_date: '2026-11-28' }, 'Europe/Moscow')).toBe('2026-11-28');
    expect(tripDay({ ...t, service_date: 'bad' }, 'Europe/Moscow')).toBe('2026-11-29');
    expect(tripDay({ planned_start: '' })).toBe('');
    const week = { from: '2026-11-23', to: '2026-11-29' };
    expect(['2026-11-22', '2026-11-23', '2026-11-29', '2026-11-30', ''].map((d) => inRange(d, week))).toEqual([false, true, true, false, false]);
    expect(inRange('2026-01-01', null)).toBe(true);
    expect(daySpan(['2026-11-29', '', '2026-11-28', '2026-11-29'])).toEqual({ from: '2026-11-28', to: '2026-11-29' });
    expect(daySpan([])).toBeNull();
  });

  it('shows all plan days by default only when the plan has no trips today', () => {
    const q = { period: '', from: '', to: '' };
    expect(tripsPeriod(q, '2026-11-29', ['2026-11-28', '2026-11-29'])).toEqual({ period: { preset: 'today', range: { from: '2026-11-29', to: '2026-11-29' } }, fallback: false });
    expect(tripsPeriod(q, '2026-11-29', ['2026-11-28', ''])).toEqual({ period: { preset: 'all', range: null }, fallback: true });
    expect(tripsPeriod(q, '2026-11-29', [])).toEqual({ period: { preset: 'today', range: { from: '2026-11-29', to: '2026-11-29' } }, fallback: false });
    expect(tripsPeriod({ ...q, period: 'today' }, '2026-11-29', ['2026-11-28']).fallback).toBe(false);
    expect(tripsPeriod({ ...q, period: 'all' }, '2026-11-29', ['2026-11-29'])).toEqual({ period: { preset: 'all', range: null }, fallback: false });
    expect(tripsPeriod({ ...q, period: 'yesterday' }, '2026-11-29', ['2026-11-29']).period.range).toEqual({ from: '2026-11-28', to: '2026-11-28' });
  });

  it('labels periods with dates', () => {
    expect(rangeLabel({ from: '2026-11-29', to: '2026-11-29' })).toBe('29.11.2026');
    expect(rangeLabel({ from: '2026-11-23', to: '2026-11-29' })).toBe('23.11-29.11.2026');
    expect(rangeLabel({ from: '2026-12-28', to: '2027-01-03' })).toBe('28.12.2026-03.01.2027');
    expect(periodLabel({ preset: 'today', range: { from: '2026-11-29', to: '2026-11-29' } })).toBe('Сегодня, 29.11.2026');
    expect(periodLabel({ preset: '7d', range: { from: '2026-11-23', to: '2026-11-29' } })).toBe('Последние 7 дней, 23.11-29.11.2026');
    expect(periodLabel({ preset: 'custom', range: { from: '2026-11-01', to: '2026-11-15' } })).toBe('01.11-15.11.2026');
    expect(periodLabel({ preset: 'all', range: null })).toBe('Все дни плана');
    expect([1, 3, 7, 21, 31].map(daysText)).toEqual(['1 день', '3 дня', '7 дней', '21 день', '31 день']);
  });
});
