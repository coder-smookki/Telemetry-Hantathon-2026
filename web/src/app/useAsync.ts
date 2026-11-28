/**
 * Загрузка данных REST с отменой устаревших запросов: состояние
 * загрузки, данные, ошибка, повтор и тихое обновление без мигания
 * экрана (данные остаются на месте, пока идёт новый запрос).
 */
import { useCallback, useEffect, useRef, useState } from 'react';

/** Состояние загрузки: данные, ошибка, признак первой загрузки и обновления. */
export interface AsyncState<T> {
  data: T | null;
  error: unknown;
  loading: boolean;
  refreshing: boolean;
  loadedAt: number | null;
  reload: () => void;
}

/** Последний завершённый запрос: ключ, версия, номер повтора, данные, ошибка и время. */
interface Settled<T> {
  key: string | null;
  version: string;
  nonce: number;
  data: T | null;
  error: unknown;
  loadedAt: number | null;
}

/**
 * Загружает данные функцией load при изменении key или version. Смена key
 * - другие данные (показанные сбрасываются); смена version и reload -
 * обновление тех же данных, показанные данные остаются до ответа. Ответ
 * устаревшего запроса отбрасывается.
 */
export function useAsync<T>(key: string, load: (signal: AbortSignal) => Promise<T>, version = ''): AsyncState<T> {
  const [nonce, setNonce] = useState(0);
  const [settled, setSettled] = useState<Settled<T>>({ key: null, version: '', nonce: -1, data: null, error: null, loadedAt: null });
  const loadRef = useRef(load);
  useEffect(() => {
    loadRef.current = load;
  });
  useEffect(() => {
    const ctrl = new AbortController();
    loadRef.current(ctrl.signal).then(
      (value) => {
        if (!ctrl.signal.aborted) {
          setSettled({ key, version, nonce, data: value, error: null, loadedAt: Date.now() });
        }
      },
      (err: unknown) => {
        if (!ctrl.signal.aborted) {
          setSettled((prev) => ({
            key,
            version,
            nonce,
            data: prev.key === key ? prev.data : null,
            error: err,
            loadedAt: prev.key === key ? prev.loadedAt : null,
          }));
        }
      },
    );
    return () => {
      ctrl.abort();
    };
  }, [key, version, nonce]);
  const reload = useCallback(() => {
    setNonce((n) => n + 1);
  }, []);
  const current = settled.key === key;
  const fresh = current && settled.nonce === nonce && settled.version === version;
  return {
    data: current ? settled.data : null,
    error: fresh ? settled.error : null,
    loading: !current,
    refreshing: current && !fresh,
    loadedAt: current ? settled.loadedAt : null,
    reload,
  };
}
