/**
 * Контексты приложения: сессия (ключ доступа, клиент API и права роли) и
 * live-данные потока изменений. LiveProvider держит одно соединение
 * WebSocket на всё приложение, следит за состоянием сети, раз в секунду
 * обновляет "сейчас" для подписей "N с назад" и отмечает уведомления
 * прочитанными.
 */
import { createContext, useCallback, useContext, useEffect, useMemo, useReducer, useRef, useState, type ReactNode } from 'react';
import { ApiClient } from '../api/client';
import type { Capabilities } from '../auth/role';
import type { DemoHandle } from '../demo/handle';
import { initialLiveState, liveReducer, type LiveState } from '../live/store';
import { StreamConnection, type SocketLike } from '../live/stream';

/** Сессия: клиент API, права роли ключа, выход и, в демо-режиме, управление генератором. */
export interface Session {
  client: ApiClient;
  caps: Capabilities;
  signOut: () => void;
  demo: DemoHandle | null;
}

/** Live-данные: состояние потока, признак сети, текущий момент (мс эпохи) и отметка уведомлений прочитанными. */
export interface Live {
  state: LiveState;
  online: boolean;
  now: number;
  markNoticesRead: () => void;
}

const SessionContext = createContext<Session | null>(null);
const LiveContext = createContext<Live | null>(null);

/** Поставщик сессии для дочерних компонентов. */
export function SessionProvider({ session, children }: { session: Session; children: ReactNode }) {
  return <SessionContext.Provider value={session}>{children}</SessionContext.Provider>;
}

/** Текущая сессия; вне SessionProvider - ошибка программы. */
export function useSession(): Session {
  const s = useContext(SessionContext);
  if (!s) {
    throw new Error('useSession outside SessionProvider');
  }
  return s;
}

/** Текущие live-данные; вне LiveProvider - ошибка программы. */
export function useLive(): Live {
  const l = useContext(LiveContext);
  if (!l) {
    throw new Error('useLive outside LiveProvider');
  }
  return l;
}

/** Признак сети браузера с подпиской на события online и offline. */
function useOnline(): boolean {
  const [online, setOnline] = useState(() => navigator.onLine);
  useEffect(() => {
    const up = () => {
      setOnline(true);
    };
    const down = () => {
      setOnline(false);
    };
    window.addEventListener('online', up);
    window.addEventListener('offline', down);
    return () => {
      window.removeEventListener('online', up);
      window.removeEventListener('offline', down);
    };
  }, []);
  return online;
}

/** Текущий момент, обновляемый с периодом periodMs. */
function useNow(periodMs: number): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const id = window.setInterval(() => {
      setNow(Date.now());
    }, periodMs);
    return () => {
      window.clearInterval(id);
    };
  }, [periodMs]);
  return now;
}

/** Поставщик live-данных: одно подключение к потоку изменений на клиент client через фабрику сокетов createSocket. */
export function LiveProvider({ client, createSocket, children }: { client: ApiClient; createSocket: (url: string) => SocketLike; children: ReactNode }) {
  const [state, dispatch] = useReducer(liveReducer, initialLiveState);
  const online = useOnline();
  const now = useNow(1000);
  const conn = useRef<StreamConnection | null>(null);
  useEffect(() => {
    const c = new StreamConnection(client, dispatch, {
      createSocket,
      location: window.location,
      setTimer: (fn, ms) => window.setTimeout(fn, ms),
      clearTimer: (h) => {
        window.clearTimeout(h as number);
      },
      now: () => Date.now(),
      isOnline: () => navigator.onLine,
    });
    conn.current = c;
    c.start();
    return () => {
      c.stop();
      conn.current = null;
      dispatch({ type: 'reset' });
    };
  }, [client, createSocket]);
  useEffect(() => {
    if (online) {
      conn.current?.online();
    }
  }, [online]);
  const markNoticesRead = useCallback(() => {
    dispatch({ type: 'notices-read', at: Date.now() });
  }, []);
  const value = useMemo(() => ({ state, online, now, markNoticesRead }), [state, online, now, markNoticesRead]);
  return <LiveContext.Provider value={value}>{children}</LiveContext.Provider>;
}
