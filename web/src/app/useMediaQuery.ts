/**
 * Подписка на медиазапрос CSS: ширина экрана телефона, системная
 * настройка уменьшения анимации. Без matchMedia (старый браузер)
 * запрос считается невыполненным.
 */
import { useCallback, useSyncExternalStore } from 'react';

/** Ширина экрана телефона: та же граница, что у нижней панели навигации в стилях. */
export const PHONE_QUERY = '(max-width: 767px)';

/** Системная настройка уменьшения анимации. */
export const REDUCED_MOTION_QUERY = '(prefers-reduced-motion: reduce)';

/** Медиазапрос query выполняется; значение обновляется при изменении размера окна или настройки системы. */
export function useMediaQuery(query: string): boolean {
  const subscribe = useCallback(
    (fn: () => void) => {
      if (typeof window.matchMedia !== 'function') {
        return () => undefined;
      }
      const mq = window.matchMedia(query);
      mq.addEventListener('change', fn);
      return () => {
        mq.removeEventListener('change', fn);
      };
    },
    [query],
  );
  const read = useCallback(() => typeof window.matchMedia === 'function' && window.matchMedia(query).matches, [query]);
  return useSyncExternalStore(subscribe, read, () => false);
}
