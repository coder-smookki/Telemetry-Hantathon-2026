import { describe, expect, it } from 'vitest';
import { ApiClient } from '../api/client';
import type { LiveAction } from './store';
import { StreamConnection, type SocketLike, type StreamEnv } from './stream';

class FakeSocket implements SocketLike {
  onopen: ((ev: Event) => void) | null = null;
  onmessage: ((ev: MessageEvent) => void) | null = null;
  onclose: ((ev: CloseEvent) => void) | null = null;
  onerror: ((ev: Event) => void) | null = null;
  closed = false;
  constructor(readonly url: string) {}
  close(): void {
    this.closed = true;
  }
  open(): void {
    this.onopen?.(new Event('open'));
  }
  receive(data: unknown): void {
    this.onmessage?.(new MessageEvent('message', { data: JSON.stringify(data) }));
  }
  drop(): void {
    this.onclose?.(Object.assign(new Event('close'), { code: 1006, reason: '', wasClean: false }));
  }
}

function harness(status = 200, online = true) {
  const sockets: FakeSocket[] = [];
  const timers: (() => void)[] = [];
  const actions: LiveAction[] = [];
  const env: StreamEnv = {
    createSocket: (url) => {
      const s = new FakeSocket(url);
      sockets.push(s);
      return s;
    },
    location: { protocol: 'http:', host: 'app.test' },
    setTimer: (fn) => timers.push(fn),
    clearTimer: () => undefined,
    now: () => 1000,
    isOnline: () => online,
  };
  const client = new ApiClient('key-value-123456', '', () =>
    Promise.resolve(new Response(JSON.stringify({ code: status === 401 ? 'UNAUTHENTICATED' : 'OK', message: '', items: [], server_time: '' }), { status })),
  );
  const conn = new StreamConnection(client, (a) => actions.push(a), env);
  return { sockets, timers, actions, conn };
}

const tick = () => new Promise((r) => setTimeout(r, 0));

describe('stream connection', () => {
  it('reconnects with the last cursor after a drop', async () => {
    const h = harness();
    h.conn.start();
    const first = h.sockets[0];
    expect(first?.url).toBe('ws://app.test/api/v1/ws?api_key=key-value-123456');
    first?.open();
    first?.receive({ type: 'resumed', cursor: 'e1.7' });
    first?.drop();
    await tick();
    expect(h.actions.map((a) => (a.type === 'connection' ? a.state : a.type))).toEqual(['connecting', 'open', 'message', 'reconnecting']);
    h.timers.shift()?.();
    expect(h.sockets[1]?.url).toBe('ws://app.test/api/v1/ws?api_key=key-value-123456&cursor=e1.7');
  });

  it('stops and reports denied access when the key is rejected', async () => {
    const h = harness(401);
    h.conn.start();
    h.sockets[0]?.drop();
    await tick();
    h.timers.shift()?.();
    h.sockets[1]?.drop();
    await tick();
    await tick();
    const last = h.actions.at(-1);
    expect(last).toMatchObject({ type: 'connection', state: 'denied' });
    expect(h.timers).toHaveLength(0);
  });

  it('reports offline when the browser has no network', async () => {
    const h = harness(200, false);
    h.conn.start();
    h.sockets[0]?.drop();
    await tick();
    expect(h.actions.at(-1)).toMatchObject({ type: 'connection', state: 'offline' });
    h.conn.online();
    expect(h.sockets).toHaveLength(2);
  });

  it('ignores unknown messages and closes cleanly on stop', () => {
    const h = harness();
    h.conn.start();
    h.sockets[0]?.receive({ type: 'mystery', cursor: 'x' });
    expect(h.actions.filter((a) => a.type === 'message')).toHaveLength(0);
    h.conn.stop();
    expect(h.sockets[0]?.closed).toBe(true);
    expect(h.conn.lastCursor).toBeNull();
  });

  it('keeps exactly one socket when the network returns during a pending key probe', async () => {
    const sockets: FakeSocket[] = [];
    const timers: (() => void)[] = [];
    const actions: LiveAction[] = [];
    let releaseProbe: () => void = () => undefined;
    const env: StreamEnv = {
      createSocket: (url) => {
        const s = new FakeSocket(url);
        sockets.push(s);
        return s;
      },
      location: { protocol: 'http:', host: 'app.test' },
      setTimer: (fn) => timers.push(fn),
      clearTimer: () => undefined,
      now: () => 1000,
      isOnline: () => true,
    };
    const client = new ApiClient('key-value-123456', '', () =>
      new Promise<Response>((resolve) => {
        releaseProbe = () => {
          resolve(new Response(JSON.stringify({ items: [], server_time: '' }), { status: 200 }));
        };
      }),
    );
    const conn = new StreamConnection(client, (a) => actions.push(a), env);
    conn.start();
    sockets[0]?.drop();
    await tick();
    timers.shift()?.();
    sockets[1]?.drop();
    await tick();
    conn.online();
    sockets[2]?.open();
    releaseProbe();
    await tick();
    await tick();
    expect(timers).toHaveLength(0);
    expect(sockets).toHaveLength(3);
    expect(sockets[2]?.closed).toBe(false);
    expect(actions.at(-1)).toMatchObject({ type: 'connection', state: 'open' });
    sockets[1]?.drop();
    await tick();
    expect(timers).toHaveLength(0);
    expect(sockets).toHaveLength(3);
  });
});
