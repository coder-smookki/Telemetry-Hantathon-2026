/**
 * Состояние потока изменений: live-положения ТС, сводки рейсов, курсор,
 * состояние соединения и уведомления диспетчера. Чистый редьюсер
 * применяет сообщения WebSocket по протоколу api/openapi.yaml: снимок
 * заменяет всё состояние, дельты применяются только с версией больше
 * известной, сообщение resumed сдвигает курсор. Версии на клиенте поэтому
 * никогда не убывают; уведомления выводятся из той же дельты.
 */
import type { LivePosition, StreamMessage, TripDelta, TripSummary } from '../api/types';
import { mergeNotices, noticesFor, type AppNotice } from './notify';

/** Состояние соединения с потоком изменений. */
export type ConnectionState = 'idle' | 'connecting' | 'open' | 'reconnecting' | 'offline' | 'denied';

/** Состояние live-данных клиента. */
export interface LiveState {
  connection: ConnectionState;
  fleet: Record<string, LivePosition>;
  trips: Record<string, TripSummary>;
  cursor: string | null;
  serverTime: string | null;
  serverOffsetMs: number;
  hasSnapshot: boolean;
  lastSyncAt: number | null;
  disconnectedAt: number | null;
  resyncCount: number;
  incompleteTrips: string[];
  notices: AppNotice[];
  noticesReadAt: number;
}

/** Действие редьюсера: сообщение потока, смена состояния соединения, прочтение уведомлений или сброс. */
export type LiveAction =
  | { type: 'message'; message: StreamMessage; receivedAt: number }
  | { type: 'connection'; state: ConnectionState; at: number }
  | { type: 'notices-read'; at: number }
  | { type: 'reset' };

/** Начальное состояние без данных. */
export const initialLiveState: LiveState = {
  connection: 'idle',
  fleet: {},
  trips: {},
  cursor: null,
  serverTime: null,
  serverOffsetMs: 0,
  hasSnapshot: false,
  lastSyncAt: null,
  disconnectedAt: null,
  resyncCount: 0,
  incompleteTrips: [],
  notices: [],
  noticesReadAt: 0,
};

/** Сводка рейса с изменяемыми полями из дельты d; плановые поля сохраняются. */
export function applyTripDelta(prev: TripSummary | undefined, d: TripDelta): TripSummary {
  return {
    ...prev,
    trip_id: d.trip_id,
    pattern_id: d.pattern_id ?? prev?.pattern_id ?? '',
    vehicle_id: prev?.vehicle_id ?? '',
    planned_start: prev?.planned_start ?? '',
    planned_end: prev?.planned_end ?? '',
    lifecycle: d.lifecycle,
    status: d.status,
    result: d.result,
    revision: d.revision,
    reason_codes: [...d.reason_codes],
  };
}

/** Применяет действие a к состоянию s. */
export function liveReducer(s: LiveState, a: LiveAction): LiveState {
  switch (a.type) {
    case 'reset':
      return initialLiveState;
    case 'connection':
      return {
        ...s,
        connection: a.state,
        disconnectedAt: a.state === 'open' ? null : (s.disconnectedAt ?? (s.hasSnapshot ? a.at : null)),
      };
    case 'notices-read':
      return { ...s, noticesReadAt: Math.max(s.noticesReadAt, a.at) };
    case 'message': {
      const next = applyMessage(s, a.message, a.receivedAt);
      const notices = mergeNotices(next.notices, noticesFor(s, a.message, a.receivedAt));
      return notices === next.notices ? next : { ...next, notices };
    }
  }
}

/** Применяет одно сообщение потока m, полученное в момент receivedAt (мс эпохи). */
function applyMessage(s: LiveState, m: StreamMessage, receivedAt: number): LiveState {
  switch (m.type) {
    case 'snapshot': {
      const fleet: Record<string, LivePosition> = {};
      for (const p of m.fleet) {
        fleet[p.device_id] = p;
      }
      const trips: Record<string, TripSummary> = {};
      for (const t of m.trips) {
        trips[t.trip_id] = t;
      }
      const serverMs = Date.parse(m.server_time);
      return {
        ...s,
        fleet,
        trips,
        cursor: m.cursor,
        serverTime: m.server_time,
        serverOffsetMs: Number.isNaN(serverMs) ? s.serverOffsetMs : serverMs - receivedAt,
        hasSnapshot: true,
        lastSyncAt: receivedAt,
        resyncCount: m.resync ? s.resyncCount + 1 : s.resyncCount,
        incompleteTrips: [],
      };
    }
    case 'position.delta': {
      const prev = s.fleet[m.device_id];
      if (prev && prev.version >= m.version) {
        return { ...s, cursor: m.cursor, lastSyncAt: receivedAt };
      }
      return { ...s, cursor: m.cursor, lastSyncAt: receivedAt, fleet: { ...s.fleet, [m.device_id]: m.position } };
    }
    case 'trip.revised': {
      const prev = s.trips[m.trip_id];
      if (prev && prev.revision >= m.trip.revision) {
        return { ...s, cursor: m.cursor, lastSyncAt: receivedAt };
      }
      const incomplete = prev ? s.incompleteTrips : [...s.incompleteTrips.filter((id) => id !== m.trip_id), m.trip_id];
      return {
        ...s,
        cursor: m.cursor,
        lastSyncAt: receivedAt,
        trips: { ...s.trips, [m.trip_id]: applyTripDelta(prev, m.trip) },
        incompleteTrips: incomplete,
      };
    }
    case 'resumed':
      return { ...s, cursor: m.cursor, lastSyncAt: receivedAt };
    case 'trip.pending':
    case 'alert':
      return { ...s, lastSyncAt: receivedAt };
  }
}

/** Разбирает текст сообщения потока; null для некорректного JSON или неизвестного типа. */
export function parseStreamMessage(text: string): StreamMessage | null {
  let value: unknown;
  try {
    value = JSON.parse(text);
  } catch {
    return null;
  }
  if (typeof value !== 'object' || value === null || !('type' in value) || !('cursor' in value)) {
    return null;
  }
  const type = (value as { type: unknown }).type;
  if (type === 'snapshot' || type === 'position.delta' || type === 'trip.revised' || type === 'resumed') {
    return value as StreamMessage;
  }
  return null;
}

/** Задержка перед попыткой переподключения attempt (с 0): 1, 2, 5, 10, 20, 30 с. */
export function reconnectDelayMs(attempt: number): number {
  const steps = [1000, 2000, 5000, 10_000, 20_000, 30_000];
  return steps[Math.min(attempt, steps.length - 1)] ?? 30_000;
}

/** Сводки рейсов в порядке планового начала и идентификатора. */
export function sortedTrips(trips: Record<string, TripSummary>): TripSummary[] {
  return Object.values(trips).sort((a, b) => a.planned_start.localeCompare(b.planned_start) || a.trip_id.localeCompare(b.trip_id));
}

/** Live-положения в порядке идентификатора устройства. */
export function sortedFleet(fleet: Record<string, LivePosition>): LivePosition[] {
  return Object.values(fleet).sort((a, b) => a.device_id.localeCompare(b.device_id));
}
