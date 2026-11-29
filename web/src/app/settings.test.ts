import { describe, expect, it } from 'vitest';
import type { StorageLike } from '../auth/session';
import {
  DEFAULT_SETTINGS,
  SETTINGS_KEY,
  SettingsStore,
  clearDeviceData,
  confirmationsAllowed,
  countDeviceData,
  levelAllows,
  loadSettings,
  noticeLevelLabel,
  parseSettings,
  saveSettings,
  type EnumerableStorage,
} from './settings';

function memory(initial: Record<string, string> = {}): EnumerableStorage & { data: Map<string, string> } {
  const data = new Map(Object.entries(initial));
  return {
    data,
    get length() {
      return data.size;
    },
    key: (i) => [...data.keys()][i] ?? null,
    getItem: (k) => data.get(k) ?? null,
    setItem: (k, v) => {
      data.set(k, v);
    },
    removeItem: (k) => {
      data.delete(k);
    },
  };
}

const broken: StorageLike = {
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

describe('device settings', () => {
  it('uses the defaults when nothing is stored or storage is unavailable', () => {
    expect(loadSettings(memory())).toEqual(DEFAULT_SETTINGS);
    expect(loadSettings(null)).toEqual(DEFAULT_SETTINGS);
    expect(loadSettings(broken)).toEqual(DEFAULT_SETTINGS);
    expect(saveSettings(broken, DEFAULT_SETTINGS)).toBe(false);
    expect(saveSettings(null, DEFAULT_SETTINGS)).toBe(false);
  });

  it('round-trips through the versioned key', () => {
    const s = memory();
    const changed = { ...DEFAULT_SETTINGS, highContrast: true, popupDuration: 'sticky' as const, noticeLevel: 'critical' as const, vehicleLabels: false };
    expect(saveSettings(s, changed)).toBe(true);
    expect(SETTINGS_KEY).toBe('transitlab.settings.v1');
    expect(JSON.parse(s.data.get(SETTINGS_KEY) ?? '{}')).toMatchObject({ version: 1, highContrast: true });
    expect(loadSettings(s)).toEqual(changed);
  });

  it('validates every field and ignores records of another version or broken JSON', () => {
    const stored = { version: 1, highContrast: 'yes', reducedMotion: true, popups: false, popupDuration: 'forever', noticeLevel: 'loud', sound: 1, routeLines: false, systemNotices: true, extra: 5 };
    expect(parseSettings(stored)).toEqual({ ...DEFAULT_SETTINGS, reducedMotion: true, popups: false, routeLines: false });
    expect(parseSettings(stored)).not.toHaveProperty('systemNotices');
    expect(parseSettings({ ...stored, version: 2 })).toEqual(DEFAULT_SETTINGS);
    expect(parseSettings([])).toEqual(DEFAULT_SETTINGS);
    expect(parseSettings(null)).toEqual(DEFAULT_SETTINGS);
    expect(loadSettings(memory({ [SETTINGS_KEY]: '{not json' }))).toEqual(DEFAULT_SETTINGS);
  });

  it('migrates the settings of the previous client and removes the old records on save', () => {
    const s = memory({ 'transitlab.contrast': 'high', 'transitlab.noticeLevel': 'critical', 'transitlab.systemNotices': 'on' });
    const loaded = loadSettings(s);
    expect(loaded).toEqual({ ...DEFAULT_SETTINGS, highContrast: true, noticeLevel: 'critical-replies' });
    expect(loaded).not.toHaveProperty('systemNotices');
    saveSettings(s, loaded);
    expect([...s.data.keys()]).toEqual([SETTINGS_KEY]);
    expect(loadSettings(memory({ 'transitlab.noticeLevel': 'off' })).noticeLevel).toBe('off');
  });

  it('filters events and confirmations by the notification level', () => {
    expect(['deviation', 'link-lost', 'decision'].map((k) => levelAllows('all', k as 'deviation'))).toEqual([true, true, true]);
    expect(['deviation', 'link-lost', 'decision'].map((k) => levelAllows('critical-replies', k as 'deviation'))).toEqual([true, true, false]);
    expect(['deviation', 'link-lost', 'decision'].map((k) => levelAllows('critical', k as 'deviation'))).toEqual([true, true, false]);
    expect(['deviation', 'link-lost', 'decision'].map((k) => levelAllows('off', k as 'deviation'))).toEqual([false, false, false]);
    expect(confirmationsAllowed({ popups: true, noticeLevel: 'critical-replies' })).toBe(true);
    expect(confirmationsAllowed({ popups: true, noticeLevel: 'critical' })).toBe(false);
    expect(confirmationsAllowed({ popups: false, noticeLevel: 'all' })).toBe(false);
    expect(noticeLevelLabel('critical-replies')).toBe('Критические события и ответы');
  });

  it('clears only the records of the application on this device', () => {
    const local = memory({ 'transitlab.apiKey': 'k', 'transitlab.settings.v1': '{}', 'transitlab.demo': '{}', 'other.app': 'keep' });
    const session = memory({ 'transitlab.exports': '[]', 'transitlab.role': 'dispatcher' });
    expect(countDeviceData([local, session, null])).toBe(5);
    expect(clearDeviceData([local, session, null])).toBe(5);
    expect([...local.data.keys()]).toEqual(['other.app']);
    expect(session.data.size).toBe(0);
  });

  it('keeps changes in memory when saving fails and notifies subscribers', () => {
    const store = new SettingsStore(broken);
    let calls = 0;
    const off = store.subscribe(() => {
      calls += 1;
    });
    expect(store.update({ highContrast: true })).toBe(false);
    expect(store.snapshot().highContrast).toBe(true);
    store.reset();
    expect(store.snapshot()).toEqual(DEFAULT_SETTINGS);
    off();
    store.update({ sound: true });
    expect(calls).toBe(2);
  });

  it('saves every change and reloads what another tab wrote', () => {
    const s = memory();
    const store = new SettingsStore(s);
    expect(store.update({ routeLines: false })).toBe(true);
    expect(loadSettings(s).routeLines).toBe(false);
    saveSettings(s, { ...DEFAULT_SETTINGS, reducedMotion: true });
    store.reload();
    expect(store.snapshot()).toMatchObject({ reducedMotion: true, routeLines: true });
  });
});
