import { describe, expect, it } from 'vitest';
import type { ApiFailure } from '../api/client';
import { lastDelay } from './connection';
import { ConnectionMonitor, PROBE_TIMEOUT_MS, probeDelayMs, type HealthSource, type MonitorEnv, type PageEvents } from './monitor';

/** Ручные часы с таймерами: advance выполняет наступившие таймеры по порядку. */
class Clock {
  now = Date.UTC(2026, 10, 29, 2, 0, 0);
  private seq = 0;
  private readonly timers = new Map<number, { at: number; fn: () => void }>();

  readonly set = (fn: () => void, ms: number): unknown => {
    this.seq += 1;
    this.timers.set(this.seq, { at: this.now + ms, fn });
    return this.seq;
  };

  readonly clear = (handle: unknown): void => {
    this.timers.delete(handle as number);
  };

  advance(ms: number): void {
    const end = this.now + ms;
    for (;;) {
      let next: [number, { at: number; fn: () => void }] | null = null;
      for (const entry of this.timers) {
        if (entry[1].at <= end && (!next || entry[1].at < next[1].at)) {
          next = entry;
        }
      }
      if (!next) {
        break;
      }
      this.timers.delete(next[0]);
      this.now = Math.max(this.now, next[1].at);
      next[1].fn();
    }
    this.now = end;
  }
}

/** Проверка, ответ на которую задаёт тест. */
interface Call {
  signal: AbortSignal;
  resolve: () => void;
  reject: (err: unknown) => void;
}

/** Источник проверок с ручными ответами и рассылкой неудачных запросов. */
class FakeSource implements HealthSource {
  readonly calls: Call[] = [];
  private readonly listeners = new Set<(f: ApiFailure) => void>();

  health(signal: AbortSignal): Promise<void> {
    return new Promise((resolve, reject) => {
      this.calls.push({ signal, resolve, reject });
      signal.addEventListener('abort', () => {
        reject(new DOMException('aborted', 'AbortError'));
      });
    });
  }

  onFailure(fn: (f: ApiFailure) => void): () => void {
    this.listeners.add(fn);
    return () => {
      this.listeners.delete(fn);
    };
  }

  fail(f: ApiFailure): void {
    for (const fn of this.listeners) {
      fn(f);
    }
  }

  get subscribers(): number {
    return this.listeners.size;
  }
}

/** Хранилище в памяти. */
class MemoryStorage {
  readonly data = new Map<string, string>();
  getItem(key: string): string | null {
    return this.data.get(key) ?? null;
  }
  setItem(key: string, value: string): void {
    this.data.set(key, value);
  }
}

const tick = () => new Promise((r) => setTimeout(r, 0));

/** Наблюдатель с ручными часами, видимостью вкладки, хранилищем и захваченными событиями страницы. */
function harness(storage = new MemoryStorage(), clock = new Clock()) {
  const page = { visible: true, events: null as PageEvents | null };
  const env: MonitorEnv = {
    now: () => clock.now,
    perf: () => clock.now,
    setTimer: clock.set,
    clearTimer: clock.clear,
    visible: () => page.visible,
    storage,
    storageKey: 'transitlab.connection.test',
    listen: (events) => {
      page.events = events;
      return () => {
        page.events = null;
      };
    },
  };
  return { monitor: new ConnectionMonitor(env), clock, page, storage, source: new FakeSource() };
}

/** Отвечает на последнюю проверку и даёт наблюдателю записать результат. */
async function answer(source: FakeSource): Promise<void> {
  source.calls[source.calls.length - 1]?.resolve();
  await tick();
}

describe('connection monitor', () => {
  it('measures one probe at a time and repeats every 5 s', async () => {
    const h = harness();
    h.monitor.attach(h.source);
    h.clock.advance(0);
    expect(h.source.calls).toHaveLength(1);
    h.clock.advance(42);
    await answer(h.source);
    expect(lastDelay(h.monitor.snapshot().history)).toBe(42);
    h.clock.advance(4999);
    expect(h.source.calls).toHaveLength(1);
    h.clock.advance(1);
    expect(h.source.calls).toHaveLength(2);
    h.clock.advance(3000);
    expect(h.source.calls).toHaveLength(2);
    expect(h.source.calls[1]?.signal.aborted).toBe(false);
  });

  it('counts a probe without an answer in 5 s as failed and backs off to 30 s after three failures', async () => {
    const h = harness();
    h.monitor.attach(h.source);
    h.clock.advance(0);
    const start = h.clock.now;
    const gaps: number[] = [];
    for (let i = 0; i < 7; i += 1) {
      h.clock.advance(PROBE_TIMEOUT_MS);
      await tick();
      const before = h.source.calls.length;
      const from = h.clock.now;
      while (h.source.calls.length === before) {
        h.clock.advance(1000);
      }
      gaps.push(h.clock.now - from);
    }
    expect(gaps).toEqual([5000, 5000, 5000, 10_000, 20_000, 30_000, 30_000]);
    const history = h.monitor.snapshot().history;
    expect(history.probes.map((p) => p[1])).toEqual([null, null, null, null, null, null, null]);
    expect(history.outages).toEqual([[start, null]]);
    h.clock.advance(80);
    await answer(h.source);
    expect(h.monitor.snapshot().history.outages).toEqual([[start, h.clock.now - 80]]);
    expect(probeDelayMs(0)).toBe(5000);
  });

  it('pauses while the tab is hidden and probes at once when it is shown again', async () => {
    const h = harness();
    h.page.visible = false;
    h.monitor.attach(h.source);
    h.clock.advance(20_000);
    expect(h.source.calls).toHaveLength(0);
    h.page.visible = true;
    h.page.events?.visibility();
    h.clock.advance(0);
    expect(h.source.calls).toHaveLength(1);
    h.page.visible = false;
    h.page.events?.visibility();
    await tick();
    expect(h.source.calls[0]?.signal.aborted).toBe(true);
    expect(h.monitor.snapshot().history.probes).toEqual([]);
    h.clock.advance(60_000);
    expect(h.source.calls).toHaveLength(1);
  });

  it('records api failures once per client and stops with the last component', () => {
    const h = harness();
    const first = h.monitor.attach(h.source);
    const second = h.monitor.attach(h.source);
    expect(h.source.subscribers).toBe(1);
    h.source.fail({ kind: 'server', status: 503, method: 'GET', path: '/api/v1/trips' });
    h.source.fail({ kind: 'network', status: 0, method: 'GET', path: '/api/v1/vehicles' });
    first();
    first();
    expect(h.monitor.active).toBe(true);
    h.source.fail({ kind: 'timeout', status: 0, method: 'GET', path: '/api/v1/me' });
    second();
    expect(h.monitor.active).toBe(false);
    expect(h.source.subscribers).toBe(0);
    expect(h.monitor.snapshot().history.api.map((a) => a[1])).toEqual(['503', 'network', 'timeout']);
  });

  it('turns stream drops into breaks and counts reconnects', () => {
    const h = harness();
    h.monitor.attach(h.source);
    h.monitor.stream({ connection: 'connecting', hasSnapshot: false, disconnectedAt: null });
    expect(h.monitor.snapshot().stream).toBe('connecting');
    h.monitor.stream({ connection: 'open', hasSnapshot: false, disconnectedAt: null });
    expect(h.monitor.snapshot().stream).toBe('up');
    h.clock.advance(1000);
    const droppedAt = h.clock.now - 400;
    h.monitor.stream({ connection: 'reconnecting', hasSnapshot: true, disconnectedAt: droppedAt });
    h.clock.advance(4000);
    h.monitor.stream({ connection: 'offline', hasSnapshot: true, disconnectedAt: droppedAt });
    h.monitor.stream({ connection: 'open', hasSnapshot: true, disconnectedAt: null });
    const { history, stream } = h.monitor.snapshot();
    expect(stream).toBe('up');
    expect(history.stream).toEqual([[droppedAt, h.clock.now]]);
    expect(history.reconnects).toEqual([h.clock.now]);
    h.monitor.stream({ connection: 'denied', hasSnapshot: true, disconnectedAt: h.clock.now });
    expect(h.monitor.snapshot().stream).toBe('unknown');
  });

  it('counts a first connection longer than the grace period as a stream break', async () => {
    const h = harness();
    h.monitor.attach(h.source);
    const since = h.clock.now;
    h.monitor.stream({ connection: 'connecting', hasSnapshot: false, disconnectedAt: null });
    h.clock.advance(0);
    await answer(h.source);
    for (let i = 0; i < 2; i += 1) {
      h.clock.advance(5000);
      await answer(h.source);
    }
    expect(h.monitor.snapshot().stream).toBe('connecting');
    h.clock.advance(5000);
    await answer(h.source);
    expect(h.monitor.snapshot().stream).toBe('down');
    expect(h.monitor.snapshot().history.stream).toEqual([[since, null]]);
  });

  it('keeps the hour in storage across a reload', async () => {
    const storage = new MemoryStorage();
    const h = harness(storage);
    const detach = h.monitor.attach(h.source);
    h.clock.advance(35);
    await answer(h.source);
    h.source.fail({ kind: 'server', status: 502, method: 'GET', path: '/api/v1/trips' });
    h.clock.advance(1000);
    expect(storage.data.has('transitlab.connection.test')).toBe(true);
    detach();
    const reloaded = harness(storage, h.clock);
    expect(reloaded.monitor.snapshot().history.probes).toEqual(h.monitor.snapshot().history.probes);
    expect(reloaded.monitor.snapshot().history.api).toEqual([[h.clock.now - 1000, '502']]);
  });
});
