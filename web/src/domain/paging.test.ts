import { describe, expect, it } from 'vitest';
import { DEFAULT_PAGE_SIZE, groupRepeats, pageNumbers, pageOf, pageSize, repeatKey } from './paging';

describe('pageSize', () => {
  it('accepts only the offered sizes', () => {
    expect(pageSize('10')).toBe(10);
    expect(pageSize('50')).toBe(50);
    expect(pageSize('')).toBe(DEFAULT_PAGE_SIZE);
    expect(pageSize('13')).toBe(DEFAULT_PAGE_SIZE);
    expect(pageSize('abc')).toBe(DEFAULT_PAGE_SIZE);
    expect(pageSize('', 10)).toBe(10);
  });
});

describe('pageOf', () => {
  it('slices the requested page', () => {
    expect(pageOf(45, '2', 20)).toEqual({ page: 2, pages: 3, size: 20, from: 20, to: 40, total: 45 });
    expect(pageOf(45, 3, 20)).toMatchObject({ from: 40, to: 45 });
  });
  it('clamps out-of-range and invalid numbers', () => {
    expect(pageOf(45, '9', 20).page).toBe(3);
    expect(pageOf(45, '0', 20).page).toBe(1);
    expect(pageOf(45, '-2', 20).page).toBe(1);
    expect(pageOf(45, 'x', 20).page).toBe(1);
    expect(pageOf(45, '', 20).page).toBe(1);
  });
  it('gives one empty page for an empty list', () => {
    expect(pageOf(0, '4', 10)).toEqual({ page: 1, pages: 1, size: 10, from: 0, to: 0, total: 0 });
  });
});

describe('groupRepeats', () => {
  const items = [
    { id: 1, k: 'a' },
    { id: 2, k: 'b' },
    { id: 3, k: 'a' },
    { id: 4, k: 'c' },
    { id: 5, k: 'a' },
  ];
  it('keeps the first position and the inner order', () => {
    const g = groupRepeats(items, (x) => x.k);
    expect(g.map((x) => x.key)).toEqual(['a', 'b', 'c']);
    expect(g[0]?.items.map((x) => x.id)).toEqual([1, 3, 5]);
    expect(g[0]?.head.id).toBe(1);
  });
  it('keeps the total count', () => {
    const g = groupRepeats(items, (x) => x.k);
    expect(g.reduce((n, x) => n + x.items.length, 0)).toBe(items.length);
  });
  it('returns no groups for an empty list', () => {
    expect(groupRepeats([], () => '')).toEqual([]);
  });
});

describe('pageNumbers', () => {
  it('lists all pages when there are few', () => {
    expect(pageNumbers(2, 5)).toEqual([1, 2, 3, 4, 5]);
  });
  it('keeps the ends and the neighbours with gaps', () => {
    expect(pageNumbers(6, 12)).toEqual([1, null, 5, 6, 7, null, 12]);
    expect(pageNumbers(1, 12)).toEqual([1, 2, 3, 4, null, 12]);
    expect(pageNumbers(12, 12)).toEqual([1, null, 9, 10, 11, 12]);
  });
});

describe('repeatKey', () => {
  it('joins the same type of one bus and falls back to the trip', () => {
    const a = { vehicle_id: 'B1', trip_id: 'T1', event: { type: 'OFF_ROUTE' } };
    expect(repeatKey(a)).toBe(repeatKey({ ...a, trip_id: 'T2' }));
    expect(repeatKey(a)).not.toBe(repeatKey({ ...a, event: { type: 'LINK_OUTAGE' } }));
    expect(repeatKey({ ...a, vehicle_id: '' })).toBe('trip:T1|OFF_ROUTE');
  });
});
