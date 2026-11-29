/**
 * Слои карты рейса (TL2/Map/Evidence) по варианту маршрута, треку и
 * вердикту: плановая трасса, факт по точкам ГЛОНАСС/GPS, участки схода,
 * разрывы данных, исключённые точки, остановки (кружки) и контрольные
 * пункты (ромбы) слоями GL из того же варианта маршрута, что и трасса,
 * подписи начала и возврата схода. Чистая функция без зависимости от
 * MapLibre, поэтому проверяется модульными тестами.
 */
import { validLatLon } from '../api/client';
import type { ControlEvent, RoutePattern, Track, TrackPoint, Verdict } from '../api/types';
import type { LineLayer, MapMarker, PointLayer } from '../components/MapCanvas';
import { formatDistance, formatTime } from './format';
import { toLngLat } from './geometry';
import { deviationNumber, deviations } from './trip';

/** Цвета слоёв карты рейса из TL2/MapLegend. */
export const TRIP_MAP_COLORS = { plan: '#175CD3', fact: '#007A6B', deviation: '#ED1C24', nodata: '#8C8C8C', excluded: '#5C5C5A', stop: '#175CD3', checkpoint: '#1F1F1F' };

/** Момент точки трека, мс эпохи. */
function at(p: TrackPoint): number {
  return Date.parse(p.event_time);
}

/**
 * Слои карты рейса по варианту pattern, треку track и вердикту v до
 * момента until (null - весь трек); focus - сход для приближения.
 * Остановки и контрольные пункты берутся из pattern.stops, как и линия
 * плана, поэтому лежат на ней.
 */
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
    { id: 'plan', lines: [shape], color: TRIP_MAP_COLORS.plan, width: 6, opacity: 0.55 },
    { id: 'fact', lines: [usable.map((p) => toLngLat(p.pos as { lat: number; lon: number }))], color: TRIP_MAP_COLORS.fact, width: 3 },
    { id: 'nodata', lines: gapLines, color: TRIP_MAP_COLORS.nodata, width: 3, dash: [0.4, 1.6] },
    { id: 'deviations', lines: devs.map(inside), color: TRIP_MAP_COLORS.deviation, width: 6, casing: 'rgba(237,28,36,0.18)' },
  ];
  const stopsByCp = (cp: boolean) => pattern.stops.filter((s) => s.is_checkpoint === cp && validLatLon(s.pos)).map((s) => toLngLat(s.pos));
  const points: PointLayer[] = [
    { id: 'excluded', points: items.filter((p) => !p.usable).map((p) => toLngLat(p.pos as { lat: number; lon: number })), color: '#FFFFFF', radius: 4, stroke: TRIP_MAP_COLORS.excluded, strokeWidth: 1.5 },
    { id: 'stops', points: stopsByCp(false), color: '#FFFFFF', radius: 5, stroke: TRIP_MAP_COLORS.stop, strokeWidth: 2.5 },
    { id: 'checkpoints', points: stopsByCp(true), color: TRIP_MAP_COLORS.checkpoint, radius: 9, stroke: '#FFFFFF', strokeWidth: 2, shape: 'diamond' },
  ];
  const markers: MapMarker[] = [];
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
