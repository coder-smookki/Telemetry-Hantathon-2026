/**
 * События по всем начатым рейсам: сначала подтверждённые нарушения, затем
 * качество данных и стоянки. В API нет общего списка событий, поэтому
 * экран читает карточки рейсов (не больше MAX_TRIPS, по EVENT_CONCURRENCY
 * запросов одновременно) и собирает их нарушения, разрывы, события
 * качества ГЛОНАСС/GPS и стоянки.
 */
import { useMemo, useState } from 'react';
import type { ApiClient } from '../api/client';
import type { ControlEvent, TripCard, TripSummary } from '../api/types';
import { useLive, useSession } from '../app/context';
import { formatRoute } from '../app/router';
import { useAsync } from '../app/useAsync';
import { Icon } from '../components/Icon';
import { Card, Empty, ErrorState, Loading, PageHeader, Tag } from '../components/ui';
import { formatDistance, formatTime, plural } from '../domain/format';
import { eventDuration, eventKind } from '../domain/verdict';
import { sortedTrips } from '../live/store';

/** Наибольшее число карточек рейсов, которые читает экран событий. */
const MAX_TRIPS = 100;

/** Число одновременных запросов карточек. */
const EVENT_CONCURRENCY = 4;

/** Событие с рейсом и ТС. */
export interface FeedEvent {
  event: ControlEvent;
  tripId: string;
  vehicleId: string;
}

/** Категория фильтра событий. */
type Category = 'all' | 'violation' | 'quality' | 'info';

/** События карточки card: нарушения, разрывы, качество ГЛОНАСС/GPS и стоянки. */
export function eventsOfCard(card: TripCard): FeedEvent[] {
  const v = card.verdict;
  const vehicleId = v.vehicle_id ?? '';
  const all = [...(v.violations ?? []).filter((e) => e.confirmed), ...(v.gaps ?? []), ...(v.quality_events ?? []), ...(v.dwells ?? [])];
  return all.map((event) => ({ event, tripId: card.trip_id, vehicleId }));
}

/** Порядок ленты: нарушения, затем качество данных, затем прочее; внутри - сначала новые. */
export function sortFeed(items: FeedEvent[]): FeedEvent[] {
  const rank = { violation: 0, quality: 1, info: 2 } as const;
  return [...items].sort(
    (a, b) => rank[eventKind(a.event.type).category] - rank[eventKind(b.event.type).category] || b.event.start.earliest.localeCompare(a.event.start.earliest),
  );
}

/** Читает карточки рейсов trips не более чем по limit одновременно. */
async function loadCards(client: ApiClient, trips: TripSummary[], limit: number, signal: AbortSignal): Promise<TripCard[]> {
  const out: TripCard[] = [];
  let next = 0;
  const worker = async () => {
    while (next < trips.length && !signal.aborted) {
      const t = trips[next];
      next += 1;
      if (t) {
        out.push(await client.trip(t.trip_id, signal));
      }
    }
  };
  await Promise.all(Array.from({ length: Math.min(limit, trips.length) }, worker));
  return out;
}

/** Экран событий. */
export function Events() {
  const { client, signOut } = useSession();
  const { state } = useLive();
  const [category, setCategory] = useState<Category>('all');
  const started = useMemo(
    () =>
      sortedTrips(state.trips)
        .filter((t) => t.lifecycle !== 'SCHEDULED')
        .reverse()
        .slice(0, MAX_TRIPS),
    [state.trips],
  );
  const version = started.map((t) => `${t.trip_id}@${t.revision}`).join(',');
  const cards = useAsync('events', (signal) => loadCards(client, started, EVENT_CONCURRENCY, signal), version);
  const feed = useMemo(() => sortFeed((cards.data ?? []).flatMap(eventsOfCard)), [cards.data]);
  const shown = feed.filter((f) => category === 'all' || eventKind(f.event.type).category === category);
  const counts = {
    violation: feed.filter((f) => eventKind(f.event.type).category === 'violation').length,
    quality: feed.filter((f) => eventKind(f.event.type).category === 'quality').length,
    info: feed.filter((f) => eventKind(f.event.type).category === 'info').length,
  };
  const tabs: { id: Category; label: string }[] = [
    { id: 'all', label: `Все ${feed.length}` },
    { id: 'violation', label: `Нарушения ${counts.violation}` },
    { id: 'quality', label: `Качество данных ${counts.quality}` },
    { id: 'info', label: `Стоянки ${counts.info}` },
  ];

  return (
    <>
      <PageHeader title="События" subtitle="Сначала подтверждённые нарушения, затем качество данных" />
      <div className="segmented" role="group" aria-label="Категория событий">
        {tabs.map((t) => (
          <button
            key={t.id}
            type="button"
            className="segmented__btn"
            aria-pressed={category === t.id}
            onClick={() => {
              setCategory(t.id);
            }}
          >
            {t.label}
          </button>
        ))}
      </div>
      <Card title="Очередь событий" titleId="events-title">
        {!state.hasSnapshot || cards.loading ? <Loading text="Собираем события рейсов" /> : null}
        {cards.error && !cards.data ? <ErrorState error={cards.error} onRetry={cards.reload} onSignOut={signOut} /> : null}
        {state.hasSnapshot && cards.data && shown.length === 0 ? <Empty title="Событий нет" text="В выбранной категории событий не зафиксировано." icon="check" /> : null}
        {shown.length > 0 ? (
          <ul className="attention">
            {shown.map((f) => {
              const kind = eventKind(f.event.type);
              return (
                <li key={`${f.tripId}:${f.event.id}`}>
                  <a className="attention__item" href={formatRoute({ name: 'trip', tripId: f.tripId })}>
                    <span className={`attention__icon attention__icon--${kind.tone}`} aria-hidden="true">
                      <Icon name={kind.category === 'violation' ? 'alert' : kind.category === 'quality' ? 'signal' : 'clock'} />
                    </span>
                    <span className="attention__body">
                      <span className="attention__title">
                        {kind.label} <Tag tone={kind.tone}>{kind.category === 'violation' ? 'нарушение' : kind.category === 'quality' ? 'качество данных' : 'информация'}</Tag>
                      </span>
                      <span className="attention__meta">
                        Рейс {f.tripId}
                        {f.vehicleId ? `, ТС ${f.vehicleId}` : ''}, {formatTime(f.event.start.earliest)}, {eventDuration(f.event)}
                        {f.event.max_distance_m ? `, до ${formatDistance(f.event.max_distance_m)}` : ''}
                      </span>
                    </span>
                    <Icon name="chevron" />
                  </a>
                </li>
              );
            })}
          </ul>
        ) : null}
        <p className="muted">
          Просмотрено {cards.data?.length ?? 0} {plural(cards.data?.length ?? 0, 'начатый рейс', 'начатых рейса', 'начатых рейсов')} (не больше {MAX_TRIPS}). Общего списка событий в API пока нет.
        </p>
      </Card>
    </>
  );
}
