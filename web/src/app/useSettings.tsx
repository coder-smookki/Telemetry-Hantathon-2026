/**
 * Настройки устройства в React: поставщик над всем приложением (и над
 * экраном входа), хук чтения и изменения. Высокий контраст и уменьшение
 * анимации применяются к корню документа (html[data-contrast],
 * html[data-motion]) сразу после изменения; изменение в другой вкладке
 * подхватывается по событию storage.
 */
import { createContext, useContext, useEffect, useMemo, useSyncExternalStore, type ReactNode } from 'react';
import { SETTINGS_KEY, SettingsStore, type Settings } from './settings';
import { REDUCED_MOTION_QUERY, useMediaQuery } from './useMediaQuery';

const SettingsContext = createContext<SettingsStore | null>(null);

/** localStorage браузера; null, если обращение запрещено (приватный режим, запрет сайта). */
export function browserLocalStorage(): Storage | null {
  try {
    return window.localStorage;
  } catch {
    return null;
  }
}

/** sessionStorage браузера; null, если обращение запрещено. */
export function browserSessionStorage(): Storage | null {
  try {
    return window.sessionStorage;
  } catch {
    return null;
  }
}

/** Поставщик настроек устройства. */
export function SettingsProvider({ children }: { children: ReactNode }) {
  const store = useMemo(() => new SettingsStore(browserLocalStorage()), []);
  const settings = useSyncExternalStore(store.subscribe, store.snapshot);
  useEffect(() => {
    const root = document.documentElement;
    root.dataset.contrast = settings.highContrast ? 'high' : 'normal';
    root.dataset.motion = settings.reducedMotion ? 'reduce' : 'system';
  }, [settings.highContrast, settings.reducedMotion]);
  useEffect(() => {
    const onStorage = (e: StorageEvent) => {
      if (e.key === null || e.key === SETTINGS_KEY) {
        store.reload();
      }
    };
    window.addEventListener('storage', onStorage);
    return () => {
      window.removeEventListener('storage', onStorage);
    };
  }, [store]);
  return <SettingsContext.Provider value={store}>{children}</SettingsContext.Provider>;
}

/** Хранилище настроек; вне SettingsProvider - ошибка программы. */
export function useSettingsStore(): SettingsStore {
  const store = useContext(SettingsContext);
  if (!store) {
    throw new Error('useSettingsStore outside SettingsProvider');
  }
  return store;
}

/** Текущие настройки и их изменение: update возвращает false, если сохранить на устройстве не удалось. */
export function useSettings(): { settings: Settings; update: (patch: Partial<Settings>) => boolean; reset: () => void } {
  const store = useSettingsStore();
  const settings = useSyncExternalStore(store.subscribe, store.snapshot);
  return useMemo(
    () => ({
      settings,
      update: (patch: Partial<Settings>) => store.update(patch),
      reset: () => {
        store.reset();
      },
    }),
    [settings, store],
  );
}

/** Анимация уменьшена: так выбрано в настройках или в системе. */
export function useReducedMotion(): boolean {
  const { settings } = useSettings();
  const system = useMediaQuery(REDUCED_MOTION_QUERY);
  return settings.reducedMotion || system;
}
