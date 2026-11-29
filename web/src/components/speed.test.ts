import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { describe, expect, it } from 'vitest';
import { roundedKey, SPEED_MAX_MS, speedAllowed, speedPlan, speedRuns } from './speed';
import { SpeedNumber, SpeedText } from './SpeedText';

/** Текст разметки без тегов и атрибутов - то, что прочитает программа чтения с экрана. */
function visibleText(html: string): string {
  return html.replace(/<[^>]*>/g, '').replace(/&lt;/g, '<').replace(/&gt;/g, '>').replace(/&amp;/g, '&');
}

describe('speedRuns', () => {
  it('splits numbers from labels and units, keeping digit groups and decimals together', () => {
    expect(speedRuns('42 мс')).toEqual([
      { num: true, text: '42' },
      { num: false, text: ' мс' },
    ]);
    expect(speedRuns('1\u00a0234,5 из 12')).toEqual([
      { num: true, text: '1\u00a0234,5' },
      { num: false, text: ' из ' },
      { num: true, text: '12' },
    ]);
    expect(speedRuns('нет связи')).toEqual([{ num: false, text: 'нет связи' }]);
  });
});

describe('speedPlan', () => {
  it('animates only the changed digits and keeps the unit still', () => {
    const p = speedPlan('42 мс', '47 мс');
    expect(p?.dir).toBe('up');
    expect(p?.marks).toEqual([{ cell: 1, prev: '2', delayMs: 0 }]);
  });

  it('moves in the opposite direction when the value falls', () => {
    expect(speedPlan('57 мс', '42 мс')?.dir).toBe('down');
    expect(speedPlan('3/4', '3/5')?.dir).toBe('up');
    expect(speedPlan('10', '9')?.dir).toBe('down');
  });

  it('aligns digits on the right and staggers them left to right within the duration limit', () => {
    const p = speedPlan('9', '10');
    expect(p?.marks.map((m) => [m.cell, m.prev])).toEqual([
      [0, ''],
      [1, '9'],
    ]);
    const many = speedPlan('1111111', '2222222');
    expect(many?.marks).toHaveLength(7);
    const delays = many?.marks.map((m) => m.delayMs) ?? [];
    expect(delays).toEqual([...delays].sort((a, b) => a - b));
    expect(many?.totalMs).toBeLessThanOrEqual(SPEED_MAX_MS);
    expect(many?.totalMs).toBeGreaterThanOrEqual(350);
  });

  it('changes instantly when the words around the number change or nothing changed', () => {
    expect(speedPlan('нет связи', '42 мс')).toBeNull();
    expect(speedPlan('42 мс', 'нет связи')).toBeNull();
    expect(speedPlan('+1 мин', '-1 мин')).toBeNull();
    expect(speedPlan('12', '12')).toBeNull();
  });
});

describe('speedAllowed', () => {
  const base = { lastChangeAt: null, now: 10_000, reducedMotion: false, hidden: false };

  it('allows the animation for a single update', () => {
    expect(speedAllowed(base)).toBe(true);
    expect(speedAllowed({ ...base, lastChangeAt: base.now - SPEED_MAX_MS })).toBe(true);
  });

  it('is instant with reduced motion and on a hidden tab', () => {
    expect(speedAllowed({ ...base, reducedMotion: true })).toBe(false);
    expect(speedAllowed({ ...base, hidden: true })).toBe(false);
  });

  it('skips updates that arrive faster than the animation', () => {
    expect(speedAllowed({ ...base, lastChangeAt: base.now - SPEED_MAX_MS + 1 })).toBe(false);
  });
});

describe('roundedKey', () => {
  it('rounds decimals so the delay pill does not move for tenths', () => {
    expect(roundedKey('4,2 мс')).toBe(roundedKey('4,4 мс'));
    expect(roundedKey('4,2 мс')).not.toBe(roundedKey('4,6 мс'));
    expect(roundedKey('42 мс')).toBe('42 мс');
  });
});

describe('SpeedText', () => {
  it('renders the first value statically, without old digits or animation marks', () => {
    const html = renderToStaticMarkup(createElement(SpeedText, { text: '42 мс' }));
    expect(html).not.toContain('spd__c--run');
    expect(html).not.toContain('data-prev');
    expect(html).toContain('aria-live="off"');
  });

  it('gives screen readers exactly the final value', () => {
    expect(visibleText(renderToStaticMarkup(createElement(SpeedText, { text: '3/4' })))).toBe('3/4');
    expect(visibleText(renderToStaticMarkup(createElement(SpeedText, { text: '<0,1 мс' })))).toBe('<0,1 мс');
    expect(visibleText(renderToStaticMarkup(createElement(SpeedNumber, { value: 12345, format: (v: number) => v.toLocaleString('ru-RU') })))).toBe((12345).toLocaleString('ru-RU'));
  });

  it('numbers its digit cells in the same order as the plan', () => {
    const html = renderToStaticMarkup(createElement(SpeedText, { text: '5 из 12' }));
    expect(html.match(/class="spd__c"/g)).toHaveLength(3);
    expect(speedPlan('5 из 12', '6 из 12')?.marks.map((m) => m.cell)).toEqual([0]);
    expect(speedPlan('5 из 12', '5 из 13')?.marks.map((m) => m.cell)).toEqual([2]);
  });
});
