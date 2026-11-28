/**
 * Карта доказательств рейса: плановая линия, трек, участки схода и
 * разрывов по линейной привязке событий (route_from_m, route_to_m),
 * остановки со статусом посещения. Геометрию и трек сервер отдаёт через
 * предлагаемые маршруты API /api/v1/patterns/{id} и
 * /api/v1/trips/{id}/track; пока их нет, карта честно сообщает об этом,
 * а таблицы карточки содержат те же сведения.
 */
import { useMemo } from 'react';
import { isMissingEndpoint } from '../api/client';
import type { Verdict } from '../api/types';
import { useSession } from '../app/context';
import { useAsync } from '../app/useAsync';
import { evidenceLayers } from '../domain/evidence';
import { MapCanvas } from './MapCanvas';
import { Empty, ErrorState, Loading } from './ui';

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
      <MapCanvas ariaLabel={`Карта доказательств рейса ${tripId}`} lines={layers.lines} points={layers.points} markers={layers.markers} fit={layers.fit} fitKey={tripId} height={420} />
      <ul className="legend" aria-label="Обозначения карты">
        <li>
          <span className="legend__line legend__line--plan" aria-hidden="true" />
          План
        </li>
        <li>
          <span className="legend__line legend__line--track" aria-hidden="true" />
          Факт (трек)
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
      </ul>
      <p className="muted">
        На карте {layers.drawn} из {layers.total} участков схода.
        {trackMissing ? ' Трек рейса сервер пока не передаёт: показаны план, сходы и остановки.' : ''}
      </p>
    </>
  );
}
