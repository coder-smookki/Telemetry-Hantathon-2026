import { describe, expect, it } from 'vitest';
import { axisStep, DAY_SERIES } from './DayChart';

describe('day chart', () => {
  it('picks round axis steps and stacks the parts from passed to not started', () => {
    expect([0, 3, 4, 7, 10, 50, 526].map((m) => axisStep(m))).toEqual([1, 1, 1, 2, 5, 20, 200]);
    expect(DAY_SERIES.map((s) => s.label)).toEqual(['Зачтено', 'Не определено', 'Не зачтено', 'Не начались']);
  });
});
