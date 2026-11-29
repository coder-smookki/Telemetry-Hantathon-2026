/**
 * Рейсы (D02): поиск по автобусу, рейсу и маршруту, фильтры города
 * (app/city.tsx), периода (сегодня, вчера, последние 7 и 30 дней, свой
 * период, все дни плана), маршрута, решения и причины, вкладки с числом
 * рейсов (все, в пути, завершены, недостаточно данных, ручные решения,
 * ждут решения) и таблица рейсов: время и маршрут, ТС и конечные, ход по
 * остановкам, решение (окончательное - заливка, предварительное -
 * пунктир), причина, ревизия и быстрые действия по роли. Все рейсы
 * арендатора приходят в снимке потока изменений, строки обновляются по
 * сообщениям trip.revised; подробности строк берутся из карточек рейсов.
 * Период отбирает рейсы по дню обслуживания (местная дата планового
 * начала), и вкладки, счётчики и списки маршрутов и причин считаются по
 * рейсам периода. Если в плане нет рейсов на сегодня, период по умолчанию
 * показывает все дни плана и говорит об этом. Таблица выводится по
 * страницам (по 20, размер 10, 20 или 50; страница и размер - в адресе),
 * фильтры остаются видны при прокрутке.
 */
import { useMemo } from 'react';
import type { TripSummary } from '../api/types';
import { CitySelect, useCityScope } from '../app/city';
import { useLive, useSession } from '../app/context';
import { usePatterns, useTripCards } from '../app/data';
import { formatRoute, navigate, tripRoute, type TripsQuery } from '../app/router';
import { Icon } from '../components/Icon';
import { PeriodControl } from '../components/PeriodControl';
import { RecomputeRange } from '../components/TripActions';
import { Card, Empty, FilterSelect, Loading, PageHeader, Pager, TabButtons, VerdictPill } from '../components/ui';
import { formatTime, timeZoneLabel } from '../domain/format';
import { pageOf, pageSize } from '../domain/paging';
import { ALL_DAYS_LABEL, dayCount, daySpan, formatDay, inRange, localDate, periodLabel, periodQuery, rangeLabel, tripDay, tripsPeriod } from '../domain/period';
import { MAX_SUMMARY_DAYS } from '../domain/summary';
import { reasonShort, revisionNote, routeNumber, stopProgress, tripMatches, tripSubtitle, tripTitle } from '../domain/trip';
import { isManual, lifecycleView, reasonText } from '../domain/verdict';
import { needsDecision } from '../live/notify';
import { sortedTrips } from '../live/store';
import { filterTrips } from './Overview';

/** Размер страницы таблицы. */
const PAGE = 20;

/** Вкладки списка рейсов: отбор по состоянию. */
const TABS: { id: string; label: string; test: (t: TripSummary) => boolean }[] = [
  { id: '', label: 'Все', test: () => true },
  { id: 'in_progress', label: 'В пути', test: (t) => t.lifecycle === 'IN_PROGRESS' },
  { id: 'finished', label: 'Завершены', test: (t) => t.lifecycle === 'FINISHED' },
  { id: 'insufficient', label: 'Недостаточно данных', test: (t) => t.reason_codes.includes('INSUFFICIENT_EVIDENCE') },
  { id: 'manual', label: 'Ручные решения', test: (t) => isManual(t) },
  { id: 'decision', label: 'Ждут решения', test: (t) => needsDecision(t) },
];

/** Порядок таблицы: незачёты сверху, затем по времени, новые раньше. */
export function sortRows(rows: TripSummary[]): TripSummary[] {
  const rank = (t: TripSummary) => (t.result === 'FAIL' && t.lifecycle !== 'SCHEDULED' ? 0 : needsDecision(t) ? 1 : t.lifecycle === 'SCHEDULED' ? 3 : 2);
  return [...rows].sort((a, b) => rank(a) - rank(b) || b.planned_start.localeCompare(a.planned_start) || a.trip_id.localeCompare(b.trip_id));
}

/** Экран списка рейсов с фильтром query из адреса. */
export function Trips({ query }: { query: TripsQuery }) {
  const { caps } = useSession();
  const { state, now } = useLive();
  const all = useMemo(() => sortedTrips(state.trips), [state.trips]);
  const { patterns } = usePatterns(all.map((t) => t.pattern_id));
  const scope = useCityScope(patterns);
  /** Смена фильтра возвращает к первой странице; смена страницы её сохраняет. */
  const setQuery = (patch: Partial<TripsQuery>) => {
    navigate({ name: 'trips', query: { ...query, page: '', ...patch } });
  };
  const today = localDate(now);
  const days = useMemo(() => new Map(all.map((t) => [t.trip_id, tripDay(t)])), [all]);
  const { period, fallback } = useMemo(() => tripsPeriod(query, today, days.values()), [query, today, days]);
  const scoped = useMemo(() => all.filter((t) => inRange(days.get(t.trip_id) ?? '', period.range) && scope.matches(t)), [all, days, period, scope]);
  const base = useMemo(
    () => filterTrips(scoped, 'all', query.route, now, patterns).filter((t) => (query.result === '' || t.result === query.result) && (query.reason === '' || t.reason_codes.includes(query.reason)) && tripMatches(t, patterns[t.pattern_id], query.q)),
    [scoped, query.route, query.result, query.reason, query.q, now, patterns],
  );
  const tab = TABS.find((t) => t.id === query.tab) ?? TABS[0];
  const rows = useMemo(() => sortRows(base.filter((t) => tab?.test(t) ?? true)), [base, tab]);
  const page = pageOf(rows.length, query.page, pageSize(query.size, PAGE));
  const shown = rows.slice(page.from, page.to);
  const cards = useTripCards(shown.filter((t) => t.revision > 0));
  const routes = [...new Set([...scoped.map((t) => patterns[t.pattern_id]?.route_number ?? ''), query.route])].filter((r) => r !== '').sort((a, b) => a.localeCompare(b, 'ru', { numeric: true }));
  const reasons = [...new Set([...scoped.flatMap((t) => t.reason_codes), query.reason])].filter((r) => r !== '').sort();
  const span = daySpan(days.values());
  const label = period.range ? periodLabel(period) : `${ALL_DAYS_LABEL}${span ? `, ${rangeLabel(span)}` : ''}`;
  const summary = caps.summary && period.range && dayCount(period.range) <= MAX_SUMMARY_DAYS ? formatRoute({ name: 'summary', query: periodQuery(period) }) : null;
  return (
    <>
      <PageHeader
        title="Рейсы"
        subtitle={`${label} · время местное, ${timeZoneLabel(new Date(now))} · решения на ${state.lastSyncAt ? formatTime(new Date(state.lastSyncAt).toISOString()).slice(0, 5) : '...'}`}
        aside={
          <>
            {summary ? (
              <a className="btn btn--outline" href={summary}>
                <Icon name="chart" size={18} />
                Сводка за период
              </a>
            ) : null}
            <RecomputeRange />
          </>
        }
      />
      <div className="toolbar toolbar--sticky" role="search" aria-label="Фильтры рейсов">
        <label className="search search--page">
          <Icon name="search" size={18} />
          <span className="sr-only">Поиск по автобусу, рейсу или маршруту</span>
          <input
            type="search"
            placeholder="Автобус, рейс или маршрут"
            value={query.q}
            onChange={(e) => {
              setQuery({ q: e.target.value });
            }}
          />
        </label>
        <div className="toolbar__group">
          <CitySelect scope={scope} />
          <PeriodControl
            period={period}
            today={today}
            allowAll
            onChange={(q) => {
              setQuery(fallback && q.period === '' ? { ...q, period: 'today' } : q);
            }}
          />
          <FilterSelect label="Маршрут" value={query.route} onChange={(v) => { setQuery({ route: v }); }} options={[{ value: '', label: 'Все' }, ...routes.map((r) => ({ value: r, label: `№ ${r}` }))]} />
          <FilterSelect label="Решение" value={query.result} onChange={(v) => { setQuery({ result: v }); }} options={[{ value: '', label: 'Все' }, { value: 'PASS', label: 'Зачёт' }, { value: 'FAIL', label: 'Незачёт' }, { value: 'UNKNOWN', label: 'Неизвестно' }]} />
          <FilterSelect label="Причина" value={query.reason} onChange={(v) => { setQuery({ reason: v }); }} options={[{ value: '', label: 'Все' }, ...reasons.map((r) => ({ value: r, label: reasonText(r) }))]} />
        </div>
      </div>
      {fallback ? (
        <p className="muted" role="status">
          В плане нет рейсов на сегодня ({formatDay(today)}), поэтому показаны все дни плана. Выберите период, чтобы сузить список.
        </p>
      ) : null}
      <TabButtons label="Состояние рейсов" value={query.tab} onChange={(id) => { setQuery({ tab: id }); }} items={TABS.map((t) => ({ id: t.id, label: `${t.label} · ${String(base.filter(t.test).length)}` }))} />
      <Card title={period.preset === 'today' ? 'Сегодня в парке' : 'Рейсы за период'} titleId="trips-title">
        {!state.hasSnapshot ? <Loading text="Загружаем рейсы" /> : null}
        {state.hasSnapshot && rows.length === 0 ? <TripsEmpty total={all.length} inPeriod={scoped.length} span={span ? rangeLabel(span) : ''} /> : null}
        {shown.length > 0 ? (
          <div className="table-wrap">
            <table className="table table--hover table--trips">
              <caption className="sr-only">Рейсы и решения по ним</caption>
              <thead>
                <tr>
                  <th scope="col">Рейс</th>
                  <th scope="col">Статус</th>
                  <th scope="col">Решение</th>
                  <th scope="col">Причина</th>
                  <th scope="col">Ревизия</th>
                  <th scope="col">
                    <span className="sr-only">Действия</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {shown.map((t) => {
                  const p = patterns[t.pattern_id];
                  const card = cards[t.trip_id];
                  const progress = card ? stopProgress(card.verdict) : '';
                  const href = formatRoute(tripRoute(t.trip_id));
                  const canDecide = caps.decide && t.lifecycle !== 'SCHEDULED' && !isManual(t) && t.result !== 'PASS';
                  return (
                    <tr key={t.trip_id}>
                      <th scope="row">
                        <a href={href} aria-label={`Рейс ${t.trip_id}, ${tripTitle(t, p)}`}>
                          <span className="cell-strong">{tripTitle(t, p)}</span>
                          <span className="cell-strong">{tripSubtitle(t, p)}</span>
                        </a>
                        <span className="cell-sub">
                          {t.trip_id}
                          {p ? '' : ` · маршрут ${routeNumber(p, t.pattern_id)}`}
                        </span>
                      </th>
                      <td>
                        {lifecycleView(t.lifecycle).label}
                        {progress ? ` · ${progress}` : ''}
                      </td>
                      <td>
                        <VerdictPill result={t.result} status={t.status} lifecycle={t.lifecycle} manual={isManual(t)} />
                      </td>
                      <td>{reasonShort(t, card)}</td>
                      <td>{revisionNote(t, card)}</td>
                      <td>
                        <span className="row-actions">
                          <span className="row-actions__inline">
                            {canDecide ? (
                              <a className="link-btn" href={formatRoute(tripRoute(t.trip_id))}>
                                Ручной зачёт
                              </a>
                            ) : null}
                            {caps.recompute && t.revision > 0 ? (
                              <a className="link-btn" href={formatRoute(tripRoute(t.trip_id))}>
                                Пересчитать
                              </a>
                            ) : null}
                            <a className="link-btn" href={formatRoute(tripRoute(t.trip_id, 'replay'))}>
                              Повтор
                            </a>
                          </span>
                          <a className="icon-btn icon-btn--ghost icon-btn--sm" href={href} aria-label={`Открыть рейс ${t.trip_id}`}>
                            <Icon name="chevron" size={18} />
                          </a>
                        </span>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        ) : null}
        {rows.length > 0 ? (
          <p className="caption">Сортировка: незачёты сверху, затем по времени</p>
        ) : null}
        <Pager page={page} noun={['рейса', 'рейсов', 'рейсов']} label="Страницы списка рейсов" onPage={(n) => { setQuery({ page: String(n) }); }} onSize={(n) => { setQuery({ size: String(n) }); }} />
      </Card>
    </>
  );
}

/** Пустой список: в плане нет рейсов, нет рейсов за период (span - дни плана) или фильтры ничего не нашли. */
function TripsEmpty({ total, inPeriod, span }: { total: number; inPeriod: number; span: string }) {
  if (total === 0) {
    return <Empty title="Рейсов нет" text="В плане нет рейсов." />;
  }
  if (inPeriod === 0) {
    return <Empty title="За период рейсов нет" text={`Рейсы плана есть за ${span}. Выберите другой период.`} />;
  }
  return <Empty title="Ничего не найдено" text="Измените строку поиска, фильтр или вкладку." />;
}
