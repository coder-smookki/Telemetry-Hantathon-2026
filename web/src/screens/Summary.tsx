/**
 * Сводка за дату для руководителя транспортного предприятия и
 * представителя администрации: сколько рейсов, зачтено, не зачтено, не
 * определено, предварительных, сходов и ручных решений, разбивка по
 * маршрутам. Только просмотр: кнопок, меняющих решения, здесь нет.
 */
import type { ApiClient } from '../api/client';
import type { DaySummary } from '../api/types';
import { useLive, useSession } from '../app/context';
import { navigate } from '../app/router';
import { useAsync } from '../app/useAsync';
import { Card, Empty, ErrorState, Loading, Metric, PageHeader } from '../components/ui';
import { plural, timeZoneLabel } from '../domain/format';
import { fromServerSummary, localDate, percent } from '../domain/summary';

/** Сводка за дату day по GET /api/v1/summary. */
export async function loadSummary(client: ApiClient, day: string, signal: AbortSignal): Promise<DaySummary> {
  return fromServerSummary(await client.summary(day, signal));
}

/** Экран сводки за дату date ("" - сегодня). */
export function SummaryScreen({ date }: { date: string }) {
  const { client, signOut } = useSession();
  const { now } = useLive();
  const day = date || localDate(now);
  const data = useAsync(`summary:${day}`, (signal) => loadSummary(client, day, signal));
  const s = data.data;
  const decided = s ? s.passed + s.failed : 0;
  return (
    <>
      <PageHeader
        title="Сводка за день"
        subtitle="Зачтено и не зачтено, сходы и ручные решения по маршрутам. Только просмотр: решения принимает диспетчер."
        aside={
          <label className="field field--inline">
            <span className="field__label">Дата</span>
            <input
              className="input"
              type="date"
              value={day}
              max={localDate(now)}
              onChange={(e) => {
                if (/^\d{4}-\d{2}-\d{2}$/.test(e.target.value)) {
                  navigate({ name: 'summary', date: e.target.value });
                }
              }}
            />
          </label>
        }
      />
      {data.loading ? <Loading text="Считаем сводку" /> : null}
      {data.error && !s ? <ErrorState error={data.error} onRetry={data.reload} onSignOut={signOut} /> : null}
      {s ? (
        <>
          <div className="metrics metrics--summary" role="group" aria-label="Сводка за день">
            <Metric variant="dark" label="Рейсов" value={s.trips_total} note={`${String(s.provisional)} ещё предварительных`} />
            <Metric variant="accent" label="Не зачтено" value={s.failed} note={`${percent(s.failed, decided)} окончательных решений`} />
            <Metric label="Зачтено" value={s.passed} note={`${percent(s.passed, decided)} окончательных решений`} />
            <Metric label="Не определено" value={s.unknown} note="ждут данных или решения" />
            <Metric
              label="Сходов"
              value={s.deviations}
              note="подтверждённые сходы и объезды по одометру"
            />
            <Metric label="Ручных решений" value={s.manual_decisions} note="зачёт или незачёт диспетчером" />
          </div>
          <Card title="По маршрутам" titleId="summary-routes-title">
            {s.routes.length === 0 ? (
              <Empty title="Рейсов за дату нет" text="Выберите другую дату." icon="trips" />
            ) : (
              <div className="table-wrap">
                <table className="table table--summary">
                  <caption className="sr-only">Сводка по маршрутам</caption>
                  <thead>
                    <tr>
                      <th scope="col">Маршрут</th>
                      <th scope="col">Рейсов</th>
                      <th scope="col">Зачтено</th>
                      <th scope="col">Не зачтено</th>
                      <th scope="col">Не определено</th>
                      <th scope="col">Сходов</th>
                      <th scope="col">Ручных</th>
                      <th scope="col">Доля зачёта</th>
                    </tr>
                  </thead>
                  <tbody>
                    {s.routes.map((r) => {
                      const share = r.passed + r.failed > 0 ? r.passed / (r.passed + r.failed) : 0;
                      return (
                        <tr key={r.route}>
                          <th scope="row">{r.route}</th>
                          <td>{r.trips_total}</td>
                          <td>{r.passed}</td>
                          <td>{r.failed}</td>
                          <td>{r.unknown}</td>
                          <td>{r.deviations}</td>
                          <td>{r.manual_decisions}</td>
                          <td>
                            <span className="share">
                              <span className="share__bar" aria-hidden="true">
                                <span className="share__fill" style={{ width: `${String(Math.round(share * 100))}%` }} />
                              </span>
                              {percent(r.passed, r.passed + r.failed)}
                            </span>
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            )}
            <p className="muted">
              {s.trips_total} {plural(s.trips_total, 'рейс', 'рейса', 'рейсов')} за {s.date.split('-').reverse().join('.')}, время местное ({timeZoneLabel(new Date(now))}).
            </p>
          </Card>
        </>
      ) : null}
    </>
  );
}
