/**
 * Список рейсов с фильтрами по состоянию (жизненный цикл, решение,
 * статус решения) через параметры API, поиском по рейсу и ТС и
 * постраничной загрузкой. Строки на экране обновляются по сообщениям
 * trip.revised потока изменений без перезагрузки списка.
 */
import { useMemo, useState } from 'react';
import type { TripPage, TripSummary } from '../api/types';
import { useLive, useSession } from '../app/context';
import { formatRoute, navigate, type TripsQuery } from '../app/router';
import { useAsync } from '../app/useAsync';
import { RecomputeRange } from '../components/TripActions';
import { Card, Chip, Empty, ErrorState, Loading, PageHeader } from '../components/ui';
import { formatWindow, plural, timeZoneLabel } from '../domain/format';
import { lifecycleView, reasonText, resultView, statusView } from '../domain/verdict';

/** Варианты фильтра по жизненному циклу. */
const LIFECYCLES: { value: string; label: string }[] = [
  { value: '', label: 'Все' },
  { value: 'IN_PROGRESS', label: 'В пути' },
  { value: 'FINISHED', label: 'Завершены' },
  { value: 'SCHEDULED', label: 'Запланированы' },
];

/** Варианты фильтра по решению. */
const RESULTS: { value: string; label: string }[] = [
  { value: '', label: 'Любое решение' },
  { value: 'PASS', label: 'Зачёт' },
  { value: 'FAIL', label: 'Незачёт' },
  { value: 'UNKNOWN', label: 'Не определено' },
];

/** Варианты фильтра по статусу решения. */
const STATUSES: { value: string; label: string }[] = [
  { value: '', label: 'Любой статус' },
  { value: 'PROVISIONAL', label: 'Предварительные' },
  { value: 'FINAL', label: 'Окончательные' },
];

/** Размер страницы списка. */
const PAGE_SIZE = 100;

/** Строки списка: загруженные сводки с более новыми ревизиями из потока и отбором по строке поиска q. */
export function mergeRows(items: TripSummary[], live: Record<string, TripSummary>, q: string): TripSummary[] {
  const needle = q.trim().toLowerCase();
  return items
    .map((t) => {
      const l = live[t.trip_id];
      return l && l.revision > t.revision ? { ...t, lifecycle: l.lifecycle, status: l.status, result: l.result, revision: l.revision, reason_codes: l.reason_codes } : t;
    })
    .filter((t) => needle === '' || t.trip_id.toLowerCase().includes(needle) || t.vehicle_id.toLowerCase().includes(needle));
}

/** Экран списка рейсов с фильтром query из адреса. */
export function Trips({ query }: { query: TripsQuery }) {
  const { client, signOut } = useSession();
  const { state, now } = useLive();
  const [extra, setExtra] = useState<{ key: string; pages: TripPage[] }>({ key: '', pages: [] });
  const [moreError, setMoreError] = useState<unknown>(null);
  const [loadingMore, setLoadingMore] = useState(false);
  const key = `${query.lifecycle}|${query.result}|${query.status}`;
  const filter = useMemo(
    () => ({
      lifecycle: query.lifecycle ? [query.lifecycle] : [],
      result: query.result ? [query.result] : [],
      status: query.status ? [query.status] : [],
    }),
    [query.lifecycle, query.result, query.status],
  );
  const first = useAsync(key, (signal) => client.trips(filter, undefined, PAGE_SIZE, signal));
  const pages = useMemo(() => (first.data ? [first.data, ...(extra.key === key ? extra.pages : [])] : []), [first.data, extra, key]);
  const items = useMemo(() => pages.flatMap((p) => p.items), [pages]);
  const nextCursor = pages.at(-1)?.next_cursor;
  const rows = useMemo(() => mergeRows(items, state.trips, query.q), [items, state.trips, query.q]);

  const setQuery = (patch: Partial<TripsQuery>) => {
    navigate({ name: 'trips', query: { ...query, ...patch } });
  };
  const loadMore = () => {
    if (!nextCursor) {
      return;
    }
    setLoadingMore(true);
    setMoreError(null);
    client.trips(filter, nextCursor, PAGE_SIZE).then(
      (page) => {
        setExtra((prev) => ({ key, pages: [...(prev.key === key ? prev.pages : []), page] }));
        setLoadingMore(false);
      },
      (err: unknown) => {
        setMoreError(err);
        setLoadingMore(false);
      },
    );
  };

  return (
    <>
      <PageHeader title="Рейсы" subtitle="Контроль выполнения и история решений по каждому рейсу" aside={<RecomputeRange />} />
      <div className="filters" role="search" aria-label="Фильтры рейсов">
        <div className="segmented" role="group" aria-label="Состояние рейса">
          {LIFECYCLES.map((l) => (
            <button
              key={l.value}
              type="button"
              className="segmented__btn"
              aria-pressed={query.lifecycle === l.value}
              onClick={() => {
                setQuery({ lifecycle: l.value });
              }}
            >
              {l.label}
            </button>
          ))}
        </div>
        <label className="select">
          <span className="sr-only">Решение</span>
          <select
            value={query.result}
            onChange={(e) => {
              setQuery({ result: e.target.value });
            }}
          >
            {RESULTS.map((r) => (
              <option key={r.value} value={r.value}>
                {r.label}
              </option>
            ))}
          </select>
        </label>
        <label className="select">
          <span className="sr-only">Статус решения</span>
          <select
            value={query.status}
            onChange={(e) => {
              setQuery({ status: e.target.value });
            }}
          >
            {STATUSES.map((r) => (
              <option key={r.value} value={r.value}>
                {r.label}
              </option>
            ))}
          </select>
        </label>
        <label className="search">
          <span className="sr-only">Поиск по рейсу или ТС</span>
          <input
            className="input"
            type="search"
            placeholder="Рейс или ТС"
            value={query.q}
            onChange={(e) => {
              setQuery({ q: e.target.value });
            }}
          />
        </label>
      </div>
      <Card title="Рейсы плана" titleId="trips-title">
        {first.loading ? <Loading text="Загружаем рейсы" /> : null}
        {first.error && !first.data ? <ErrorState error={first.error} onRetry={first.reload} onSignOut={signOut} /> : null}
        {first.data && rows.length === 0 ? (
          <Empty title={items.length === 0 ? 'Рейсов нет' : 'Ничего не найдено'} text={items.length === 0 ? 'По выбранному фильтру рейсов нет.' : 'Измените строку поиска или фильтр.'} />
        ) : null}
        {rows.length > 0 ? (
          <>
            <p className="muted" aria-live="polite">
              Показано {rows.length} {plural(rows.length, 'рейс', 'рейса', 'рейсов')}
              {nextCursor ? ', есть ещё' : ''}. Время - местное, {timeZoneLabel(new Date(now))}.
            </p>
            <div className="table-wrap">
              <table className="table table--trips">
                <caption className="sr-only">Рейсы и решения по ним</caption>
                <thead>
                  <tr>
                    <th scope="col">Рейс</th>
                    <th scope="col">ТС</th>
                    <th scope="col">План</th>
                    <th scope="col">Состояние</th>
                    <th scope="col">Решение</th>
                    <th scope="col">Причины</th>
                    <th scope="col">Ревизия</th>
                  </tr>
                </thead>
                <tbody>
                  {rows.map((t) => (
                    <tr key={t.trip_id}>
                      <th scope="row">
                        <a href={formatRoute({ name: 'trip', tripId: t.trip_id })}>{t.trip_id}</a>
                        <span className="cell-sub">{t.pattern_id}</span>
                      </th>
                      <td>{t.vehicle_id || 'не назначено'}</td>
                      <td>{formatWindow(t.planned_start, t.planned_end)}</td>
                      <td>{lifecycleView(t.lifecycle).label}</td>
                      <td>
                        <span className="cell-chips">
                          <Chip view={resultView(t.result, t.lifecycle)} size="sm" />
                          <Chip view={statusView(t.status)} size="sm" />
                        </span>
                      </td>
                      <td>{t.reason_codes.length > 0 ? t.reason_codes.map(reasonText).join('; ') : 'нет'}</td>
                      <td>{t.revision}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </>
        ) : null}
        {first.error && first.data ? <ErrorState error={first.error} onRetry={first.reload} onSignOut={signOut} /> : null}
        {moreError ? <ErrorState error={moreError} onRetry={loadMore} onSignOut={signOut} /> : null}
        {nextCursor ? (
          <button type="button" className="btn btn--outline" onClick={loadMore} disabled={loadingMore}>
            {loadingMore ? 'Загружаем...' : 'Показать ещё'}
          </button>
        ) : null}
      </Card>
    </>
  );
}
