import { describe, expect, it } from 'vitest';
import { makePosition } from '../testing/fixtures';
import { STREAM_STALE_AFTER_MS, freshnessView, isPositionStale, positionAgeS } from './freshness';
import { initialLiveState, type LiveState } from './store';

const live = (over: Partial<LiveState>): LiveState => ({ ...initialLiveState, ...over });

describe('freshness', () => {
  const now = Date.parse('2026-11-28T10:00:00Z');

  it('is live only with an open stream and a snapshot', () => {
    expect(freshnessView(live({ connection: 'open', hasSnapshot: true, lastSyncAt: now - 3000 }), true, now).kind).toBe('live');
    expect(freshnessView(live({ connection: 'open', hasSnapshot: false }), true, now).kind).toBe('connecting');
    expect(freshnessView(live({ connection: 'connecting' }), true, now).label).toBe('Подключение');
  });

  it('reports offline before anything else except denied access', () => {
    expect(freshnessView(live({ connection: 'open', hasSnapshot: true, lastSyncAt: now - 60_000 }), false, now)).toEqual({
      kind: 'offline',
      label: 'Нет сети',
      detail: 'последние данные 1 мин назад',
    });
    expect(freshnessView(live({ connection: 'denied' }), false, now).kind).toBe('denied');
  });

  it('becomes stale after a long disconnection', () => {
    const base = live({ connection: 'reconnecting', hasSnapshot: true, lastSyncAt: now - 20_000 });
    expect(freshnessView({ ...base, disconnectedAt: now - 1000 }, true, now).kind).toBe('connecting');
    const stale = freshnessView({ ...base, disconnectedAt: now - STREAM_STALE_AFTER_MS - 1 }, true, now);
    expect(stale.kind).toBe('stale');
    expect(stale.detail).toBe('последние данные 20 с назад, идёт переподключение');
  });

  it('judges vehicle positions by receive time against the server clock', () => {
    const p = makePosition({ received_at: '2026-11-28T09:59:30Z' });
    expect(positionAgeS(p, now)).toBe(30);
    expect(isPositionStale(p, now)).toBe(false);
    expect(isPositionStale(makePosition({ received_at: '2026-11-28T09:58:00Z' }), now)).toBe(true);
    expect(isPositionStale(makePosition({ received_at: '2026-11-28T09:59:59Z', stale: true }), now)).toBe(true);
    expect(isPositionStale(makePosition({ received_at: 'bad' }), now)).toBe(true);
  });
});
