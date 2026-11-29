import { describe, expect, it } from 'vitest';
import type { StorageLike } from '../auth/session';
import {
  addWidget,
  decodeLayout,
  DEFAULT_PRESET,
  encodeLayout,
  LAYOUT_KEY,
  loadLayout,
  moveWidget,
  moveWidgetTo,
  packRows,
  presetLayout,
  PRESET_IDS,
  PRESETS,
  removeWidget,
  resizeWidget,
  saveLayout,
  sizeLabel,
  sizeSpan,
  widgetAllowed,
  widgetPosition,
  WIDGET_KINDS,
  WIDGETS,
  type BoardLayout,
} from './layout';

/** Хранилище в памяти для проверки записи и чтения. */
function memoryStorage(): StorageLike & { data: Map<string, string> } {
  const data = new Map<string, string>();
  return {
    data,
    getItem: (k) => data.get(k) ?? null,
    setItem: (k, v) => {
      data.set(k, v);
    },
    removeItem: (k) => {
      data.delete(k);
    },
  };
}

/** Хранилище, которое запрещает любое обращение (приватный режим, запрет сайта). */
const brokenStorage: StorageLike = {
  getItem: () => {
    throw new Error('denied');
  },
  setItem: () => {
    throw new Error('denied');
  },
  removeItem: () => {
    throw new Error('denied');
  },
};

/** Запись раскладки в формате хранилища с заданными полями. */
function record(over: Record<string, unknown>): string {
  return JSON.stringify({ version: 1, preset: 'manager', items: [{ kind: 'map', size: '2x2' }], ...over });
}

/** Виды виджетов раскладки по порядку. */
function kinds(l: BoardLayout): string[] {
  return l.items.map((i) => i.kind);
}

describe('wallboard presets', () => {
  it('starts with the dispatcher preset: clock, the counters of the former board, network map, attention list and trips by hour', () => {
    expect(DEFAULT_PRESET).toBe('dispatcher');
    const l = presetLayout('dispatcher');
    expect(kinds(l)).toEqual(['clock', 'kpi-in-progress', 'kpi-failing', 'kpi-decisions', 'map', 'list-attention', 'chart-hours', 'kpi-passed', 'kpi-stale']);
    expect(PRESETS.dispatcher.label).toBe('Диспетчерская');
  });

  it('gives the manager decisions, deviations and delays by route with day KPIs', () => {
    const l = presetLayout('manager');
    expect(PRESETS.manager.label).toBe('Руководитель');
    expect(kinds(l)).toEqual(['clock', 'kpi-finished', 'kpi-pass-share', 'kpi-deviations', 'chart-decisions', 'chart-deviations', 'chart-hours', 'chart-delays']);
  });

  it('fills a landscape screen of 4 x 4 and a portrait screen of 2 x 8 without holes in every preset', () => {
    for (const id of PRESET_IDS) {
      const l = presetLayout(id);
      const cells = l.items.reduce((n, i) => n + sizeSpan(i.size).cols * sizeSpan(i.size).rows, 0);
      expect(cells, id).toBe(16);
      expect(packRows(l.items, 4), id).toBe(4);
      expect(packRows(l.items, 2), id).toBe(8);
      expect(new Set(kinds(l)).size, id).toBe(l.items.length);
    }
  });

  it('packs widgets densely like the browser grid and narrows wide widgets to one column', () => {
    expect(packRows([], 4)).toBe(0);
    expect(packRows([{ kind: 'map', size: '2x2' }, { kind: 'clock', size: '1x1' }, { kind: 'chart-hours', size: '2x1' }, { kind: 'kpi-stale', size: '1x1' }], 4)).toBe(2);
    expect(packRows([{ kind: 'clock', size: '1x1' }, { kind: 'chart-hours', size: '2x1' }, { kind: 'kpi-stale', size: '1x1' }], 2)).toBe(2);
    expect(packRows([{ kind: 'map', size: '2x2' }, { kind: 'chart-hours', size: '2x1' }], 1)).toBe(3);
  });

  it('returns a copy that does not change the preset', () => {
    const l = presetLayout('dispatcher');
    l.items[0] = { kind: 'map', size: '2x2' };
    expect(presetLayout('dispatcher').items[0]).toEqual({ kind: 'clock', size: '1x1' });
  });

  it('describes every widget kind with a unique catalog name', () => {
    const names = WIDGET_KINDS.map((k) => WIDGETS[k].name);
    expect(new Set(names).size).toBe(WIDGET_KINDS.length);
    expect(WIDGETS.map.description).toContain('ГЛОНАСС/GPS');
    expect(WIDGET_KINDS).toHaveLength(20);
    expect(['kpi-in-progress', 'kpi-failing', 'kpi-decisions', 'kpi-passed', 'kpi-stale', 'list-attention', 'clock'].every((k) => (WIDGET_KINDS as readonly string[]).includes(k))).toBe(true);
  });
});

describe('wallboard layout storage', () => {
  it('round-trips a layout through the versioned record', () => {
    const l: BoardLayout = { preset: 'manager', items: [{ kind: 'clock', size: '2x1' }, { kind: 'map', size: '1x1' }] };
    const text = encodeLayout(l);
    expect(JSON.parse(text)).toEqual({ version: 1, preset: 'manager', items: [{ kind: 'clock', size: '2x1' }, { kind: 'map', size: '1x1' }] });
    expect(decodeLayout(text)).toEqual(l);
    expect(LAYOUT_KEY).toBe('transitlab.wallboard.v1');
  });

  it('keeps an empty board the user chose', () => {
    expect(decodeLayout(record({ items: [] }))).toEqual({ preset: 'manager', items: [] });
  });

  it('falls back to the default preset for a missing, damaged or invalid record', () => {
    const fallback = presetLayout(DEFAULT_PRESET);
    const bad = [
      null,
      '',
      '{',
      'null',
      '[]',
      '"map"',
      record({ version: 2 }),
      record({ version: '1' }),
      record({ preset: 'boss' }),
      record({ items: 'map' }),
      record({ items: [null] }),
      record({ items: [{ kind: 'weather', size: '1x1' }] }),
      record({ items: [{ kind: 'map', size: '3x3' }] }),
      record({ items: [{ kind: 'map' }] }),
      record({ items: [{ kind: 'map', size: '1x1' }, { kind: 'map', size: '2x2' }] }),
    ];
    for (const text of bad) {
      expect(decodeLayout(text), String(text)).toEqual(fallback);
    }
  });

  it('accepts a longer list only when every widget is known and unique', () => {
    const all = WIDGET_KINDS.map((kind) => ({ kind, size: '1x1' }));
    expect(decodeLayout(record({ items: all })).items).toHaveLength(WIDGET_KINDS.length);
    expect(decodeLayout(record({ items: [...all, { kind: 'map', size: '1x1' }] }))).toEqual(presetLayout(DEFAULT_PRESET));
  });

  it('saves and loads the layout per device and survives a storage that refuses access', () => {
    const storage = memoryStorage();
    expect(loadLayout(storage)).toEqual(presetLayout('dispatcher'));
    const l: BoardLayout = { preset: 'dispatcher', items: [{ kind: 'chart-link', size: '2x2' }] };
    expect(saveLayout(storage, l)).toBe(true);
    expect(storage.data.get('transitlab.wallboard.v1')).toBe(encodeLayout(l));
    expect(loadLayout(storage)).toEqual(l);
    storage.data.set(LAYOUT_KEY, '{"version":1,"preset":"dispatcher","items":[{"kind":"chart-link","size":"9x9"}]}');
    expect(loadLayout(storage)).toEqual(presetLayout('dispatcher'));
    expect(loadLayout(brokenStorage)).toEqual(presetLayout('dispatcher'));
    expect(loadLayout(null)).toEqual(presetLayout('dispatcher'));
    expect(saveLayout(brokenStorage, l)).toBe(false);
    expect(saveLayout(null, l)).toBe(false);
  });
});

describe('wallboard layout editing', () => {
  const base: BoardLayout = {
    preset: 'dispatcher',
    items: [
      { kind: 'kpi-online', size: '1x1' },
      { kind: 'map', size: '2x2' },
      { kind: 'clock', size: '1x1' },
    ],
  };

  it('adds a widget at the end with its default size and never twice', () => {
    const l = addWidget(base, 'chart-hours');
    expect(l.items.at(-1)).toEqual({ kind: 'chart-hours', size: '2x1' });
    expect(addWidget(l, 'chart-hours')).toBe(l);
    expect(addWidget(base, 'list-attention').items.at(-1)).toEqual({ kind: 'list-attention', size: '2x2' });
  });

  it('removes and resizes widgets without touching the others', () => {
    expect(kinds(removeWidget(base, 'map'))).toEqual(['kpi-online', 'clock']);
    expect(removeWidget(base, 'chart-link')).toBe(base);
    expect(resizeWidget(base, 'clock', '2x2').items).toEqual([
      { kind: 'kpi-online', size: '1x1' },
      { kind: 'map', size: '2x2' },
      { kind: 'clock', size: '2x2' },
    ]);
    expect(base.items[2]).toEqual({ kind: 'clock', size: '1x1' });
  });

  it('moves a widget one place earlier or later and stops at the edges', () => {
    expect(kinds(moveWidget(base, 'clock', -1))).toEqual(['kpi-online', 'clock', 'map']);
    expect(kinds(moveWidget(base, 'kpi-online', 1))).toEqual(['map', 'kpi-online', 'clock']);
    expect(moveWidget(base, 'kpi-online', -1)).toBe(base);
    expect(moveWidget(base, 'clock', 1)).toBe(base);
    expect(moveWidget(base, 'chart-link', 1)).toBe(base);
  });

  it('drops a dragged widget before or after another one or at the end', () => {
    expect(kinds(moveWidgetTo(base, 'clock', 'kpi-online', true))).toEqual(['clock', 'kpi-online', 'map']);
    expect(kinds(moveWidgetTo(base, 'kpi-online', 'map', false))).toEqual(['map', 'kpi-online', 'clock']);
    expect(kinds(moveWidgetTo(base, 'kpi-online', null, false))).toEqual(['map', 'clock', 'kpi-online']);
    expect(moveWidgetTo(base, 'map', 'map', true)).toBe(base);
    expect(moveWidgetTo(base, 'kpi-online', 'map', true)).toBe(base);
    expect(moveWidgetTo(base, 'chart-link', 'map', true)).toBe(base);
    expect(moveWidgetTo(base, 'map', 'chart-link', true)).toBe(base);
  });

  it('reports positions, spans and size labels', () => {
    expect(widgetPosition(base, 'map')).toBe(2);
    expect(widgetPosition(base, 'chart-link')).toBe(0);
    expect(sizeSpan('2x1')).toEqual({ cols: 2, rows: 1 });
    expect(sizeSpan('2x2')).toEqual({ cols: 2, rows: 2 });
    expect(sizeLabel('2x1')).toBe('2 на 1');
  });

  it('hides the event queue from the manager like the events section', () => {
    expect(widgetAllowed('list-events', { role: 'manager' })).toBe(false);
    expect(widgetAllowed('list-events', { role: 'dispatcher' })).toBe(true);
    expect(widgetAllowed('list-events', { role: 'engineer' })).toBe(true);
    expect(WIDGET_KINDS.filter((k) => !widgetAllowed(k, { role: 'manager' }))).toEqual(['list-events']);
  });
});
