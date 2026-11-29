/**
 * Обзор «Город в движении» (D01): фильтры периода и маршрута, показатели
 * (на линии, требуют внимания, в пути, завершено), транспортная сеть -
 * live-карта ТС с трассами маршрутов (2D или наклон 3D) или список ТС, и
 * очередь «Требуют внимания» со сходами, потерей связи, выходом из окна и
 * рейсами, ждущими решения диспетчера. Данные приходят из потока
 * изменений; подробности событий берутся из карточек рейсов. Слой трасс
 * маршрутов - настройка устройства «Трассы маршрутов на картах».
 */
import { useMemo, useState } from 'react';
import type { LivePosition, RoutePattern, TripCard, TripSummary } from '../api/types';
import { routeAllowed } from '../app/access';
import { CitySelect, useCityScope } from '../app/city';
import { useLive, useSession } from '../app/context';
import { usePatterns, useTripCards } from '../app/data';
import { emptyEventsQuery, emptyTripsQuery, formatRoute, navigate, tripRoute } from '../app/router';
import { useAsync } from '../app/useAsync';
import { useSettings } from '../app/useSettings';
import { Icon, type IconName } from '../components/Icon';
import { MapCanvas, type LineLayer, type MapMarker, type PolygonLayer } from '../components/MapCanvas';
import { Card, Chip, Empty, FilterSelect, Legend, ListLink, Loading, Metric, PageHeader, Segmented, type TileTone } from '../components/ui';
import { formatAgo, formatDuration, formatTime, lowerFirst, plural, timeZoneLabel } from '../domain/format';
import { toLngLat } from '../domain/geometry';
import { coveragePct, deltaMinutes, deviations, eventMeta, firstOutOfWindow, routeLabel, routeNumber } from '../domain/trip';
import { needsAttention, reasonText, resultView } from '../domain/verdict';
import { circlePolygon, zoneState } from '../domain/zones';
import { isPositionStale } from '../live/freshness';
import { needsDecision } from '../live/notify';
import { sortedFleet, sortedTrips } from '../live/store';
import { validLatLon } from '../api/client';
import legendOther from '../assets/tl2/legend-other.svg';
import legendPlan from '../assets/tl2/legend-plan.svg';

/** Рейс, который сейчас обслуживает ТС deviceId: в пути, иначе последний начатый. */
export function currentTripFor(deviceId: string, trips: TripSummary[]): TripSummary | undefined {
  const own = trips.filter((t) => t.vehicle_id === deviceId);
  return own.find((t) => t.lifecycle === 'IN_PROGRESS') ?? own.filter((t) => t.lifecycle !== 'SCHEDULED').at(-1);
}

/** Местная дата момента ms в формате ГГГГ-ММ-ДД. */
function localDay(ms: number): string {
  return new Date(ms).toLocaleDateString('sv');
}

/** Рейсы периода period ("" - сегодня, "yesterday", "all") и маршрута route. */
export function filterTrips(trips: TripSummary[], period: string, route: string, now: number, patterns: Record<string, RoutePattern>): TripSummary[] {
  const today = localDay(now);
  const yesterday = localDay(now - 86_400_000);
  const any = period === 'all' || (period === '' && !trips.some((t) => localDay(Date.parse(t.planned_start)) === today));
  return trips.filter((t) => {
    const day = localDay(Date.parse(t.planned_start));
    const inPeriod = any || (period === 'yesterday' ? day === yesterday : day === today);
    return inPeriod && (route === '' || routeNumber(patterns[t.pattern_id], t.pattern_id) === route);
  });
}

/** Счётчики обзора по сводкам рейсов и положениям ТС. */
export function overviewCounts(trips: TripSummary[], fleet: LivePosition[], serverNow: number) {
  const inProgress = trips.filter((t) => t.lifecycle === 'IN_PROGRESS');
  const finished = trips.filter((t) => t.lifecycle === 'FINISHED');
  const passed = finished.filter((t) => t.result === 'PASS').length;
  const failed = finished.filter((t) => t.result === 'FAIL').length;
  const attention = trips.filter(needsAttention);
  const failing = attention.filter((t) => t.result === 'FAIL' && !needsDecision(t)).length;
  const decisions = trips.filter(needsDecision).length;
  const staleVehicles = fleet.filter((p) => isPositionStale(p, serverNow)).length;
  const onLine = new Set(inProgress.map((t) => t.vehicle_id).filter((v) => v !== '')).size;
  const lost = inProgress.filter((t) => fleet.some((p) => p.device_id === t.vehicle_id && isPositionStale(p, serverNow))).length;
  return {
    total: trips.length,
    inProgress: inProgress.length,
    provFail: inProgress.filter((t) => t.result === 'FAIL').length,
    provUnknown: inProgress.filter((t) => t.result === 'UNKNOWN').length,
    finished: finished.length,
    passed,
    failed,
    attention: attention.length,
    failing,
    decisions,
    staleVehicles,
    vehicles: fleet.length,
    onLine,
    lost,
  };
}

/** Открывает обзор во весь экран: маршрут без навигации и полноэкранный режим браузера. */
export function openFullscreen(): void {
  navigate({ name: 'board' });
  const el = document.documentElement;
  if (typeof el.requestFullscreen === 'function') {
    el.requestFullscreen().catch(() => undefined);
  }
}

/** Строка очереди внимания. */
interface AttentionRow {
  key: string;
  href: string;
  icon: IconName;
  tone: TileTone;
  title: string;
  meta: string;
}

/** Строка внимания по рейсу t с подробностями карточки card, если она загружена. */
export function attentionRow(t: TripSummary, p: RoutePattern | undefined, card: TripCard | undefined): AttentionRow {
  const vehicle = t.vehicle_id || 'ТС не назначено';
  const base = { key: t.trip_id, href: formatRoute(tripRoute(t.trip_id)) };
  const dev = card ? deviations(card.verdict)[0] : undefined;
  if (dev) {
    return { ...base, href: formatRoute({ name: 'evidence', tripId: t.trip_id, eventId: dev.id }), icon: 'alert', tone: 'fail', title: `Сход с маршрута · ${vehicle}`, meta: eventMeta(dev) };
  }
  const late = card ? firstOutOfWindow(card.verdict) : undefined;
  if (late) {
    return { ...base, href: formatRoute(tripRoute(t.trip_id, 'stops')), icon: 'clock', tone: 'fail', title: `${late.status === 'LATE' ? 'Позже окна' : 'Раньше окна'} ${deltaMinutes(late.delta_s)} · ${vehicle}`, meta: `${routeLabel(p, t.pattern_id)} · ост. ${late.name}` };
  }
  if (needsDecision(t)) {
    const pct = card ? coveragePct(card.coverage) : null;
    return { ...base, icon: 'question', tone: 'warn', title: `Нужно решение · ${vehicle}`, meta: `${routeLabel(p, t.pattern_id)} · ${t.reason_codes.map((c) => lowerFirst(reasonText(c))).join(', ') || 'итог не определён'}${pct === null ? '' : ` · покрытие ${String(pct)} %`}` };
  }
  return { ...base, icon: t.result === 'FAIL' ? 'alert' : 'question', tone: t.result === 'FAIL' ? 'fail' : 'warn', title: `${resultView(t.result, t.lifecycle).label} · ${vehicle}`, meta: `${routeLabel(p, t.pattern_id)} · ${t.reason_codes.map((c) => lowerFirst(reasonText(c))).join(', ') || 'причина уточняется'}` };
}

/** Экран обзора. */
export function Overview() {
  const { state, now } = useLive();
  const { client, caps } = useSession();
  const { settings, update } = useSettings();
  const [period, setPeriod] = useState('');
  const [route, setRoute] = useState('');
  const [mode, setMode] = useState('map');
  const [dim, setDim] = useState('2d');
  const [zoneLayer, setZoneLayer] = useState(true);
  const layers = { routes: settings.routeLines, zones: zoneLayer };
  const [layersOpen, setLayersOpen] = useState(false);
  const zones = useAsync(`overview-zones:${String(caps.zones)}`, (signal) => (caps.zones ? client.zones(signal) : Promise.resolve({ items: [], suggestions: [] })));
  const all = useMemo(() => sortedTrips(state.trips), [state.trips]);
  const fleetAll = useMemo(() => sortedFleet(state.fleet), [state.fleet]);
  const { patterns } = usePatterns(all.map((t) => t.pattern_id));
  const scope = useCityScope(patterns);
  const local = useMemo(() => Object.values(patterns).filter((p) => scope.matches({ pattern_id: p.pattern_id })), [patterns, scope]);
  const routes = [...new Set(local.map((p) => p.route_number ?? ''))].filter((r) => r !== '').sort((a, b) => a.localeCompare(b, 'ru', { numeric: true }));
  const shownRoute = routes.includes(route) ? route : '';
  const trips = useMemo(() => filterTrips(all, period, shownRoute, now, patterns).filter((t) => scope.matches(t)), [all, period, shownRoute, now, patterns, scope]);
  const serverNow = now + state.serverOffsetMs;
  const fleet = useMemo(() => fleetAll.filter((p) => scope.near(p.pos) && (shownRoute === '' || trips.some((t) => t.vehicle_id === p.device_id))), [fleetAll, trips, shownRoute, scope]);
  const counts = overviewCounts(trips, fleet, serverNow);
  const attention = useMemo(() => {
    const live = (t: TripSummary) => (t.lifecycle === 'IN_PROGRESS' && t.result === 'FAIL' ? 0 : needsDecision(t) ? 1 : 2);
    return trips.filter(needsAttention).sort((a, b) => live(a) - live(b) || b.planned_start.localeCompare(a.planned_start));
  }, [trips]);
  const lostTrips = trips.filter((t) => t.lifecycle === 'IN_PROGRESS' && fleet.some((p) => p.device_id === t.vehicle_id && isPositionStale(p, serverNow)));
  const cards = useTripCards(attention.slice(0, ATTENTION_ROWS));
  const activeZones = (zones.data?.items ?? []).filter((z) => zoneState(z, now) === 'active' && validLatLon(z.center));
  const polygons: PolygonLayer[] = useMemo(() => [{ id: 'zones', polygons: layers.zones ? activeZones.map((z) => circlePolygon(z.center, z.radius_m)) : [], fill: '#C4232F', opacity: 0.14, outline: '#C4232F' }], [activeZones, layers.zones]);
  const lines: LineLayer[] = useMemo(() => {
    const shown = layers.routes ? local : [];
    const mine = shown.filter((p) => shownRoute !== '' && p.route_number === shownRoute);
    const other = shown.filter((p) => !(shownRoute !== '' && p.route_number === shownRoute));
    return [
      { id: 'other-routes', lines: other.map((p) => p.shape.filter(validLatLon).map(toLngLat)), color: '#8C8C8C', width: 2.5, dash: [1.6, 1.4], opacity: 0.7 },
      { id: 'plan-routes', lines: mine.map((p) => p.shape.filter(validLatLon).map(toLngLat)), color: '#175CD3', width: 6, opacity: 0.55 },
    ];
  }, [local, layers.routes, shownRoute]);
  const markers: MapMarker[] = useMemo(
    () =>
      fleet
        .filter((p) => validLatLon(p.pos))
        .map((p) => {
          const trip = currentTripFor(p.device_id, trips);
          const stale = isPositionStale(p, serverNow);
          const lost = stale && trip?.lifecycle === 'IN_PROGRESS';
          const failing = trip?.result === 'FAIL' && trip.lifecycle === 'IN_PROGRESS';
          const ago = Math.round((serverNow - Date.parse(p.received_at)) / 60_000);
          return {
            id: p.device_id,
            lngLat: toLngLat(p.pos),
            label: lost ? `${p.device_id} · нет связи ${String(Math.max(1, ago))} мин` : failing ? `${p.device_id} !` : p.device_id,
            description: `ТС ${p.device_id}${trip ? `, рейс ${trip.trip_id}, ${resultView(trip.result, trip.lifecycle).label.toLowerCase()}` : ''}${stale ? ', нет свежих данных' : ''}`,
            tone: lost ? 'lost' : failing ? 'alert' : stale ? 'stale' : 'active',
            ...(trip ? { onSelect: () => { navigate(tripRoute(trip.trip_id)); } } : {}),
          } satisfies MapMarker;
        }),
    [fleet, trips, serverNow],
  );
  const fit = useMemo(() => (markers.length > 0 ? markers.map((m) => m.lngLat) : local.flatMap((p) => p.shape.filter(validLatLon).map(toLngLat))), [markers, local]);
  const rows: AttentionRow[] = [
    ...lostTrips.slice(0, LOST_ROWS).map((t) => {
      const p = fleet.find((f) => f.device_id === t.vehicle_id);
      return { key: `link-${t.trip_id}`, href: formatRoute({ name: 'vehicle', deviceId: t.vehicle_id }), icon: 'offline' as const, tone: 'warn' as const, title: `Нет связи с ТС · ${t.vehicle_id}`, meta: p ? `с ${formatTime(p.received_at)} · ${formatDuration((serverNow - Date.parse(p.received_at)) / 1000)} без пакетов` : 'нет свежих данных' };
    }),
    ...attention.slice(0, ATTENTION_ROWS).map((t) => attentionRow(t, patterns[t.pattern_id], cards[t.trip_id])),
  ];
  const attentionTotal = lostTrips.length + attention.length;
  const queueRoute = routeAllowed({ name: 'events', query: emptyEventsQuery }, caps) ? { name: 'events' as const, query: emptyEventsQuery } : { name: 'trips' as const, query: emptyTripsQuery };
  const today = period === '';
  const head = (
    <PageHeader
      title="Город в движении"
      subtitle={`Диспетчерская · ${today ? 'сегодня, ' : ''}${new Date(now).toLocaleDateString('ru-RU')} · данные на ${state.lastSyncAt ? formatTime(new Date(state.lastSyncAt).toISOString()).slice(0, 5) : '...'} · время местное, ${timeZoneLabel(new Date(now))}`}
      aside={
        <button type="button" className="btn btn--outline" onClick={openFullscreen}>
          <Icon name="fullscreen" size={18} />
          Во весь экран
        </button>
      }
    />
  );
  if (!state.hasSnapshot) {
    return (
      <>
        {head}
        <Loading text="Подключаемся к потоку данных" />
      </>
    );
  }
  return (
    <>
      {head}
      <div className="toolbar__group" role="group" aria-label="Фильтры обзора">
        <CitySelect scope={scope} />
        <FilterSelect label="Период" value={period} onChange={setPeriod} options={[{ value: '', label: 'Сегодня' }, { value: 'yesterday', label: 'Вчера' }, { value: 'all', label: 'Все дни плана' }]} />
        <FilterSelect label="Маршрут" value={shownRoute} onChange={setRoute} options={[{ value: '', label: 'Все' }, ...routes.map((r) => ({ value: r, label: `№ ${r}` }))]} />
      </div>
      <div className="metrics" role="group" aria-label="Сводка">
        <Metric variant="dark" label="На линии" value={counts.onLine} note={`Из ${String(counts.vehicles)} ТС с данными`} />
        <Metric variant="accent" label="Требуют внимания" value={counts.attention + counts.lost} note={`${String(counts.failing)} незачёт · ${String(counts.lost)} нет связи · ${String(counts.decisions)} ждут решения`} />
        <Metric label="Рейсов в пути" value={counts.inProgress} note={`пока незачёт ${String(counts.provFail)} · не определено ${String(counts.provUnknown)}`} />
        <Metric label={today ? 'Завершено сегодня' : 'Завершено'} value={counts.finished} note={`зачёт ${String(counts.passed)} · незачёт ${String(counts.failed)}`} />
      </div>
      <div className="grid-2 overview-grid">
        <Card title="Транспортная сеть" titleId="network-title" className="card--gap card--map-fill">
          <div className="row row--between">
            <Segmented label="Вид" value={mode} onChange={setMode} items={[{ id: 'map', label: 'Карта' }, { id: 'list', label: 'Список' }]} />
            {mode === 'map' ? (
              <div className="row row-more">
                <Segmented label="Проекция карты" value={dim} onChange={setDim} items={[{ id: '2d', label: '2D' }, { id: '3d', label: '3D' }]} />
                <button type="button" className="icon-btn" aria-label="Слои карты" aria-expanded={layersOpen} onClick={() => { setLayersOpen((o) => !o); }}>
                  <Icon name="layers" size={21} />
                </button>
                {layersOpen ? (
                  <div className="menu" role="region" aria-label="Слои карты">
                    <label className="checkbox">
                      <input type="checkbox" checked={layers.routes} onChange={() => { update({ routeLines: !layers.routes }); }} />
                      Трассы маршрутов
                    </label>
                    {caps.zones ? (
                      <label className="checkbox">
                        <input type="checkbox" checked={layers.zones} onChange={() => { setZoneLayer((z) => !z); }} />
                        Зоны помех ГЛОНАСС/GPS ({activeZones.length})
                      </label>
                    ) : null}
                  </div>
                ) : null}
              </div>
            ) : null}
          </div>
          {mode === 'map' ? (
            markers.length > 0 ? (
              <>
                <MapCanvas ariaLabel="Карта положения ТС" markers={markers} lines={lines} polygons={polygons} fit={fit} fitKey={fit.length > 0 ? `fleet:${scope.city}:${shownRoute}` : ''} height={380} pitch={dim === '3d' ? 55 : 0} />
                <Legend
                  items={[
                    ...(shownRoute !== '' ? [{ label: 'План', image: legendPlan }] : []),
                    ...(local.length > 0 && layers.routes ? [{ label: shownRoute !== '' ? 'Другие маршруты' : 'Маршруты', image: legendOther }] : []),
                    { label: 'ТС на линии', swatch: 'active' },
                    { label: 'Рейс с незачётом', swatch: 'alert' },
                    { label: 'Нет связи на рейсе', swatch: 'lost' },
                    { label: 'Позиция устарела (>45 с)', swatch: 'stale' },
                    ...(caps.zones ? [{ label: `Зона помех ГЛОНАСС/GPS (${String(activeZones.length)})`, swatch: 'zone' }] : []),
                  ]}
                />
              </>
            ) : (
              <Empty title="Нет положений ТС" text="Поток пока не передал ни одной точки телематики." icon="bus" />
            )
          ) : (
            <VehicleTable fleet={fleet} trips={trips} serverNow={serverNow} />
          )}
        </Card>
        <Card title="Требуют внимания" titleId="attention-title">
          <p className="muted">
            {attentionTotal} {plural(attentionTotal, 'событие', 'события', 'событий')}
            {attentionTotal > rows.length ? `, показаны первые ${String(rows.length)}` : ''} · {state.lastSyncAt ? formatTime(new Date(state.lastSyncAt).toISOString()) : ''}
          </p>
          {rows.length === 0 ? (
            <Empty title="Всё в порядке" text="Нет рейсов с незачётом, потерей связи, нехваткой данных или ждущих решения." icon="check" />
          ) : (
            <ul className="attention">
              {rows.map((r) => (
                <li key={r.key}>
                  <ListLink href={r.href} icon={r.icon} tone={r.tone} title={r.title} meta={r.meta} />
                </li>
              ))}
            </ul>
          )}
          {attentionTotal > rows.length ? (
            <div className="table-foot">
              <p className="caption">Ещё {attentionTotal - rows.length} в очереди</p>
              <a className="btn btn--outline btn--sm" href={formatRoute(queueRoute)}>
                {queueRoute.name === 'events' ? 'Вся очередь событий' : 'Все рейсы'}
              </a>
            </div>
          ) : null}
        </Card>
      </div>
    </>
  );
}

/** Строк потери связи в списке «Требуют внимания». */
const LOST_ROWS = 3;

/** Строк рейсов в списке «Требуют внимания»; остальные - в очереди событий. */
const ATTENTION_ROWS = 8;

/** Таблица ТС: текстовая замена карты с рейсом, временем точки и свежестью; длинный список прокручивается внутри панели. */
function VehicleTable({ fleet, trips, serverNow }: { fleet: LivePosition[]; trips: TripSummary[]; serverNow: number }) {
  if (fleet.length === 0) {
    return <Empty title="Нет положений ТС" text="Поток пока не передал ни одной точки телематики." icon="bus" />;
  }
  return (
    <div className="table-wrap table-wrap--scroll" role="region" aria-label="Список ТС на линии" tabIndex={0}>
      <table className="table table--hover">
        <caption className="sr-only">ТС на линии</caption>
        <thead>
          <tr>
            <th scope="col">ТС</th>
            <th scope="col">Рейс</th>
            <th scope="col">Последняя точка</th>
            <th scope="col">Получена</th>
            <th scope="col">Связь</th>
          </tr>
        </thead>
        <tbody>
          {fleet.map((p) => {
            const trip = currentTripFor(p.device_id, trips);
            const stale = isPositionStale(p, serverNow);
            return (
              <tr key={p.device_id} data-testid={`vehicle-${p.device_id}`}>
                <th scope="row">{p.device_id}</th>
                <td>{trip ? <a href={formatRoute(tripRoute(trip.trip_id))}>{trip.trip_id}</a> : 'нет рейса'}</td>
                <td>{formatTime(p.event_time)}</td>
                <td>{formatAgo(p.received_at, new Date(serverNow))}</td>
                <td>
                  <Chip view={stale ? { label: 'Нет данных', tone: 'unknown', glyph: 'question' } : { label: 'На связи', tone: 'pass', glyph: 'check' }} size="sm" />
                </td>
              </tr>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}
