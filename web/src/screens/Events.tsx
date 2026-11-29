/**
 * События (D04): очередь событий диспетчера - нарушения, затем качество
 * данных, затем справочные - с вкладками обработки (новые, в работе,
 * закрытые), фильтрами города (app/city.tsx), типа и маршрута,
 * сортировкой, свёрткой повторов (один тип события одного ТС - одна строка
 * со счётчиком, раскрывается по щелчку), постраничным выводом с выбором
 * размера страницы (страница, размер и свёртка - в адресе), фильтрами,
 * которые остаются видны при прокрутке, и панелью выбранного события с картой, границами,
 * длительностью, удалением и действиями
 * «Взять в работу», «Открыть доказательства», «Связаться с водителем».
 * Обработка хранится на сервере (GET /api/v1/events); пока сервер её не
 * отдаёт, очередь собирается из карточек начатых рейсов без статусов. В
 * одну колонку (телефон, планшет) выбор события прокручивает экран к его
 * панели. Итоги действий сообщают всплывающие уведомления.
 */
import { useMemo, useState } from 'react';
import { actionErrorMessage, isMissingEndpoint } from '../api/client';
import type { ControlEvent, EventState, QueueEvent, TripSummary } from '../api/types';
import { CitySelect, useCityScope } from '../app/city';
import { useLive, useSession } from '../app/context';
import { usePatterns, useTripCards } from '../app/data';
import { formatRoute, navigate, tripRoute, type EventsQuery } from '../app/router';
import { useAsync } from '../app/useAsync';
import { type IconName } from '../components/Icon';
import { useToast } from '../components/Toasts';
import { TripMap } from '../components/TripMap';
import { Badge, Card, Empty, ErrorState, FilterSelect, ListLink, Loading, PageHeader, Pager, TabButtons, type TileTone } from '../components/ui';
import { formatDistance, formatTime, plural, timeZoneLabel } from '../domain/format';
import { groupRepeats, pageOf, pageSize, repeatKey, type Group } from '../domain/paging';
import { durationRange, eventMeta, eventSpan, eventTitle, routeLabel, routeNumber } from '../domain/trip';
import { eventKind } from '../domain/verdict';
import { sortedTrips } from '../live/store';
import { AssignDialog } from './Evidence';

/** Ширина, на которой очередь и панель события стоят в одну колонку. */
const ONE_COLUMN = '(max-width: 1023px)';

/** Идентификатор панели выбранного события: к ней прокручивается экран в одну колонку. */
const DETAIL_ID = 'event-detail';

/** Строк очереди на странице по умолчанию: очередь видна целиком рядом с панелью события. */
const QUEUE_PAGE = 10;

/** Подписи состояний обработки. */
const STATES: { id: EventState; label: string }[] = [
  { id: 'new', label: 'Новые' },
  { id: 'in_progress', label: 'В работе' },
  { id: 'closed', label: 'Закрытые' },
];

/** Порядок важности события: нарушения, качество данных, справочные. */
function rank(e: ControlEvent): number {
  const k = eventKind(e.type).category;
  return k === 'violation' ? 0 : k === 'quality' ? 1 : 2;
}

/** Значок и тон плитки события. */
function look(e: ControlEvent): { icon: IconName; tone: TileTone } {
  if (e.type === 'LINK_OUTAGE' || e.type === 'OBSERVATION_GAP') {
    return { icon: 'offline', tone: 'warn' };
  }
  if (e.type === 'LONG_DWELL') {
    return { icon: 'clock', tone: 'neutral' };
  }
  if (eventKind(e.type).category === 'violation') {
    return { icon: e.type.includes('LATE') || e.type.includes('EARLY') ? 'clock' : 'alert', tone: 'fail' };
  }
  return { icon: 'locate', tone: 'warn' };
}

/** События карточек рейсов без статусов обработки (сервер их пока не хранит). */
function fromCards(trips: TripSummary[], cards: ReturnType<typeof useTripCards>): QueueEvent[] {
  return trips.flatMap((t) => {
    const v = cards[t.trip_id]?.verdict;
    if (!v) {
      return [];
    }
    const all = [...(v.violations ?? []).filter((e) => e.confirmed), ...(v.gaps ?? []), ...(v.quality_events ?? []), ...(v.dwells ?? [])];
    return all.map((event) => ({ id: `${t.trip_id}:${event.id}`, trip_id: t.trip_id, vehicle_id: t.vehicle_id, pattern_id: t.pattern_id, event, state: 'new' as const, updated_at: event.end.latest }));
  });
}

/**
 * Строка очереди: одно событие или свёрнутые повторы одного ТС со
 * счётчиком «×N». Щелчок по свёрнутой строке выбирает последнее событие и
 * раскрывает остальные; раскрытые повторы - короткие строки со временем.
 */
function QueueRow({ group, selected, open, onSelect, onToggle }: { group: Group<QueueEvent>; selected: string | undefined; open: boolean; onSelect: (id: string) => void; onToggle: () => void }) {
  const e = group.head;
  const l = look(e.event);
  const more = group.items.length - 1;
  const title = (
    <>
      {eventTitle(e.event, e.vehicle_id)}
      {more > 0 ? (
        <span className="attention__count" aria-label={`${String(group.items.length)} ${plural(group.items.length, 'событие', 'события', 'событий')}`}>
          ×{group.items.length}
        </span>
      ) : null}
    </>
  );
  return (
    <li>
      <ListLink
        icon={l.icon}
        tone={l.tone}
        current={group.items.some((x) => x.id === selected) && (!open || selected === e.id)}
        title={title}
        meta={`${eventMeta(e.event)}${e.assignee ? ` · ${e.assignee}` : ''}${more > 0 ? ` · ещё ${String(more)} ${plural(more, 'такое', 'таких', 'таких')}` : ''}`}
        onClick={() => {
          onSelect(e.id);
          if (more > 0) {
            onToggle();
          }
        }}
      />
      {more > 0 && open ? (
        <ul className="attention__more" aria-label="Повторы события">
          {group.items.slice(1).map((x) => (
            <li key={x.id}>
              <ListLink icon={l.icon} tone={l.tone} current={x.id === selected} title={eventMeta(x.event)} meta={x.assignee ?? ''} onClick={() => { onSelect(x.id); }} />
            </li>
          ))}
        </ul>
      ) : null}
    </li>
  );
}

/** Экран событий с фильтром query из адреса. */
export function Events({ query }: { query: EventsQuery }) {
  const { client, caps, signOut } = useSession();
  const { state, now } = useLive();
  const notify = useToast();
  const version = String(Object.values(state.trips).reduce((n, t) => n + t.revision, 0));
  const queue = useAsync('events', (signal) => client.events('', signal), version);
  const missing = queue.error !== null && isMissingEndpoint(queue.error);
  const started = useMemo(() => sortedTrips(state.trips).filter((t) => t.lifecycle !== 'SCHEDULED').reverse().slice(0, 60), [state.trips]);
  const cards = useTripCards(missing ? started : []);
  const queued = useMemo(() => (missing ? fromCards(started, cards) : (queue.data?.items ?? [])), [missing, started, cards, queue.data]);
  const { patterns } = usePatterns(queued.map((e) => e.pattern_id));
  const scope = useCityScope(patterns);
  const items = useMemo(() => queued.filter((e) => scope.matches(e)), [queued, scope]);
  const [assign, setAssign] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [open, setOpen] = useState<ReadonlySet<string>>(new Set());
  const stateTab = (query.state || 'new') as EventState;
  const types = [...new Set(items.map((e) => e.event.type))];
  const routes = [...new Set(items.map((e) => routeNumber(patterns[e.pattern_id], e.pattern_id)))].sort((a, b) => a.localeCompare(b, 'ru', { numeric: true }));
  const shown = items
    .filter((e) => (missing || e.state === stateTab) && (query.type === '' || e.event.type === query.type) && (query.route === '' || routeNumber(patterns[e.pattern_id], e.pattern_id) === query.route))
    .sort((a, b) => (query.sort === 'time' ? 0 : rank(a.event) - rank(b.event)) || b.event.start.earliest.localeCompare(a.event.start.earliest));
  const folded = query.group !== 'all';
  const groups = useMemo(() => (folded ? groupRepeats(shown, repeatKey) : shown.map((e) => ({ key: e.id, head: e, items: [e] }))), [folded, shown]);
  const size = pageSize(query.size, QUEUE_PAGE);
  const page = pageOf(groups.length, query.page, size);
  const visible = groups.slice(page.from, page.to);
  const selected = shown.find((e) => e.id === query.id) ?? visible[0]?.head;
  const setQuery = (patch: Partial<EventsQuery>) => {
    navigate({ name: 'events', query: { ...query, ...patch } });
  };
  /** Фильтр поменялся: к первой странице и без выбранного события. */
  const refilter = (patch: Partial<EventsQuery>) => {
    setQuery({ ...patch, id: '', page: '' });
  };
  const toggle = (key: string) => {
    setOpen((prev) => {
      const next = new Set(prev);
      if (next.has(key)) {
        next.delete(key);
      } else {
        next.add(key);
      }
      return next;
    });
  };
  const select = (id: string) => {
    setQuery({ id });
    if (window.matchMedia(ONE_COLUMN).matches) {
      window.requestAnimationFrame(() => {
        const detail = document.getElementById(DETAIL_ID);
        detail?.scrollIntoView({ block: 'start' });
        detail?.focus({ preventScroll: true });
      });
    }
  };
  const counts = scope.city === '' ? queue.data?.counts : Object.fromEntries(STATES.map((st) => [st.id, items.filter((e) => e.state === st.id).length]));
  const act = (fn: () => Promise<unknown>, done: string, failed: string) => {
    setBusy(true);
    fn().then(
      () => {
        setBusy(false);
        notify.success(done);
        queue.reload();
      },
      (err: unknown) => {
        setBusy(false);
        if (isMissingEndpoint(err)) {
          notify.warning('Обработка событий недоступна', { text: 'Сервер пока не хранит обработку событий.' });
        } else {
          notify.error(failed, {
            text: actionErrorMessage(err),
            action: {
              label: 'Повторить',
              onClick: () => {
                act(fn, done, failed);
              },
            },
          });
        }
      },
    );
  };
  const selectedCard = useTripCards(selected ? [{ trip_id: selected.trip_id, revision: state.trips[selected.trip_id]?.revision ?? 0 }] : []);
  const card = selected ? selectedCard[selected.trip_id] : undefined;
  return (
    <>
      <PageHeader title="События" subtitle={`Нарушения -> качество данных -> справочно · новые сверху${state.lastSyncAt ? ` · данные на ${formatTime(new Date(state.lastSyncAt).toISOString()).slice(0, 5)} (${timeZoneLabel(new Date(now))})` : ''}`} />
      <div className="toolbar toolbar--split toolbar--sticky">
        {missing ? <span className="muted">Статусы обработки событий сервер пока не хранит: показаны события начатых рейсов.</span> : <TabButtons label="Состояние обработки" value={stateTab} onChange={(id) => { refilter({ state: id }); }} items={STATES.map((s) => ({ id: s.id, label: s.id === 'closed' ? s.label : `${s.label} · ${String(counts?.[s.id] ?? 0)}` }))} />}
        <div className="toolbar__group">
          <CitySelect scope={scope} />
          <FilterSelect label="Тип события" value={query.type} onChange={(v) => { refilter({ type: v }); }} options={[{ value: '', label: 'Все' }, ...types.map((t) => ({ value: t, label: eventKind(t).label }))]} />
          <FilterSelect label="Маршрут" value={query.route} onChange={(v) => { refilter({ route: v }); }} options={[{ value: '', label: 'Все' }, ...routes.map((r) => ({ value: r, label: `№ ${r}` }))]} />
          <FilterSelect label="Сортировка" value={query.sort} onChange={(v) => { setQuery({ sort: v, page: '' }); }} options={[{ value: '', label: 'По важности' }, { value: 'time', label: 'По времени' }]} />
          <FilterSelect label="Повторы" value={query.group} onChange={(v) => { setQuery({ group: v, page: '' }); }} options={[{ value: '', label: 'Свёрнуты' }, { value: 'all', label: 'Все строки' }]} />
        </div>
      </div>
      <div className={`grid-events${selected ? '' : ' grid-events--single'}`}>
        <Card title="Очередь событий" titleId="events-title">
          <p className="muted">
            {shown.length} {plural(shown.length, 'событие', 'события', 'событий')}
            {folded && groups.length < shown.length ? ` · ${String(groups.length)} ${plural(groups.length, 'строка', 'строки', 'строк')}, повторы одного ТС свёрнуты` : ''}
            {state.lastSyncAt ? ` · ${formatTime(new Date(state.lastSyncAt).toISOString())}` : ''}
          </p>
          {queue.loading && !missing ? <Loading text="Собираем события" /> : null}
          {queue.error && !missing ? <ErrorState error={queue.error} onRetry={queue.reload} onSignOut={signOut} /> : null}
          {!queue.loading && shown.length === 0 ? <Empty title="Событий нет" text="В выбранной вкладке и по фильтрам событий нет." icon="check" /> : null}
          <ul className="attention">
            {visible.map((g) => (
              <QueueRow key={g.key} group={g} selected={selected?.id} open={open.has(g.key) || (g.items.length > 1 && g.items.some((e) => e.id === selected?.id && e.id !== g.head.id))} onSelect={select} onToggle={() => { toggle(g.key); }} />
            ))}
          </ul>
          <Pager page={page} noun={folded ? ['строки', 'строк', 'строк'] : ['события', 'событий', 'событий']} label="Страницы очереди событий" onPage={(n) => { setQuery({ page: String(n), id: '' }); }} onSize={(n) => { setQuery({ size: String(n), page: '', id: '' }); }} />
        </Card>
        {selected ? (
          <Card title={eventKind(selected.event.type).label} titleId="event-title" id={DETAIL_ID}>
            <div className="row">
              <Badge>{selected.state === 'new' ? 'Новое' : selected.state === 'in_progress' ? `В работе · ${selected.assignee ?? ''}` : 'Закрыто'}</Badge>
              <Badge>
                Рейс {state.trips[selected.trip_id] ? formatTime(state.trips[selected.trip_id]?.planned_start).slice(0, 5) : selected.trip_id} · {routeLabel(patterns[selected.pattern_id], selected.pattern_id)} · {selected.vehicle_id}
              </Badge>
            </div>
            {card ? <TripMap tripId={selected.trip_id} verdict={card.verdict} focus={selected.event.type === 'OFF_ROUTE' ? selected.event.id : null} height={340} legend={false} /> : <Loading text="Загружаем карту рейса" />}
            <dl className="facts facts--grid">
              <div>
                <dt>Начало</dt>
                <dd>{eventSpan(selected.event).replace(/ и .*$/, '')} и {formatTime(selected.event.start.latest)}</dd>
              </div>
              <div>
                <dt>Длительность</dt>
                <dd>{durationRange(selected.event)}</dd>
              </div>
              {selected.event.max_distance_m ? (
                <div>
                  <dt>Макс. расстояние</dt>
                  <dd className="text-danger">{formatDistance(selected.event.max_distance_m)}</dd>
                </div>
              ) : null}
            </dl>
            <div className="row">
              {caps.decide && !missing && selected.state === 'new' ? (
                <button type="button" className="btn btn--primary" disabled={busy} onClick={() => { act(() => client.takeEvent(selected.id), 'Событие взято в работу', 'Событие не взято в работу'); }}>
                  Взять в работу
                </button>
              ) : null}
              {caps.decide && !missing && selected.state === 'in_progress' ? (
                <button type="button" className="btn btn--primary" disabled={busy} onClick={() => { act(() => client.closeEvent(selected.id, 'разобрано'), 'Событие закрыто', 'Событие не закрыто'); }}>
                  Закрыть событие
                </button>
              ) : null}
              <a className="btn btn--outline" href={selected.event.type === 'OFF_ROUTE' ? formatRoute({ name: 'evidence', tripId: selected.trip_id, eventId: selected.event.id }) : selected.event.type === 'LINK_OUTAGE' ? formatRoute({ name: 'vehicle', deviceId: selected.vehicle_id }) : formatRoute(tripRoute(selected.trip_id, 'events'))}>
                Открыть доказательства
              </a>
              {caps.decide && !missing ? (
                <button type="button" className="btn btn--outline" onClick={() => { setAssign(selected.id); }}>
                  Назначить разбор
                </button>
              ) : null}
            </div>
          </Card>
        ) : null}
      </div>
      <AssignDialog open={assign !== null} id={assign ?? ''} onClose={() => { setAssign(null); queue.reload(); }} />
    </>
  );
}
