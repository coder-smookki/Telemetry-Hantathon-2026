/**
 * Длина видимой части длинного списка для «Показать ещё» и страница списка
 * без адресного состояния. «Показать ещё»: сначала step
 * строк, каждое нажатие добавляет ещё step. Смена ключа reset (фильтры,
 * вкладка) возвращает список к первым step строкам без эффекта.
 */
import { useState } from 'react';

/** Текущий предел строк и функция «показать ещё». */
export function useLimit(step: number, reset: string): [number, () => void] {
  const [state, setState] = useState({ reset, limit: step });
  const limit = state.reset === reset ? state.limit : step;
  return [
    limit,
    () => {
      setState({ reset, limit: limit + step });
    },
  ];
}

/**
 * Номер страницы и её размер для списка без адресного состояния (журнал,
 * зоны): смена ключа reset (фильтры) возвращает к первой странице, смена
 * размера - тоже.
 */
export function usePaging(reset: string, initialSize: number): { page: number; size: number; setPage: (n: number) => void; setSize: (n: number) => void } {
  const [state, setState] = useState({ reset, page: 1, size: initialSize });
  const page = state.reset === reset ? state.page : 1;
  return {
    page,
    size: state.size,
    setPage: (n) => {
      setState({ reset, page: n, size: state.size });
    },
    setSize: (n) => {
      setState({ reset, page: 1, size: n });
    },
  };
}
