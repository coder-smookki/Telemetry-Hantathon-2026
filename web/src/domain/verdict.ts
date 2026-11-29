/**
 * Представление вердикта рейса: подписи итога, статуса, критериев A, B, C,
 * причин, статусов остановок, типов событий и разбор причины пересмотра.
 * Логика зачёта остаётся на сервере; здесь только объяснение решения
 * человеку. Цвет никогда не единственный признак: у каждого состояния есть
 * текст и значок.
 */
import type { ControlEvent, Criterion, EventType, Lifecycle, ManualDecision, StopStatus, Tri, TripSummary, Verdict, VerdictStatus } from '../api/types';
import { MANUAL_CODES, needsDecision } from '../live/notify';
import { formatDateTime, formatDistance, formatDuration, plural } from './format';

/** Тон состояния для цветового кодирования: зачёт, незачёт, неизвестно, предупреждение, нейтральный. */
export type Tone = 'pass' | 'fail' | 'unknown' | 'warn' | 'neutral';

/** Значок состояния; дублирует цвет формой. */
export type Glyph = 'check' | 'cross' | 'question' | 'clock' | 'dot' | 'minus' | 'alert';

/** Подпись состояния: текст, тон и значок. */
export interface StateView {
  label: string;
  tone: Tone;
  glyph: Glyph;
}

/** Итог рейса: "Зачёт", "Незачёт" или "Не определён" с учётом жизненного цикла. */
export function resultView(result: Tri, lifecycle: Lifecycle): StateView {
  if (lifecycle === 'SCHEDULED' && result === 'UNKNOWN') {
    return { label: 'Не начат', tone: 'neutral', glyph: 'clock' };
  }
  switch (result) {
    case 'PASS':
      return { label: 'Зачёт', tone: 'pass', glyph: 'check' };
    case 'FAIL':
      return { label: 'Незачёт', tone: 'fail', glyph: 'cross' };
    default:
      return { label: 'Не определён', tone: 'unknown', glyph: 'question' };
  }
}

/** Статус решения: "Предварительный" во время движения, "Окончательный" после завершения. */
export function statusView(status: VerdictStatus): StateView {
  return status === 'FINAL'
    ? { label: 'Окончательный', tone: 'neutral', glyph: 'check' }
    : { label: 'Предварительный', tone: 'warn', glyph: 'clock' };
}

/** Статус решения во фразе: "Предварительное решение" или "Окончательное решение". */
export function statusPhrase(status: VerdictStatus): string {
  return status === 'FINAL' ? 'Окончательное решение' : 'Предварительное решение';
}

/** Жизненный цикл рейса: "Запланирован", "В пути", "Завершён". */
export function lifecycleView(lifecycle: Lifecycle): StateView {
  switch (lifecycle) {
    case 'IN_PROGRESS':
      return { label: 'В пути', tone: 'neutral', glyph: 'dot' };
    case 'FINISHED':
      return { label: 'Завершён', tone: 'neutral', glyph: 'check' };
    default:
      return { label: 'Запланирован', tone: 'neutral', glyph: 'clock' };
  }
}

/** Ключ критерия зачёта. */
export type CriterionKey = 'A' | 'B' | 'C';

/** Названия и пояснения критериев зачёта. */
export const CRITERIA: Record<CriterionKey, { title: string; hint: string }> = {
  A: { title: 'Контрольные пункты', hint: 'Каждый КП пройден в окне допуска' },
  B: { title: 'Остановки', hint: 'Посещена требуемая доля остановок в окне допуска' },
  C: { title: 'Трасса', hint: 'Нет подтверждённых сходов с маршрута' },
};

/** Состояние критерия: "выполнен", "не выполнен", "неизвестно" или "отключён". */
export function criterionView(c: Criterion): StateView {
  if (!c.enabled) {
    return { label: 'отключён', tone: 'neutral', glyph: 'minus' };
  }
  return triView(c.state);
}

/** Трёхзначная оценка: "выполнен", "не выполнен", "неизвестно". */
export function triView(t: Tri): StateView {
  switch (t) {
    case 'PASS':
      return { label: 'выполнен', tone: 'pass', glyph: 'check' };
    case 'FAIL':
      return { label: 'не выполнен', tone: 'fail', glyph: 'cross' };
    default:
      return { label: 'неизвестно', tone: 'unknown', glyph: 'question' };
  }
}

/** Тексты кодов причин решения. */
const REASONS: Record<string, string> = {
  OFF_ROUTE: 'Сход с маршрута',
  CHECKPOINT_MISSED: 'Пропущен контрольный пункт',
  CHECKPOINT_OUT_OF_WINDOW: 'Контрольный пункт пройден вне окна допуска',
  STOP_SHARE_BELOW_MIN: 'Посещено меньше требуемой доли остановок',
  STOP_OUT_OF_WINDOW: 'Остановка пройдена вне окна допуска',
  INSUFFICIENT_EVIDENCE: 'Недостаточно данных, чтобы доказать выполнение',
  OBSERVATION_GAP: 'Длинный разрыв в данных ГЛОНАСС/GPS',
  POLICY_INVALID: 'Ошибка настройки политики зачёта',
  NO_CHECKPOINTS_CONFIGURED: 'Контрольные пункты не настроены',
  NO_SCHEDULE: 'Нет планового расписания',
  MANUAL_CREDIT: 'Ручной зачёт диспетчера',
  MANUAL_FAIL: 'Ручной незачёт диспетчера',
  GNSS_INTERFERENCE: 'Помехи ГЛОНАСС/GPS: точки в зоне помех не учтены',
  GNSS_GROUP_SPOOF: 'Групповая подмена ГЛОНАСС/GPS',
  ODOMETER_DETOUR: 'Объезд по одометру: пробег между остановками больше плана',
  ROUTE_NOT_COMPLETED: 'Маршрут пройден не полностью',
};

/** Текст кода причины; неизвестный код показывается как есть. */
export function reasonText(code: string): string {
  return REASONS[code] ?? code;
}

/** Вид события: подпись, категория и тон. */
export interface EventKindView {
  label: string;
  category: 'violation' | 'quality' | 'info';
  tone: Tone;
}

/**
 * Подписи типов событий контроля. Ключи - строки, а не перечисление
 * контракта: ядро добавляет новые типы событий качества, и клиент
 * показывает их без пересборки (неизвестный тип - как есть).
 */
const EVENT_TYPES: Record<string, EventKindView | undefined> = {
  OFF_ROUTE: { label: 'Сход с маршрута', category: 'violation', tone: 'fail' },
  MISSED_STOP: { label: 'Пропуск остановки', category: 'violation', tone: 'fail' },
  STOP_EARLY: { label: 'Остановка пройдена раньше допуска', category: 'violation', tone: 'fail' },
  STOP_LATE: { label: 'Опоздание на остановку', category: 'violation', tone: 'fail' },
  CHECKPOINT_MISSED: { label: 'Пропуск контрольного пункта', category: 'violation', tone: 'fail' },
  CHECKPOINT_EARLY: { label: 'КП пройден раньше допуска', category: 'violation', tone: 'fail' },
  CHECKPOINT_LATE: { label: 'Опоздание на КП', category: 'violation', tone: 'fail' },
  ODOMETER_DETOUR: { label: 'Объезд по одометру', category: 'violation', tone: 'fail' },
  ROUTE_NOT_COMPLETED: { label: 'Маршрут не пройден до конца', category: 'violation', tone: 'fail' },
  OBSERVATION_GAP: { label: 'Разрыв данных ГЛОНАСС/GPS', category: 'quality', tone: 'unknown' },
  GNSS_INTERFERENCE: { label: 'Помехи ГЛОНАСС/GPS (зона помех)', category: 'quality', tone: 'unknown' },
  GNSS_GROUP_SPOOF: { label: 'Групповая подмена ГЛОНАСС/GPS', category: 'quality', tone: 'warn' },
  LOW_ACCURACY: { label: 'Низкая точность альтернативных координат', category: 'quality', tone: 'unknown' },
  LINK_OUTAGE: { label: 'Потеря связи', category: 'quality', tone: 'unknown' },
  POSITION_SPIKE: { label: 'Выброс координат', category: 'quality', tone: 'warn' },
  SPEED_INVALID: { label: 'Недостоверная скорость', category: 'quality', tone: 'warn' },
  SPEED_SUSPECT: { label: 'Подозрительная скорость', category: 'quality', tone: 'warn' },
  GROSS_POSITION_ERROR: { label: 'Грубая ошибка координат', category: 'quality', tone: 'warn' },
  COORD_INVALID: { label: 'Недопустимые координаты', category: 'quality', tone: 'warn' },
  LONG_DWELL: { label: 'Длительная стоянка', category: 'info', tone: 'warn' },
};

/** Подпись типа события; неизвестный тип показывается как есть. */
export function eventKind(type: string): EventKindView {
  return EVENT_TYPES[type] ?? { label: type, category: 'info', tone: 'neutral' };
}

/** Подписи статусов вхождения остановки. */
const STOP_STATUSES: Record<StopStatus, StateView> = {
  ON_TIME: { label: 'В графике', tone: 'pass', glyph: 'check' },
  EARLY: { label: 'Раньше допуска', tone: 'fail', glyph: 'alert' },
  LATE: { label: 'Позже допуска', tone: 'fail', glyph: 'alert' },
  VISITED_NO_SCHEDULE: { label: 'Посещена, нет плана', tone: 'neutral', glyph: 'check' },
  MISSED: { label: 'Пропущена', tone: 'fail', glyph: 'cross' },
  PENDING: { label: 'Ожидается', tone: 'neutral', glyph: 'clock' },
  UNKNOWN: { label: 'Нет данных', tone: 'unknown', glyph: 'question' },
  PASSED_UNOBSERVED: { label: 'Проехал между точками', tone: 'unknown', glyph: 'question' },
};

/** Подпись статуса вхождения остановки. */
export function stopStatusView(status: StopStatus): StateView {
  return STOP_STATUSES[status];
}

/** Подписи значений в причине пересмотра. */
const VALUE_LABELS: Record<string, string> = {
  PASS: 'Зачёт',
  FAIL: 'Незачёт',
  UNKNOWN: 'Не определён',
  PROVISIONAL: 'предварительный',
  FINAL: 'окончательный',
  SCHEDULED: 'запланирован',
  IN_PROGRESS: 'в пути',
  FINISHED: 'завершён',
};

/**
 * Подписи поводов пересчёта (engine.changeReason): новые и поздние данные,
 * данные в запасе окна рейса, завершение рейса, изменение зон помех и
 * пересчёт по запросу.
 */
const TRIGGERS: Record<string, string> = {
  'trip finished': 'рейс завершён',
  'late data': 'поздние данные',
  'new data': 'новые данные',
  'data near the trip window': 'данные рядом с окном рейса',
  'interference zone changed': 'изменились зоны помех ГЛОНАСС/GPS',
  recompute: 'пересчёт',
};

/**
 * Поводы ревизий ручного решения (engine: triggerManual*): ядро пишет их
 * по-русски, а после двоеточия - причину диспетчера (ручной зачёт и
 * незачёт) или список изменений (отмена).
 */
const MANUAL_TRIGGERS = new Set(['ручной зачёт', 'ручной незачёт']);
const MANUAL_REVOKE = 'ручное решение отменено';

/** Разобранная причина пересмотра: поводы и изменения на русском языке. */
export interface ChangeReasonView {
  triggers: string[];
  changes: string[];
}

/** Подпись списка кодов причин из причины пересмотра. */
function reasonList(raw: string): string {
  const codes = raw.split(',').map((c) => c.trim()).filter((c) => c !== '');
  return codes.length === 0 ? 'нет' : codes.map(reasonText).join(', ');
}

/** Значения итога и статуса решения в причине пересмотра. */
const RESULT_VALUES = new Set(['PASS', 'FAIL', 'UNKNOWN']);
const STATUS_VALUES = new Set(['PROVISIONAL', 'FINAL']);

/** Подпись значения из причины пересмотра; неизвестное значение возвращается как есть. */
function valueLabel(value: string): string {
  return VALUE_LABELS[value] ?? value;
}

/** Описание одного изменения из причины пересмотра; нераспознанный текст возвращается как есть. */
function describeChange(part: string): string {
  const criterion = /^([ABC]) ([A-Z]+)->([A-Z]+)$/.exec(part);
  if (criterion) {
    const key = criterion[1] as CriterionKey;
    const from = triView(criterion[2] as Tri).label;
    const to = triView(criterion[3] as Tri).label;
    return `критерий ${key} (${CRITERIA[key].title.toLowerCase()}): ${from} -> ${to}`;
  }
  const value = /^([A-Z_]+)->([A-Z_]+)$/.exec(part);
  if (value) {
    const from = value[1] ?? '';
    const to = value[2] ?? '';
    const subject = RESULT_VALUES.has(from) ? 'итог' : STATUS_VALUES.has(from) ? 'статус' : 'рейс';
    return `${subject}: ${valueLabel(from)} -> ${valueLabel(to)}`;
  }
  const reasons = /^reasons \[(.*)\]->\[(.*)\]$/.exec(part);
  if (reasons) {
    return `причины: ${reasonList(reasons[1] ?? '')} -> ${reasonList(reasons[2] ?? '')}`;
  }
  const added = /^([A-Z_]+) (added|removed)$/.exec(part);
  if (added) {
    const label = eventKind(added[1] ?? '').label.toLowerCase();
    return added[2] === 'added' ? `добавлено событие: ${label}` : `снято событие: ${label}`;
  }
  const evidence = /^evidence complete (true|false)->(true|false)$/.exec(part);
  if (evidence) {
    return evidence[2] === 'true' ? 'доказательства стали полными' : 'доказательства стали неполными';
  }
  if (part === 'stop statuses changed') {
    return 'изменились статусы остановок';
  }
  if (part === 'violation bounds changed') {
    return 'уточнены границы нарушений';
  }
  if (part === 'evidence bounds changed') {
    return 'уточнены границы доказательств';
  }
  if (part === 'initial evaluation') {
    return 'первая оценка';
  }
  if (part === 'manual decision changed') {
    return 'изменилось ручное решение';
  }
  const auto = /^auto ([A-Z]+)->([A-Z]+)$/.exec(part);
  if (auto) {
    return `автоматический итог: ${valueLabel(auto[1] ?? '')} -> ${valueLabel(auto[2] ?? '')}`;
  }
  const kept = /^manual ([A-Z]+) kept$/.exec(part);
  if (kept) {
    return `ручное решение «${valueLabel(kept[1] ?? '')}» остаётся в силе`;
  }
  return part;
}

/**
 * Разбирает причину пересмотра ревизии, которую формирует ядро:
 * "<поводы через запятую>: <изменения через точку с запятой>", например
 * "late data: FAIL->PASS; C FAIL->PASS; reasons [OFF_ROUTE]->[]". У ревизии
 * ручного зачёта или незачёта после двоеточия - причина диспетчера: она
 * показывается одной строкой как есть, без разбора на изменения.
 */
export function parseChangeReason(reason: string | null | undefined): ChangeReasonView {
  if (!reason) {
    return { triggers: [], changes: [] };
  }
  const idx = reason.indexOf(': ');
  const head = idx >= 0 ? reason.slice(0, idx) : '';
  const tail = idx >= 0 ? reason.slice(idx + 2) : reason;
  if (MANUAL_TRIGGERS.has(head)) {
    return { triggers: [head], changes: tail.trim() === '' ? [] : [`причина: ${tail.trim()}`] };
  }
  const triggers = head === '' ? [] : head === MANUAL_REVOKE ? [head] : head.split(', ').map((t) => TRIGGERS[t] ?? t);
  const changes = tail
    .split('; ')
    .map((p) => p.trim())
    .filter((p) => p !== '')
    .map(describeChange);
  return { triggers, changes };
}

/** Подтверждённые нарушения вердикта указанного типа. */
export function violationsOf(v: Verdict, type: EventType): ControlEvent[] {
  return (v.violations ?? []).filter((e) => e.type === type && e.confirmed);
}

/**
 * Объяснение решения одной-тремя фразами: итог и главный довод по каждому
 * критерию, который повлиял на итог.
 */
export function explainVerdict(v: Verdict): string[] {
  const lines: string[] = [];
  const offRoute = violationsOf(v, 'OFF_ROUTE');
  if (v.criterion_c.enabled && v.criterion_c.state === 'FAIL' && offRoute.length > 0) {
    const maxDist = Math.max(...offRoute.map((e) => e.max_distance_m ?? 0));
    lines.push(`Трасса: ${offRoute.length} ${plural(offRoute.length, 'подтверждённый сход', 'подтверждённых схода', 'подтверждённых сходов')} с маршрута, наибольшее удаление ${formatDistance(maxDist)}.`);
  } else if (v.criterion_c.enabled && v.criterion_c.state === 'UNKNOWN') {
    lines.push('Трасса: данных недостаточно, чтобы доказать проезд без схода.');
  } else if (v.criterion_c.enabled && v.criterion_c.state === 'PASS') {
    lines.push('Трасса: сходов с маршрута не обнаружено.');
  }
  const sc = v.stop_counts;
  if (v.criterion_b.enabled) {
    lines.push(`Остановки: посещено ${sc.visited} из ${sc.total}, в окне допуска ${sc.on_time}, требуется ${sc.required}.`);
  }
  if (v.criterion_a.enabled) {
    const cps = (v.stops ?? []).filter((s) => s.is_checkpoint);
    const ok = cps.filter((s) => s.status === 'ON_TIME').length;
    lines.push(`Контрольные пункты: в окне допуска ${ok} из ${cps.length}.`);
  }
  if ((v.reason_codes ?? []).includes('INSUFFICIENT_EVIDENCE') && v.status === 'FINAL' && !v.manual) {
    lines.push('Рейс завершён, а выполнение не доказано: по правилу это незачёт с причиной "недостаточно данных". Итог может принять диспетчер ручным решением.');
  }
  if (v.manual) {
    const auto = v.auto_result ? resultView(v.auto_result, v.lifecycle).label : 'не сохранён';
    lines.unshift(`${manualView(v.manual).label} диспетчера заменяет автоматический итог (${auto}); новые данные его не меняют, пока решение не отменят.`);
  }
  return lines;
}

/** Длительность события: наблюдённая и верхняя граница, например "84 с (не более 1 мин 40 с)". */
export function eventDuration(e: ControlEvent): string {
  const observed = formatDuration(e.observed_duration_s);
  if (e.max_duration_s > e.observed_duration_s + 0.5) {
    return `${observed} (не более ${formatDuration(e.max_duration_s)})`;
  }
  return observed;
}

/**
 * Сводка рейса требует внимания: незачёт, нет данных, неполные
 * доказательства или нужно решение диспетчера. Рейс с ручным решением
 * уже разобран и внимания не требует.
 */
export function needsAttention(t: TripSummary): boolean {
  if (t.lifecycle === 'SCHEDULED' || isManual(t)) {
    return false;
  }
  return t.result === 'FAIL' || t.reason_codes.length > 0 || needsDecision(t);
}

/**
 * Порядок важности сводки для списка внимания: рейс ждёт решения
 * диспетчера, затем незачёт в пути, окончательный незачёт и прочее.
 */
export function attentionRank(t: TripSummary): number {
  if (needsDecision(t)) {
    return 0;
  }
  if (t.result === 'FAIL' && t.lifecycle === 'IN_PROGRESS') {
    return 1;
  }
  if (t.result === 'FAIL') {
    return 2;
  }
  return 3;
}

/** У рейса есть ручное решение диспетчера (по кодам причин сводки). */
export function isManual(t: Pick<TripSummary, 'reason_codes'>): boolean {
  return t.reason_codes.some((c) => MANUAL_CODES.includes(c));
}

/** Подпись ручного решения: "Ручной зачёт" или "Ручной незачёт". */
export function manualView(m: Pick<ManualDecision, 'result'>): StateView {
  return m.result === 'PASS' ? { label: 'Ручной зачёт', tone: 'pass', glyph: 'check' } : { label: 'Ручной незачёт', tone: 'fail', glyph: 'cross' };
}

/** Строка "кто, когда, почему" о ручном решении m. */
export function manualLine(m: ManualDecision): string {
  return `${manualView(m).label}: ${m.decided_by || 'диспетчер'}, ${formatDateTime(m.decided_at)}. Причина: «${m.reason}»`;
}

/** Итог ревизии с учётом ручного решения: подпись ручного решения или автоматического итога. */
export function verdictResultView(v: Pick<Verdict, 'result' | 'lifecycle' | 'manual'>): StateView {
  return v.manual ? manualView(v.manual) : resultView(v.result, v.lifecycle);
}
