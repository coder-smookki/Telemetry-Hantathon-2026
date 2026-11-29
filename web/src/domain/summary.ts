/**
 * Сводка руководителя и журнал действий по ответам сервера
 * (Schemas['DaySummary'] и Schemas['AuditRecord'] контракта OpenAPI). Рейсы
 * за день считает сервер; сводку за период клиент собирает из сводок дней:
 * запрашивает каждый день периода (не больше SUMMARY_CONCURRENCY запросов
 * одновременно), складывает счётчики и строки маршрутов и заново считает
 * доли. На экране рейсы делятся без пересечений: зачтено, не зачтено, не
 * определено (рейс начался, итога нет) и не начались. По контракту unknown
 * - итог UNKNOWN вместе с рейсами без ревизии, scheduled - рейсы без
 * ревизии, поэтому «не определено» = unknown - scheduled; passed и failed
 * включают предварительные решения рейсов в пути.
 */
import type { AuditEntry, AuditRecord, DaySummary, RouteSummary, ServerDaySummary } from '../api/types';
import { plural } from './format';
import { daysText, enumerateDays, formatDay, type DayRange } from './period';

export { localDate } from './period';

/** Наибольшее число дней в сводке за период. */
export const MAX_SUMMARY_DAYS = 31;

/** Наибольшее число одновременных запросов сводки дня. */
export const SUMMARY_CONCURRENCY = 4;

/** Счётчики сводки: за день, за период или по маршруту. */
export type SummaryCounts = Omit<RouteSummary, 'route'>;

/** Поля счётчиков сводки. */
const COUNT_KEYS = ['trips_total', 'passed', 'failed', 'unknown', 'scheduled', 'provisional', 'final', 'deviations', 'manual_decisions'] as const satisfies readonly (keyof SummaryCounts)[];

/** Счётчики сводки сервера в виде строки экрана. */
function counters(c: ServerDaySummary | ServerDaySummary['routes'][number]): SummaryCounts {
  return {
    trips_total: c.trips,
    passed: c.passed,
    failed: c.failed,
    unknown: c.unknown,
    scheduled: c.scheduled,
    provisional: c.provisional,
    final: c.final,
    deviations: c.deviations,
    manual_decisions: c.manual_decisions,
  };
}

/** Сводка экрана по ответу GET /api/v1/summary. */
export function fromServerSummary(s: ServerDaySummary): DaySummary {
  const routes = s.routes.map((r) => ({ route: r.route_number || 'без маршрута', ...counters(r) }));
  return { date: s.date, ...counters(s), routes };
}

/** Нулевые счётчики. */
export function emptyCounts(): SummaryCounts {
  return { trips_total: 0, passed: 0, failed: 0, unknown: 0, scheduled: 0, provisional: 0, final: 0, deviations: 0, manual_decisions: 0 };
}

/** Только счётчики из строки сводки s. */
function countsOf(s: SummaryCounts): SummaryCounts {
  const out = emptyCounts();
  for (const k of COUNT_KEYS) {
    out[k] = s[k];
  }
  return out;
}

/** Сумма счётчиков a и b. */
export function addCounts(a: SummaryCounts, b: SummaryCounts): SummaryCounts {
  const out = emptyCounts();
  for (const k of COUNT_KEYS) {
    out[k] = a[k] + b[k];
  }
  return out;
}

/** Разбивка рейсов без пересечений и число рейсов с решением (база долей). */
export interface Breakdown {
  passed: number;
  failed: number;
  undetermined: number;
  notStarted: number;
  decided: number;
}

/**
 * Разбивка рейсов сводки c: зачтено и не зачтено (в том числе
 * предварительно), не определено - unknown без не начавшихся, не начались
 * - scheduled, с решением - зачтено и не зачтено вместе.
 */
export function breakdown(c: Pick<SummaryCounts, 'passed' | 'failed' | 'unknown' | 'scheduled'>): Breakdown {
  return {
    passed: c.passed,
    failed: c.failed,
    undetermined: Math.max(0, c.unknown - c.scheduled),
    notStarted: c.scheduled,
    decided: c.passed + c.failed,
  };
}

/** Доля part от whole в процентах, округлённая; "-" при whole = 0. */
export function percent(part: number, whole: number): string {
  return whole > 0 ? `${String(Math.round((part / whole) * 100))} %` : '-';
}

/** Пояснение доли от рейсов с решением: "68 % от 22 рейсов с решением"; без решений - "решений пока нет". */
export function decidedShare(part: number, decided: number): string {
  return decided > 0 ? `${percent(part, decided)} от ${String(decided)} ${plural(decided, 'рейса', 'рейсов', 'рейсов')} с решением` : 'решений пока нет';
}

/** День сводки за период: день и его счётчики; counts = null - сервер не ответил. */
export interface PeriodDay {
  day: string;
  counts: SummaryCounts | null;
}

/** Сводка за период: дни по порядку, итог по ответившим дням, маршруты и дни без ответа. */
export interface PeriodSummary {
  range: DayRange;
  days: PeriodDay[];
  totals: SummaryCounts;
  routes: RouteSummary[];
  missing: string[];
}

/**
 * Сводка за период range по сводкам дней byDay: счётчики дней складываются
 * в итог, строки маршрутов с одинаковым номером - в одну строку; день без
 * сводки попадает в missing и в итог не входит.
 */
export function aggregatePeriod(range: DayRange, byDay: ReadonlyMap<string, DaySummary>): PeriodSummary {
  let totals = emptyCounts();
  const routes = new Map<string, SummaryCounts>();
  const missing: string[] = [];
  const days = enumerateDays(range).map((day): PeriodDay => {
    const s = byDay.get(day);
    if (!s) {
      missing.push(day);
      return { day, counts: null };
    }
    const counts = countsOf(s);
    totals = addCounts(totals, counts);
    for (const r of s.routes) {
      routes.set(r.route, addCounts(routes.get(r.route) ?? emptyCounts(), countsOf(r)));
    }
    return { day, counts };
  });
  const rows = [...routes.entries()].sort(([a], [b]) => a.localeCompare(b, 'ru', { numeric: true })).map(([route, c]) => ({ route, ...c }));
  return { range, days, totals, routes: rows, missing };
}

/**
 * Вызывает fn для каждого элемента items, не больше limit вызовов
 * одновременно. Результаты - в порядке items; ошибка одного вызова не
 * прерывает остальные. Отмена signal прекращает запуск новых вызовов, и
 * обещание отклоняется причиной отмены.
 */
export async function settleLimited<T, R>(items: readonly T[], limit: number, fn: (item: T) => Promise<R>, signal?: AbortSignal): Promise<PromiseSettledResult<R>[]> {
  const out = new Array<PromiseSettledResult<R>>(items.length);
  const queue = items.map((item, i) => [i, item] as const);
  const worker = async (): Promise<void> => {
    let job = queue.shift();
    while (job) {
      signal?.throwIfAborted();
      const [i, item] = job;
      try {
        out[i] = { status: 'fulfilled', value: await fn(item) };
      } catch (reason) {
        signal?.throwIfAborted();
        out[i] = { status: 'rejected', reason };
      }
      job = queue.shift();
    }
  };
  await Promise.all(Array.from({ length: Math.max(1, Math.min(limit, items.length)) }, worker));
  return out;
}

/**
 * Сводка за период range: сводка каждого дня запрашивается функцией
 * fetchDay, не больше SUMMARY_CONCURRENCY запросов одновременно; onProgress
 * получает число готовых дней после каждого ответа. Дни с ошибкой попадают
 * в missing; если не ответил ни один день, обещание отклоняется первой
 * ошибкой, чтобы экран показал её состояние (нет сети, нет прав, ключ
 * отозван).
 */
export async function loadPeriodSummary(
  range: DayRange,
  fetchDay: (day: string, signal?: AbortSignal) => Promise<DaySummary>,
  signal?: AbortSignal,
  onProgress?: (done: number, total: number) => void,
): Promise<PeriodSummary> {
  const days = enumerateDays(range);
  let done = 0;
  const settled = await settleLimited(
    days,
    SUMMARY_CONCURRENCY,
    async (day) => {
      try {
        return await fetchDay(day, signal);
      } finally {
        done += 1;
        onProgress?.(done, days.length);
      }
    },
    signal,
  );
  const byDay = new Map<string, DaySummary>();
  const errors: unknown[] = [];
  for (const [i, r] of settled.entries()) {
    const day = days[i];
    if (r.status === 'rejected') {
      errors.push(r.reason);
    } else if (day !== undefined) {
      byDay.set(day, r.value);
    }
  }
  const first = errors[0];
  if (byDay.size === 0 && errors.length > 0) {
    throw first instanceof Error ? first : new Error(String(first));
  }
  return aggregatePeriod(range, byDay);
}

/** Ячейка CSV в кавычках с удвоением кавычек; текст, который Excel принял бы за формулу, получает апостроф. */
function csvCell(v: string | number): string {
  const s = typeof v === 'number' ? String(v) : /^[=+\-@\t\r]/.test(v) ? `'${v}` : v;
  return `"${s.replace(/"/g, '""')}"`;
}

/** Текст CSV из строк rows: точка с запятой (Excel в русской локали) и CRLF. */
export function csvText(rows: (string | number)[][]): string {
  return `${rows.map((r) => r.map(csvCell).join(';')).join('\r\n')}\r\n`;
}

/** Заголовки счётчиков в выгрузке CSV. */
const CSV_COUNT_COLUMNS = ['Рейсов', 'Зачтено', 'Не зачтено', 'Не определено', 'Не начались', 'Предварительных', 'Окончательных', 'Сходов', 'Ручных решений', 'Доля зачёта, %'];

/** Ячейки счётчиков c для CSV: разбивка без пересечений и доля зачёта от рейсов с решением. */
function csvCounts(c: SummaryCounts): (string | number)[] {
  const b = breakdown(c);
  return [c.trips_total, b.passed, b.failed, b.undetermined, b.notStarted, c.provisional, c.final, c.deviations, c.manual_decisions, b.decided > 0 ? Math.round((b.passed / b.decided) * 100) : ''];
}

/** CSV строк сводки s по маршрутам с итоговой строкой. */
export function routesCsv(s: PeriodSummary): string {
  return csvText([['Маршрут', ...CSV_COUNT_COLUMNS], ...s.routes.map((r) => [r.route, ...csvCounts(r)]), ['Итого', ...csvCounts(s.totals)]]);
}

/** CSV строк сводки s по дням: день без ответа сервера - пустые счётчики и пометка. */
export function daysCsv(s: PeriodSummary): string {
  const rows = s.days.map((d) => (d.counts ? [formatDay(d.day), ...csvCounts(d.counts), 'есть'] : [formatDay(d.day), ...CSV_COUNT_COLUMNS.map(() => ''), 'нет ответа сервера']));
  const total = ['Итого', ...csvCounts(s.totals), s.missing.length > 0 ? `нет ответа за ${daysText(s.missing.length)}` : 'есть'];
  return csvText([['Дата', ...CSV_COUNT_COLUMNS, 'Данные'], ...rows, total]);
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

/** Права ролей сервера (internal/api/auth.go) по-русски для записей об отказе в доступе. */
const PERMISSIONS: Record<string, string> = {
  read: 'просмотр рейсов и ТС',
  summary: 'сводка за день',
  ingest: 'приём телематики',
  advance: 'завершение рейсов',
  decide: 'ручное решение',
  zones: 'зоны помех',
  recompute: 'пересчёт',
  review: 'разбор наблюдений',
  audit: 'журнал действий',
  self: 'сведения о ключе',
};

/** Роли сервера по-русски для записей об отказе в доступе. */
const ROLE_NAMES: Record<string, string> = { dispatcher: 'диспетчер', manager: 'руководитель', viewer: 'руководитель', engineer: 'инженер данных', ingest: 'источник телематики' };

/**
 * Причина записи журнала для экрана. Отказ в доступе сервер записывает
 * строкой "МЕТОД путь: причина" по-английски ("role engineer lacks
 * permission summary", "device is not registered to source sim", "key is
 * bound to source sim"); известные причины переводятся, путь запроса
 * остаётся, незнакомая причина показывается как есть.
 */
export function auditReasonText(action: string, reason: string): string {
  const m = action === 'access.denied' ? /^([A-Z]+) (\S+): (.*)$/.exec(reason) : null;
  if (!m) {
    return reason;
  }
  const [, method = '', path = '', why = ''] = m;
  const role = /^role (\S+) lacks permission (\S+)$/.exec(why);
  const device = /^device is not registered to source (\S+)$/.exec(why);
  const bound = /^key is bound to source (\S+)$/.exec(why);
  const text = role
    ? `у роли «${ROLE_NAMES[role[1] ?? ''] ?? role[1] ?? ''}» нет права «${PERMISSIONS[role[2] ?? ''] ?? role[2] ?? ''}»`
    : device
      ? `устройство не закреплено за источником ${device[1] ?? ''}`
      : bound
        ? `ключ закреплён за источником ${bound[1] ?? ''}`
        : why;
  return `${method} ${path}: ${text}`;
}
