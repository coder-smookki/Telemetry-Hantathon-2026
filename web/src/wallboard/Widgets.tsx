/**
 * Виджеты табло диспетчерской: показатели, графики, списки, карта сети и
 * часы. Данные берутся из потока изменений, кэша вариантов маршрутов и
 * карточек рейсов; очередь событий и зоны помех читаются из API с
 * повтором раз в 30 и 60 с. Если сервер не знает маршрута (404 NOT_FOUND:
 * расширение контракта не реализовано), виджет показывает понятное пустое
 * состояние, а не ошибку. Табло только показывает данные: строки, метки
 * карты и графики не ведут на другие экраны.
 */
import { useMemo, useState, type ReactNode } from 'react';
import { isMissingEndpoint, validLatLon } from '../api/client';
import type { ControlEvent, LivePosition, QueueEvent, RoutePattern, TripCard, TripSummary } from '../api/types';
import { useLive, useSession } from '../app/context';
import { usePatterns, useTripCards } from '../app/data';
import { useAsync } from '../app/useAsync';
import { Icon, type IconName } from '../components/Icon';
import { SpeedText } from '../components/SpeedText';
import { MapCanvas, type LineLayer, type MapMarker, type PolygonLayer } from '../components/MapCanvas';
import { formatClock, formatDistance, formatDuration, formatTime, plural, timeZoneLabel } from '../domain/format';
import { toLngLat } from '../domain/geometry';
import { groupRepeats, repeatKey } from '../domain/paging';
import { deltaMinutes, deviations, eventMeta, firstOutOfWindow, routeLabel } from '../domain/trip';
import { eventKind, reasonText, resultView } from '../domain/verdict';
import { circlePolygon, zoneState } from '../domain/zones';
import { freshnessView, isPositionStale, VEHICLE_STALE_AFTER_S, type FreshnessView } from '../live/freshness';
import { needsDecision, type AppNotice, type NoticeKind } from '../live/notify';
import { sortedFleet, sortedTrips } from '../live/store';
import { currentTripFor, overviewCounts } from '../screens/Overview';
import { ChartLegend, DataTable, Measured, SegmentBar, StackedBars, StackedColumns, barRowsFit, useBox, type Series } from './ChartViews';
import {
  attentionEntries,
  boardTrips,
  bucketTotal,
  dayDeviations,
  dayKey,
  decisionsByRoute,
  delaysByRoute,
  deviationsByRoute,
  foldDecisions,
  foldDelays,
  foldDeviations,
  hasDeviation,
  hasWindowMiss,
  hourOf,
  linkStatus,
  passShare,
  recentDeviations,
  recentDeviationTrips,
  tripsByHour,
  type AttentionEntry,
} from './charts';
import { WIDGETS, type WidgetItem, type WidgetKind } from './layout';

/** Данные табло, общие для виджетов: рейсы дня, ТС, часы, счётчики обзора, варианты маршрутов и свежесть потока. */
export interface BoardData {
  ready: boolean;
  now: number;
  serverNow: number;
  today: boolean;
  trips: TripSummary[];
  allTrips: TripSummary[];
  fleet: LivePosition[];
  counts: ReturnType<typeof overviewCounts>;
  patterns: Record<string, RoutePattern>;
  routeNumbers: ReadonlySet<string>;
  patternsMissing: boolean;
  fresh: FreshnessView;
  lastSyncAt: number | null;
  notices: AppNotice[];
}

/** Значение value, которое остаётся прежним объектом, пока ключ key не меняется (меньше перерисовок карты). */
function useKeyed<T>(key: string, value: T): T {
  const [held, setHeld] = useState({ key, value });
  if (held.key !== key) {
    setHeld({ key, value });
  }
  return held.key === key ? held.value : value;
}

/** Данные табло из live-потока и кэша вариантов маршрутов: рейсы дня по правилу обзора с периодом «Сегодня». */
export function useBoardData(): BoardData {
  const { state, online, now } = useLive();
  const all = useMemo(() => sortedTrips(state.trips), [state.trips]);
  const fleet = useMemo(() => sortedFleet(state.fleet), [state.fleet]);
  const day = dayKey(now);
  const board = useMemo(() => boardTrips(all, day), [all, day]);
  const loaded = usePatterns(board.trips.map((t) => t.pattern_id));
  const patterns = useKeyed(Object.keys(loaded.patterns).sort().join('\n'), loaded.patterns);
  const routeNumbers = useMemo(() => new Set(Object.values(patterns).flatMap((p) => (p.route_number ? [p.route_number] : []))), [patterns]);
  const serverNow = now + state.serverOffsetMs;
  return {
    ready: state.hasSnapshot,
    now,
    serverNow,
    today: board.today,
    trips: board.trips,
    allTrips: all,
    fleet,
    counts: overviewCounts(board.trips, fleet, serverNow),
    patterns,
    routeNumbers,
    patternsMissing: loaded.missing,
    fresh: freshnessView(state, online, now),
    lastSyncAt: state.lastSyncAt,
    notices: state.notices,
  };
}

/** Строка с первой буквой в нижнем регистре; остальное как есть (аббревиатуры вроде ГЛОНАСС/GPS не меняются). */
function lowerFirst(s: string): string {
  return s.charAt(0).toLowerCase() + s.slice(1);
}

/** Час "06" для подписи оси. */
function hourLabel(h: number): string {
  return String(h).padStart(2, '0');
}

/** Панель виджета с заголовком title и пояснением aside справа. */
function Panel({ titleId, title, aside, className = '', children }: { titleId: string; title: string; aside?: ReactNode; className?: string; children: ReactNode }) {
  return (
    <section className={`wb-w ${className}`} aria-labelledby={titleId}>
      <header className="wb-w__head">
        <h2 className="wb-w__title" id={titleId}>
          {title}
        </h2>
        {aside !== undefined && aside !== null && aside !== '' ? <p className="wb-w__aside">{aside}</p> : null}
      </header>
      {children}
    </section>
  );
}

/** Состояние виджета без данных: значок, заголовок и пояснение. */
function WidgetState({ icon = 'dot', title, text }: { icon?: IconName; title: string; text?: string }) {
  return (
    <div className="wb-state">
      <Icon name={icon} size={24} />
      <p className="wb-state__title">{title}</p>
      {text ? <p className="wb-state__text">{text}</p> : null}
    </div>
  );
}

/** Тон плитки показателя: обычный, тревожный (незачёт, требуют внимания) или предупреждение (ждут решения, нет свежих данных). */
type KpiTone = 'calm' | 'alert' | 'warn';

/** Плитка показателя: подпись, крупное значение и пояснение; строка в value меняется со «скоростной» сменой цифр. */
function KpiTile({ titleId, label, value, note, tone = 'calm' }: { titleId: string; label: string; value: ReactNode; note: string; tone?: KpiTone }) {
  return (
    <section className={`wb-w wb-kpi wb-kpi--${tone}`} aria-labelledby={titleId}>
      <h2 className="wb-kpi__label" id={titleId}>
        {label}
      </h2>
      <p className="wb-kpi__value">{typeof value === 'string' ? <SpeedText text={value} /> : value}</p>
      <p className="wb-kpi__note">{note}</p>
    </section>
  );
}

/** Показатель вида kind по данным табло, кроме сходов (им нужны карточки рейсов). */
function kpiView(kind: WidgetKind, data: BoardData): { label: string; value: string; note: string; tone: KpiTone } {
  const c = data.counts;
  switch (kind) {
    case 'kpi-online':
      return { label: 'На линии', value: String(c.onLine), note: `из ${String(c.vehicles)} ТС с данными`, tone: 'calm' };
    case 'kpi-attention': {
      const n = c.attention + c.lost;
      return { label: 'Требуют внимания', value: String(n), note: `${String(c.failing)} незачёт · ${String(c.lost)} нет связи · ${String(c.decisions)} ждут решения`, tone: n > 0 ? 'alert' : 'calm' };
    }
    case 'kpi-in-progress':
      return { label: 'Рейсов в пути', value: String(c.inProgress), note: `пока незачёт ${String(c.provFail)} · не определено ${String(c.provUnknown)}`, tone: 'calm' };
    case 'kpi-failing':
      return { label: 'Рейсов с незачётом', value: String(c.failing), note: `в пути ${String(Math.min(c.provFail, c.failing))} · завершено ${String(Math.max(0, c.failing - c.provFail))}`, tone: c.failing > 0 ? 'alert' : 'calm' };
    case 'kpi-decisions':
      return { label: 'Ждут решения', value: String(c.decisions), note: 'итог решает диспетчер', tone: c.decisions > 0 ? 'warn' : 'calm' };
    case 'kpi-finished':
      return { label: data.today ? 'Завершено сегодня' : 'Завершено', value: String(c.finished), note: `зачёт ${String(c.passed)} · незачёт ${String(c.failed)}${data.today ? '' : ' · все дни плана'}`, tone: 'calm' };
    case 'kpi-passed': {
      const open = Math.max(0, c.finished - c.passed - c.failed);
      return { label: 'Зачтено из завершённых', value: `${String(c.passed)}/${String(c.finished)}`, note: `незачёт ${String(c.failed)}${open > 0 ? ` · не определено ${String(open)}` : ''}${data.today ? '' : ' · все дни плана'}`, tone: 'calm' };
    }
    case 'kpi-stale':
      return { label: 'ТС без свежих данных', value: String(c.staleVehicles), note: `из ${String(c.vehicles)} ТС · порог ${String(VEHICLE_STALE_AFTER_S)} с`, tone: c.staleVehicles > 0 ? 'warn' : 'calm' };
    default: {
      const s = passShare(data.trips);
      return { label: 'Доля зачёта', value: s.pct === null ? '-' : `${String(s.pct)} %`, note: s.decided > 0 ? `зачёт ${String(s.passed)} из ${String(s.decided)} ${plural(s.decided, 'рейса', 'рейсов', 'рейсов')} с решением` : 'нет завершённых рейсов с решением', tone: 'calm' };
    }
  }
}

/** Показатель «Сходы за день»: подтверждённые сходы и объезды по карточкам рейсов дня. */
function DeviationsKpi({ data, titleId }: { data: BoardData; titleId: string }) {
  const hit = useMemo(() => data.trips.filter(hasDeviation), [data.trips]);
  const cards = useTripCards(hit);
  const d = dayDeviations(hit, cards);
  const note = d.count === 0 ? 'подтверждённых сходов и объездов нет' : `на ${String(d.trips)} ${plural(d.trips, 'рейсе', 'рейсах', 'рейсах')}${d.pending > 0 ? ` · уточняем ${String(d.pending)}` : ''}`;
  return <KpiTile titleId={titleId} label={data.today ? 'Сходы за день' : 'Сходы'} value={String(d.count)} note={note} />;
}

/** Серии графика «Рейсы по часам» снизу вверх. */
const HOUR_SERIES: Series[] = [
  { key: 'done', label: 'Завершено' },
  { key: 'live', label: 'В пути' },
  { key: 'plan', label: 'Запланировано' },
];

/** График «Рейсы по часам»: колонки по часу планового начала с подсветкой текущего часа. */
function HoursWidget({ data, titleId }: { data: BoardData; titleId: string }) {
  const buckets = useMemo(() => tripsByHour(data.trips), [data.trips]);
  const current = data.today ? hourOf(data.now) : null;
  const at = current === null ? -1 : buckets.findIndex((b) => b.hour === current);
  const sum = (k: 'finished' | 'inProgress' | 'scheduled') => buckets.reduce((n, b) => n + b[k], 0);
  return (
    <Panel titleId={titleId} title={WIDGETS['chart-hours'].title} aside={data.today ? 'по часу начала' : 'все дни плана'}>
      <ChartLegend
        items={[
          { key: 'done', label: 'Завершено', value: sum('finished') },
          { key: 'live', label: 'В пути', value: sum('inProgress') },
          { key: 'plan', label: 'Запланировано', value: sum('scheduled') },
        ]}
      />
      {buckets.length === 0 ? (
        <WidgetState icon="clock" title="В плане дня нет рейсов" />
      ) : (
        <Measured>
          {(box) => (
            <StackedColumns
              box={box}
              label={`Рейсы по часам планового начала, всего ${String(buckets.reduce((n, b) => n + bucketTotal(b), 0))}`}
              categories={buckets.map((b) => hourLabel(b.hour))}
              series={HOUR_SERIES}
              values={buckets.map((b) => [b.finished, b.inProgress, b.scheduled])}
              highlight={at >= 0 ? at : null}
              describe={(i) => {
                const b = buckets[i];
                return b ? `${hourLabel(b.hour)}:00-${hourLabel((b.hour + 1) % 24)}:00${i === at ? ' (сейчас)' : ''}: завершено ${String(b.finished)}, в пути ${String(b.inProgress)}, запланировано ${String(b.scheduled)}` : '';
              }}
            />
          )}
        </Measured>
      )}
      <DataTable caption="Рейсы по часам планового начала" head={['Час', 'Завершено', 'В пути', 'Запланировано']} rows={buckets.map((b) => [`${hourLabel(b.hour)}:00`, b.finished, b.inProgress, b.scheduled])} />
    </Panel>
  );
}

/** Серии графика «Решения по маршрутам» слева направо. */
const DECISION_SERIES: Series[] = [
  { key: 'pass', label: 'Зачёт' },
  { key: 'fail', label: 'Незачёт' },
  { key: 'unknown', label: 'Не определено' },
];

/** Подпись маршрута на графике: «№ 7» для номера из варианта маршрута; идентификатор варианта и строка «Остальные» - как есть. */
function routeName(route: string, data: BoardData): string {
  return data.routeNumbers.has(route) ? `№ ${route}` : route;
}

/** Пояснение, что номера маршрутов неизвестны и строки графика - варианты маршрутов. */
function VariantNote({ data }: { data: BoardData }) {
  return data.patternsMissing ? <p className="wb-caption">Номера маршрутов сервер не отдаёт: строки - варианты маршрутов.</p> : null;
}

/** График «Решения по маршрутам»: зачёт, незачёт и не определено по начатым рейсам дня. */
function DecisionsWidget({ data, titleId }: { data: BoardData; titleId: string }) {
  const rows = useMemo(() => decisionsByRoute(data.trips, data.patterns), [data.trips, data.patterns]);
  const total = (k: 'pass' | 'fail' | 'unknown') => rows.reduce((n, r) => n + r[k], 0);
  return (
    <Panel titleId={titleId} title={WIDGETS['chart-decisions'].title} aside="начатые рейсы">
      <ChartLegend
        items={[
          { key: 'pass', label: 'Зачёт', value: total('pass') },
          { key: 'fail', label: 'Незачёт', value: total('fail') },
          { key: 'unknown', label: 'Не определено', value: total('unknown') },
        ]}
      />
      {rows.length === 0 ? (
        <WidgetState icon="clock" title="Начатых рейсов пока нет" text="Решения появятся, когда рейсы дня начнутся." />
      ) : (
        <Measured>
          {(box) => {
            const shown = foldDecisions(rows, barRowsFit(box));
            return (
              <StackedBars
                box={box}
                label="Решения по маршрутам: зачёт, незачёт и не определено"
                rows={shown.map((r) => routeName(r.route, data))}
                series={DECISION_SERIES}
                values={shown.map((r) => [r.pass, r.fail, r.unknown])}
                describe={(i) => {
                  const r = shown[i];
                  return r ? `${routeName(r.route, data)}: зачёт ${String(r.pass)}, незачёт ${String(r.fail)}, не определено ${String(r.unknown)}` : '';
                }}
              />
            );
          }}
        </Measured>
      )}
      <VariantNote data={data} />
      <DataTable caption="Решения по маршрутам" head={['Маршрут', 'Зачёт', 'Незачёт', 'Не определено']} rows={rows.map((r) => [routeName(r.route, data), r.pass, r.fail, r.unknown])} />
    </Panel>
  );
}

/** Серия графика «Сходы по маршрутам». */
const DEVIATION_SERIES: Series[] = [{ key: 'dev', label: 'Сходы' }];

/** График «Сходы по маршрутам»: подтверждённые сходы и объезды за день, больше - выше. */
function DeviationsWidget({ data, titleId }: { data: BoardData; titleId: string }) {
  const hit = useMemo(() => data.trips.filter(hasDeviation), [data.trips]);
  const cards = useTripCards(hit);
  const rows = deviationsByRoute(hit, cards, data.patterns);
  const d = dayDeviations(hit, cards);
  return (
    <Panel titleId={titleId} title={WIDGETS['chart-deviations'].title} aside={d.count > 0 ? `${String(d.count)} на ${String(d.trips)} ${plural(d.trips, 'рейсе', 'рейсах', 'рейсах')}` : undefined}>
      {rows.length === 0 ? (
        <WidgetState icon="check" title="Сходов нет" text={data.today ? 'За день подтверждённых сходов с маршрута и объездов нет.' : 'Подтверждённых сходов с маршрута и объездов нет.'} />
      ) : (
        <Measured>
          {(box) => {
            const shown = foldDeviations(rows, barRowsFit(box));
            return (
              <StackedBars
                box={box}
                label="Сходы по маршрутам"
                rows={shown.map((r) => routeName(r.route, data))}
                series={DEVIATION_SERIES}
                values={shown.map((r) => [r.count])}
                describe={(i) => {
                  const r = shown[i];
                  return r ? `${routeName(r.route, data)}: ${String(r.count)} ${plural(r.count, 'сход', 'схода', 'сходов')} на ${String(r.trips)} ${plural(r.trips, 'рейсе', 'рейсах', 'рейсах')}` : '';
                }}
              />
            );
          }}
        </Measured>
      )}
      {d.pending > 0 ? <p className="wb-caption">Уточняем по карточкам: {d.pending}</p> : <VariantNote data={data} />}
      <DataTable caption="Сходы по маршрутам" head={['Маршрут', 'Сходы', 'Рейсы со сходом']} rows={rows.map((r) => [routeName(r.route, data), r.count, r.trips])} />
    </Panel>
  );
}

/** Серии графика «Опоздания по маршрутам» слева направо. */
const DELAY_SERIES: Series[] = [
  { key: 'late', label: 'Позже окна' },
  { key: 'early', label: 'Раньше окна' },
  { key: 'pending', label: 'Уточняется' },
];

/**
 * График «Опоздания по маршрутам»: рейсы дня с остановкой или
 * контрольным пунктом вне окна допуска - позже окна, раньше окна и ещё не
 * уточнённые по карточке; в подписи - наибольшее опоздание дня.
 */
function DelaysWidget({ data, titleId }: { data: BoardData; titleId: string }) {
  const hit = useMemo(() => data.trips.filter(hasWindowMiss), [data.trips]);
  const cards = useTripCards(hit);
  const rows = delaysByRoute(hit, cards, data.patterns);
  const total = (k: 'late' | 'early' | 'pending') => rows.reduce((n, r) => n + r[k], 0);
  const worst = rows.reduce<{ route: string; worstS: number } | null>((w, r) => (r.worstS > 0 && (!w || r.worstS > w.worstS) ? { route: r.route, worstS: r.worstS } : w), null);
  return (
    <Panel titleId={titleId} title={WIDGETS['chart-delays'].title} aside={hit.length > 0 ? `${String(hit.length)} ${plural(hit.length, 'рейс', 'рейса', 'рейсов')}` : undefined}>
      {rows.length === 0 ? (
        <WidgetState icon="check" title="Опозданий нет" text="Все пройденные остановки и контрольные пункты - в окне допуска." />
      ) : (
        <>
          <ChartLegend
            items={[
              { key: 'late', label: 'Позже окна', value: total('late') },
              { key: 'early', label: 'Раньше окна', value: total('early') },
              ...(total('pending') > 0 ? [{ key: 'pending', label: 'Уточняется', value: total('pending') }] : []),
            ]}
          />
          <Measured>
            {(box) => {
              const shown = foldDelays(rows, barRowsFit(box));
              return (
                <StackedBars
                  box={box}
                  label="Опоздания по маршрутам: рейсы с прохождением вне окна допуска"
                  rows={shown.map((r) => routeName(r.route, data))}
                  series={DELAY_SERIES}
                  values={shown.map((r) => [r.late, r.early, r.pending])}
                  describe={(i) => {
                    const r = shown[i];
                    return r ? `${routeName(r.route, data)}: позже окна ${String(r.late)}, раньше окна ${String(r.early)}, уточняется ${String(r.pending)}${r.worstS > 0 ? `, наибольшее опоздание ${deltaMinutes(r.worstS)}` : ''}` : '';
                  }}
                />
              );
            }}
          </Measured>
        </>
      )}
      {worst ? (
        <p className="wb-caption">
          Наибольшее опоздание {deltaMinutes(worst.worstS)} · {routeName(worst.route, data)}
        </p>
      ) : (
        <VariantNote data={data} />
      )}
      <DataTable caption="Опоздания по маршрутам" head={['Маршрут', 'Позже окна', 'Раньше окна', 'Уточняется']} rows={rows.map((r) => [routeName(r.route, data), r.late, r.early, r.pending])} />
    </Panel>
  );
}

/** Серия графика «Сходы за 2 часа». */
const RECENT_SERIES: Series[] = [{ key: 'dev', label: 'Сходы' }];

/**
 * График «Сходы за 2 часа»: подтверждённые сходы и объезды по четвертям
 * часа за последние два часа; текущая четверть подсвечена, в подписи -
 * последний сход.
 */
function RecentWidget({ data, titleId }: { data: BoardData; titleId: string }) {
  const minute = Math.floor(data.serverNow / 60_000) * 60_000;
  const candidates = useMemo(() => recentDeviationTrips(data.allTrips, minute), [data.allTrips, minute]);
  const cards = useTripCards(candidates);
  const r = recentDeviations(candidates, cards, data.serverNow);
  const clock = (ms: number) => formatClock(new Date(ms).toISOString());
  const lastTrip = r.last?.trip;
  return (
    <Panel titleId={titleId} title={WIDGETS['chart-recent'].title} aside={`${String(r.total)} ${plural(r.total, 'сход', 'схода', 'сходов')}`}>
      <Measured>
        {(box) => (
          <StackedColumns
            box={box}
            label={`Сходы за последние два часа по 15 минут, всего ${String(r.total)}`}
            categories={r.buckets.map((b) => clock(b.start))}
            series={RECENT_SERIES}
            values={r.buckets.map((b) => [b.count])}
            highlight={r.buckets.length - 1}
            describe={(i) => {
              const b = r.buckets[i];
              return b ? `${clock(b.start)}-${clock(b.start + 15 * 60_000)}${i === r.buckets.length - 1 ? ' (сейчас)' : ''}: ${String(b.count)} ${plural(b.count, 'сход', 'схода', 'сходов')}` : '';
            }}
          />
        )}
      </Measured>
      <p className="wb-caption">
        {r.pending > 0
          ? `Уточняем по карточкам: ${String(r.pending)}`
          : r.last && lastTrip
            ? `Последний сход ${clock(r.last.at)} · ${routeLabel(data.patterns[lastTrip.pattern_id], lastTrip.pattern_id)} · ТС ${lastTrip.vehicle_id || 'не назначено'}`
            : 'За два часа подтверждённых сходов нет'}
      </p>
      <DataTable caption="Сходы за последние два часа" head={['Время', 'Сходы']} rows={r.buckets.map((b) => [clock(b.start), b.count])} />
    </Panel>
  );
}

/** График «Связь с ТС»: на связи, данные устарели и ТС плана без данных. */
function LinkWidget({ data, titleId }: { data: BoardData; titleId: string }) {
  const s = linkStatus(data.fleet, data.trips, data.serverNow);
  const parts = [
    { key: 'online', label: 'На связи', value: s.online },
    { key: 'stale', label: 'Данные устарели', value: s.stale },
    { key: 'nodata', label: 'Нет данных', value: s.noData },
  ];
  const total = s.online + s.stale + s.noData;
  return (
    <Panel titleId={titleId} title={WIDGETS['chart-link'].title} className="wb-link" aside={total > 0 ? `${String(s.online)} из ${String(total)}` : undefined}>
      <ChartLegend items={parts} />
      {total === 0 ? (
        <WidgetState icon="bus" title="Нет ТС" text="В плане дня нет ТС, и поток не передал ни одной точки." />
      ) : (
        <Measured className="wb-plot--bar">{(box) => <SegmentBar box={box} label={`Связь с ТС: на связи ${String(s.online)}, данные устарели ${String(s.stale)}, нет данных ${String(s.noData)}`} parts={parts} />}</Measured>
      )}
      <p className="wb-caption wb-link__note" title="Нет данных - ТС из плана дня без единой точки">
        Устарели: нет новых точек дольше {VEHICLE_STALE_AFTER_S} с
      </p>
    </Panel>
  );
}

/** Строка списка табло: значок, тон, заголовок и пояснение. */
interface Line {
  icon: IconName;
  tone: 'fail' | 'warn' | 'neutral';
  title: string;
  meta: string;
}

/** Строка очереди внимания по записи e с вариантом маршрута p и карточкой рейса card, если она загружена. */
function attentionLine(e: AttentionEntry, p: RoutePattern | undefined, card: TripCard | undefined, serverNow: number): Line {
  const t = e.trip;
  const vehicle = t.vehicle_id || 'ТС не назначено';
  const route = routeLabel(p, t.pattern_id);
  if (e.kind === 'link') {
    const age = (serverNow - Date.parse(e.position.received_at)) / 1000;
    return { icon: 'offline', tone: 'warn', title: `Нет связи с ТС · ${vehicle}`, meta: `${route} · рейс ${t.trip_id} · последняя точка ${formatTime(e.position.received_at)}, ${formatDuration(age)} без данных` };
  }
  const dev = card ? deviations(card.verdict)[0] : undefined;
  if (dev) {
    return { icon: 'alert', tone: 'fail', title: `Сход с маршрута · ${vehicle}`, meta: `${route} · рейс ${t.trip_id} · ${eventMeta(dev)}` };
  }
  const late = card ? firstOutOfWindow(card.verdict) : undefined;
  if (late) {
    return { icon: 'clock', tone: 'fail', title: `${late.status === 'LATE' ? 'Позже окна' : 'Раньше окна'} ${deltaMinutes(late.delta_s)} · ${vehicle}`, meta: `${route} · рейс ${t.trip_id} · ост. ${late.name}` };
  }
  const reasons = lowerFirst(t.reason_codes.map(reasonText).join(', '));
  if (needsDecision(t)) {
    return { icon: 'question', tone: 'warn', title: `Нужно решение · ${vehicle}`, meta: `${route} · рейс ${t.trip_id} · ${reasons || 'итог не определён'}` };
  }
  const fail = t.result === 'FAIL';
  return { icon: fail ? 'alert' : 'question', tone: fail ? 'fail' : 'warn', title: `${resultView(t.result, t.lifecycle).label}${t.lifecycle === 'IN_PROGRESS' ? ' в пути' : ''} · ${vehicle}`, meta: `${route} · рейс ${t.trip_id} · ${reasons || 'причина уточняется'}` };
}

/** Высота строки списка в em шрифта списка и зазор между строками (совпадают с wallboard.css). */
const ROW_EM = 3.1;
const ROW_GAP_EM = 0.5;

/** Сколько строк списка помещается в область высотой height при шрифте font. */
function rowsFit(height: number, font: number): number {
  return Math.max(1, Math.floor((height + font * ROW_GAP_EM) / (font * (ROW_EM + ROW_GAP_EM))));
}

/** Строка списка табло. */
function ListRow({ line }: { line: Line }) {
  return (
    <li className={`wb-row wb-row--${line.tone}`} title={`${line.title}. ${line.meta}`}>
      <span className={`wb-row__icon wb-row__icon--${line.tone}`} aria-hidden="true">
        <Icon name={line.icon} size={24} />
      </span>
      <span className="wb-row__body">
        <span className="wb-row__title">{line.title}</span>
        <span className="wb-row__meta">{line.meta}</span>
      </span>
    </li>
  );
}

/** Подпись числа строк списка: "5" или "5 из 12", когда показаны не все. */
function shownLabel(shown: number, total: number): string {
  return shown < total ? `${String(shown)} из ${String(total)}` : String(total);
}

/** Список «Требуют внимания»: потери связи на рейсах в пути и рейсы, требующие внимания, в порядке обзора; строк - сколько помещается. */
function AttentionWidget({ data, titleId }: { data: BoardData; titleId: string }) {
  const entries = useMemo(() => attentionEntries(data.trips, data.fleet, data.serverNow), [data.trips, data.fleet, data.serverNow]);
  const [ref, box] = useBox();
  const shown = entries.slice(0, box ? rowsFit(box.height, box.font) : 3);
  const cards = useTripCards(shown.flatMap((e) => (e.kind === 'trip' ? [e.trip] : [])));
  return (
    <Panel titleId={titleId} title={WIDGETS['list-attention'].title} aside={shownLabel(shown.length, entries.length)}>
      {entries.length === 0 ? (
        <WidgetState icon="check" title="Всё в порядке" text="Нет рейсов с незачётом, потерей связи, нехваткой данных или ждущих решения." />
      ) : (
        <div ref={ref} className="wb-list">
          <ol className="wb-rows">
            {shown.map((e) => (
              <ListRow key={`${e.kind}:${e.trip.trip_id}`} line={attentionLine(e, data.patterns[e.trip.pattern_id], e.kind === 'trip' ? cards[e.trip.trip_id] : undefined, data.serverNow)} />
            ))}
          </ol>
        </div>
      )}
    </Panel>
  );
}

/** Значок и тон строки события по типу. */
function eventLook(e: ControlEvent): { icon: IconName; tone: Line['tone'] } {
  if (e.type === 'LINK_OUTAGE' || e.type === 'OBSERVATION_GAP') {
    return { icon: 'offline', tone: 'warn' };
  }
  if (e.type === 'LONG_DWELL') {
    return { icon: 'clock', tone: 'neutral' };
  }
  if (eventKind(e.type).category === 'violation') {
    return { icon: e.type.includes('LATE') || e.type.includes('EARLY') ? 'clock' : 'alert', tone: 'fail' };
  }
  return { icon: 'locate', tone: 'warn' };
}

/** Подписи состояний обработки события, кроме нового. */
const EVENT_STATES: Record<string, string> = { in_progress: 'в работе', closed: 'закрыто' };

/** Строка события очереди q с вариантом маршрута p; repeats - сколько ещё таких событий того же ТС свёрнуто в строку. */
function eventLine(q: QueueEvent, p: RoutePattern | undefined, repeats = 0): Line {
  const e = q.event;
  const parts = [formatClock(e.start.latest), routeLabel(p, q.pattern_id)];
  if (e.max_distance_m !== undefined && e.max_distance_m > 0) {
    parts.push(formatDistance(e.max_distance_m));
  }
  parts.push(formatDuration(e.observed_duration_s));
  const state = EVENT_STATES[q.state];
  if (state) {
    parts.push(state);
  }
  if (repeats > 0) {
    parts.push(`ещё ${String(repeats)} ${plural(repeats, 'такое', 'таких', 'таких')}`);
  }
  return { ...eventLook(e), title: `${eventKind(e.type).label}${q.vehicle_id ? ` · ${q.vehicle_id}` : ''}${repeats > 0 ? ` ×${String(repeats + 1)}` : ''}`, meta: parts.join(' · ') };
}

/** Значок и тон уведомления потока по виду. */
const NOTICE_LOOK: Record<NoticeKind, { icon: IconName; tone: Line['tone'] }> = {
  deviation: { icon: 'alert', tone: 'fail' },
  'link-lost': { icon: 'offline', tone: 'warn' },
  decision: { icon: 'question', tone: 'warn' },
};

/** Строка уведомления потока n. */
function noticeLine(n: AppNotice): Line {
  return { ...NOTICE_LOOK[n.kind], title: n.title, meta: `${formatTime(new Date(n.at).toISOString())} · ${n.text}` };
}

/** Как часто табло перечитывает очередь событий, мс. */
const EVENTS_EVERY_MS = 30_000;

/** Время начала события для сортировки (мс эпохи); некорректное время - 0. */
function eventStart(q: QueueEvent): number {
  const ms = Date.parse(q.event.start.latest);
  return Number.isNaN(ms) ? 0 : ms;
}

/** Порядок состояния обработки на табло: необработанные выше закрытых. */
function stateOrder(q: QueueEvent): number {
  return q.state === 'closed' ? 1 : 0;
}

/**
 * Список «Последние события» из очереди событий (GET /api/v1/events), новые
 * сверху, закрытые - после необработанных; повторы одного типа у одного ТС
 * свёрнуты в строку со счётчиком «×N». Если сервер очереди не отдаёт (404 NOT_FOUND), вместо неё
 * показываются уведомления потока, полученные с открытия табло: сходы,
 * потери связи и рейсы, ждущие решения; пока их нет - пустое состояние с
 * объяснением.
 */
function EventsWidget({ data, titleId }: { data: BoardData; titleId: string }) {
  const { client } = useSession();
  const tick = String(Math.floor(data.now / EVENTS_EVERY_MS));
  const queue = useAsync('board-events', (signal) => client.events('', signal).catch((err: unknown) => (isMissingEndpoint(err) ? null : Promise.reject(err instanceof Error ? err : new Error(String(err))))), tick);
  const missing = queue.loadedAt !== null && queue.data === null;
  const items = useMemo(() => [...(queue.data?.items ?? [])].sort((a, b) => stateOrder(a) - stateOrder(b) || eventStart(b) - eventStart(a)), [queue.data]);
  const groups = useMemo(() => groupRepeats(items, (q) => `${q.state === 'closed' ? 'closed' : 'open'}|${repeatKey(q)}`), [items]);
  const lines = missing ? data.notices.map(noticeLine) : groups.map((g) => eventLine(g.head, data.patterns[g.head.pattern_id], g.items.length - 1));
  const [ref, box] = useBox();
  const shown = lines.slice(0, box ? rowsFit(box.height, box.font) : 3);
  let body: ReactNode;
  if (lines.length > 0) {
    body = (
      <div ref={ref} className="wb-list">
        <ol className="wb-rows">
          {shown.map((l, i) => (
            <ListRow key={`${String(i)}:${l.title}:${l.meta}`} line={l} />
          ))}
        </ol>
      </div>
    );
  } else if (missing) {
    body = <WidgetState icon="events" title="Очередь событий недоступна" text="Сервер не отдаёт очередь событий. Здесь появятся сходы, потери связи и рейсы, ждущие решения, полученные потоком с момента открытия табло." />;
  } else if (queue.error !== null && queue.data === null) {
    body = <WidgetState icon="alert" title="События не загрузились" text="Повторим автоматически через 30 с." />;
  } else if (queue.loading) {
    body = <WidgetState icon="clock" title="Загружаем события" />;
  } else {
    body = <WidgetState icon="check" title="Событий нет" text="Сходов, разрывов данных и потерь связи нет." />;
  }
  return (
    <Panel titleId={titleId} title={WIDGETS['list-events'].title} aside={lines.length > 0 ? `${missing ? 'из потока · ' : ''}${shownLabel(shown.length, lines.length)}${!missing && items.length > lines.length ? ` · ${String(items.length)} ${plural(items.length, 'событие', 'события', 'событий')}` : ''}` : undefined}>
      {body}
    </Panel>
  );
}

/** Как часто табло перечитывает зоны помех, мс. */
const ZONES_EVERY_MS = 60_000;

/** Шаг, с которым карта пересчитывает свежесть меток ТС, мс. */
const MARKERS_EVERY_MS = 5_000;

/** Метки ТС карты табло: без перехода по щелчку, тон по рейсу и свежести положения. */
function boardMarkers(fleet: LivePosition[], trips: TripSummary[], serverNow: number): MapMarker[] {
  return fleet
    .filter((p) => validLatLon(p.pos))
    .map((p) => {
      const trip = currentTripFor(p.device_id, trips);
      const stale = isPositionStale(p, serverNow);
      const lost = stale && trip?.lifecycle === 'IN_PROGRESS';
      const failing = trip?.result === 'FAIL' && trip.lifecycle === 'IN_PROGRESS';
      const ago = Math.max(1, Math.round((serverNow - Date.parse(p.received_at)) / 60_000));
      return {
        id: p.device_id,
        lngLat: toLngLat(p.pos),
        label: lost ? `${p.device_id} · нет связи ${String(ago)} мин` : failing ? `${p.device_id} !` : p.device_id,
        description: `ТС ${p.device_id}${trip ? `, рейс ${trip.trip_id}, ${lowerFirst(resultView(trip.result, trip.lifecycle).label)}` : ''}${stale ? ', нет свежих данных' : ''}`,
        tone: lost ? 'lost' : failing ? 'alert' : stale ? 'stale' : 'active',
      };
    });
}

/** Шаг размера области карты, после которого карта заново подстраивает видимую область под ТС, пиксели. */
const MAP_REFIT_STEP_PX = 80;

/**
 * Карта сети: ТС на линии, трассы маршрутов дня и действующие зоны помех
 * ГЛОНАСС/GPS (для диспетчера). Видимая область подстраивается под ТС при
 * первом появлении данных и при заметном изменении размера виджета или
 * экрана; движение ТС её не сдвигает.
 */
function MapWidget({ data, titleId }: { data: BoardData; titleId: string }) {
  const { client, caps } = useSession();
  const [canvasRef, canvasBox] = useBox();
  const minute = Math.floor(data.now / ZONES_EVERY_MS);
  const zones = useAsync(`board-zones:${String(caps.zones)}`, (signal) => (caps.zones ? client.zones(signal) : Promise.resolve(null)), String(minute));
  const active = useMemo(() => (zones.data?.items ?? []).filter((z) => zoneState(z, minute * ZONES_EVERY_MS) === 'active' && validLatLon(z.center)), [zones.data, minute]);
  const polygons: PolygonLayer[] = useMemo(() => [{ id: 'board-zones', polygons: active.map((z) => circlePolygon(z.center, z.radius_m)), fill: '#ED1C24', opacity: 0.18, outline: '#ED1C24' }], [active]);
  const lines: LineLayer[] = useMemo(() => [{ id: 'board-routes', lines: Object.values(data.patterns).map((p) => p.shape.filter(validLatLon).map(toLngLat)), color: '#175CD3', width: 3, opacity: 0.6 }], [data.patterns]);
  const step = Math.floor(data.serverNow / MARKERS_EVERY_MS) * MARKERS_EVERY_MS;
  const markers = useMemo(() => boardMarkers(data.fleet, data.trips, step), [data.fleet, data.trips, step]);
  const fit = useMemo(() => markers.map((m) => m.lngLat), [markers]);
  const routes = Object.keys(data.patterns).length;
  const sizeKey = canvasBox ? `${String(Math.round(canvasBox.width / MAP_REFIT_STEP_PX))}x${String(Math.round(canvasBox.height / MAP_REFIT_STEP_PX))}` : '';
  return (
    <Panel titleId={titleId} title={WIDGETS.map.title} className="wb-map" aside={`${String(markers.length)} ТС`}>
      {markers.length === 0 ? (
        <WidgetState icon="bus" title="Нет положений ТС" text="Поток пока не передал ни одной точки телематики." />
      ) : (
        <div ref={canvasRef} className="wb-map__canvas">
          <MapCanvas ariaLabel="Карта сети: положения ТС" markers={markers} lines={lines} polygons={polygons} fit={fit} fitKey={fit.length > 0 && sizeKey !== '' ? `board:${sizeKey}` : ''} height="100%" controls={false} />
        </div>
      )}
      <ul className="wb-legend wb-legend--map" aria-label="Обозначения карты">
        <li>
          <span className="wb-swatch wb-swatch--marker" aria-hidden="true" />
          ТС на линии
        </li>
        <li>
          <span className="wb-swatch wb-swatch--marker-alert" aria-hidden="true" />
          Рейс с незачётом
        </li>
        <li>
          <span className="wb-swatch wb-swatch--marker-lost" aria-hidden="true" />
          Нет связи на рейсе
        </li>
        <li>
          <span className="wb-swatch wb-swatch--marker-stale" aria-hidden="true" />
          Позиция устарела
        </li>
        {routes > 0 ? (
          <li>
            <span className="wb-swatch wb-swatch--route" aria-hidden="true" />
            Трассы маршрутов
          </li>
        ) : null}
        {caps.zones ? (
          <li>
            <span className="wb-swatch wb-swatch--zone" aria-hidden="true" />
            Зоны помех ГЛОНАСС/GPS: {active.length}
          </li>
        ) : null}
        {data.patternsMissing ? <li className="wb-legend__note">Трассы маршрутов сервер не отдаёт: на карте только ТС.</li> : null}
      </ul>
    </Panel>
  );
}

/** Значок свежести данных потока для состояний с проблемой; в остальных - точка, как в верхней полосе приложения. */
const FRESH_ICON: Partial<Record<FreshnessView['kind'], IconName>> = { stale: 'alert', offline: 'offline', denied: 'key' };

/**
 * Метка свежести данных потока в виджете часов: зелёная точка с кольцом
 * и подпись, как в верхней полосе приложения; при устаревших данных и без
 * сети - красная плашка со значком и пояснением.
 */
function FreshBadge({ fresh, detail = false }: { fresh: FreshnessView; detail?: boolean }) {
  const icon = FRESH_ICON[fresh.kind];
  return (
    <p className={`wb-fresh wb-fresh--${fresh.kind}`} role="status" title={fresh.kind === 'live' ? fresh.detail : `${fresh.label}: ${fresh.detail}. Значения на табло могут быть неактуальны`}>
      {icon ? <Icon name={icon} size={24} /> : <span className="wb-fresh__dot" aria-hidden="true" />}
      <span>{fresh.label}</span>
      {detail && fresh.kind !== 'live' ? <span className="wb-fresh__detail">· {fresh.detail}</span> : null}
    </p>
  );
}

/**
 * Часы и свежесть данных: местное время с секундами, дата и пояс. Пока
 * поток живой, свежесть - тихая строка с зелёной точкой (состояние уже
 * видно в верхней полосе табло); при устаревших данных и без сети -
 * красная плашка, заметная издалека.
 */
function ClockWidget({ data, titleId }: { data: BoardData; titleId: string }) {
  const at = new Date(data.now);
  const iso = at.toISOString();
  const date = at.toLocaleDateString('ru-RU', { weekday: 'long', day: 'numeric', month: 'long' });
  const live = data.fresh.kind === 'live';
  return (
    <section className="wb-w wb-clock" aria-labelledby={titleId}>
      <h2 className="sr-only" id={titleId}>
        {WIDGETS.clock.title}
      </h2>
      <p className="wb-clock__time" aria-label={`Время ${formatTime(iso)}`}>
        <span>{formatClock(iso)}</span>
        <span className="wb-clock__sec">{formatTime(iso).slice(6)}</span>
      </p>
      <p className="wb-clock__date">
        {date} · {timeZoneLabel(at)}
      </p>
      {live ? (
        <p className="wb-clock__detail">
          <span className="wb-fresh__dot wb-fresh__dot--live" aria-hidden="true" />
          <span>{data.fresh.detail.charAt(0).toUpperCase() + data.fresh.detail.slice(1)}</span>
          <span className="wb-clock__extra"> · ТС с данными: {data.fleet.length}</span>
        </p>
      ) : (
        <FreshBadge fresh={data.fresh} detail />
      )}
    </section>
  );
}

/** Содержимое виджета item по данным табло; до первого снимка потока - состояние подключения. */
export function WidgetView({ item, data, titleId }: { item: WidgetItem; data: BoardData; titleId: string }) {
  const meta = WIDGETS[item.kind];
  if (!data.ready && item.kind !== 'clock') {
    return item.kind.startsWith('kpi-') ? (
      <KpiTile titleId={titleId} label={meta.title} value="-" note="подключаемся к потоку данных" />
    ) : (
      <Panel titleId={titleId} title={meta.title}>
        <WidgetState icon="clock" title="Подключаемся к потоку данных" />
      </Panel>
    );
  }
  switch (item.kind) {
    case 'kpi-deviations':
      return <DeviationsKpi data={data} titleId={titleId} />;
    case 'kpi-online':
    case 'kpi-attention':
    case 'kpi-in-progress':
    case 'kpi-failing':
    case 'kpi-decisions':
    case 'kpi-finished':
    case 'kpi-passed':
    case 'kpi-pass-share':
    case 'kpi-stale': {
      const v = kpiView(item.kind, data);
      return <KpiTile titleId={titleId} label={v.label} value={v.value} note={v.note} tone={v.tone} />;
    }
    case 'chart-hours':
      return <HoursWidget data={data} titleId={titleId} />;
    case 'chart-decisions':
      return <DecisionsWidget data={data} titleId={titleId} />;
    case 'chart-deviations':
      return <DeviationsWidget data={data} titleId={titleId} />;
    case 'chart-delays':
      return <DelaysWidget data={data} titleId={titleId} />;
    case 'chart-recent':
      return <RecentWidget data={data} titleId={titleId} />;
    case 'chart-link':
      return <LinkWidget data={data} titleId={titleId} />;
    case 'list-attention':
      return <AttentionWidget data={data} titleId={titleId} />;
    case 'list-events':
      return <EventsWidget data={data} titleId={titleId} />;
    case 'map':
      return <MapWidget data={data} titleId={titleId} />;
    case 'clock':
      return <ClockWidget data={data} titleId={titleId} />;
  }
}

/** Заглушка виджета, недоступного роли: заголовок и пояснение, как его убрать. */
export function WidgetDenied({ item, roleLabel, titleId }: { item: WidgetItem; roleLabel: string; titleId: string }) {
  return (
    <Panel titleId={titleId} title={WIDGETS[item.kind].title}>
      <WidgetState icon="key" title={`Недоступно для роли «${roleLabel}»`} text="Этот виджет показывает раздел, закрытый для роли. Уберите его в режиме настройки." />
    </Panel>
  );
}
