/**
 * Общие кэши данных сессии: варианты маршрутов (номер, конечные,
 * остановки и геометрия трассы из GET /api/v1/patterns/{id}) и карточки
 * рейсов для списков (рейсы, обзор, события). Каждый вариант читается
 * один раз за сессию; карточка перечитывается, когда поток сообщает о
 * более новой ревизии. Если сервер не знает маршрута вариантов (404
 * NOT_FOUND), запросы прекращаются, и экраны показывают идентификатор
 * варианта вместо номера маршрута.
 */
import { createContext, useContext, useEffect, useMemo, useSyncExternalStore, type ReactNode } from 'react';
import { isMissingEndpoint, type ApiClient } from '../api/client';
import type { RoutePattern, TripCard } from '../api/types';

/** Наибольшее число одновременных запросов карточек. */
const CARD_CONCURRENCY = 4;

/** Кэш вариантов маршрутов и карточек рейсов с подпиской на изменения. */
class DataStore {
  private readonly client: ApiClient;
  private readonly patterns = new Map<string, RoutePattern>();
  private readonly patternRequested = new Set<string>();
  private readonly cards = new Map<string, TripCard>();
  private readonly cardWanted = new Map<string, number>();
  private readonly cardInFlight = new Set<string>();
  private readonly listeners = new Set<() => void>();
  private version = 0;
  patternsMissing = false;

  constructor(client: ApiClient) {
    this.client = client;
  }

  /** Подписка на изменения кэша. */
  subscribe = (fn: () => void): (() => void) => {
    this.listeners.add(fn);
    return () => {
      this.listeners.delete(fn);
    };
  };

  /** Номер версии кэша для useSyncExternalStore. */
  snapshot = (): number => this.version;

  /** Сообщает подписчикам об изменении. */
  private changed(): void {
    this.version += 1;
    for (const fn of this.listeners) {
      fn();
    }
  }

  /** Вариант маршрута id из кэша. */
  pattern(id: string): RoutePattern | undefined {
    return this.patterns.get(id);
  }

  /** Запрашивает варианты ids, которых ещё нет в кэше. */
  wantPatterns(ids: string[]): void {
    if (this.patternsMissing) {
      return;
    }
    for (const id of ids) {
      if (id === '' || this.patternRequested.has(id)) {
        continue;
      }
      this.patternRequested.add(id);
      this.client.pattern(id).then(
        (p) => {
          this.patterns.set(id, p);
          this.changed();
        },
        (err: unknown) => {
          if (isMissingEndpoint(err) && !this.patternsMissing) {
            this.patternsMissing = true;
            this.changed();
          }
        },
      );
    }
  }

  /** Карточка рейса из кэша. */
  card(tripId: string): TripCard | undefined {
    return this.cards.get(tripId);
  }

  /** Запоминает карточку, прочитанную экраном рейса. */
  putCard(card: TripCard): void {
    const prev = this.cards.get(card.trip_id);
    if (!prev || prev.revision <= card.revision) {
      this.cards.set(card.trip_id, card);
      this.changed();
    }
  }

  /** Запрашивает карточки рейсов, у которых в кэше нет ревизии не ниже нужной. */
  wantCards(items: { trip_id: string; revision: number }[]): void {
    for (const t of items) {
      const have = this.cards.get(t.trip_id);
      if (have && have.revision >= t.revision) {
        continue;
      }
      this.cardWanted.set(t.trip_id, Math.max(t.revision, this.cardWanted.get(t.trip_id) ?? 0));
    }
    this.pump();
  }

  /** Запускает загрузку карточек из очереди, не больше CARD_CONCURRENCY одновременно. */
  private pump(): void {
    for (const [tripId] of this.cardWanted) {
      if (this.cardInFlight.size >= CARD_CONCURRENCY) {
        return;
      }
      if (this.cardInFlight.has(tripId)) {
        continue;
      }
      this.cardWanted.delete(tripId);
      this.cardInFlight.add(tripId);
      this.client.trip(tripId).then(
        (card) => {
          this.cardInFlight.delete(tripId);
          this.putCard(card);
          this.pump();
        },
        () => {
          this.cardInFlight.delete(tripId);
          this.pump();
        },
      );
    }
  }
}

const DataContext = createContext<DataStore | null>(null);

/** Поставщик кэшей данных для клиента client. */
export function DataProvider({ client, children }: { client: ApiClient; children: ReactNode }) {
  const store = useMemo(() => new DataStore(client), [client]);
  return <DataContext.Provider value={store}>{children}</DataContext.Provider>;
}

/** Кэш данных сессии; вне DataProvider - ошибка программы. */
function useStore(): DataStore {
  const s = useContext(DataContext);
  if (!s) {
    throw new Error('useStore outside DataProvider');
  }
  useSyncExternalStore(s.subscribe, s.snapshot);
  return s;
}

/** Варианты маршрутов ids: загруженные из кэша; признак missing - сервер их не отдаёт. */
export function usePatterns(ids: string[]): { patterns: Record<string, RoutePattern>; missing: boolean } {
  const store = useStore();
  const key = [...new Set(ids)].sort().join('\n');
  useEffect(() => {
    store.wantPatterns(key === '' ? [] : key.split('\n'));
  }, [store, key]);
  const patterns: Record<string, RoutePattern> = {};
  for (const id of key === '' ? [] : key.split('\n')) {
    const p = store.pattern(id);
    if (p) {
      patterns[id] = p;
    }
  }
  return { patterns, missing: store.patternsMissing };
}

/** Вариант маршрута id; null, пока не загружен или сервер его не отдаёт. */
export function usePattern(id: string): RoutePattern | null {
  const { patterns } = usePatterns(id === '' ? [] : [id]);
  return patterns[id] ?? null;
}

/** Карточки рейсов items из кэша с загрузкой недостающих и устаревших. */
export function useTripCards(items: { trip_id: string; revision: number }[]): Record<string, TripCard> {
  const store = useStore();
  const key = items.map((t) => `${t.trip_id}@${String(t.revision)}`).join('\n');
  useEffect(() => {
    if (key === '') {
      return;
    }
    store.wantCards(
      key.split('\n').map((s) => {
        const at = s.lastIndexOf('@');
        return { trip_id: s.slice(0, at), revision: Number(s.slice(at + 1)) };
      }),
    );
  }, [store, key]);
  const out: Record<string, TripCard> = {};
  for (const t of items) {
    const c = store.card(t.trip_id);
    if (c) {
      out[t.trip_id] = c;
    }
  }
  return out;
}

/** Функция, которой экран рейса кладёт прочитанную карточку в общий кэш. */
export function usePutCard(): (card: TripCard) => void {
  const store = useContext(DataContext);
  return useMemo(() => (card: TripCard) => store?.putCard(card), [store]);
}
