/**
 * Постраничный вывод и свёртка повторов для длинных списков: очередь
 * событий, журнал действий, зоны помех, уведомления. Чистые функции без
 * React: номер страницы и её размер приходят из адреса или состояния
 * экрана и здесь только проверяются и ограничиваются.
 */

/** Размеры страницы, которые предлагает выбор «По N». */
export const PAGE_SIZES = [10, 20, 50] as const;

/** Размер страницы по умолчанию. */
export const DEFAULT_PAGE_SIZE = 20;

/** Страница списка: номер (с 1), число страниц и границы среза [from, to). */
export interface Page {
  page: number;
  pages: number;
  size: number;
  from: number;
  to: number;
  total: number;
}

/** Размер страницы из строки адреса; неизвестное значение - размер fallback. */
export function pageSize(raw: string, fallback: number = DEFAULT_PAGE_SIZE): number {
  const n = Number(raw);
  return (PAGE_SIZES as readonly number[]).includes(n) ? n : fallback;
}

/**
 * Страница raw (строка из адреса, с 1) списка из total элементов по size:
 * номер вне диапазона прижимается к первой или последней странице, пустой
 * список - одна пустая страница.
 */
export function pageOf(total: number, raw: string | number, size: number): Page {
  const pages = Math.max(1, Math.ceil(total / size));
  const n = Math.trunc(Number(raw));
  const page = Number.isFinite(n) && n >= 1 ? Math.min(n, pages) : 1;
  const from = (page - 1) * size;
  return { page, pages, size, from, to: Math.min(total, from + size), total };
}

/** Группа повторов: первый элемент и все элементы с тем же ключом в исходном порядке. */
export interface Group<T> {
  key: string;
  head: T;
  items: T[];
}

/**
 * Сворачивает элементы с одинаковым ключом key в одну группу. Группа стоит
 * на месте первого своего элемента, порядок внутри группы - исходный,
 * поэтому сортировка списка сохраняется. Сумма размеров групп равна длине
 * исходного списка.
 */
export function groupRepeats<T>(items: readonly T[], key: (item: T) => string): Group<T>[] {
  const groups: Group<T>[] = [];
  const index = new Map<string, Group<T>>();
  for (const item of items) {
    const k = key(item);
    const g = index.get(k);
    if (g) {
      g.items.push(item);
    } else {
      const created = { key: k, head: item, items: [item] };
      index.set(k, created);
      groups.push(created);
    }
  }
  return groups;
}

/** Номера страниц для переключателя: первая, последняя и соседи текущей; null - пропуск «…». */
export function pageNumbers(page: number, pages: number): (number | null)[] {
  if (pages <= 7) {
    return Array.from({ length: pages }, (_, i) => i + 1);
  }
  const keep = new Set([1, pages, page - 1, page, page + 1]);
  if (page <= 3) {
    [2, 3, 4].forEach((n) => keep.add(n));
  }
  if (page >= pages - 2) {
    [pages - 3, pages - 2, pages - 1].forEach((n) => keep.add(n));
  }
  const list = [...keep].filter((n) => n >= 1 && n <= pages).sort((a, b) => a - b);
  const out: (number | null)[] = [];
  list.forEach((n, i) => {
    const prev = list[i - 1];
    if (prev !== undefined && n - prev > 1) {
      out.push(null);
    }
    out.push(n);
  });
  return out;
}

/**
 * Ключ повтора события очереди: один и тот же тип события одного ТС
 * (без номера ТС - того же рейса). Такие события сворачиваются в одну
 * строку со счётчиком.
 */
export function repeatKey(q: { vehicle_id: string; trip_id: string; event: { type: string } }): string {
  return `${q.vehicle_id === '' ? `trip:${q.trip_id}` : `bus:${q.vehicle_id}`}|${q.event.type}`;
}
