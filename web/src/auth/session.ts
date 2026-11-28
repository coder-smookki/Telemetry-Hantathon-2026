/**
 * Хранение ключа доступа в браузере. По умолчанию ключ живёт до закрытия
 * вкладки (sessionStorage); с отметкой "Запомнить на этом устройстве" - в
 * localStorage, что нужно табло и постоянным рабочим местам. Хранилище
 * может быть недоступно (приватный режим, запрет сайта), поэтому каждое
 * обращение защищено и приложение работает без него до перезагрузки.
 */

/** Имя записи с ключом доступа. */
const STORAGE_KEY = 'transitlab.apiKey';

/** Имя записи с последней определённой ролью ключа (не секрет, нужна без сети). */
const ROLE_KEY = 'transitlab.role';

/** Хранилище ключа доступа и последней известной роли. */
export interface SessionStore {
  load(): string | null;
  save(key: string, remember: boolean): void;
  loadRole(): string | null;
  saveRole(role: string): void;
  clear(): void;
}

/** Минимальный интерфейс Web Storage. */
export interface StorageLike {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
  removeItem(key: string): void;
}

/** Возвращает хранилище, если оно доступно; null, если обращение запрещено. */
function safe(get: () => StorageLike): StorageLike | null {
  try {
    return get();
  } catch {
    return null;
  }
}

/** Хранилище ключа поверх временного (session) и постоянного (local) Web Storage. */
export function createSessionStore(session: StorageLike | null, local: StorageLike | null): SessionStore {
  const read = (s: StorageLike | null): string | null => {
    try {
      return s?.getItem(STORAGE_KEY) ?? null;
    } catch {
      return null;
    }
  };
  const readRole = (s: StorageLike | null): string | null => {
    try {
      return s?.getItem(ROLE_KEY) ?? null;
    } catch {
      return null;
    }
  };
  const remove = (s: StorageLike | null) => {
    try {
      s?.removeItem(STORAGE_KEY);
      s?.removeItem(ROLE_KEY);
    } catch {
      return;
    }
  };
  return {
    load: () => read(session) ?? read(local),
    save: (key, remember) => {
      remove(session);
      remove(local);
      try {
        (remember ? local : session)?.setItem(STORAGE_KEY, key);
      } catch {
        return;
      }
    },
    loadRole: () => (read(session) !== null ? readRole(session) : readRole(local)),
    saveRole: (role) => {
      const target = read(session) !== null ? session : local;
      try {
        target?.setItem(ROLE_KEY, role);
      } catch {
        return;
      }
    },
    clear: () => {
      remove(session);
      remove(local);
    },
  };
}

/** Хранилище ключа текущего браузера. */
export function browserSessionStore(): SessionStore {
  return createSessionStore(
    safe(() => window.sessionStorage),
    safe(() => window.localStorage),
  );
}
