/**
 * Карта рейса (TL2/Map/Evidence): только выбранный рейс - плановая трасса,
 * факт по точкам ГЛОНАСС/GPS, участки схода с окантовкой, номером и
 * наибольшим удалением, разрывы данных пунктиром, исключённые точки,
 * остановки и контрольные пункты, подписи начала и возврата схода. В
 * режиме повтора трек обрезается моментом until и показывается положение
 * ТС. Геометрию и трек сервер отдаёт через GET /api/v1/patterns/{id} и
 * GET /api/v1/trips/{id}/track; пока их нет, карта честно сообщает об
 * этом, а таблицы и списки содержат те же сведения.
 */
import { useMemo } from 'react';
import { isMissingEndpoint, validLatLon } from '../api/client';
import type { ControlEvent, RoutePattern, Track, TrackPoint, Verdict } from '../api/types';
import { useSession } from '../app/context';
import { useAsync } from '../app/useAsync';
import { formatDistance, formatTime } from '../domain/format';
import { toLngLat } from '../domain/geometry';
import { deviationNumber, deviations } from '../domain/trip';
import legendDeviation from '../assets/tl2/legend-deviation.svg';
import legendExcluded from '../assets/tl2/legend-excluded.svg';
import legendFact from '../assets/tl2/legend-fact.svg';
import legendNoData from '../assets/tl2/legend-nodata.svg';
import legendPlan from '../assets/tl2/legend-plan.svg';
import legendStop from '../assets/tl2/legend-stop.svg';
import { MapCanvas, type LineLayer, type MapMarker, type PointLayer } from './MapCanvas';
import { Empty, ErrorState, Legend, Loading, type LegendItem } from './ui';

/** Цвета слоёв карты рейса из TL2/MapLegend. */
const COLORS = { plan: '#175CD3', fact: '#007A6B', deviation: '#ED1C24', nodata: '#8C8C8C', excluded: '#5C5C5A', stop: '#175CD3' };

/** Момент точки трека, мс эпохи. */
function at(p: TrackPoint): number {
  return Date.parse(p.event_time);
}

/** Слои карты рейса по варианту pattern, треку track и вердикту v до момента until. */
export function tripLayers(pattern: RoutePattern, track: Track | null, v: Verdict, until: number | null, focus: string | null) {
  const items = (track?.items ?? []).filter((p) => validLatLon(p.pos) && (until === null || at(p) <= until));
  const usable = items.filter((p) => p.usable);
  const shape = pattern.shape.filter(validLatLon).map(toLngLat);
  const devs = deviations(v);
  const inside = (e: ControlEvent) => usable.filter((p) => at(p) >= Date.parse(e.start.earliest) && at(p) <= Date.parse(e.end.latest)).map((p) => toLngLat(p.pos as { lat: number; lon: number }));
  const gapLines = (v.gaps ?? []).map((g) => {
    const a = usable.findLast((p) => at(p) <= Date.parse(g.start.latest));
    const b = usable.find((p) => at(p) >= Date.parse(g.end.earliest));
    return a?.pos && b?.pos ? [toLngLat(a.pos), toLngLat(b.pos)] : [];
  });
  const lines: LineLayer[] = [
    { id: 'plan', lines: [shape], color: COLORS.plan, width: 6, opacity: 0.55 },
    { id: 'fact', lines: [usable.map((p) => toLngLat(p.pos as { lat: number; lon: number }))], color: COLORS.fact, width: 3 },
    { id: 'nodata', lines: gapLines, color: COLORS.nodata, width: 3, dash: [0.4, 1.6] },
    { id: 'deviations', lines: devs.map(inside), color: COLORS.deviation, width: 6, casing: 'rgba(237,28,36,0.18)' },
  ];
  const stopsByCp = (cp: boolean) => pattern.stops.filter((s) => s.is_checkpoint === cp && validLatLon(s.pos)).map((s) => toLngLat(s.pos));
  const points: PointLayer[] = [
    { id: 'excluded', points: items.filter((p) => !p.usable).map((p) => toLngLat(p.pos as { lat: number; lon: number })), color: '#FFFFFF', radius: 4, stroke: COLORS.excluded, strokeWidth: 1.5 },
    { id: 'stops', points: stopsByCp(false), color: '#FFFFFF', radius: 5, stroke: COLORS.stop, strokeWidth: 2.5 },
  ];
  const markers: MapMarker[] = pattern.stops
    .filter((s) => s.is_checkpoint && validLatLon(s.pos))
    .map((s) => ({ id: `cp-${String(s.seq)}`, lngLat: toLngLat(s.pos), label: '', description: `КП ${s.name}`, tone: 'cp' as const }));
  devs.forEach((e, i) => {
    const seg = usable.filter((p) => at(p) >= Date.parse(e.start.earliest) && at(p) <= Date.parse(e.end.latest));
    const peak = seg.find((p) => p.event_id === e.evidence?.[Math.floor((e.evidence.length - 1) / 2)]) ?? seg[Math.floor(seg.length / 2)];
    const first = seg[0];
    const last = seg.at(-1);
    if (peak?.pos) {
      markers.push({ id: `dev-${e.id}`, lngLat: toLngLat(peak.pos), label: `${deviationNumber(i)} · макс. ${formatDistance(e.max_distance_m)}`, description: `Сход ${deviationNumber(i)}, удаление до ${formatDistance(e.max_distance_m)}`, tone: 'label-fail' });
    }
    if (first?.pos && (focus === null || focus === e.id)) {
      markers.push({ id: `dev-start-${e.id}`, lngLat: toLngLat(first.pos), label: formatTime(e.start.latest), description: `Начало схода ${formatTime(e.start.latest)}`, tone: 'label' });
    }
    if (last?.pos && last !== first && (focus === null || focus === e.id)) {
      markers.push({ id: `dev-end-${e.id}`, lngLat: toLngLat(last.pos), label: formatTime(e.end.earliest), description: `Возврат ${formatTime(e.end.earliest)}`, tone: 'label' });
    }
  });
  const focused = focus ? devs.find((e) => e.id === focus) : undefined;
  const focusPts = focused ? inside(focused) : [];
  return { lines, points, markers, fit: focusPts.length > 0 ? focusPts : shape, last: usable.at(-1) ?? null };
}

/** Легенда карты рейса; replay - повтор с восстановленными участками и исключёнными точками. */
export function tripLegend(replay: boolean): LegendItem[] {
  return replay
    ? [
        { label: 'План', image: legendPlan },
        { label: 'Факт (ГЛОНАСС/GPS)', image: legendFact },
        { label: 'Сход', image: legendDeviation },
        { label: 'Нет данных', image: legendNoData },
        { label: 'Исключённая точка', image: legendExcluded },
      ]
    : [
        { label: 'План', image: legendPlan },
        { label: 'Факт (ГЛОНАСС/GPS)', image: legendFact },
        { label: 'Сход', image: legendDeviation },
        { label: 'Нет данных', image: legendNoData },
        { label: 'Остановка', image: legendStop },
        { label: 'КП', swatch: 'cp' },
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
