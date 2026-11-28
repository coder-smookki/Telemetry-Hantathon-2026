/**
 * Обзор "Город в движении": счётчики рейсов, live-карта парка, таблица
 * ТС (текстовая замена карты) и список рейсов, которым нужно внимание.
 * Все данные приходят из потока изменений WebSocket.
 */
import { useMemo } from 'react';
import type { LivePosition, TripSummary } from '../api/types';
import { useLive } from '../app/context';
import { formatRoute, navigate } from '../app/router';
import { Icon } from '../components/Icon';
import { MapCanvas, type MapMarker } from '../components/MapCanvas';
import { Card, Chip, Empty, Loading, Metric, PageHeader } from '../components/ui';
import { formatAgo, formatTime, formatWindow, plural } from '../domain/format';
import { toLngLat } from '../domain/geometry';
import { attentionRank, needsAttention, reasonText, resultView, statusView } from '../domain/verdict';
import { isPositionStale } from '../live/freshness';
import { sortedFleet, sortedTrips } from '../live/store';
import { validLatLon } from '../api/client';

/** Рейс, который сейчас обслуживает ТС deviceId: в пути, иначе последний по плану. */
export function currentTripFor(deviceId: string, trips: TripSummary[]): TripSummary | undefined {
  const own = trips.filter((t) => t.vehicle_id === deviceId);
  return own.find((t) => t.lifecycle === 'IN_PROGRESS') ?? own.filter((t) => t.lifecycle !== 'SCHEDULED').at(-1);
}

/** Счётчики обзора по сводкам рейсов и положениям ТС. */
export function overviewCounts(trips: TripSummary[], fleet: LivePosition[], serverNow: number) {
  const inProgress = trips.filter((t) => t.lifecycle === 'IN_PROGRESS').length;
  const finished = trips.filter((t) => t.lifecycle === 'FINISHED');
  const passed = finished.filter((t) => t.result === 'PASS').length;
  const failed = finished.filter((t) => t.result === 'FAIL').length;
  const attention = trips.filter(needsAttention);
  const failing = attention.filter((t) => t.result === 'FAIL').length;
  const staleVehicles = fleet.filter((p) => isPositionStale(p, serverNow)).length;
  return { total: trips.length, inProgress, finished: finished.length, passed, failed, attention: attention.length, failing, staleVehicles, vehicles: fleet.length };
}

/** Экран обзора. */
export function Overview() {
  const { state, now } = useLive();
  const trips = useMemo(() => sortedTrips(state.trips), [state.trips]);
  const fleet = useMemo(() => sortedFleet(state.fleet), [state.fleet]);
  const serverNow = now + state.serverOffsetMs;
  const counts = overviewCounts(trips, fleet, serverNow);
  const attention = useMemo(
    () => trips.filter(needsAttention).sort((a, b) => attentionRank(a) - attentionRank(b) || b.planned_start.localeCompare(a.planned_start)),
    [trips],
  );
  const staleKey = fleet
    .filter((p) => isPositionStale(p, serverNow))
    .map((p) => p.device_id)
    .join('\n');
  const markers: MapMarker[] = useMemo(() => {
    const stale = new Set(staleKey.split('\n'));
    return fleet
      .filter((p) => validLatLon(p.pos))
      .map((p) => {
          const trip = currentTripFor(p.device_id, trips);
          const isStale = stale.has(p.device_id);
          const failing = trip?.result === 'FAIL';
          return {
            id: p.device_id,
            lngLat: toLngLat(p.pos),
            label: p.device_id,
            description: `ТС ${p.device_id}${trip ? `, рейс ${trip.trip_id}, ${resultView(trip.result, trip.lifecycle).label.toLowerCase()}` : ''}${isStale ? ', нет свежих данных' : ''}`,
            tone: failing ? 'alert' : isStale ? 'stale' : 'active',
            ...(trip
              ? {
                  onSelect: () => {
                    navigate({ name: 'trip', tripId: trip.trip_id });
                  },
                }
              : {}),
          } satisfies MapMarker;
        });
  }, [fleet, trips, staleKey]);
  const fit = useMemo(() => markers.map((m) => m.lngLat), [markers]);

  if (!state.hasSnapshot) {
    return (
      <>
        <PageHeader title="Город в движении" subtitle="Диспетчерская: рейсы и ТС в реальном времени" />
        <Loading text="Подключаемся к потоку данных" />
      </>
    );
  }

  return (
    <>
      <PageHeader title="Город в движении" subtitle="Диспетчерская: рейсы и ТС в реальном времени" />
      <div className="metrics" role="group" aria-label="Сводка">
        <Metric variant="dark" label="В пути" value={counts.inProgress} note={`из ${counts.total} ${plural(counts.total, 'рейса', 'рейсов', 'рейсов')} плана`} />
        <Metric variant="accent" label="Требуют внимания" value={counts.attention} note={`${counts.failing} с незачётом, ${counts.attention - counts.failing} с вопросами к данным`} />
        <Metric label="Завершено" value={counts.finished} note={`${counts.passed} зачтено, ${counts.failed} не зачтено`} />
        <Metric label="Связь с ТС" value={`${counts.vehicles - counts.staleVehicles}/${counts.vehicles}`} note={counts.staleVehicles > 0 ? `${counts.staleVehicles} без свежих данных` : 'все ТС передают данные'} />
      </div>
      <div className="grid-2">
        <Card title="Транспортная сеть" titleId="network-title" className="card--wide">
          {markers.length > 0 ? (
            <>
              <MapCanvas ariaLabel="Карта положения ТС" markers={markers} fit={fit} fitKey={fit.length > 0 ? 'fleet' : ''} height={380} />
              <ul className="legend" aria-label="Обозначения карты">
                <li>
                  <span className="legend__swatch legend__swatch--active" aria-hidden="true" />
                  ТС на связи
                </li>
                <li>
                  <span className="legend__swatch legend__swatch--alert" aria-hidden="true" />
                  Рейс с незачётом
                </li>
                <li>
                  <span className="legend__swatch legend__swatch--stale" aria-hidden="true" />
                  Нет свежих данных
                </li>
              </ul>
            </>
          ) : (
            <Empty title="Нет положений ТС" text="Поток пока не передал ни одной точки телематики." icon="bus" />
          )}
          <VehicleTable fleet={fleet} trips={trips} serverNow={serverNow} />
        </Card>
        <Card title="Нужно внимание" titleId="attention-title">
          <p className="muted">
            {attention.length} {plural(attention.length, 'рейс', 'рейса', 'рейсов')}
          </p>
          {attention.length === 0 ? (
            <Empty title="Всё в порядке" text="Нет рейсов с незачётом или нехваткой данных." icon="check" />
          ) : (
            <ul className="attention">
              {attention.slice(0, 8).map((t) => (
                <li key={t.trip_id}>
                  <a className="attention__item" href={formatRoute({ name: 'trip', tripId: t.trip_id })}>
                    <span className={`attention__icon attention__icon--${resultView(t.result, t.lifecycle).tone}`} aria-hidden="true">
                      <Icon name={t.result === 'FAIL' ? 'alert' : 'question'} />
                    </span>
                    <span className="attention__body">
                      <span className="attention__title">
                        {t.trip_id} <Chip view={resultView(t.result, t.lifecycle)} size="sm" /> <Chip view={statusView(t.status)} size="sm" />
                      </span>
                      <span className="attention__meta">
                        {t.vehicle_id || 'ТС не назначено'}, план {formatWindow(t.planned_start, t.planned_end)}
                        {t.reason_codes.length > 0 ? `, ${t.reason_codes.map(reasonText).join(', ').toLowerCase()}` : ''}
                      </span>
                    </span>
                    <Icon name="chevron" />
                  </a>
                </li>
              ))}
            </ul>
          )}
          <a className="btn btn--primary btn--block" href={formatRoute({ name: 'events' })}>
            Открыть события
          </a>
        </Card>
      </div>
    </>
  );
}

/** Таблица ТС: текстовая замена карты с рейсом, временем точки и свежестью. */
function VehicleTable({ fleet, trips, serverNow }: { fleet: LivePosition[]; trips: TripSummary[]; serverNow: number }) {
  if (fleet.length === 0) {
    return null;
  }
  return (
    <div className="table-wrap">
      <table className="table">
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
                <td>{trip ? <a href={formatRoute({ name: 'trip', tripId: trip.trip_id })}>{trip.trip_id}</a> : 'нет рейса'}</td>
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
