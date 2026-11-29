/**
 * Карта рейса (TL2/Map/Evidence): только выбранный рейс - плановая трасса,
 * факт по точкам ГЛОНАСС/GPS, участки схода с окантовкой, номером и
 * наибольшим удалением, разрывы данных пунктиром, исключённые точки,
 * остановки и контрольные пункты (слои domain/tripMap), подписи начала и возврата схода. В
 * режиме повтора трек обрезается моментом until и показывается положение
 * ТС. Геометрию и трек сервер отдаёт через GET /api/v1/patterns/{id} и
 * GET /api/v1/trips/{id}/track; пока их нет, карта честно сообщает об
 * этом, а таблицы и списки содержат те же сведения.
 */
import { useMemo } from 'react';
import { isMissingEndpoint } from '../api/client';
import type { Verdict } from '../api/types';
import { useSession } from '../app/context';
import { useAsync } from '../app/useAsync';
import { toLngLat } from '../domain/geometry';
import { tripLayers } from '../domain/tripMap';
import legendDeviation from '../assets/tl2/legend-deviation.svg';
import legendExcluded from '../assets/tl2/legend-excluded.svg';
import legendFact from '../assets/tl2/legend-fact.svg';
import legendNoData from '../assets/tl2/legend-nodata.svg';
import legendPlan from '../assets/tl2/legend-plan.svg';
import legendStop from '../assets/tl2/legend-stop.svg';
import { MapCanvas } from './MapCanvas';
import { Empty, ErrorState, Legend, Loading, type LegendItem } from './ui';

/**
 * Легенда карты рейса: те же обозначения, что рисуют слои tripLayers;
 * replay - повтор, где добавляется положение ТС.
 */
export function tripLegend(replay: boolean): LegendItem[] {
  return [
    { label: 'План', image: legendPlan },
    { label: 'Факт (ГЛОНАСС/GPS)', image: legendFact },
    { label: 'Сход', image: legendDeviation },
    { label: 'Нет данных', image: legendNoData },
    { label: 'Исключённая точка', image: legendExcluded },
    { label: 'Остановка', image: legendStop },
    { label: 'КП', swatch: 'cp' },
    ...(replay ? [{ label: 'ТС', swatch: 'active' }] : []),
  ];
}

/** Загрузка варианта маршрута и трека рейса для карты; повторно трек читается на каждой ревизии. */
export function useTripGeometry(tripId: string, verdict: Verdict) {
  const { client } = useSession();
  const pattern = useAsync(`pattern:${verdict.pattern_id}`, (signal) => client.pattern(verdict.pattern_id, signal));
  const track = useAsync(`track:${tripId}`, (signal) => client.track(tripId, signal), String(verdict.revision));
  return { pattern, track };
}

/** Карта рейса tripId по вердикту verdict; until - момент повтора, focus - сход для приближения. */
export function TripMap({
  tripId,
  verdict,
  height = 340,
  until = null,
  focus = null,
  vehicle = '',
  legend = true,
  replay = false,
}: {
  tripId: string;
  verdict: Verdict;
  height?: number;
  until?: number | null;
  focus?: string | null;
  vehicle?: string;
  legend?: boolean;
  replay?: boolean;
}) {
  const { signOut } = useSession();
  const { pattern, track } = useTripGeometry(tripId, verdict);
  const layers = useMemo(() => (pattern.data ? tripLayers(pattern.data, track.data, verdict, until, focus) : null), [pattern.data, track.data, verdict, until, focus]);
  const bus = layers && until !== null && layers.last?.pos ? layers.last.pos : null;
  const markers = useMemo(
    () => (layers ? [...layers.markers, ...(bus ? [{ id: 'bus', lngLat: toLngLat(bus), label: vehicle || 'ТС', description: `ТС ${vehicle}`, tone: 'bus' as const }] : [])] : []),
    [layers, bus, vehicle],
  );
  if (pattern.loading) {
    return <Loading text="Загружаем трассу рейса" />;
  }
  if (pattern.error && isMissingEndpoint(pattern.error)) {
    return <Empty title="Сервер пока не передаёт трассу маршрута" text="План, факт и участки схода появятся на карте, когда API начнёт отдавать вариант маршрута и трек рейса. Сходы, разрывы и остановки перечислены рядом." icon="route" />;
  }
  if (pattern.error || !layers) {
    return <ErrorState error={pattern.error} onRetry={pattern.reload} onSignOut={signOut} />;
  }
  const trackMissing = track.error !== null && isMissingEndpoint(track.error);
  return (
    <>
      <MapCanvas ariaLabel={`Карта рейса ${tripId}`} lines={layers.lines} points={layers.points} markers={markers} fit={layers.fit} fitKey={`${tripId}:${focus ?? ''}`} height={height} />
      {legend ? <Legend items={tripLegend(replay)} /> : null}
      {trackMissing ? <p className="caption">Трек рейса сервер пока не передаёт: показаны план, остановки и КП.</p> : null}
    </>
  );
}
