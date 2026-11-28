import { describe, expect, it } from 'vitest';
import { createSessionStore, type StorageLike } from './session';

function memory(): StorageLike & { data: Map<string, string> } {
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

describe('session store', () => {
  it('keeps the key for the tab unless remembered', () => {
    const session = memory();
    const local = memory();
    const s = createSessionStore(session, local);
    s.save('key-1', false);
    expect(session.data.size).toBe(1);
    expect(local.data.size).toBe(0);
    s.save('key-2', true);
    expect(session.data.size).toBe(0);
    expect(s.load()).toBe('key-2');
    s.clear();
    expect(s.load()).toBeNull();
  });

  it('works when storage is unavailable or throws', () => {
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
    const s = createSessionStore(broken, null);
    expect(() => {
      s.save('k', true);
      s.save('k', false);
      s.clear();
    }).not.toThrow();
    expect(s.load()).toBeNull();
  });
});
