/**
 * Сводка руководителя за дату и журнал действий по ответам сервера
 * (Schemas['DaySummary'] и Schemas['AuditRecord'] контракта OpenAPI). Счёт
 * ведёт сервер; здесь только подача данных.
 */
import type { AuditEntry, AuditRecord, DaySummary, RouteSummary, ServerDaySummary } from '../api/types';

/** Счётчики сводки сервера в виде строки экрана. */
function counters(c: ServerDaySummary | ServerDaySummary['routes'][number]): Omit<RouteSummary, 'route'> {
  return {
    trips_total: c.trips,
    passed: c.passed,
    failed: c.failed,
    unknown: c.unknown,
    provisional: c.provisional,
    deviations: c.deviations,
    manual_decisions: c.manual_decisions,
  };
}

/** Сводка экрана по ответу GET /api/v1/summary. */
export function fromServerSummary(s: ServerDaySummary): DaySummary {
  const routes = s.routes.map((r) => ({ route: r.route_number || 'без маршрута', ...counters(r) }));
  return { date: s.date, ...counters(s), routes };
}

/** Дата "ГГГГ-ММ-ДД" момента ms в поясе timeZone (по умолчанию - пояс браузера). */
export function localDate(ms: number, timeZone?: string): string {
  return new Intl.DateTimeFormat('en-CA', { year: 'numeric', month: '2-digit', day: '2-digit', timeZone }).format(new Date(ms));
}

/** Доля part от whole в процентах, округлённая; "-" при whole = 0. */
export function percent(part: number, whole: number): string {
  return whole > 0 ? `${String(Math.round((part / whole) * 100))} %` : '-';
}

/** Записи журнала действий экрана по записям сервера, от новых к старым. */
export function auditEntries(records: AuditRecord[]): AuditEntry[] {
  return records
    .map((r) => ({
      id: String(r.seq),
      seq: r.seq,
      at: r.at,
      actor: r.actor,
      role: r.role,
      action: r.action,
      trip_id: r.trip_id ?? '',
      zone_id: r.zone_id ?? '',
      result: r.result ?? '',
      reason: r.reason || r.detail || '',
    }))
    .sort((a, b) => b.seq - a.seq);
}

/** Подписи действий журнала (ports.Audit*). */
const AUDIT_ACTIONS: Record<string, string> = {
  'decision.set': 'Ручное решение',
  'decision.revoke': 'Отмена ручного решения',
  'zone.add': 'Создана зона помех',
  'zone.remove': 'Удалена зона помех',
  'recompute.trip': 'Пересчёт рейса',
  'recompute.range': 'Пересчёт за период',
  'history.reload': 'Загрузка поздней истории',
  'access.denied': 'Отказ в доступе',
};

/** Подпись действия журнала; неизвестное действие показывается как есть. */
export function auditActionLabel(action: string): string {
  return AUDIT_ACTIONS[action] ?? action;
}
