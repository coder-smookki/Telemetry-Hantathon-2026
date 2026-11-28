/**
 * Свежесть данных на экране: живой поток, подключение, устаревшие данные,
 * нет сети или нет доступа. Свежесть положения ТС оценивается по времени
 * приёма относительно часов сервера: поток не присылает отдельного
 * сообщения, когда ТС перестаёт передавать данные.
 */
import type { LivePosition } from '../api/types';
import { formatAgo } from '../domain/format';
import type { LiveState } from './store';

/** Через сколько миллисекунд без соединения данные на экране считаются устаревшими. */
export const STREAM_STALE_AFTER_MS = 15_000;

/** Через сколько секунд без новых точек положение ТС считается устаревшим (StaleAfterS политики по умолчанию). */
export const VEHICLE_STALE_AFTER_S = 45;

/** Вид свежести данных экрана. */
export type FreshnessKind = 'live' | 'connecting' | 'stale' | 'offline' | 'denied';

/** Свежесть данных: вид, короткая подпись и пояснение. */
export interface FreshnessView {
  kind: FreshnessKind;
  label: string;
  detail: string;
}

/** Свежесть данных потока s при состоянии сети online в момент now (мс эпохи). */
export function freshnessView(s: LiveState, online: boolean, now: number): FreshnessView {
  const since = s.lastSyncAt === null ? 'данных ещё нет' : `последние данные ${formatAgo(new Date(s.lastSyncAt).toISOString(), new Date(now))}`;
  if (s.connection === 'denied') {
    return { kind: 'denied', label: 'Нет доступа', detail: 'Ключ не даёт права на поток изменений' };
  }
  if (!online || s.connection === 'offline') {
    return { kind: 'offline', label: 'Нет сети', detail: since };
  }
  if (s.connection === 'open' && s.hasSnapshot) {
    return { kind: 'live', label: 'В реальном времени', detail: since };
  }
  if (s.hasSnapshot && s.disconnectedAt !== null && now - s.disconnectedAt > STREAM_STALE_AFTER_MS) {
    return { kind: 'stale', label: 'Данные устарели', detail: `${since}, идёт переподключение` };
  }
  return { kind: 'connecting', label: s.hasSnapshot ? 'Переподключение' : 'Подключение', detail: since };
}

/** Возраст положения ТС в секундах по часам сервера; null, если время приёма неизвестно. */
export function positionAgeS(p: LivePosition, serverNowMs: number): number | null {
  const received = Date.parse(p.received_at);
  if (Number.isNaN(received)) {
    return null;
  }
  return Math.max(0, (serverNowMs - received) / 1000);
}

/** Положение ТС устарело: так считает сервер или с момента приёма прошло больше VEHICLE_STALE_AFTER_S. */
export function isPositionStale(p: LivePosition, serverNowMs: number): boolean {
  const age = positionAgeS(p, serverNowMs);
  return p.stale || age === null || age > VEHICLE_STALE_AFTER_S;
}
