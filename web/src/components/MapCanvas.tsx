/**
 * Карта MapLibre GL JS на растровых тайлах OpenStreetMap с видимой
 * атрибуцией. Слои линий, многоугольников (зоны помех, круги точности) и
 * точек задаются данными GeoJSON, подписи ТС - кнопками-маркерами DOM
 * (доступны с клавиатуры и экранному диктору). Щелчок по карте передаётся
 * onMapClick (центр зоны помех). Если браузер не поддерживает WebGL, вместо
 * карты показывается текст; таблицы и поля ввода дублируют карту.
 */
import { AttributionControl, LngLatBounds, Map as MapLibreMap, Marker, NavigationControl, setWorkerUrl, type GeoJSONSource, type StyleSpecification } from 'maplibre-gl';
import 'maplibre-gl/dist/maplibre-gl.css';
import workerUrl from 'maplibre-gl/dist/maplibre-gl-worker.mjs?worker&url';
import type { FeatureCollection } from 'geojson';
import { useEffect, useRef, useState } from 'react';

setWorkerUrl(workerUrl);

/** Слой линий: набор ломаных одного оформления; dash - пунктир для различения без цвета. */
export interface LineLayer {
  id: string;
  lines: [number, number][][];
  color: string;
  width: number;
  dash?: number[];
  opacity?: number;
  casing?: string;
}

/** Слой точек одного оформления; opacity - прозрачность заливки, strokeWidth - толщина обводки. */
export interface PointLayer {
  id: string;
  points: [number, number][];
  color: string;
  radius: number;
  stroke?: string;
  strokeWidth?: number;
  opacity?: number;
}

/** Слой многоугольников (замкнутых колец) одного оформления с контуром outline. */
export interface PolygonLayer {
  id: string;
  polygons: [number, number][][];
  fill: string;
  opacity: number;
  outline?: string;
}

/** Маркер-кнопка с подписью label, описанием для диктора и действием onSelect. */
export interface MapMarker {
  id: string;
  lngLat: [number, number];
  label: string;
  description: string;
  tone: 'active' | 'stale' | 'alert';
  onSelect?: () => void;
}

/** Стиль подложки: растровые тайлы OpenStreetMap с обязательной атрибуцией. */
const BASE_STYLE: StyleSpecification = {
  version: 8,
  sources: {
    osm: {
      type: 'raster',
      tiles: ['https://tile.openstreetmap.org/{z}/{x}/{y}.png'],
      tileSize: 256,
      maxzoom: 19,
      attribution: '&copy; <a href="https://www.openstreetmap.org/copyright" target="_blank" rel="noopener">OpenStreetMap contributors</a>',
    },
  },
  layers: [{ id: 'osm', type: 'raster', source: 'osm', paint: { 'raster-saturation': -0.7, 'raster-opacity': 0.85 } }],
};

/** Русские подписи элементов управления карты. */
const LOCALE = {
  'NavigationControl.ZoomIn': 'Приблизить',
  'NavigationControl.ZoomOut': 'Отдалить',
  'NavigationControl.ResetBearing': 'Сбросить поворот',
  'AttributionControl.ToggleAttribution': 'Показать источники карты',
};

/** Коллекция GeoJSON из ломаных lines. */
function lineCollection(lines: [number, number][][]): FeatureCollection {
  return {
    type: 'FeatureCollection',
    features: lines.filter((l) => l.length >= 2).map((coordinates) => ({ type: 'Feature', properties: {}, geometry: { type: 'LineString', coordinates } })),
  };
}

/** Коллекция GeoJSON из точек points. */
function pointCollection(points: [number, number][]): FeatureCollection {
  return {
    type: 'FeatureCollection',
    features: points.map((coordinates) => ({ type: 'Feature', properties: {}, geometry: { type: 'Point', coordinates } })),
  };
}

/** Коллекция GeoJSON из колец многоугольников polygons. */
function polygonCollection(polygons: [number, number][][]): FeatureCollection {
  return {
    type: 'FeatureCollection',
    features: polygons.filter((r) => r.length >= 4).map((ring) => ({ type: 'Feature', properties: {}, geometry: { type: 'Polygon', coordinates: [ring] } })),
  };
}

/** Создаёт или обновляет источники и слои карты по описаниям polygons, lines и points. */
function syncLayers(map: MapLibreMap, polygons: PolygonLayer[], lines: LineLayer[], points: PointLayer[]): void {
  for (const pg of polygons) {
    const data = polygonCollection(pg.polygons);
    const src = map.getSource<GeoJSONSource>(pg.id);
    if (src) {
      void src.setData(data);
      continue;
    }
    map.addSource(pg.id, { type: 'geojson', data });
    map.addLayer({ id: pg.id, type: 'fill', source: pg.id, paint: { 'fill-color': pg.fill, 'fill-opacity': pg.opacity } });
    if (pg.outline) {
      map.addLayer({ id: `${pg.id}-outline`, type: 'line', source: pg.id, paint: { 'line-color': pg.outline, 'line-width': 2, 'line-dasharray': [2, 1] } });
    }
  }
  for (const l of lines) {
    const data = lineCollection(l.lines);
    const src = map.getSource<GeoJSONSource>(l.id);
    if (src) {
      void src.setData(data);
      continue;
    }
    map.addSource(l.id, { type: 'geojson', data });
    if (l.casing) {
      map.addLayer({ id: `${l.id}-casing`, type: 'line', source: l.id, layout: { 'line-cap': 'round', 'line-join': 'round' }, paint: { 'line-color': l.casing, 'line-width': l.width + 3 } });
    }
    map.addLayer({
      id: l.id,
      type: 'line',
      source: l.id,
      layout: { 'line-cap': l.dash ? 'butt' : 'round', 'line-join': 'round' },
      paint: { 'line-color': l.color, 'line-width': l.width, 'line-opacity': l.opacity ?? 1, ...(l.dash ? { 'line-dasharray': l.dash } : {}) },
    });
  }
  for (const p of points) {
    const data = pointCollection(p.points);
    const src = map.getSource<GeoJSONSource>(p.id);
    if (src) {
      void src.setData(data);
      continue;
    }
    map.addSource(p.id, { type: 'geojson', data });
    map.addLayer({
      id: p.id,
      type: 'circle',
      source: p.id,
      paint: { 'circle-color': p.color, 'circle-radius': p.radius, 'circle-opacity': p.opacity ?? 1, 'circle-stroke-color': p.stroke ?? '#FFFFFF', 'circle-stroke-width': p.strokeWidth ?? 2 },
    });
  }
}

/** Элемент DOM маркера: кнопка с подписью и описанием. */
function markerElement(m: MapMarker): HTMLElement {
  const el = document.createElement(m.onSelect ? 'button' : 'span');
  el.className = `map-marker map-marker--${m.tone}`;
  el.textContent = m.label;
  el.setAttribute('aria-label', m.description);
  el.title = m.description;
  if (el instanceof HTMLButtonElement) {
    el.type = 'button';
  }
  return el;
}

/**
 * Карта высотой height с подписью ariaLabel. fit - точки, по которым карта
 * один раз подстраивает видимую область для каждого значения fitKey.
 */
export function MapCanvas({
  ariaLabel,
  lines = [],
  points = [],
  polygons = [],
  markers = [],
  fit,
  fitKey,
  height = 360,
  onMapClick,
}: {
  ariaLabel: string;
  lines?: LineLayer[];
  points?: PointLayer[];
  polygons?: PolygonLayer[];
  markers?: MapMarker[];
  fit: [number, number][];
  fitKey: string;
  height?: number;
  onMapClick?: (lngLat: [number, number]) => void;
}) {
  const container = useRef<HTMLDivElement | null>(null);
  const mapRef = useRef<MapLibreMap | null>(null);
  const loaded = useRef(false);
  const fitted = useRef<string | null>(null);
  const markerRefs = useRef(new globalThis.Map<string, { marker: Marker; key: string }>());
  const latest = useRef({ lines, points, polygons, markers, fit, fitKey, onMapClick });
  const [failed, setFailed] = useState(false);
  const [tilesFailed, setTilesFailed] = useState(false);
  useEffect(() => {
    latest.current = { lines, points, polygons, markers, fit, fitKey, onMapClick };
  });

  useEffect(() => {
    const el = container.current;
    if (!el) {
      return;
    }
    let map: MapLibreMap;
    try {
      map = new MapLibreMap({
        container: el,
        style: BASE_STYLE,
        center: [37.6, 55.75],
        zoom: 3,
        attributionControl: false,
        locale: LOCALE,
        cooperativeGestures: false,
      });
    } catch {
      queueMicrotask(() => {
        setFailed(true);
      });
      return;
    }
    map.addControl(new AttributionControl({ compact: false }), 'bottom-right');
    map.addControl(new NavigationControl({ showCompass: false }), 'top-right');
    map.on('error', (ev) => {
      if ('sourceId' in ev && ev.sourceId === 'osm') {
        setTilesFailed(true);
      }
    });
    map.on('load', () => {
      loaded.current = true;
      const cur = latest.current;
      syncLayers(map, cur.polygons, cur.lines, cur.points);
      fitTo(map, cur.fit, cur.fitKey, fitted);
    });
    map.on('click', (ev) => {
      latest.current.onMapClick?.([ev.lngLat.lng, ev.lngLat.lat]);
    });
    mapRef.current = map;
    const markersMap = markerRefs.current;
    return () => {
      for (const { marker } of markersMap.values()) {
        marker.remove();
      }
      markersMap.clear();
      map.remove();
      mapRef.current = null;
      loaded.current = false;
      fitted.current = null;
    };
  }, []);

  useEffect(() => {
    const map = mapRef.current;
    if (map && loaded.current) {
      syncLayers(map, polygons, lines, points);
    }
  }, [polygons, lines, points]);

  useEffect(() => {
    const map = mapRef.current;
    if (map && loaded.current) {
      fitTo(map, fit, fitKey, fitted);
    }
  }, [fit, fitKey]);

  useEffect(() => {
    const map = mapRef.current;
    if (!map) {
      return;
    }
    const refs = markerRefs.current;
    const seen = new Set<string>();
    for (const m of markers) {
      seen.add(m.id);
      const key = `${m.label}|${m.description}|${m.tone}`;
      const existing = refs.get(m.id);
      if (existing && existing.key === key) {
        existing.marker.setLngLat(m.lngLat);
        continue;
      }
      existing?.marker.remove();
      const el = markerElement(m);
      if (m.onSelect) {
        el.addEventListener('click', m.onSelect);
      }
      const marker = new Marker({ element: el }).setLngLat(m.lngLat).addTo(map);
      refs.set(m.id, { marker, key });
    }
    for (const [id, ref] of refs) {
      if (!seen.has(id)) {
        ref.marker.remove();
        refs.delete(id);
      }
    }
  }, [markers]);

  if (failed) {
    return (
      <div className="map map--fallback" style={{ height }} role="note">
        Карта недоступна в этом браузере (нет WebGL). Данные карты приведены в таблицах ниже.
      </div>
    );
  }
  return (
    <div className="map-wrap">
      <div ref={container} className={`map ${onMapClick ? 'map--pick' : ''}`} style={{ height }} role="region" aria-label={ariaLabel} />
      {tilesFailed ? <p className="map-note">Подложка OpenStreetMap не загрузилась; линии и точки показаны без неё.</p> : null}
    </div>
  );
}

/** Подстраивает видимую область карты под точки fit, если для fitKey это ещё не сделано. */
function fitTo(map: MapLibreMap, fit: [number, number][], fitKey: string, fitted: { current: string | null }): void {
  if (fit.length === 0 || fitted.current === fitKey) {
    return;
  }
  const first = fit[0];
  if (!first) {
    return;
  }
  const bounds = fit.reduce((b, p) => b.extend(p), new LngLatBounds(first, first));
  map.fitBounds(bounds, { padding: 48, maxZoom: 16, duration: 0 });
  fitted.current = fitKey;
}
