/**
 * Разрыв наблюдений ГЛОНАСС/GPS по ТС (D23): последнее известное
 * положение на карте (другие ТС приглушены), длительность без связи,
 * влияние на зачёт текущего рейса (C неизвестно с момента последней
 * точки; если данные не придут до закрытия рейса - незачёт с причиной
 * «недостаточно данных»; досланные точки пересчитают решение), время
 * измерения и получения последней точки, покрытие рейса и источники
 * данных. Отсутствие точек не объявляется сходом. Итог «Взять в работу»
 * сообщает всплывающее уведомление.
 */
import { useMemo } from 'react';
import { actionErrorMessage, isMissingEndpoint, validLatLon } from '../api/client';
import { useLive, useSession } from '../app/context';
import { usePattern, useTripCards } from '../app/data';
import { useSettings } from '../app/useSettings';
import { formatRoute, tripRoute } from '../app/router';
import { Icon } from '../components/Icon';
import { MapCanvas, type MapMarker } from '../components/MapCanvas';
import { useToast } from '../components/Toasts';
import { Badge, Card, Empty, PageHeader } from '../components/ui';
import { formatDuration, formatTime, formatWindow, timeZoneLabel } from '../domain/format';
import { toLngLat } from '../domain/geometry';
import { coveragePct, routeLabel } from '../domain/trip';
import { isPositionStale } from '../live/freshness';
import { sortedFleet, sortedTrips } from '../live/store';
import { currentTripFor } from './Overview';

/** Экран разрыва наблюдений ТС deviceId. */
export function LinkLossScreen({ deviceId }: { deviceId: string }) {
  const { client, caps } = useSession();
  const { state, now } = useLive();
  const { settings } = useSettings();
  const notify = useToast();
  const serverNow = now + state.serverOffsetMs;
  const pos = state.fleet[deviceId];
  const trips = useMemo(() => sortedTrips(state.trips), [state.trips]);
  const trip = currentTripFor(deviceId, trips);
  const pattern = usePattern(trip?.pattern_id ?? '');
  const cards = useTripCards(trip ? [trip] : []);
  const card = trip ? cards[trip.trip_id] : undefined;
  const fleet = useMemo(() => sortedFleet(state.fleet), [state.fleet]);
  const markers: MapMarker[] = useMemo(
    () =>
      fleet
        .filter((p) => validLatLon(p.pos))
        .map((p) => {
          const mine = p.device_id === deviceId;
          const ago = Math.max(1, Math.round((serverNow - Date.parse(p.received_at)) / 60_000));
          return { id: p.device_id, lngLat: toLngLat(p.pos), label: mine ? `${p.device_id} · нет связи ${String(ago)} мин` : p.device_id, description: `ТС ${p.device_id}${mine ? ', последнее известное положение' : ''}`, tone: mine ? 'lost' : 'stale' };
        }),
    [fleet, deviceId, serverNow],
  );
  if (!pos) {
    return (
      <>
        <PageHeader title={`Разрыв наблюдений ГЛОНАСС/GPS · ${deviceId}`} />
        <Empty title="ТС не найдено" text="Поток не передавал положений этого ТС." icon="bus" />
      </>
    );
  }
  const stale = isPositionStale(pos, serverNow);
  const silentS = Math.max(0, (serverNow - Date.parse(pos.received_at)) / 1000);
  const fit = validLatLon(pos.pos) ? [toLngLat(pos.pos), ...(pattern ? pattern.shape.filter(validLatLon).map(toLngLat) : [])] : [];
  const lines = pattern && settings.routeLines ? [{ id: 'plan', lines: [pattern.shape.filter(validLatLon).map(toLngLat)], color: '#175CD3', width: 6, opacity: 0.55 }] : [];
  const pct = card ? coveragePct(card.coverage) : null;
  const take = async () => {
    if (!trip) {
      return;
    }
    const retry = { label: 'Повторить', onClick: () => void take() };
    try {
      const q = await client.events('');
      const item = q.items.find((e) => e.trip_id === trip.trip_id && e.event.type === 'LINK_OUTAGE');
      if (!item) {
        notify.warning('Событие ещё не в очереди', { text: 'Потеря связи пока не попала в очередь событий. Повторите через минуту.', action: retry });
        return;
      }
      await client.takeEvent(item.id);
      notify.success('Событие взято в работу', { text: `Потеря связи с ТС ${deviceId}.` });
    } catch (err) {
      if (isMissingEndpoint(err)) {
        notify.warning('Обработка событий недоступна', { text: 'Сервер пока не хранит обработку событий.' });
      } else {
        notify.error('Событие не взято в работу', { text: actionErrorMessage(err), action: retry });
      }
    }
  };
  return (
    <>
      <PageHeader title={`Разрыв наблюдений ГЛОНАСС/GPS · ${deviceId}`} subtitle={`${stale ? `Нет связи с ${formatTime(pos.event_time)}` : `На связи, последняя точка ${formatTime(pos.event_time)}`} · сход по этому интервалу не определяется · время местное, ${timeZoneLabel(new Date(now))}`} />
      <div className="grid-main">
        <Card title="Последнее известное положение" titleId="last-title">
          <MapCanvas ariaLabel={`Последнее положение ТС ${deviceId}`} markers={markers} lines={lines} fit={fit} fitKey={`link:${deviceId}`} height={300} />
          <div className="row">
            <Badge tone="stale" icon="clock">
              Последняя точка {formatTime(pos.event_time)}
              {stale ? ' · устарело' : ''}
            </Badge>
            <Badge>
              {deviceId}
              {trip ? ` · ${routeLabel(pattern, trip.pattern_id)} · рейс ${trip.trip_id}` : ' · без рейса'}
            </Badge>
          </div>
          <p className="muted">На карте - последняя позиция {deviceId}; дальше нет данных. Другие ТС приглушены.</p>
        </Card>
        <Card title={stale ? `Нет связи ${formatDuration(silentS)}` : 'Связь восстановлена'} titleId="silent-title">
          <div className="row">
            <Icon name="zone" size={28} />
            <Badge tone="warning">Трасса: {card?.verdict.criterion_c.state === 'UNKNOWN' ? 'неизвестно' : card?.verdict.criterion_c.state === 'FAIL' ? 'не выполнена' : 'по последним данным'}</Badge>
          </div>
          <p className="subhead">
            {trip
              ? `Влияние на зачёт: рейс ${formatWindow(trip.planned_start, trip.planned_end)} · вердикт ${trip.status === 'FINAL' ? 'окончательный' : 'предварительный'} · C (трасса): ${stale ? `неизвестно с ${formatTime(pos.event_time)}` : 'считается по новым точкам'}. Если данные не придут до закрытия рейса - Незачёт: недостаточно данных. Досланные точки пересчитают решение.`
              : 'ТС сейчас не на рейсе: на зачёт разрыв не влияет.'}
          </p>
          <p className="caption">Измерено / получено</p>
          <p className="strong">
            {formatTime(pos.event_time)} / {formatTime(pos.received_at)} · тип: {stale ? 'нет связи (> 45 с)' : 'на связи'}
            {pct === null ? '' : ` · покрытие рейса ${String(pct)} % (порог 80 %)`} · источники рейса: бортовой терминал ГЛОНАСС/GPS
          </p>
          {caps.decide ? (
            <button type="button" className="btn btn--primary btn--block" disabled={!trip || !stale} onClick={() => void take()}>
              Взять в работу
            </button>
          ) : null}
          {trip ? (
            <a className="btn btn--outline btn--block" href={formatRoute(tripRoute(trip.trip_id, 'replay'))}>
              Открыть повтор
            </a>
          ) : null}
        </Card>
      </div>
    </>
  );
}
