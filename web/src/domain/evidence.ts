/**
 * Слои карты доказательств рейса: плановая линия, трек, участки схода и
 * разрывов по линейной привязке событий (route_from_m, route_to_m),
 * исключённые точки и остановки по статусу посещения. Чистые функции без
 * зависимости от MapLibre, поэтому проверяются модульными тестами.
 */
import { validLatLon } from '../api/client';
import type { ControlEvent, RoutePattern, StopVisit, Track, Verdict } from '../api/types';
import type { LineLayer, MapMarker, PointLayer } from '../components/MapCanvas';
import { formatDistance } from './format';
import { sliceByDistance, toLngLat } from './geometry';

/** Цвета слоёв карты доказательств. */
const COLORS = {
  plan: '#2F6BD8',
  track: '#0B6E62',
  deviation: '#C4232F',
  gap: '#8A5A00',
  excluded: '#8C8C88',
  stopOk: '#0B6E62',
  stopFail: '#C4232F',
  stopUnknown: '#B7791F',
  stopPending: '#8C8C88',
};

/** Слои карты доказательств по геометрии pattern, треку track и вердикту v. */
export function evidenceLayers(pattern: RoutePattern, track: Track | null, v: Verdict) {
  const shape = pattern.shape.filter(validLatLon);
  const deviations = (v.violations ?? []).filter((e) => e.type === 'OFF_ROUTE');
  const gaps: ControlEvent[] = v.gaps ?? [];
  const slice = (e: ControlEvent) => (e.route_from_m !== undefined && e.route_to_m !== undefined ? sliceByDistance(shape, e.route_from_m, e.route_to_m).map(toLngLat) : []);
  const lines: LineLayer[] = [{ id: 'plan', lines: [shape.map(toLngLat)], color: COLORS.plan, width: 5, opacity: 0.55 }];
  const usable = (track?.items ?? []).filter((p) => p.usable && validLatLon(p.pos));
  const excluded = (track?.items ?? []).filter((p) => !p.usable && validLatLon(p.pos));
  lines.push({ id: 'track', lines: [usable.flatMap((p) => (p.pos ? [toLngLat(p.pos)] : []))], color: COLORS.track, width: 3 });
  lines.push({ id: 'gaps', lines: gaps.map(slice), color: COLORS.gap, width: 5, dash: [1.2, 1.2] });
  lines.push({ id: 'deviations', lines: deviations.map(slice), color: COLORS.deviation, width: 7, casing: '#FFFFFF' });
  const stopStatus = new Map<number, StopVisit['status']>((v.stops ?? []).map((s) => [s.seq, s.status]));
  const group = (statuses: StopVisit['status'][]) =>
    pattern.stops.filter((s) => validLatLon(s.pos) && statuses.includes(stopStatus.get(s.seq) ?? 'PENDING')).map((s) => toLngLat(s.pos));
  const points: PointLayer[] = [
    { id: 'excluded', points: excluded.flatMap((p) => (p.pos ? [toLngLat(p.pos)] : [])), color: COLORS.excluded, radius: 3 },
    { id: 'stops-ok', points: group(['ON_TIME', 'VISITED_NO_SCHEDULE']), color: COLORS.stopOk, radius: 6 },
    { id: 'stops-fail', points: group(['MISSED', 'EARLY', 'LATE']), color: COLORS.stopFail, radius: 7 },
    { id: 'stops-unknown', points: group(['UNKNOWN']), color: COLORS.stopUnknown, radius: 6 },
    { id: 'stops-pending', points: group(['PENDING']), color: COLORS.stopPending, radius: 5 },
  ];
  const markers: MapMarker[] = deviations.flatMap((e, i) => {
    const seg = slice(e);
    const mid = seg[Math.floor(seg.length / 2)];
    return mid ? [{ id: e.id, lngLat: mid, label: `Сход ${i + 1}`, description: `Сход ${i + 1}, удаление до ${formatDistance(e.max_distance_m)}`, tone: 'alert' as const }] : [];
  });
  const drawn = deviations.filter((e) => slice(e).length >= 2).length;
  return { lines, points, markers, fit: shape.map(toLngLat), drawn, total: deviations.length };
}
