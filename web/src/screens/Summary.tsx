/**
 * Сводка за период для руководителя транспортного предприятия,
 * представителя администрации и диспетчера - дашборд выбранного периода:
 * показатели (рейсов, доля зачёта, зачтено, не зачтено, «Незачёт»
 * доказанный и по недостатку данных, сходов, ручных решений) с изменением
 * к прошлому периоду той же длины; по дням - линия доли зачёта и столбцы
 * рейсов; доля зачёта по маршрутам с худшими маршрутами; причины
 * «Незачёта»; сортируемая таблица маршрутов с мини-столбцами по дням.
 * Сервер считает сводку за один день (GET /api/v1/summary?date=), поэтому
 * экран запрашивает каждый день периода и прошлого периода (не больше 31
 * дня, по четыре запроса одновременно) и складывает счётчики. Выгрузка -
 * книга Excel (.xlsx: «Итоги», «По дням», «По маршрутам») и CSV для
 * русского Excel; «Печать» даёт отчёт A4 в альбомной ориентации. Только
 * просмотр: кнопок, меняющих решения, здесь нет.
 */
import { useState } from 'react';
import '../styles/reports.css';
import { useLive, useSession } from '../app/context';
import { navigate } from '../app/router';
import { useAsync } from '../app/useAsync';
import { DayChart } from '../components/DayChart';
import { Icon } from '../components/Icon';
import { PeriodControl } from '../components/PeriodControl';
import { HBarChart, MiniBars, type HBarRow } from '../components/ReportCharts';
import { SpeedText } from '../components/SpeedText';
import { useToast } from '../components/Toasts';
import { Card, Empty, ErrorState, Loading, Notice, PageHeader } from '../components/ui';
import { formatClock, formatCount, formatShare, plural, timeZoneLabel } from '../domain/format';
import { dayCount, daysText, formatDay, formatDayShort, localDate, periodLabel, rangeError, rangeLabel, resolvePeriod, type DayRange, type PeriodQuery } from '../domain/period';
import { breakdown, daysCsv, delta, failReasons, fromServerSummary, loadPeriodSummary, MAX_SUMMARY_DAYS, passRate, previousRange, routesCsv, summaryBook, type PeriodSummary, type SummaryCounts } from '../domain/summary';
import { XLSX_MIME, xlsxBook } from '../domain/xlsx';

/** Сохраняет содержимое parts файлом name с типом type. */
function downloadBlob(name: string, parts: BlobPart[], type: string): void {
  const url = URL.createObjectURL(new Blob(parts, { type }));
  const a = document.createElement('a');
  a.href = url;
  a.download = name;
  document.body.append(a);
  a.click();
  a.remove();
  window.setTimeout(() => {
    URL.revokeObjectURL(url);
  }, 1000);
}

/** Показатель дашборда: что считает, как форматируется и хорошо ли его рост. */
interface KpiSpec {
  label: string;
  value: (c: SummaryCounts) => number | null;
  share?: boolean;
  upIsGood: boolean | null;
  note: (c: SummaryCounts) => string;
  variant?: 'dark' | 'accent';
}

/** Показатели дашборда по порядку плиток. */
const KPIS: KpiSpec[] = [
  { label: 'Рейсов', value: (c) => c.trips_total, upIsGood: null, variant: 'dark', note: (c) => `предварительно ${formatCount(c.provisional)} · окончательно ${formatCount(c.final)}` },
  { label: 'Доля зачёта', value: passRate, share: true, upIsGood: true, note: (c) => `от ${formatCount(c.passed + c.failed)} ${plural(c.passed + c.failed, 'рейса', 'рейсов', 'рейсов')} с решением` },
  { label: 'Зачтено', value: (c) => c.passed, upIsGood: true, note: (c) => `не определено ${formatCount(breakdown(c).undetermined)} · не начались ${formatCount(c.scheduled)}` },
  { label: 'Не зачтено', value: (c) => c.failed, upIsGood: false, variant: 'accent', note: (c) => (c.passed + c.failed > 0 ? `${formatShare(c.failed / (c.passed + c.failed))} рейсов с решением` : 'решений пока нет') },
  { label: 'Незачёт доказан', value: (c) => c.failed_proven, upIsGood: false, note: () => 'сход, пропуск участка, КП или остановок' },
  { label: 'Незачёт: недостаточно данных', value: (c) => c.failed_data, upIsGood: false, note: () => 'может измениться после досылки данных' },
  { label: 'Сходов', value: (c) => c.deviations, upIsGood: false, note: () => 'подтверждённые сходы и объезды по одометру' },
  { label: 'Ручных решений', value: (c) => c.manual_decisions, upIsGood: null, note: () => 'зачёт или незачёт диспетчером' },
];

/** Текст изменения d показателя: доля - в процентных пунктах, счётчик - в рейсах. */
function deltaText(d: number, share: boolean): string {
  const sign = d > 0 ? '+' : d < 0 ? '-' : '';
  const abs = Math.abs(d);
  return share ? `${sign}${(abs * 100).toLocaleString('ru-RU', { maximumFractionDigits: 1 })} п. п.` : `${sign}${formatCount(abs)}`;
}

/** Плитка показателя k: значение со скоростной сменой цифр и изменение к прошлому периоду prev. */
function KpiTile({ k, cur, prev, prevLabel }: { k: KpiSpec; cur: SummaryCounts; prev: SummaryCounts | null; prevLabel: string }) {
  const v = k.value(cur);
  const text = v === null ? '-' : k.share ? formatShare(v) : formatCount(v);
  const before = prev ? k.value(prev) : null;
  const d = prev && prev.trips_total > 0 ? delta(v, before) : null;
  const tone = d === null || d === 0 || k.upIsGood === null ? 'flat' : d > 0 === k.upIsGood ? 'good' : 'bad';
  const arrow = d === null || d === 0 ? '' : d > 0 ? '▲ ' : '▼ ';
  return (
    <div className={`metric metric--${k.variant ?? 'light'} kpi`}>
      <p className="metric__label">{k.label}</p>
      <p className="metric__value">
        <SpeedText text={text} />
      </p>
      <p className={`kpi__delta kpi__delta--${tone}`}>
        {prev === null ? (
          'прошлый период: нет данных'
        ) : prev.trips_total === 0 ? (
          `к ${prevLabel}: рейсов не было`
        ) : d === null ? (
          `прошлый период: ${before === null ? '-' : k.share ? formatShare(before) : formatCount(before)}`
        ) : d === 0 ? (
          `без изменений к ${prevLabel}`
        ) : (
          <>
            <span aria-hidden="true">{arrow}</span>
            {deltaText(d, k.share === true)} к {prevLabel}
          </>
        )}
      </p>
      <p className="metric__note">{k.note(cur)}</p>
    </div>
  );
}

/** Ячейки счётчиков строки таблицы по дням. */
function DayCells({ c }: { c: SummaryCounts }) {
  const b = breakdown(c);
  const r = passRate(c);
  return (
    <>
      <td>{formatCount(c.trips_total)}</td>
      <td>{formatCount(b.passed)}</td>
      <td>{formatCount(b.failed)}</td>
      <td>{formatCount(b.undetermined)}</td>
      <td>{formatCount(b.notStarted)}</td>
      <td>{formatCount(c.deviations)}</td>
      <td>{formatCount(c.manual_decisions)}</td>
      <td>{r === null ? '-' : formatShare(r)}</td>
    </>
  );
}

/** Таблица по дням: строки дней и итог. */
function DaysTable({ s }: { s: PeriodSummary }) {
  return (
    <div className="table-wrap">
      <table className="table table--summary">
        <caption className="sr-only">Сводка по дням</caption>
        <thead>
          <tr>
            <th scope="col">Дата</th>
            <th scope="col">Рейсов</th>
            <th scope="col">Зачтено</th>
            <th scope="col">Не зачтено</th>
            <th scope="col">Не определено</th>
            <th scope="col">Не начались</th>
            <th scope="col">Сходов</th>
            <th scope="col">Ручных</th>
            <th scope="col">Доля зачёта</th>
          </tr>
        </thead>
        <tbody>
          {s.days.map((d) => (
            <tr key={d.day}>
              <th scope="row">{formatDay(d.day)}</th>
              {d.counts ? (
                <DayCells c={d.counts} />
              ) : (
                <td colSpan={8} className="muted">
                  нет ответа сервера
                </td>
              )}
            </tr>
          ))}
        </tbody>
        <tfoot>
          <tr>
            <th scope="row">Итого</th>
            <DayCells c={s.totals} />
          </tr>
        </tfoot>
      </table>
    </div>
  );
}

/** Колонка сортировки таблицы маршрутов. */
type SortKey = 'route' | 'trips' | 'rate' | 'failed' | 'deviations' | 'manual';

/** Значение строки r для сортировки по key. */
function sortValue(r: SummaryCounts & { route: string }, key: SortKey): number | string {
  switch (key) {
    case 'route':
      return r.route;
    case 'trips':
      return r.trips_total;
    case 'rate':
      return passRate(r) ?? -1;
    case 'failed':
      return r.failed;
    case 'deviations':
      return r.deviations;
    case 'manual':
      return r.manual_decisions;
  }
}

/** Заголовки таблицы маршрутов: ключ сортировки и подпись. */
const ROUTE_COLUMNS: { key: SortKey; label: string }[] = [
  { key: 'route', label: 'Маршрут' },
  { key: 'trips', label: 'Рейсов' },
  { key: 'rate', label: 'Доля зачёта' },
  { key: 'failed', label: 'Не зачтено' },
  { key: 'deviations', label: 'Сходов' },
  { key: 'manual', label: 'Ручных' },
];

/** Сортируемая таблица маршрутов сводки s с долей зачёта и мини-столбцами по дням. */
function RoutesTable({ s, single }: { s: PeriodSummary; single: boolean }) {
  const [sort, setSort] = useState<{ key: SortKey; dir: 1 | -1 }>({ key: 'route', dir: 1 });
  const overall = passRate(s.totals);
  const rows = [...s.routes].sort((a, b) => {
    const x = sortValue(a, sort.key);
    const y = sortValue(b, sort.key);
    const c = typeof x === 'string' && typeof y === 'string' ? x.localeCompare(y, 'ru', { numeric: true }) : Number(x) - Number(y);
    return c * sort.dir || a.route.localeCompare(b.route, 'ru', { numeric: true });
  });
  return (
    <div className="table-wrap">
      <table className="table table--summary table--routes">
        <caption className="sr-only">Сводка по маршрутам. Заголовки колонок меняют порядок строк.</caption>
        <thead>
          <tr>
            {ROUTE_COLUMNS.map((c) => (
              <th key={c.key} scope="col" aria-sort={sort.key === c.key ? (sort.dir === 1 ? 'ascending' : 'descending') : 'none'}>
                <button
                  type="button"
                  className="sort-btn"
                  onClick={() => {
                    setSort((cur) => (cur.key === c.key ? { key: c.key, dir: cur.dir === 1 ? -1 : 1 } : { key: c.key, dir: c.key === 'route' ? 1 : -1 }));
                  }}
                >
                  {c.label}
                  <span className="sort-btn__mark" aria-hidden="true">
                    {sort.key === c.key ? (sort.dir === 1 ? '↑' : '↓') : '↕'}
                  </span>
                </button>
              </th>
            ))}
            {!single ? <th scope="col">По дням</th> : null}
          </tr>
        </thead>
        <tbody>
          {rows.map((r) => {
            const rate = passRate(r);
            const low = rate !== null && overall !== null && rate < overall;
            const series = (s.routeDays[r.route] ?? []).map((c) => (c ? passRate(c) : null));
            return (
              <tr key={r.route}>
                <th scope="row">№ {r.route}</th>
                <td>{formatCount(r.trips_total)}</td>
                <td>
                  <span className={`share ${low ? 'share--low' : ''}`}>
                    {rate !== null ? (
                      <span className="share__bar" aria-hidden="true">
                        <span className="share__fill" style={{ width: `${(rate * 100).toFixed(1)}%` }} />
                      </span>
                    ) : null}
                    {rate === null ? '-' : formatShare(rate)}
                  </span>
                </td>
                <td>{formatCount(r.failed)}</td>
                <td>{formatCount(r.deviations)}</td>
                <td>{formatCount(r.manual_decisions)}</td>
                {!single ? (
                  <td>
                    <MiniBars values={series} low={overall} label={`Доля зачёта маршрута ${r.route} по дням: ${series.map((v) => (v === null ? 'нет решений' : formatShare(v))).join(', ')}`} />
                  </td>
                ) : null}
              </tr>
            );
          })}
        </tbody>
        {s.routes.length > 1 ? (
          <tfoot>
            <tr>
              <th scope="row">Итого</th>
              <td>{formatCount(s.totals.trips_total)}</td>
              <td>{overall === null ? '-' : formatShare(overall)}</td>
              <td>{formatCount(s.totals.failed)}</td>
              <td>{formatCount(s.totals.deviations)}</td>
              <td>{formatCount(s.totals.manual_decisions)}</td>
              {!single ? <td /> : null}
            </tr>
          </tfoot>
        ) : null}
      </table>
    </div>
  );
}

/** Строки графика доли зачёта по маршрутам: от худшей доли к лучшей, маршруты ниже доли по парку выделены. */
function routeRateRows(s: PeriodSummary): HBarRow[] {
  const overall = passRate(s.totals);
  const ranked = s.routes
    .map((r) => ({ r, rate: passRate(r) }))
    .filter((x): x is { r: (typeof s.routes)[number]; rate: number } => x.rate !== null)
    .sort((a, b) => a.rate - b.rate || b.r.failed - a.r.failed);
  return ranked.map(({ r, rate }) => {
    const worst = overall !== null && rate < overall;
    return {
      key: r.route,
      label: `№ ${r.route}`,
      value: rate,
      valueText: formatShare(rate),
      tone: worst ? 'fail' : 'pass',
      ...(worst ? { flag: 'ниже среднего' } : {}),
      tip: [`зачтено ${formatCount(r.passed)} из ${formatCount(r.passed + r.failed)} с решением`, `не зачтено ${formatCount(r.failed)} · сходов ${formatCount(r.deviations)}`, `всего рейсов ${formatCount(r.trips_total)}`],
    };
  });
}

/** Строки графика причин «Незачёта»: длина - доля от всех незачётов. */
function reasonRows(c: SummaryCounts): HBarRow[] {
  const failed = c.failed;
  return failReasons(c)
    .filter((r) => r.count > 0 || r.key === 'proven' || r.key === 'data')
    .map((r) => ({
      key: r.key,
      label: r.label,
      value: failed > 0 ? r.count / failed : 0,
      valueText: formatCount(r.count),
      tone: r.key === 'proven' ? 'fail' : r.key === 'data' ? 'neutral' : 'muted',
      tip: [`${formatCount(r.count)} ${plural(r.count, 'рейс', 'рейса', 'рейсов')} · ${failed > 0 ? formatShare(r.count / failed) : '0 %'} незачётов`, r.hint],
    }));
}

/** Короткая подпись периода r: "22.11-28.11" или день. */
function rangeShort(r: DayRange): string {
  return r.from === r.to ? formatDayShort(r.from) : `${formatDayShort(r.from)}-${formatDayShort(r.to)}`;
}

/** Экран сводки за период из адреса query (по умолчанию - сегодня). */
export function SummaryScreen({ query }: { query: PeriodQuery }) {
  const { client, signOut } = useSession();
  const { now } = useLive();
  const today = localDate(now);
  const period = resolvePeriod(query, today);
  const range = period.range ?? { from: today, to: today };
  const tooLong = rangeError(range, { maxDays: MAX_SUMMARY_DAYS });
  const key = tooLong ? 'summary:too-long' : `summary:${range.from}:${range.to}`;
  const prevRange = previousRange(range);
  const [progress, setProgress] = useState<{ key: string; done: number; total: number } | null>(null);
  const notify = useToast();
  const fetchDay = (day: string, sig?: AbortSignal) => client.summary(day, sig).then(fromServerSummary);
  const data = useAsync(key, (signal) =>
    tooLong
      ? Promise.resolve(null)
      : loadPeriodSummary(range, fetchDay, signal, (done, total) => {
          setProgress({ key, done, total });
        }),
  );
  const prevData = useAsync(tooLong ? 'summary-prev:none' : `summary-prev:${prevRange.from}:${prevRange.to}`, (signal) => (tooLong ? Promise.resolve(null) : loadPeriodSummary(prevRange, fetchDay, signal)));
  const s = data.data;
  const prev = prevData.data;
  const single = range.from === range.to;
  const days = dayCount(range);
  const t = s?.totals;
  const step = progress?.key === key && progress.total > 1 ? progress : null;
  const tz = timeZoneLabel(new Date(now));
  const prevLabel = rangeShort(prevRange);
  const generated = new Date(now).toLocaleString('ru-RU', { dateStyle: 'short', timeStyle: 'short' });
  const save = (kind: 'xlsx' | 'days' | 'routes') => {
    if (!s) {
      return;
    }
    const base = `${range.from}-${range.to}`;
    try {
      if (kind === 'xlsx') {
        const name = `Сводка-${base}.xlsx`;
        downloadBlob(name, [xlsxBook(summaryBook(s, prev, `${generated} (${tz})`)) as BlobPart], XLSX_MIME);
        notify.success('Файл Excel сформирован', { text: `${name}: листы «Итоги», «По дням» и «По маршрутам».` });
        return;
      }
      const name = kind === 'days' ? `Сводка-по-дням-${base}.csv` : `Сводка-по-маршрутам-${base}.csv`;
      downloadBlob(name, ['﻿', kind === 'days' ? daysCsv(s) : routesCsv(s)], 'text/csv;charset=utf-8');
      notify.success('Файл CSV сформирован', { text: name });
    } catch {
      notify.error('Не удалось сформировать файл', { text: 'Повторите выгрузку.' });
    }
  };
  const overall = t ? passRate(t) : null;
  const rateRows = s ? routeRateRows(s) : [];
  return (
    <div className="report-dash">
      <PageHeader
        title={single ? 'Сводка за день' : 'Сводка за период'}
        subtitle="Зачтено и не зачтено, причины незачёта, сходы и ручные решения по маршрутам. Только просмотр: решения принимает диспетчер."
        aside={
          <div className="row report-dash__actions">
            <button type="button" className="btn btn--outline" onClick={data.reload} disabled={data.loading || data.refreshing || tooLong !== null}>
              <Icon name="refresh" size={18} />
              {data.refreshing ? 'Обновляем...' : 'Обновить'}
            </button>
            <button
              type="button"
              className="btn btn--outline"
              disabled={!s}
              onClick={() => {
                window.print();
              }}
            >
              Печать
            </button>
          </div>
        }
      />
      <div className="toolbar" role="group" aria-label="Период сводки">
        <PeriodControl
          period={period}
          today={today}
          max={today}
          maxDays={MAX_SUMMARY_DAYS}
          onChange={(q) => {
            navigate({ name: 'summary', query: q });
          }}
        />
        <p className="muted">
          {periodLabel(period)} · {daysText(days)}
          {data.loadedAt ? ` · данные на ${formatClock(new Date(data.loadedAt).toISOString())}` : ''}
        </p>
      </div>
      <p className="report-dash__print-meta">
        {rangeLabel(range)} · {daysText(days)} · сравнение с {rangeLabel(prevRange)} · сформировано {generated} ({tz})
      </p>
      {tooLong ? (
        <Notice tone="warn">
          Период {rangeLabel(range)} длиннее {MAX_SUMMARY_DAYS} {plural(MAX_SUMMARY_DAYS, 'дня', 'дней', 'дней')}: сервер считает сводку по одному дню, поэтому за раз показываем не больше {MAX_SUMMARY_DAYS} {plural(MAX_SUMMARY_DAYS, 'дня', 'дней', 'дней')}. Выберите период короче.
        </Notice>
      ) : null}
      {data.loading ? <Loading text={step ? `Считаем сводку: ${String(step.done)} из ${String(step.total)} ${plural(step.total, 'дня', 'дней', 'дней')}` : 'Считаем сводку'} /> : null}
      {data.error && !s ? <ErrorState error={data.error} onRetry={data.reload} onSignOut={signOut} /> : null}
      {s && t ? (
        <div className={`stack ${data.refreshing ? 'is-refreshing' : ''}`} aria-busy={data.refreshing}>
          {s.missing.length > 0 ? (
            <Notice tone="warn">
              Нет ответа сервера за {daysText(s.missing.length)} из {days}: {s.missing.map(formatDayShort).join(', ')}. Итоги посчитаны без этих дней.{' '}
              <button type="button" className="link-btn" onClick={data.reload} disabled={data.refreshing}>
                Повторить запрос
              </button>
            </Notice>
          ) : null}
          <div className="export-bar" role="group" aria-label="Выгрузка сводки">
            <span className="export-bar__label">Скачать</span>
            <button
              type="button"
              className="btn btn--primary btn--sm"
              onClick={() => {
                save('xlsx');
              }}
            >
              <Icon name="download" size={18} />
              Excel (.xlsx)
            </button>
            {!single ? (
              <button
                type="button"
                className="btn btn--outline btn--sm"
                onClick={() => {
                  save('days');
                }}
              >
                CSV по дням
              </button>
            ) : null}
            {s.routes.length > 0 ? (
              <button
                type="button"
                className="btn btn--outline btn--sm"
                onClick={() => {
                  save('routes');
                }}
              >
                CSV по маршрутам
              </button>
            ) : null}
          </div>
          <div className="stack stack--tight">
            <div className="metrics kpis" role="group" aria-label={single ? 'Сводка за день' : 'Сводка за период'}>
              {KPIS.map((k) => (
                <KpiTile key={k.label} k={k} cur={t} prev={prevData.loading ? null : prev ? prev.totals : null} prevLabel={prevLabel} />
              ))}
            </div>
            <p className="caption">
              Изменение - к прошлому периоду той же длины ({rangeLabel(prevRange)}){prevData.loading ? ', считаем' : ''}. Доля зачёта - зачтено от рейсов с решением; у рейсов в пути решения предварительные. Не определено - рейс начался, но итога пока нет.
            </p>
          </div>
          {!single ? (
            <Card title="По дням" titleId="summary-days-title" className="report-card">
              <DayChart days={s.days} />
              <details className="disclosure">
                <summary>Таблица по дням</summary>
                <DaysTable s={s} />
              </details>
            </Card>
          ) : null}
          <div className="report-grid">
            <Card title="Доля зачёта по маршрутам" titleId="summary-rate-title" className="report-card">
              {rateRows.length === 0 ? (
                <p className="muted">Решений по маршрутам за период пока нет.</p>
              ) : (
                <>
                  <HBarChart rows={rateRows} label="Доля зачёта по маршрутам, от худшей к лучшей" mark={overall} markLabel={`по парку ${overall === null ? '-' : formatShare(overall)}`} />
                  <p className="caption">От худшей доли к лучшей; красным - маршруты ниже доли по парку (вертикальная линия).</p>
                </>
              )}
            </Card>
            <Card title={`Причины «Незачёта» · ${formatCount(t.failed)}`} titleId="summary-reasons-title" className="report-card">
              {t.failed === 0 ? (
                <p className="muted">Незачётов за период нет.</p>
              ) : (
                <>
                  <HBarChart rows={reasonRows(t)} label="Причины незачёта: число рейсов и доля от всех незачётов" />
                  <p className="caption">Длина столбца - доля от всех незачётов периода, число - рейсы.</p>
                </>
              )}
            </Card>
          </div>
          <Card title="По маршрутам" titleId="summary-routes-title" className="report-card">
            {s.routes.length === 0 ? <Empty title={single ? 'Рейсов за дату нет' : 'Рейсов за период нет'} text="Выберите другой период." icon="trips" /> : <RoutesTable s={s} single={single} />}
            <p className="muted">
              {formatCount(t.trips_total)} {plural(t.trips_total, 'рейс', 'рейса', 'рейсов')} за {rangeLabel(range)}
              {s.missing.length > 0 ? ' (дни без ответа сервера не учтены)' : ''}, время местное ({tz}).
            </p>
          </Card>
        </div>
      ) : null}
    </div>
  );
}
