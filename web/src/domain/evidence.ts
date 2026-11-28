/**
 * Слои карты доказательств рейса: плановая линия, трек по источникам
 * координат (спутники ГЛОНАСС/GPS, счисление пути по колёсам и гироскопу
 * с кругами точности, Wi-Fi), участки схода и разрывов по линейной
 * привязке событий (route_from_m, route_to_m), исключённые точки, точки в
 * зоне помех и подменённые точки, остановки по статусу посещения и
 * остановки, подтверждённые Bluetooth-маяком. Чистые функции без
 * зависимости от MapLibre, поэтому проверяются модульными тестами.
 */
import { validLatLon } from '../api/client';
import type { ControlEvent, RoutePattern, SourceKind, StopVisit, Track, TrackPoint, Verdict } from '../api/types';
import type { LineLayer, MapMarker, PointLayer, PolygonLayer } from '../components/MapCanvas';
import { formatDistance } from './format';
import { sliceByDistance, toLngLat } from './geometry';
import { circlePolygon } from './zones';

/** Цвета слоёв карты доказательств. */
const COLORS = {
  plan: '#2F6BD8',
  track: '#0B6E62',
  deadReckoning: '#5B3FC4',
  wifi: '#1F4FA8',
  deviation: '#C4232F',
  gap: '#8A5A00',
  excluded: '#8C8C88',
  interference: '#4A4A48',
  spoof: '#C4232F',
  stopOk: '#0B6E62',
  stopFail: '#C4232F',
  stopUnknown: '#B7791F',
  stopPending: '#8C8C88',
  beacon: '#1F4FA8',
};

/**
 * Признак точки трека в зоне помех ГЛОНАСС/GPS: код причины контракта
 * GNSS_INTERFERENCE (трек рейса - предлагаемое расширение контракта).
 */
const INTERFERENCE_FLAGS: ReadonlySet<string> = new Set(['GNSS_INTERFERENCE']);

/** Признак точки трека в зоне групповой подмены ГЛОНАСС/GPS: код причины GNSS_GROUP_SPOOF. */
const SPOOF_FLAGS: ReadonlySet<string> = new Set(['GNSS_GROUP_SPOOF']);

/** Наибольшее число кругов точности на карте (чтобы карта оставалась читаемой). */
const ACCURACY_CIRCLES_MAX = 200;

/** Источник координаты точки p; пустое значение - спутники ГЛОНАСС/GPS. */
export function sourceKind(p: Pick<TrackPoint, 'source_kind'>): SourceKind {
  return p.source_kind === 'dead_reckoning' || p.source_kind === 'wifi' ? p.source_kind : 'gnss';
}

/** Точка помечена как попавшая в зону помех ГЛОНАСС/GPS. */
export function isInterference(p: Pick<TrackPoint, 'flags'>): boolean {
  return (p.flags ?? []).some((f) => INTERFERENCE_FLAGS.has(f));
}

/** Точка помечена как подменённая (подмена ГЛОНАСС/GPS). */
export function isSpoofed(p: Pick<TrackPoint, 'flags'>): boolean {
  return (p.flags ?? []).some((f) => SPOOF_FLAGS.has(f));
}

/** Непрерывный участок трека одного источника координат. */
export interface TrackRun {
  kind: SourceKind;
  coords: [number, number][];
}

/**
 * Делит использованные точки трека на участки по источнику координат.
 * Новый участок начинается с последней точки предыдущего, чтобы линия на
 * карте не прерывалась при смене источника.
 */
export function trackRuns(points: TrackPoint[]): TrackRun[] {
  const runs: TrackRun[] = [];
  for (const p of points) {
    if (!p.usable || !validLatLon(p.pos)) {
      continue;
    }
    const kind = sourceKind(p);
    const xy = toLngLat(p.pos);
    const last = runs[runs.length - 1];
    if (last && last.kind === kind) {
      last.coords.push(xy);
      continue;
    }
    const joint = last?.coords[last.coords.length - 1];
    runs.push({ kind, coords: joint ? [joint, xy] : [xy] });
  }
  return runs;
}

/** Сводка источников координат трека: число точек по источникам, худшая точность счисления, помехи и подмена. */
export interface NavigationSummary {
  gnss: number;
  deadReckoning: number;
  wifi: number;
  worstAccuracyM: number | null;
  interference: number;
  spoofed: number;
}

/** Сводка источников координат трека track; null без трека. */
export function navigationSummary(track: Track | null): NavigationSummary | null {
  if (!track) {
    return null;
  }
  const items = track.items;
  const alt = items.filter((p) => sourceKind(p) !== 'gnss' && typeof p.accuracy_m === 'number' && Number.isFinite(p.accuracy_m));
  return {
    gnss: items.filter((p) => sourceKind(p) === 'gnss').length,
    deadReckoning: items.filter((p) => sourceKind(p) === 'dead_reckoning').length,
    wifi: items.filter((p) => sourceKind(p) === 'wifi').length,
    worstAccuracyM: alt.length > 0 ? Math.max(...alt.map((p) => p.accuracy_m ?? 0)) : null,
    interference: items.filter(isInterference).length,
    spoofed: items.filter(isSpoofed).length,
  };
}

/** Посещение остановки подтверждено Bluetooth-маяком: так указал сервер (method) или передан маяк. */
export function beaconConfirmed(s: Pick<StopVisit, 'method' | 'beacon_id' | 'beacon_time'>): boolean {
  return s.method === 'beacon' || Boolean(s.beacon_time) || Boolean(s.beacon_id);
}

/** Слои карты доказательств по геометрии pattern, треку track и вердикту v. */
export function evidenceLayers(pattern: RoutePattern, track: Track | null, v: Verdict) {
  const shape = pattern.shape.filter(validLatLon);
  const deviations = (v.violations ?? []).filter((e) => e.type === 'OFF_ROUTE');
  const gaps: ControlEvent[] = v.gaps ?? [];
  const slice = (e: ControlEvent) => (e.route_from_m !== undefined && e.route_to_m !== undefined ? sliceByDistance(shape, e.route_from_m, e.route_to_m).map(toLngLat) : []);
  const lines: LineLayer[] = [{ id: 'plan', lines: [shape.map(toLngLat)], color: COLORS.plan, width: 5, opacity: 0.55 }];
  const items = track?.items ?? [];
  const runs = trackRuns(items);
  const runsOf = (kind: SourceKind) => runs.filter((r) => r.kind === kind && r.coords.length >= 2).map((r) => r.coords);
  const excluded = items.filter((p) => !p.usable && validLatLon(p.pos) && !isInterference(p) && !isSpoofed(p));
  lines.push({ id: 'track', lines: runsOf('gnss'), color: COLORS.track, width: 3 });
  lines.push({ id: 'track-dr', lines: runsOf('dead_reckoning'), color: COLORS.deadReckoning, width: 4, dash: [2, 1.2] });
  lines.push({ id: 'track-wifi', lines: runsOf('wifi'), color: COLORS.wifi, width: 4, dash: [0.6, 1.4] });
  lines.push({ id: 'gaps', lines: gaps.map(slice), color: COLORS.gap, width: 5, dash: [1.2, 1.2] });
  lines.push({ id: 'deviations', lines: deviations.map(slice), color: COLORS.deviation, width: 7, casing: '#FFFFFF' });
  const accuracy = items
    .filter((p) => sourceKind(p) !== 'gnss' && validLatLon(p.pos) && typeof p.accuracy_m === 'number' && p.accuracy_m > 0)
    .slice(0, ACCURACY_CIRCLES_MAX)
    .flatMap((p) => (p.pos && p.accuracy_m ? [circlePolygon(p.pos, p.accuracy_m, 24)] : []));
  const polygons: PolygonLayer[] = [{ id: 'accuracy', polygons: accuracy, fill: COLORS.deadReckoning, opacity: 0.12, outline: COLORS.deadReckoning }];
  const stopBySeq = new Map<number, StopVisit>((v.stops ?? []).map((s) => [s.seq, s]));
  const group = (statuses: StopVisit['status'][]) =>
    pattern.stops.filter((s) => validLatLon(s.pos) && statuses.includes(stopBySeq.get(s.seq)?.status ?? 'PENDING')).map((s) => toLngLat(s.pos));
  const beaconStops = pattern.stops.filter((s) => {
    const visit = stopBySeq.get(s.seq);
    return validLatLon(s.pos) && visit !== undefined && beaconConfirmed(visit);
  });
  const coordsOf = (list: TrackPoint[]) => list.flatMap((p) => (validLatLon(p.pos) ? [toLngLat(p.pos)] : []));
  const points: PointLayer[] = [
    { id: 'excluded', points: coordsOf(excluded), color: COLORS.excluded, radius: 3 },
    { id: 'interference', points: coordsOf(items.filter(isInterference)), color: COLORS.interference, radius: 4, stroke: '#FFFFFF' },
    { id: 'spoofed', points: coordsOf(items.filter(isSpoofed)), color: '#FFFFFF', radius: 5, stroke: COLORS.spoof, strokeWidth: 3 },
    { id: 'stops-beacon', points: beaconStops.map((s) => toLngLat(s.pos)), color: COLORS.beacon, radius: 11, stroke: COLORS.beacon, opacity: 0.18, strokeWidth: 2 },
    { id: 'stops-ok', points: group(['ON_TIME', 'VISITED_NO_SCHEDULE']), color: COLORS.stopOk, radius: 6 },
    { id: 'stops-fail', points: group(['MISSED', 'EARLY', 'LATE']), color: COLORS.stopFail, radius: 7 },
    { id: 'stops-unknown', points: group(['UNKNOWN']), color: COLORS.stopUnknown, radius: 6 },
    { id: 'stops-pending', points: group(['PENDING']), color: COLORS.stopPending, radius: 5 },
  ];
  const markers: MapMarker[] = deviations.flatMap((e, i) => {
    const seg = slice(e);
    const mid = seg[Math.floor(seg.length / 2)];
    return mid ? [{ id: e.id, lngLat: mid, label: `Сход ${String(i + 1)}`, description: `Сход ${String(i + 1)}, удаление до ${formatDistance(e.max_distance_m)}`, tone: 'alert' as const }] : [];
  });
  const drawn = deviations.filter((e) => slice(e).length >= 2).length;
  return { lines, points, polygons, markers, fit: shape.map(toLngLat), drawn, total: deviations.length, navigation: navigationSummary(track) };
}
