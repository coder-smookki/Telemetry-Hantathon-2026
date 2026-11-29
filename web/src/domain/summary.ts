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
import { addDays, dayCount, daysText, enumerateDays, rangeLabel, type DayRange } from './period';
import { excelDate, type XlsxCell, type XlsxSheet } from './xlsx';

export { localDate } from './period';

/** Наибольшее число дней в сводке за период. */
export const MAX_SUMMARY_DAYS = 31;

/** Наибольшее число одновременных запросов сводки дня. */
export const SUMMARY_CONCURRENCY = 4;

/** Счётчики сводки: за день, за период или по маршруту. */
export type SummaryCounts = Omit<RouteSummary, 'route'>;

/** Поля счётчиков сводки. */
const COUNT_KEYS = ['trips_total', 'passed', 'failed', 'unknown', 'scheduled', 'provisional', 'final', 'deviations', 'manual_decisions', 'failed_proven', 'failed_data', 'failed_config', 'failed_manual'] as const satisfies readonly (keyof SummaryCounts)[];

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
    failed_proven: c.failed_proven ?? 0,
    failed_data: c.failed_data ?? 0,
    failed_config: c.failed_config ?? 0,
    failed_manual: c.failed_manual ?? 0,
  };
}

/** Сводка экрана по ответу GET /api/v1/summary. */
export function fromServerSummary(s: ServerDaySummary): DaySummary {
  const routes = s.routes.map((r) => ({ route: r.route_number || 'без маршрута', ...counters(r) }));
  return { date: s.date, ...counters(s), routes };
}

/** Нулевые счётчики. */
export function emptyCounts(): SummaryCounts {
  return { trips_total: 0, passed: 0, failed: 0, unknown: 0, scheduled: 0, provisional: 0, final: 0, deviations: 0, manual_decisions: 0, failed_proven: 0, failed_data: 0, failed_config: 0, failed_manual: 0 };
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
  /** Счётчики маршрута по дням периода в порядке days; день без ответа или без рейсов маршрута - null. */
  routeDays: Record<string, (SummaryCounts | null)[]>;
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
  const list = enumerateDays(range);
  const routeDays: Record<string, (SummaryCounts | null)[]> = {};
  const days = list.map((day, i): PeriodDay => {
    const s = byDay.get(day);
    if (!s) {
      missing.push(day);
      return { day, counts: null };
    }
    const counts = countsOf(s);
    totals = addCounts(totals, counts);
    for (const r of s.routes) {
      const c = countsOf(r);
      routes.set(r.route, addCounts(routes.get(r.route) ?? emptyCounts(), c));
      const series = (routeDays[r.route] ??= list.map(() => null));
      const prev = series[i];
      series[i] = prev ? addCounts(prev, c) : c;
    }
    return { day, counts };
  });
  const rows = [...routes.entries()].sort(([a], [b]) => a.localeCompare(b, 'ru', { numeric: true })).map(([route, c]) => ({ route, ...c }));
  return { range, days, totals, routes: rows, missing, routeDays };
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
  const s = typeof v === 'number' ? csvNumber(v) : /^[=+\-@\t\r]/.test(v) ? `'${v}` : v;
  return `"${s.replace(/"/g, '""')}"`;
}

/** Число для CSV русского Excel: десятичная запятая, без разделителя тысяч. */
function csvNumber(v: number): string {
  return Number.isFinite(v) ? String(v).replace('.', ',') : '';
}

/**
 * Текст CSV из строк rows: точка с запятой и CRLF, как ждёт Excel в русской
 * локали; файл сохраняется с меткой UTF-8 (BOM), иначе Excel не узнает
 * кириллицу.
 */
export function csvText(rows: (string | number)[][]): string {
  return `${rows.map((r) => r.map(csvCell).join(';')).join('\r\n')}\r\n`;
}

/** Дата 'YYYY-MM-DD' в виде ДД.ММ.ГГГГ: так её узнаёт как дату Excel в русской локали. */
export function dotDate(day: string): string {
  const [y = '', m = '', d = ''] = day.split('-');
  return `${d}.${m}.${y}`;
}

/** Доля зачёта: зачтено от рейсов с решением (0..1); null - решений нет. */
export function passRate(c: Pick<SummaryCounts, 'passed' | 'failed'>): number | null {
  const decided = c.passed + c.failed;
  return decided > 0 ? c.passed / decided : null;
}

/** Колонки счётчиков в выгрузках: заголовок, вид числа и значение по счётчикам. */
export const REPORT_COLUMNS: { title: string; kind: 'int' | 'pct'; value: (c: SummaryCounts) => number | null }[] = [
  { title: 'Рейсов', kind: 'int', value: (c) => c.trips_total },
  { title: 'Зачтено', kind: 'int', value: (c) => c.passed },
  { title: 'Не зачтено', kind: 'int', value: (c) => c.failed },
  { title: 'Доля зачёта', kind: 'pct', value: passRate },
  { title: 'Незачёт доказан', kind: 'int', value: (c) => c.failed_proven },
  { title: 'Незачёт: недостаточно данных', kind: 'int', value: (c) => c.failed_data },
  { title: 'Не определено', kind: 'int', value: (c) => breakdown(c).undetermined },
  { title: 'Не начались', kind: 'int', value: (c) => c.scheduled },
  { title: 'Сходов', kind: 'int', value: (c) => c.deviations },
  { title: 'Ручных решений', kind: 'int', value: (c) => c.manual_decisions },
];

/** Ячейки счётчиков c для CSV: доля зачёта в процентах с одним знаком после запятой. */
function csvCounts(c: SummaryCounts): (string | number)[] {
  return REPORT_COLUMNS.map((col) => {
    const v = col.value(c);
    return v === null ? '' : col.kind === 'pct' ? Math.round(v * 1000) / 10 : v;
  });
}

/** Заголовки счётчиков CSV. */
const CSV_HEADERS = REPORT_COLUMNS.map((c) => (c.kind === 'pct' ? `${c.title}, %` : c.title));

/** CSV строк сводки s по маршрутам с итоговой строкой. */
export function routesCsv(s: PeriodSummary): string {
  return csvText([['Маршрут', ...CSV_HEADERS], ...s.routes.map((r) => [r.route, ...csvCounts(r)]), ['Итого', ...csvCounts(s.totals)]]);
}

/** CSV строк сводки s по дням: день без ответа сервера - пустые счётчики и пометка. */
export function daysCsv(s: PeriodSummary): string {
  const rows = s.days.map((d) => (d.counts ? [dotDate(d.day), ...csvCounts(d.counts), 'есть'] : [dotDate(d.day), ...CSV_HEADERS.map(() => ''), 'нет ответа сервера']));
  const total = ['Итого', ...csvCounts(s.totals), s.missing.length > 0 ? `нет ответа за ${daysText(s.missing.length)}` : 'есть'];
  return csvText([['Дата', ...CSV_HEADERS, 'Данные'], ...rows, total]);
}

/** Период той же длины, что range, сразу перед ним. */
export function previousRange(range: DayRange): DayRange {
  const n = dayCount(range);
  return { from: addDays(range.from, -n), to: addDays(range.from, -1) };
}

/** Изменение показателя к прошлому периоду; null - сравнить не с чем. */
export function delta(cur: number | null, prev: number | null | undefined): number | null {
  return cur === null || prev === null || prev === undefined ? null : cur - prev;
}

/** Причина «Незачёта» для графика: ключ, подпись, пояснение и число рейсов. */
export interface FailReason {
  key: 'proven' | 'data' | 'config' | 'manual' | 'provisional';
  label: string;
  hint: string;
  count: number;
}

/**
 * Причины «Незачёта» по корзинам сервера: доказан наблюдениями,
 * недостаточно данных, ошибка плана или настройки, решение диспетчера и
 * предварительный незачёт рейса в пути (остаток failed без корзины).
 */
export function failReasons(c: SummaryCounts): FailReason[] {
  const known = c.failed_proven + c.failed_data + c.failed_config + c.failed_manual;
  return [
    { key: 'proven', label: 'Доказан наблюдениями', hint: 'сход, пропуск участка, КП или остановок', count: c.failed_proven },
    { key: 'data', label: 'Недостаточно данных', hint: 'может измениться после досылки данных', count: c.failed_data },
    { key: 'config', label: 'Ошибка плана или настройки', hint: 'причина в плане рейса или правилах', count: c.failed_config },
    { key: 'manual', label: 'Решение диспетчера', hint: 'ручной «Незачёт»', count: c.failed_manual },
    { key: 'provisional', label: 'Рейс в пути', hint: 'предварительный незачёт, итог после завершения', count: Math.max(0, c.failed - known) },
  ];
}

/** Ячейка книги по значению счётчика: число, доля или пустая. */
function bookCell(v: number | null, kind: 'int' | 'pct', total: boolean): XlsxCell {
  if (v === null) {
    return total ? { v: '', s: 'totalText' } : null;
  }
  return { v, s: total ? (kind === 'pct' ? 'totalPct' : 'totalInt') : kind };
}

/** Строка книги: первая ячейка first и счётчики c (null - нет ответа сервера). */
function bookRow(first: XlsxCell, c: SummaryCounts | null, total = false): XlsxCell[] {
  if (!c) {
    return [first, { v: 'нет ответа сервера', s: 'note' }];
  }
  return [first, ...REPORT_COLUMNS.map((col) => bookCell(col.value(c), col.kind, total))];
}

/**
 * Книга Excel сводки s: листы «Итоги» (показатели периода, прошлый
 * период prev и изменение, причины «Незачёта»), «По дням» и «По
 * маршрутам» с закреплённой строкой заголовков, автофильтром и строкой
 * «Итого». generated - когда сформирована, для подписи.
 */
export function summaryBook(s: PeriodSummary, prev: PeriodSummary | null, generated: string): XlsxSheet[] {
  const head = (titles: string[]): XlsxCell[] => titles.map((t) => ({ v: t, s: 'header' }));
  const titles = REPORT_COLUMNS.map((c) => c.title);
  const widths = [14, ...REPORT_COLUMNS.map((c) => Math.max(11, Math.min(18, c.title.length + 2)))];
  const period = `Период: ${rangeLabel(s.range)} (${daysText(dayCount(s.range))})`;
  const note = s.missing.length > 0 ? `Нет ответа сервера за ${daysText(s.missing.length)}: ${s.missing.map(dotDate).join(', ')}; итоги без этих дней.` : 'Данные получены за все дни периода.';
  const kpi: XlsxCell[][] = REPORT_COLUMNS.map((col) => {
    const cur = col.value(s.totals);
    const before = prev ? col.value(prev.totals) : null;
    const d = prev && prev.totals.trips_total > 0 ? delta(cur, before) : null;
    return [{ v: col.title, s: 'label' }, bookCell(cur, col.kind, false), bookCell(before, col.kind, false), bookCell(d, col.kind, false)];
  });
  const failed = s.totals.failed;
  const reasons: XlsxCell[][] = failReasons(s.totals).map((r) => [{ v: r.label }, { v: r.count, s: 'int' }, failed > 0 ? { v: r.count / failed, s: 'pct' } : null, { v: r.hint, s: 'note' }]);
  const summary: XlsxSheet = {
    name: 'Итоги',
    widths: [34, 16, 18, 46],
    rows: [
      [{ v: 'Сводка за период', s: 'title' }],
      [{ v: period }],
      [{ v: prev ? `Прошлый период: ${rangeLabel(prev.range)}` : 'Прошлый период: нет данных', s: 'note' }],
      [{ v: `Сформировано: ${generated}. ${note}`, s: 'note' }],
      [],
      head(['Показатель', 'За период', 'Прошлый период', 'Изменение']),
      ...kpi,
      [],
      head(['Причина «Незачёта»', 'Рейсов', 'Доля незачётов', 'Пояснение']),
      ...reasons,
      [{ v: 'Итого', s: 'totalText' }, { v: failed, s: 'totalInt' }, failed > 0 ? { v: 1, s: 'totalPct' } : { v: '', s: 'totalText' }, { v: '', s: 'totalText' }],
    ],
  };
  const byDay: XlsxSheet = {
    name: 'По дням',
    widths,
    freezeRows: 1,
    filterRow: 1,
    rows: [head(['Дата', ...titles]), ...s.days.map((d) => bookRow({ v: excelDate(d.day), s: 'date' }, d.counts)), bookRow({ v: 'Итого', s: 'totalText' }, s.totals, true)],
  };
  const byRoute: XlsxSheet = {
    name: 'По маршрутам',
    widths,
    freezeRows: 1,
    filterRow: 1,
    rows: [head(['Маршрут', ...titles]), ...s.routes.map((r) => bookRow({ v: r.route }, r)), bookRow({ v: 'Итого', s: 'totalText' }, s.totals, true)],
  };
  return [summary, byDay, byRoute];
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
