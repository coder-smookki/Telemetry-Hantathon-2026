/**
 * Сводка за период для руководителя транспортного предприятия,
 * представителя администрации и диспетчера: сколько рейсов, зачтено, не
 * зачтено, не определено, не начались, сходов и ручных решений, разбивка
 * по маршрутам и, для периода длиннее дня, по дням (график и таблица).
 * Сервер считает сводку за один день (GET /api/v1/summary?date=), поэтому
 * экран запрашивает каждый день периода (не больше 31 дня, по четыре
 * запроса одновременно), складывает счётчики и перечисляет дни без ответа.
 * Таблицы по маршрутам и по дням выгружаются в CSV; итог выгрузки -
 * одна строка состояния экрана (setExported), чтобы при сборке её можно
 * было заменить всплывающим уведомлением. Только просмотр: кнопок,
 * меняющих решения, здесь нет.
 */
import { useState } from 'react';
import { useLive, useSession } from '../app/context';
import { navigate } from '../app/router';
import { useAsync } from '../app/useAsync';
import { DayChart } from '../components/DayChart';
import { Icon } from '../components/Icon';
import { PeriodControl } from '../components/PeriodControl';
import { ActionStatus, Card, Empty, ErrorState, Loading, Metric, Notice, PageHeader } from '../components/ui';
import { formatClock, plural, timeZoneLabel } from '../domain/format';
import { dayCount, daysText, formatDay, formatDayShort, localDate, periodLabel, rangeError, rangeLabel, resolvePeriod, type PeriodQuery } from '../domain/period';
import { breakdown, daysCsv, decidedShare, fromServerSummary, loadPeriodSummary, MAX_SUMMARY_DAYS, percent, routesCsv, type SummaryCounts } from '../domain/summary';

/** Сохраняет текст text файлом name (CSV с меткой UTF-8 для Excel). */
function downloadCsv(name: string, text: string): void {
  const url = URL.createObjectURL(new Blob(['\ufeff', text], { type: 'text/csv;charset=utf-8' }));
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

/** Ячейки счётчиков строки таблицы: разбивка без пересечений и доля зачёта от рейсов с решением. */
function CountCells({ c }: { c: SummaryCounts }) {
  const b = breakdown(c);
  return (
    <>
      <td>{c.trips_total}</td>
      <td>{b.passed}</td>
      <td>{b.failed}</td>
      <td>{b.undetermined}</td>
      <td>{b.notStarted}</td>
      <td>{c.deviations}</td>
      <td>{c.manual_decisions}</td>
      <td>
        <span className="share">
          {b.decided > 0 ? (
            <span className="share__bar" aria-hidden="true">
              <span className="share__fill" style={{ width: `${String(Math.round((b.passed / b.decided) * 100))}%` }} />
            </span>
          ) : null}
          {percent(b.passed, b.decided)}
        </span>
      </td>
    </>
  );
}

/** Строка таблицы сводки: ключ, подпись и счётчики (null - сервер не ответил за этот день). */
interface CountsRow {
  key: string;
  label: string;
  counts: SummaryCounts | null;
}

/** Таблица счётчиков: первая колонка first, строки rows и, если задан, итог total. */
function CountsTable({ caption, first, rows, total }: { caption: string; first: string; rows: CountsRow[]; total?: SummaryCounts | undefined }) {
  return (
    <div className="table-wrap">
      <table className="table table--summary">
        <caption className="sr-only">{caption}</caption>
        <thead>
          <tr>
            <th scope="col">{first}</th>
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
          {rows.map((r) => (
            <tr key={r.key}>
              <th scope="row">{r.label}</th>
              {r.counts ? (
                <CountCells c={r.counts} />
              ) : (
                <td colSpan={8} className="muted">
                  нет ответа сервера
                </td>
              )}
            </tr>
          ))}
        </tbody>
        {total ? (
          <tfoot>
            <tr>
              <th scope="row">Итого</th>
              <CountCells c={total} />
            </tr>
          </tfoot>
        ) : null}
      </table>
    </div>
  );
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
  const [progress, setProgress] = useState<{ key: string; done: number; total: number } | null>(null);
  const [exported, setExported] = useState<{ key: string; tone: 'pass' | 'fail'; text: string } | null>(null);
  const data = useAsync(key, (signal) =>
    tooLong
      ? Promise.resolve(null)
      : loadPeriodSummary(
          range,
          (day, s) => client.summary(day, s).then(fromServerSummary),
          signal,
          (done, total) => {
            setProgress({ key, done, total });
          },
        ),
  );
  const s = data.data;
  const single = range.from === range.to;
  const days = dayCount(range);
  const t = s?.totals;
  const b = t ? breakdown(t) : null;
  const step = progress?.key === key && progress.total > 1 ? progress : null;
  const tz = timeZoneLabel(new Date(now));
  const exportCsv = (name: string, text: string) => {
    try {
      downloadCsv(name, text);
      setExported({ key, tone: 'pass', text: `Сформирован файл ${name}` });
    } catch {
      setExported({ key, tone: 'fail', text: 'Не удалось сформировать файл CSV. Повторите выгрузку.' });
    }
  };
  return (
    <>
      <PageHeader
        title={single ? 'Сводка за день' : 'Сводка за период'}
        subtitle="Зачтено и не зачтено, сходы и ручные решения по маршрутам. Только просмотр: решения принимает диспетчер."
        aside={
          <button type="button" className="btn btn--outline" onClick={data.reload} disabled={data.loading || data.refreshing || tooLong !== null}>
            <Icon name="refresh" size={18} />
            {data.refreshing ? 'Обновляем...' : 'Обновить'}
          </button>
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
      <ActionStatus status={exported?.key === key ? exported : null} />
      {tooLong ? (
        <Notice tone="warn">
          Период {rangeLabel(range)} длиннее {MAX_SUMMARY_DAYS} {plural(MAX_SUMMARY_DAYS, 'дня', 'дней', 'дней')}: сервер считает сводку по одному дню, поэтому за раз показываем не больше {MAX_SUMMARY_DAYS} {plural(MAX_SUMMARY_DAYS, 'дня', 'дней', 'дней')}. Выберите период короче.
        </Notice>
      ) : null}
      {data.loading ? <Loading text={step ? `Считаем сводку: ${String(step.done)} из ${String(step.total)} ${plural(step.total, 'дня', 'дней', 'дней')}` : 'Считаем сводку'} /> : null}
      {data.error && !s ? <ErrorState error={data.error} onRetry={data.reload} onSignOut={signOut} /> : null}
      {s && t && b ? (
        <div className={`stack ${data.refreshing ? 'is-refreshing' : ''}`} aria-busy={data.refreshing}>
          {s.missing.length > 0 ? (
            <Notice tone="warn">
              Нет ответа сервера за {daysText(s.missing.length)} из {days}: {s.missing.map(formatDayShort).join(', ')}. Итоги посчитаны без этих дней.{' '}
              <button type="button" className="link-btn" onClick={data.reload} disabled={data.refreshing}>
                Повторить запрос
              </button>
            </Notice>
          ) : null}
          <div className="stack stack--tight">
            <div className="metrics metrics--summary" role="group" aria-label={single ? 'Сводка за день' : 'Сводка за период'}>
              <Metric variant="dark" label="Рейсов" value={t.trips_total} note={`предварительно: ${String(t.provisional)} · окончательно: ${String(t.final)}`} />
              <Metric variant="accent" label="Не зачтено" value={b.failed} note={decidedShare(b.failed, b.decided)} />
              <Metric label="Зачтено" value={b.passed} note={decidedShare(b.passed, b.decided)} />
              <Metric label="Не определено" value={b.undetermined} note="рейс начался, итога пока нет" />
              <Metric label="Не начались" value={b.notStarted} note="по рейсу ещё нет ни одной оценки" />
              <Metric label="Сходов" value={t.deviations} note="подтверждённые сходы и объезды по одометру" />
              <Metric label="Ручных решений" value={t.manual_decisions} note="зачёт или незачёт диспетчером" />
            </div>
            <p className="caption">
              Зачтено и не зачтено - последние решения по рейсам, у рейсов в пути они предварительные; окончательное решение выносится после завершения рейса. Не определено - рейс начался, но итога пока нет. Не начались - рейсы плана без единой оценки.
            </p>
          </div>
          {!single ? (
            <Card
              title="По дням"
              titleId="summary-days-title"
              action={
                <button
                  type="button"
                  className="btn btn--outline btn--sm"
                  onClick={() => {
                    exportCsv(`Сводка-по-дням-${range.from}-${range.to}.csv`, daysCsv(s));
                  }}
                >
                  <Icon name="download" size={18} />
                  CSV по дням
                </button>
              }
            >
              <DayChart days={s.days} />
              <details className="disclosure">
                <summary>Таблица по дням</summary>
                <CountsTable caption="Сводка по дням" first="Дата" rows={s.days.map((d) => ({ key: d.day, label: formatDay(d.day), counts: d.counts }))} total={t} />
              </details>
            </Card>
          ) : null}
          <Card
            title="По маршрутам"
            titleId="summary-routes-title"
            action={
              s.routes.length > 0 ? (
                <button
                  type="button"
                  className="btn btn--outline btn--sm"
                  onClick={() => {
                    exportCsv(`Сводка-по-маршрутам-${range.from}-${range.to}.csv`, routesCsv(s));
                  }}
                >
                  <Icon name="download" size={18} />
                  CSV по маршрутам
                </button>
              ) : null
            }
          >
            {s.routes.length === 0 ? (
              <Empty title={single ? 'Рейсов за дату нет' : 'Рейсов за период нет'} text="Выберите другой период." icon="trips" />
            ) : (
              <CountsTable caption="Сводка по маршрутам" first="Маршрут" rows={s.routes.map((r) => ({ key: r.route, label: r.route, counts: r }))} total={s.routes.length > 1 ? t : undefined} />
            )}
            <p className="muted">
              {t.trips_total} {plural(t.trips_total, 'рейс', 'рейса', 'рейсов')} за {rangeLabel(range)}
              {s.missing.length > 0 ? ' (дни без ответа сервера не учтены)' : ''}, время местное ({tz}).
            </p>
          </Card>
        </div>
      ) : null}
    </>
  );
}
