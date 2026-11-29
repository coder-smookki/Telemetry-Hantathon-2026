/**
 * Подписи рейса для списков и карточки: номер маршрута и конечные из
 * варианта маршрута, плановое окно, ход по остановкам, короткая причина
 * решения, нумерация и описание сходов. Логика зачёта остаётся на
 * сервере; здесь только представление его решения.
 */
import type { ControlEvent, Coverage, RoutePattern, StopVisit, TripCard, TripSummary, Verdict } from '../api/types';
import { formatClock, formatDistance, formatDuration, formatTime, formatWindow } from './format';
import { eventKind, isManual, reasonText } from './verdict';
import { needsDecision } from '../live/notify';

/** Номер маршрута варианта p; без варианта - идентификатор варианта patternId. */
export function routeNumber(p: RoutePattern | null | undefined, patternId: string): string {
  return p?.route_number ? p.route_number : patternId;
}

/** Подпись маршрута: "маршрут 12" или "вариант <id>", если номер неизвестен. */
export function routeLabel(p: RoutePattern | null | undefined, patternId: string): string {
  return p?.route_number ? `маршрут ${p.route_number}` : `вариант ${patternId}`;
}

/** Конечные остановки варианта: "Центральная -> Вокзал"; пусто без остановок. */
export function terminals(p: RoutePattern | null | undefined): string {
  const first = p?.stops[0];
  const last = p?.stops.at(-1);
  return first && last && p.stops.length > 1 ? `${first.name} -> ${last.name}` : '';
}

/** Заголовок рейса: плановое окно и маршрут, "10:00-10:28 · маршрут 12". */
export function tripTitle(t: Pick<TripSummary, 'planned_start' | 'planned_end' | 'pattern_id'>, p: RoutePattern | null | undefined): string {
  return `${formatWindow(t.planned_start, t.planned_end)} · ${routeLabel(p, t.pattern_id)}`;
}

/** Вторая строка рейса: ТС и конечные, "А027 · Центральная -> Вокзал". */
export function tripSubtitle(t: Pick<TripSummary, 'vehicle_id'>, p: RoutePattern | null | undefined): string {
  return [t.vehicle_id || 'ТС не назначено', terminals(p)].filter((s) => s !== '').join(' · ');
}

/** Ход рейса по остановкам из вердикта: "11 из 11"; пусто без остановок. */
export function stopProgress(v: Pick<Verdict, 'stop_counts' | 'stops'>): string {
  const total = v.stop_counts.total || (v.stops ?? []).length;
  return total > 0 ? `${String(v.stop_counts.visited)} из ${String(total)}` : '';
}

/** Доля времени рейса, покрытая наблюдениями, в процентах; null без данных. */
export function coveragePct(c: Pick<Coverage, 'observed_s' | 'unknown_s'>): number | null {
  const total = c.observed_s + c.unknown_s;
  return total > 0 ? Math.round((c.observed_s / total) * 100) : null;
}

/** Подтверждённые сходы с маршрута в порядке начала. */
export function deviations(v: Pick<Verdict, 'violations'>): ControlEvent[] {
  return (v.violations ?? []).filter((e) => e.type === 'OFF_ROUTE' && e.confirmed).sort((a, b) => a.start.earliest.localeCompare(b.start.earliest));
}

/** Неподтверждённые выходы за порог (короче удержания или из одной точки). */
export function candidates(v: Pick<Verdict, 'violations'>): ControlEvent[] {
  return (v.violations ?? []).filter((e) => e.type === 'OFF_ROUTE' && !e.confirmed).sort((a, b) => a.start.earliest.localeCompare(b.start.earliest));
}

/** Номер схода по порядку: "№01". */
export function deviationNumber(index: number): string {
  return `№${String(index + 1).padStart(2, '0')}`;
}

/** Номер остановки в два знака: "05". */
export function stopNumber(seq: number): string {
  return String(seq).padStart(2, '0');
}

/** Остановки, между которыми было событие: по stop_seq (последняя пройденная) и следующей. */
export function eventLeg(e: Pick<ControlEvent, 'stop_seq'>, stops: StopVisit[]): { from: StopVisit; to: StopVisit | undefined } | null {
  if (e.stop_seq === undefined) {
    return null;
  }
  const i = stops.findIndex((s) => s.seq === e.stop_seq);
  const from = stops[i];
  return from ? { from, to: stops[i + 1] } : null;
}

/** Участок события: "участок 05->06" или пусто. */
export function legText(e: Pick<ControlEvent, 'stop_seq'>, stops: StopVisit[]): string {
  const leg = eventLeg(e, stops);
  if (!leg) {
    return '';
  }
  return leg.to ? `участок ${stopNumber(leg.from.seq)}->${stopNumber(leg.to.seq)}` : `после ост. ${stopNumber(leg.from.seq)}`;
}

/** Границы события: "между 10:13:52 и 10:15:41" (наиболее раннее начало и наиболее позднее окончание). */
export function eventSpan(e: Pick<ControlEvent, 'start' | 'end'>): string {
  return `между ${formatTime(e.start.earliest)} и ${formatTime(e.end.latest)}`;
}

/** Длительность события и её верхняя граница: "1 мин 24 с (до 1 мин 49 с)". */
export function durationRange(e: Pick<ControlEvent, 'observed_duration_s' | 'max_duration_s'>): string {
  const observed = formatDuration(e.observed_duration_s);
  return e.max_duration_s > e.observed_duration_s + 0.5 ? `${observed} (до ${formatDuration(e.max_duration_s)})` : observed;
}

/** Короткое описание события для строки списка: "10:14 · 186 м · 1 мин 24 с · подтверждён". */
export function eventMeta(e: ControlEvent): string {
  const parts = [formatClock(e.start.latest)];
  if (e.max_distance_m !== undefined && e.max_distance_m > 0) {
    parts.push(formatDistance(e.max_distance_m));
  }
  parts.push(formatDuration(e.observed_duration_s));
  if (e.type === 'OFF_ROUTE') {
    parts.push(e.confirmed ? 'подтверждён' : 'не подтверждён');
  }
  return parts.join(' · ');
}

/** Первая остановка вне окна допуска (опоздание или раньше окна). */
export function firstOutOfWindow(v: Pick<Verdict, 'stops'>): StopVisit | undefined {
  return (v.stops ?? []).find((s) => s.status === 'LATE' || s.status === 'EARLY');
}

/** Отклонение от плана в минутах со знаком: "+17 мин", "-12 мин". */
export function deltaMinutes(seconds: number | undefined): string {
  if (seconds === undefined) {
    return '';
  }
  const m = Math.round(seconds / 60);
  return `${m > 0 ? '+' : m < 0 ? '-' : ''}${String(Math.abs(m))} мин`;
}

/**
 * Короткая причина решения для таблицы рейсов. По карточке - с цифрами
 * («Сход 186 м (C)», «Недостаточно данных · покрытие 62 %», «Позже окна
 * +17 мин (B)»), без карточки - по кодам причин сводки.
 */
export function reasonShort(t: Pick<TripSummary, 'reason_codes' | 'result' | 'lifecycle'>, card?: TripCard): string {
  if (card) {
    const v = card.verdict;
    const dev = deviations(v);
    if (dev.length > 0 && v.criterion_c.state === 'FAIL') {
      const max = Math.max(...dev.map((e) => e.max_distance_m ?? 0));
      return `${dev.length > 1 ? `Сходы: ${String(dev.length)}, до` : 'Сход'} ${formatDistance(max)} (C)`;
    }
    const late = firstOutOfWindow(v);
    if (late && (v.criterion_a.state === 'FAIL' || v.criterion_b.state === 'FAIL')) {
      return `${late.status === 'LATE' ? 'Позже окна' : 'Раньше окна'} ${deltaMinutes(late.delta_s)} · ост. ${late.name}`;
    }
    if ((v.reason_codes ?? []).includes('INSUFFICIENT_EVIDENCE')) {
      const pct = coveragePct(card.coverage);
      return pct === null ? 'Недостаточно данных' : `Недостаточно данных · покрытие ${String(pct)} %`;
    }
    if (v.criterion_c.state === 'UNKNOWN' && card.lifecycle === 'IN_PROGRESS') {
      return card.last_received_at ? `C: неизвестно - нет данных с ${formatTime(card.last_received_at)}` : 'C: неизвестно';
    }
  }
  if (isManual(t)) {
    return t.reason_codes.map(reasonText).join('; ');
  }
  return t.reason_codes.length > 0 ? t.reason_codes.map(reasonText).join('; ') : '-';
}

/** Пометка ревизии для таблицы: "2 · ждёт решения", "3 · пересчитан", "4 · ручное решение". */
export function revisionNote(t: TripSummary, card?: TripCard): string {
  if (needsDecision(t)) {
    return `${String(t.revision)} · ждёт решения`;
  }
  if (isManual(t)) {
    return `${String(t.revision)} · ручное решение`;
  }
  if (card && card.revision === t.revision && (card.change_reason ?? '').startsWith('recompute')) {
    return `${String(t.revision)} · пересчитан`;
  }
  return String(t.revision);
}

/** Подпись события для очереди: "Сход с маршрута · А027". */
export function eventTitle(e: Pick<ControlEvent, 'type'>, vehicleId: string): string {
  return `${eventKind(e.type).label}${vehicleId ? ` · ${vehicleId}` : ''}`;
}

/** Рейс подходит под строку поиска: рейс, ТС, номер маршрута или конечные. */
export function tripMatches(t: Pick<TripSummary, 'trip_id' | 'vehicle_id' | 'pattern_id'>, p: RoutePattern | null | undefined, q: string): boolean {
  const needle = q.trim().toLowerCase();
  if (needle === '') {
    return true;
  }
  const hay = [t.trip_id, t.vehicle_id, t.pattern_id, p?.route_number ?? '', p ? `маршрут ${p.route_number ?? ''}` : '', terminals(p)].join('\n').toLowerCase();
  return hay.includes(needle);
}
