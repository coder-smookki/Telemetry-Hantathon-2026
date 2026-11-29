/**
 * Прогноз прибытия по рейсу в пути (D15): следующая остановка и время до
 * неё, отклонение от графика с окном допуска, риск выхода за окно (не
 * оценивается без откалиброванной модели), график отклонения по
 * остановкам и строки «план, факт или прогноз». Модель ETA не подключена:
 * прогноз - плановое время плюс отклонение на последней пройденной
 * остановке, и интерфейс прямо об этом говорит. Прогноз не влияет на
 * решение по рейсу.
 */
import type { StopVisit, TripCard } from '../api/types';
import { useLive, useSession } from '../app/context';
import { usePattern } from '../app/data';
import { formatRoute, tripRoute } from '../app/router';
import { useAsync } from '../app/useAsync';
import { usePolicy } from '../components/TripParts';
import { Badge, Card, ErrorState, Loading, Metric, PageHeader } from '../components/ui';
import { formatAgo, formatTime, formatWindow, timeZoneLabel } from '../domain/format';
import { deltaMinutes, routeLabel, stopNumber, terminals } from '../domain/trip';

/** Прогноз по остановкам: отклонение последней пройденной и прогноз для остальных. */
export function etaPlan(stops: StopVisit[]): { delayS: number; rows: { s: StopVisit; etaMs: number | null; delayS: number | null }[] } {
  const visited = stops.filter((s) => s.actual_time && s.delta_s !== undefined);
  const delayS = visited.at(-1)?.delta_s ?? 0;
  return {
    delayS,
    rows: stops.map((s) => {
      if (s.actual_time) {
        return { s, etaMs: Date.parse(s.actual_time), delayS: s.delta_s ?? null };
      }
      const planned = s.planned_time ? Date.parse(s.planned_time) : NaN;
      return { s, etaMs: Number.isNaN(planned) ? null : planned + delayS * 1000, delayS: Number.isNaN(planned) ? null : delayS };
    }),
  };
}

/** График отклонения от графика по остановкам: факт сплошной линией, прогноз пунктиром. */
function DelayChart({ rows }: { rows: ReturnType<typeof etaPlan>['rows'] }) {
  const pts = rows.map((r, i) => ({ i, d: r.delayS, done: Boolean(r.s.actual_time) })).filter((p): p is { i: number; d: number; done: boolean } => p.d !== null);
  if (pts.length < 2) {
    return null;
  }
  const w = 600;
  const h = 140;
  const max = Math.max(60, ...pts.map((p) => Math.abs(p.d)));
  const x = (i: number) => 10 + (i / Math.max(1, rows.length - 1)) * (w - 20);
  const y = (d: number) => h / 2 - (d / max) * (h / 2 - 12);
  const line = (list: typeof pts) => list.map((p) => `${x(p.i).toFixed(1)},${y(p.d).toFixed(1)}`).join(' ');
  const done = pts.filter((p) => p.done);
  const last = done.at(-1);
  const future = [...(last ? [last] : []), ...pts.filter((p) => !p.done)];
  const first = rows[0]?.s;
  const mid = rows[Math.floor(rows.length / 2)]?.s;
  const end = rows.at(-1)?.s;
  return (
    <>
      <svg className="eta-chart" viewBox={`0 0 ${String(w)} ${String(h)}`} role="img" aria-label="Отклонение от графика по остановкам">
        {[0.25, 0.5, 0.75].map((f) => (
          <line key={f} x1="0" x2={w} y1={h * f} y2={h * f} stroke="#E4E4E0" />
        ))}
        <polyline points={line(done)} fill="none" stroke="#ED1C24" strokeWidth="2.5" />
        <polyline points={line(future)} fill="none" stroke="#ED1C24" strokeWidth="2.5" strokeDasharray="6 5" />
      </svg>
      <div className="row row--between caption">
        <span>{first ? `${stopNumber(first.seq)} ${first.name}` : ''}</span>
        <span>{mid ? `${stopNumber(mid.seq)} ${mid.name}` : ''}</span>
        <span>{end ? `${stopNumber(end.seq)} ${end.name}` : ''}</span>
      </div>
      <p className="caption">Ось X - остановки, ось Y - отклонение от графика; сплошная линия - факт, пунктир - прогноз, середина - по графику.</p>
    </>
  );
}

/** Экран прогноза прибытия по рейсу tripId. */
export function EtaScreen({ tripId }: { tripId: string }) {
  const { client, signOut } = useSession();
  const { now } = useLive();
  const card = useAsync(`trip:${tripId}`, (signal) => client.trip(tripId, signal));
  const pattern = usePattern(card.data?.pattern_id ?? '');
  const policy = usePolicy();
  if (card.loading) {
    return <Loading text="Загружаем рейс" />;
  }
  if (!card.data) {
    return card.error ? <ErrorState error={card.error} onRetry={card.reload} onSignOut={signOut} /> : null;
  }
  const c: TripCard = card.data;
  const stops = c.verdict.stops ?? [];
  const plan = etaPlan(stops);
  const next = plan.rows.find((r) => !r.s.actual_time && r.etaMs !== null);
  const start = stops[0]?.planned_time ?? '';
  const end = stops.at(-1)?.planned_time ?? '';
  const lateS = policy?.late_tolerance_s ?? 900;
  const inWindow = plan.delayS <= lateS && plan.delayS >= -(policy?.early_tolerance_s ?? 600);
  const minutes = next?.etaMs ? Math.max(0, Math.round((next.etaMs - now) / 60_000)) : null;
  const spread = Math.max(60_000, Math.abs(plan.delayS) * 250);
  return (
    <>
      <PageHeader
        title={`Прогноз прибытия · ${c.vehicle_id}`}
        subtitle={`Рейс ${formatWindow(start, end)} · ${routeLabel(pattern, c.pattern_id)}${terminals(pattern) ? ` · ${terminals(pattern)}` : ''} · данные на ${c.last_event_time ? formatTime(c.last_event_time).slice(0, 5) : '...'} (${timeZoneLabel(new Date(now))})`}
        aside={
          <a className="btn btn--outline" href={formatRoute(tripRoute(tripId, 'replay'))}>
            Открыть повтор
          </a>
        }
      />
      <div className="metrics metrics--eta">
        <Metric variant="dark" label="Следующая остановка" value={c.lifecycle !== 'IN_PROGRESS' ? 'нет' : minutes === null ? '-' : `≈ ${String(minutes)} мин`} note={next ? `${stopNumber(next.s.seq)} ${next.s.name} · прогноз ${formatTime(new Date(next.etaMs ?? 0).toISOString()).slice(0, 5)} (${formatTime(new Date((next.etaMs ?? 0) - spread).toISOString()).slice(0, 5)}-${formatTime(new Date((next.etaMs ?? 0) + spread).toISOString()).slice(0, 5)})` : 'рейс завершён или все остановки пройдены'} />
        <Metric label="Отклонение от графика" value={deltaMinutes(plan.delayS) || '0 мин'} note={inWindow ? `в допуске (окно до +${String(Math.round(lateS / 60))} мин)` : 'вне окна допуска'} />
        <Metric label="Риск выхода за окно" value="Не оценивается" note="нет откалиброванной модели" />
      </div>
      <div className="grid-main">
        <Card title="Прогноз по остановкам" titleId="eta-title">
          <DelayChart rows={plan.rows} />
          <ul className="stops">
            {plan.rows.map((r) => (
              <li key={`${String(r.s.seq)}-${r.s.stop_id}`} className="stop">
                <span className={`stop__num ${r.s.actual_time ? (r.s.status === 'ON_TIME' ? '' : 'stop__num--fail') : 'stop__num--neutral stop__num--dashed'}`}>{stopNumber(r.s.seq)}</span>
                <span className="stop__body">
                  <span className="stop__title">{r.s.name}</span>
                  <span className="stop__meta">
                    План {r.s.planned_time ? formatTime(r.s.planned_time).slice(0, 5) : '-'}
                    {r.s.actual_time ? ` · факт ${formatTime(r.s.actual_time)} · ${deltaMinutes(r.s.delta_s)}` : r.etaMs ? ` · прогноз ${formatTime(new Date(r.etaMs).toISOString()).slice(0, 5)} (${deltaMinutes(r.delayS ?? 0)})` : ''}
                  </span>
                </span>
                <span className={`stop__status ${r.s.actual_time ? (r.s.status === 'ON_TIME' ? 'stop__status--pass' : 'stop__status--fail') : ''}`}>{r.s.actual_time ? (r.s.status === 'ON_TIME' ? `Вовремя · ${deltaMinutes(r.s.delta_s)}` : 'Вне окна') : 'Ожидается'}</span>
              </li>
            ))}
          </ul>
        </Card>
        <Card title="Источник прогноза" titleId="source-title">
          <Badge>Без модели · отклонение от графика</Badge>
          <p className="prose">Модель прогноза не подключена. Показана оценка: плановое время плюс отклонение на последней пройденной остановке. Прогноз не влияет на зачёт.</p>
          <dl className="facts">
            <div>
              <dt>Обновлено</dt>
              <dd>
                {c.last_received_at ? `${formatTime(c.last_received_at)} · ${formatAgo(c.last_received_at, new Date(now))}` : 'нет данных'}
              </dd>
            </div>
            <div>
              <dt>Рейс</dt>
              <dd>
                {formatWindow(start, end)} · {routeLabel(pattern, c.pattern_id)} · {c.vehicle_id}
              </dd>
            </div>
          </dl>
          <a className="btn btn--primary btn--block" href={formatRoute(tripRoute(tripId))}>
            Открыть рейс
          </a>
        </Card>
      </div>
    </>
  );
}
