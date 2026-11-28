/**
 * Карта доказательств рейса: плановая линия, трек по источникам координат
 * (спутники ГЛОНАСС/GPS, счисление пути по колёсам и гироскопу с кругами
 * точности, Wi-Fi), участки схода и разрывов по линейной привязке событий
 * (route_from_m, route_to_m), точки в зоне помех и подменённые точки,
 * остановки со статусом посещения и отметкой Bluetooth-маяка. Геометрию и
 * трек сервер отдаёт через предлагаемые маршруты API
 * /api/v1/patterns/{id} и /api/v1/trips/{id}/track; пока их нет, карта
 * честно сообщает об этом, а таблицы карточки содержат те же сведения.
 */
import { useMemo } from 'react';
import { isMissingEndpoint } from '../api/client';
import type { Verdict } from '../api/types';
import { useSession } from '../app/context';
import { useAsync } from '../app/useAsync';
import { evidenceLayers, type NavigationSummary } from '../domain/evidence';
import { formatDistance } from '../domain/format';
import { MapCanvas } from './MapCanvas';
import { Empty, ErrorState, Loading } from './ui';

/** Текст о источниках координат трека: сколько точек дали спутники, счисление пути и Wi-Fi, сколько помех и подмены. */
export function navigationText(n: NavigationSummary): string {
  const parts = [`ГЛОНАСС/GPS ${String(n.gnss)}`];
  if (n.deadReckoning > 0) {
    parts.push(`счисление пути ${String(n.deadReckoning)}`);
  }
  if (n.wifi > 0) {
    parts.push(`Wi-Fi ${String(n.wifi)}`);
  }
  const accuracy = n.worstAccuracyM !== null ? `, точность альтернативных координат не хуже ${formatDistance(n.worstAccuracyM)}` : '';
  const flagged = n.interference + n.spoofed > 0 ? `. В зоне помех ${String(n.interference)}, подмена ${String(n.spoofed)}` : '';
  return `Точки трека по источникам: ${parts.join(', ')}${accuracy}${flagged}.`;
}

/** Карта доказательств рейса tripId по вердикту verdict. */
export function EvidenceMap({ tripId, verdict }: { tripId: string; verdict: Verdict }) {
  const { client, signOut } = useSession();
  const pattern = useAsync(`pattern:${verdict.pattern_id}`, (signal) => client.pattern(verdict.pattern_id, signal));
  const track = useAsync(`track:${tripId}`, (signal) => client.track(tripId, signal), String(verdict.revision));
  const layers = useMemo(() => (pattern.data ? evidenceLayers(pattern.data, track.data, verdict) : null), [pattern.data, track.data, verdict]);

  if (pattern.loading) {
    return <Loading text="Загружаем геометрию маршрута" />;
  }
  if (pattern.error && isMissingEndpoint(pattern.error)) {
    return (
      <Empty
        title="Сервер пока не передаёт геометрию маршрута"
        text="Плановая линия, трек и участки схода появятся на карте, когда API начнёт отдавать вариант маршрута и трек рейса. Все сходы, разрывы и остановки перечислены в таблицах ниже."
        icon="trips"
      />
    );
  }
  if (pattern.error || !layers) {
    return <ErrorState error={pattern.error} onRetry={pattern.reload} onSignOut={signOut} />;
  }
  const trackMissing = track.error !== null && isMissingEndpoint(track.error);
  return (
    <>
      <MapCanvas
        ariaLabel={`Карта доказательств рейса ${tripId}`}
        lines={layers.lines}
        points={layers.points}
        polygons={layers.polygons}
        markers={layers.markers}
        fit={layers.fit}
        fitKey={tripId}
        height={420}
      />
      <ul className="legend" aria-label="Обозначения карты">
        <li>
          <span className="legend__line legend__line--plan" aria-hidden="true" />
          План
        </li>
        <li>
          <span className="legend__line legend__line--track" aria-hidden="true" />
          Факт (ГЛОНАСС/GPS)
        </li>
        <li>
          <span className="legend__line legend__line--dr" aria-hidden="true" />
          Счисление пути (колёса и гироскоп), круг - точность
        </li>
        <li>
          <span className="legend__line legend__line--wifi" aria-hidden="true" />
          По точкам Wi-Fi
        </li>
        <li>
          <span className="legend__line legend__line--deviation" aria-hidden="true" />
          Сход
        </li>
        <li>
          <span className="legend__line legend__line--gap" aria-hidden="true" />
          Разрыв данных (пунктир)
        </li>
        <li>
          <span className="legend__swatch legend__swatch--active" aria-hidden="true" />
          Остановка посещена
        </li>
        <li>
          <span className="legend__swatch legend__swatch--alert" aria-hidden="true" />
          Пропуск или вне окна
        </li>
        <li>
          <span className="legend__swatch legend__swatch--beacon" aria-hidden="true" />
          Посещение подтвердил Bluetooth-маяк
        </li>
        <li>
          <span className="legend__swatch legend__swatch--interference" aria-hidden="true" />
          Точка в зоне помех
        </li>
        <li>
          <span className="legend__swatch legend__swatch--spoof" aria-hidden="true" />
          Подменённая точка
        </li>
      </ul>
      <p className="muted">
        На карте {layers.drawn} из {layers.total} участков схода.
        {trackMissing ? ' Трек рейса сервер пока не передаёт: показаны план, сходы и остановки.' : ''}
        {layers.navigation ? ` ${navigationText(layers.navigation)}` : ''}
      </p>
    </>
  );
}
