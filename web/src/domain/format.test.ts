import { describe, expect, it } from 'vitest';
import { NO_VALUE, formatAgo, formatDateTime, formatDelta, formatDistance, formatDuration, formatTime, formatWindow, lowerFirst, parseTime, plural, timeZoneLabel } from './format';

describe('format', () => {
  it('formats times in an explicit time zone', () => {
    expect(formatTime('2026-11-28T04:05:06Z', 'UTC')).toBe('04:05:06');
    expect(formatTime('2026-11-28T04:05:06Z', 'Asia/Yekaterinburg')).toBe('09:05:06');
    expect(formatDateTime('2026-11-28T04:05:06Z', 'UTC')).toBe('28.11 04:05:06');
    expect(formatWindow('2026-11-28T04:00:00Z', '2026-11-28T04:28:00Z', 'UTC')).toBe('04:00-04:28');
  });

  it('treats missing and zero dates as no value', () => {
    expect(parseTime(null)).toBeNull();
    expect(parseTime('0001-01-01T00:00:00Z')).toBeNull();
    expect(formatTime(undefined)).toBe(NO_VALUE);
    expect(formatTime('not a date')).toBe(NO_VALUE);
  });

  it('formats durations, distances and deltas with a plain hyphen', () => {
    expect(formatDuration(45)).toBe('45 с');
    expect(formatDuration(84)).toBe('1 мин 24 с');
    expect(formatDuration(120)).toBe('2 мин');
    expect(formatDuration(7500)).toBe('2 ч 05 мин');
    expect(formatDuration(-1)).toBe(NO_VALUE);
    expect(formatDistance(186.4)).toBe('186 м');
    expect(formatDistance(1234)).toBe('1,2 км');
    expect(formatDelta(250)).toBe('+4 мин 10 с');
    expect(formatDelta(-30)).toBe('-30 с');
    expect(formatDelta(0)).toBe('0 с');
    expect(formatDelta(null)).toBe(NO_VALUE);
  });

  it('describes age relative to now', () => {
    const now = new Date('2026-11-28T10:00:00Z');
    expect(formatAgo('2026-11-28T09:59:58Z', now)).toBe('только что');
    expect(formatAgo('2026-11-28T09:59:48Z', now)).toBe('12 с назад');
    expect(formatAgo('2026-11-28T09:57:00Z', now)).toBe('3 мин назад');
    expect(formatAgo('2026-11-28T10:00:30Z', now)).toBe('только что');
  });

  it('labels time zones and declines nouns', () => {
    expect(timeZoneLabel(new Date('2026-11-28T00:00:00Z'), 'UTC')).toBe('UTC');
    expect(timeZoneLabel(new Date('2026-11-28T00:00:00Z'), 'Asia/Yekaterinburg')).toBe('UTC+5');
    expect(plural(1, 'рейс', 'рейса', 'рейсов')).toBe('рейс');
    expect(plural(3, 'рейс', 'рейса', 'рейсов')).toBe('рейса');
    expect(plural(11, 'рейс', 'рейса', 'рейсов')).toBe('рейсов');
    expect(plural(25, 'рейс', 'рейса', 'рейсов')).toBe('рейсов');
  });

  it('lowers the first letter but keeps acronyms', () => {
    expect(lowerFirst('Длинный разрыв в данных ГЛОНАСС/GPS')).toBe('длинный разрыв в данных ГЛОНАСС/GPS');
    expect(lowerFirst('Сегодня')).toBe('сегодня');
    expect(lowerFirst('КП пройден раньше допуска')).toBe('КП пройден раньше допуска');
    expect(lowerFirst('ГЛОНАСС/GPS-выброс')).toBe('ГЛОНАСС/GPS-выброс');
    expect(lowerFirst('№ 7')).toBe('№ 7');
    expect(lowerFirst('')).toBe('');
  });
});
