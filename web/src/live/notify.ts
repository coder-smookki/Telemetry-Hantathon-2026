/**
 * Уведомления диспетчера из потока изменений: новый сход или объезд,
 * потеря связи с ТС и рейс, которому нужно ручное решение. Уведомления
 * выводятся чистой функцией из состояния до сообщения и самого
 * сообщения; снимок (первый и повторный) уведомлений не создаёт, чтобы
 * переподключение не засыпало экран старыми событиями.
 */
import type { LivePosition, StreamMessage, TripSummary } from '../api/types';
import { formatTime } from '../domain/format';

/** Вид уведомления. */
export type NoticeKind = 'deviation' | 'link-lost' | 'decision';

/** Уведомление: заголовок, текст, рейс и ТС для перехода, момент получения (мс эпохи). */
export interface AppNotice {
  id: string;
  kind: NoticeKind;
  title: string;
  text: string;
  tripId: string | null;
  deviceId: string | null;
  at: number;
}

/** Коды причин, которые означают сход или объезд. */
const DEVIATION_TITLES: Record<string, string> = {
  OFF_ROUTE: 'Сход с маршрута',
  ODOMETER_DETOUR: 'Объезд по одометру',
  ROUTE_NOT_COMPLETED: 'Маршрут пройден не полностью',
};

/** Коды ручного решения диспетчера. */
export const MANUAL_CODES: readonly string[] = ['MANUAL_CREDIT', 'MANUAL_FAIL'];

/** Коды причин, при которых итог рейса решает диспетчер. */
const DECISION_CODES: readonly string[] = ['INSUFFICIENT_EVIDENCE', 'GNSS_INTERFERENCE', 'GNSS_GROUP_SPOOF'];

/** Сколько уведомлений хранится в центре уведомлений. */
export const NOTICE_LIMIT = 100;

/**
 * Рейсу нужно решение диспетчера: рейс завершён, ручного решения нет, а
 * итог не определён, не хватает данных или на трассе были помехи или
 * подмена ГЛОНАСС/GPS.
 */
export function needsDecision(t: Pick<TripSummary, 'lifecycle' | 'result' | 'reason_codes'>): boolean {
  if (t.lifecycle !== 'FINISHED' || t.reason_codes.some((c) => MANUAL_CODES.includes(c))) {
    return false;
  }
  return t.result === 'UNKNOWN' || t.reason_codes.some((c) => DECISION_CODES.includes(c));
}

/** Рейс, который выполняет ТС deviceId: в пути, иначе null. */
function tripOf(deviceId: string, trips: Record<string, TripSummary>): TripSummary | null {
  return Object.values(trips).find((t) => t.vehicle_id === deviceId && t.lifecycle === 'IN_PROGRESS') ?? null;
}

/** Подпись ТС в тексте уведомления. */
function vehicleText(vehicleId: string): string {
  return vehicleId ? `, ТС ${vehicleId}` : '';
}

/** Состояние, нужное для вывода уведомлений: рейсы и положения до сообщения. */
export interface NoticeContext {
  trips: Record<string, TripSummary>;
  fleet: Record<string, LivePosition>;
}

/** Уведомления, которые порождает сообщение m относительно состояния prev; at - момент получения. */
export function noticesFor(prev: NoticeContext, m: StreamMessage, at: number): AppNotice[] {
  if (m.type === 'trip.revised') {
    const before = prev.trips[m.trip_id];
    if (before && before.revision >= m.trip.revision) {
      return [];
    }
    const vehicle = before?.vehicle_id ?? '';
    const known = new Set(before?.reason_codes ?? []);
    const out: AppNotice[] = [];
    for (const code of m.trip.reason_codes) {
      const title = DEVIATION_TITLES[code];
      if (title && !known.has(code)) {
        out.push({
          id: `deviation:${m.trip_id}:${code}:${String(m.trip.revision)}`,
          kind: 'deviation',
          title,
          text: `Рейс ${m.trip_id}${vehicleText(vehicle)}, ревизия ${String(m.trip.revision)}`,
          tripId: m.trip_id,
          deviceId: vehicle || null,
          at,
        });
      }
    }
    if (needsDecision(m.trip) && !(before && needsDecision(before))) {
      out.push({
        id: `decision:${m.trip_id}:${String(m.trip.revision)}`,
        kind: 'decision',
        title: 'Нужно решение диспетчера',
        text: `Рейс ${m.trip_id}${vehicleText(vehicle)}: ${m.trip.result === 'UNKNOWN' ? 'итог не определён' : 'выполнение не доказано данными ГЛОНАСС/GPS'}`,
        tripId: m.trip_id,
        deviceId: vehicle || null,
        at,
      });
    }
    return out;
  }
  if (m.type === 'position.delta') {
    const before = prev.fleet[m.device_id];
    if (!before || before.version >= m.version || before.stale || !m.position.stale) {
      return [];
    }
    const trip = tripOf(m.device_id, prev.trips);
    return [
      {
        id: `link:${m.device_id}:${String(m.version)}`,
        kind: 'link-lost',
        title: 'Потеря связи с ТС',
        text: `ТС ${m.device_id}${trip ? `, рейс ${trip.trip_id}` : ''}: последняя точка ${formatTime(m.position.event_time)}`,
        tripId: trip?.trip_id ?? null,
        deviceId: m.device_id,
        at,
      },
    ];
  }
  return [];
}

/** Добавляет новые уведомления fresh к списку list: сначала новые, без повторов, не больше NOTICE_LIMIT. */
export function mergeNotices(list: AppNotice[], fresh: AppNotice[]): AppNotice[] {
  if (fresh.length === 0) {
    return list;
  }
  const seen = new Set(list.map((n) => n.id));
  const added = fresh.filter((n) => !seen.has(n.id)).reverse();
  return added.length === 0 ? list : [...added, ...list].slice(0, NOTICE_LIMIT);
}

/** Число непрочитанных уведомлений: полученных позже момента readAt. */
export function unreadCount(list: AppNotice[], readAt: number): number {
  return list.filter((n) => n.at > readAt).length;
}

/** Сколько миллисекунд всплывающее уведомление вида kind остаётся на экране. */
export function toastLifetimeMs(kind: NoticeKind): number {
  return kind === 'decision' ? 20_000 : 10_000;
}

/** Всплывающие уведомления на момент now: свежие и не закрытые, не больше limit, сначала новые. */
export function visibleToasts(list: AppNotice[], dismissed: ReadonlySet<string>, now: number, limit = 4): AppNotice[] {
  return list.filter((n) => !dismissed.has(n.id) && now - n.at < toastLifetimeMs(n.kind)).slice(0, limit);
}
