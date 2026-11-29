/**
 * Работа парка (D16) и отчёты с экспортом (D17) для руководителя:
 * зачтено из завершённых, незачёты по причинам со ссылками на рейсы,
 * среднее отклонение от расписания, доля прибытий в окне по часам,
 * участки частых сходов на карте и сравнение с прошлым днём; отчёты
 * формируются из тех же решений (CSV для таблиц, PDF через печать
 * браузера: печатается только таблица отчёта) и сохраняются в списке
 * последних выгрузок на этом устройстве; готовность отчёта сообщает
 * всплывающее уведомление. Только просмотр: решения здесь не меняются.
 */
import { useEffect, useMemo, useState } from 'react';
import { validLatLon } from '../api/client';
import type { RoutePattern, TripCard, TripSummary } from '../api/types';
import { useLive, useSession } from '../app/context';
import { usePatterns, useTripCards } from '../app/data';
import { emptyTripsQuery, formatRoute, navigate } from '../app/router';
import { useSettings } from '../app/useSettings';
import { Icon } from '../components/Icon';
import { MapCanvas, type LineLayer } from '../components/MapCanvas';
import { useToast } from '../components/Toasts';
import { usePolicy, windowText } from '../components/TripParts';
import { Card, Empty, FilterSelect, Metric, Notice, PageHeader } from '../components/ui';
import { formatTime, timeZoneLabel } from '../domain/format';
import { sliceByDistance, toLngLat } from '../domain/geometry';
import { deviations, routeNumber } from '../domain/trip';
import { sortedTrips } from '../live/store';
import { filterTrips } from './Overview';

/** Причины незачёта, сгруппированные для руководителя, с кодами для фильтра рейсов. */
const GROUPS: { label: string; codes: string[] }[] = [
  { label: 'Сход с маршрута', codes: ['OFF_ROUTE', 'ODOMETER_DETOUR'] },
  { label: 'КП или остановки вне окна', codes: ['CHECKPOINT_MISSED', 'CHECKPOINT_OUT_OF_WINDOW', 'STOP_OUT_OF_WINDOW', 'STOP_SHARE_BELOW_MIN'] },
  { label: 'Недостаточно данных', codes: ['INSUFFICIENT_EVIDENCE'] },
];

/** Показатели парка по завершённым рейсам и их карточкам. */
export function parkStats(finished: TripSummary[], cards: Record<string, TripCard>, patterns: Record<string, RoutePattern>) {
  const passed = finished.filter((t) => t.result === 'PASS').length;
  const failed = finished.filter((t) => t.result === 'FAIL');
  const groups = GROUPS.map((g) => ({ ...g, count: failed.filter((t) => t.reason_codes.some((c) => g.codes.includes(c))).length }));
  const visits = Object.values(cards).flatMap((c) => (c.verdict.stops ?? []).filter((s) => s.actual_time && s.delta_s !== undefined));
  const avgDelay = visits.length > 0 ? visits.reduce((n, s) => n + (s.delta_s ?? 0), 0) / visits.length : null;
  const byHour = new Map<number, { ok: number; all: number }>();
  for (const s of visits) {
    const h = new Date(s.actual_time ?? '').getHours();
    const cur = byHour.get(h) ?? { ok: 0, all: 0 };
    byHour.set(h, { ok: cur.ok + (s.status === 'ON_TIME' ? 1 : 0), all: cur.all + 1 });
  }
  const routes = new Map<string, { pass: number; all: number }>();
  for (const t of finished) {
    const r = routeNumber(patterns[t.pattern_id], t.pattern_id);
    const cur = routes.get(r) ?? { pass: 0, all: 0 };
    routes.set(r, { pass: cur.pass + (t.result === 'PASS' ? 1 : 0), all: cur.all + 1 });
  }
  return { passed, failed: failed.length, groups, avgDelay, visits: visits.length, byHour: [...byHour.entries()].sort((a, b) => a[0] - b[0]), routes: [...routes.entries()].sort((a, b) => a[0].localeCompare(b[0], 'ru', { numeric: true })) };
}

/** Процент a от b. */
function pct(a: number, b: number): number {
  return b > 0 ? Math.round((a / b) * 100) : 0;
}

/** График доли прибытий в окне по часам. */
function HourChart({ points }: { points: [number, { ok: number; all: number }][] }) {
  if (points.length < 2) {
    return <Empty title="Мало данных" text="Нужны прибытия хотя бы за два часа." />;
  }
  const w = 600;
  const h = 150;
  const xs = (i: number) => 10 + (i / (points.length - 1)) * (w - 20);
  const ys = (v: number) => h - 10 - (v / 100) * (h - 20);
  const line = points.map(([, v], i) => `${xs(i).toFixed(1)},${ys(pct(v.ok, v.all)).toFixed(1)}`).join(' ');
  return (
    <>
      <svg className="eta-chart" viewBox={`0 0 ${String(w)} ${String(h)}`} role="img" aria-label="Доля прибытий в окне по часам">
        {[0.25, 0.5, 0.75].map((f) => (
          <line key={f} x1="0" x2={w} y1={h * f} y2={h * f} stroke="#E4E4E0" />
        ))}
        <polyline points={line} fill="none" stroke="#222" strokeWidth="2.5" />
      </svg>
      <div className="row row--between caption">
        <span>{String(points[0]?.[0] ?? 0).padStart(2, '0')}:00</span>
        {points.length > 2 ? <span>{String(points[Math.floor(points.length / 2)]?.[0] ?? 0).padStart(2, '0')}:00</span> : null}
        <span>{String(points.at(-1)?.[0] ?? 0).padStart(2, '0')}:00</span>
      </div>
      <p className="caption">
        Ось X - час, ось Y - доля прибытий в окне, %. {points.map(([hh, v]) => `${String(hh).padStart(2, '0')}:00 - ${String(pct(v.ok, v.all))} %`).join(' · ')}
      </p>
    </>
  );
}

/** Экран «Работа парка». */
export function ParkScreen() {
  const { state, now } = useLive();
  const { settings } = useSettings();
  const policy = usePolicy();
  const [period, setPeriod] = useState('');
  const [route, setRoute] = useState('');
  const all = useMemo(() => sortedTrips(state.trips), [state.trips]);
  const { patterns } = usePatterns(all.map((t) => t.pattern_id));
  const trips = useMemo(() => filterTrips(all, period, route, now, patterns), [all, period, route, now, patterns]);
  const yesterday = useMemo(() => filterTrips(all, 'yesterday', route, now, patterns).filter((t) => t.lifecycle === 'FINISHED'), [all, route, now, patterns]);
  const finished = trips.filter((t) => t.lifecycle === 'FINISHED');
  const cards = useTripCards(finished.slice(-150));
  const s = parkStats(finished, cards, patterns);
  const inProgress = trips.filter((t) => t.lifecycle === 'IN_PROGRESS').length;
  const yPass = pct(yesterday.filter((t) => t.result === 'PASS').length, yesterday.length);
  const lines: LineLayer[] = useMemo(() => {
    const segs = Object.values(cards).flatMap((c) => {
      const p = patterns[c.pattern_id];
      return p ? deviations(c.verdict).map((e) => sliceByDistance(p.shape.filter(validLatLon), e.route_from_m ?? 0, e.route_to_m ?? 0).map(toLngLat)) : [];
    });
    const plans = [...new Set(Object.values(cards).map((c) => c.pattern_id))].map((id) => patterns[id]).filter((p): p is RoutePattern => p !== undefined);
    return [
      { id: 'park-routes', lines: settings.routeLines ? plans.map((p) => p.shape.filter(validLatLon).map(toLngLat)) : [], color: '#175CD3', width: 4, opacity: 0.45 },
      { id: 'park-deviations', lines: segs.filter((l) => l.length > 1), color: '#5B3FC4', width: 14, opacity: 0.35 },
    ];
  }, [cards, patterns, settings.routeLines]);
  const fit = useMemo(() => lines.flatMap((l) => l.lines.flat()), [lines]);
  const routes = [...new Set(Object.values(patterns).map((p) => p.route_number ?? ''))].filter((r) => r !== '').sort((a, b) => a.localeCompare(b, 'ru', { numeric: true }));
  const tz = timeZoneLabel(new Date(now));
  const at = state.lastSyncAt ? formatTime(new Date(state.lastSyncAt).toISOString()).slice(0, 5) : '...';
  return (
    <>
      <PageHeader
        title="Работа парка"
        subtitle={`${period === '' ? 'сегодня' : period === 'yesterday' ? 'вчера' : 'все дни плана'} · данные на ${at}${policy ? ` · правила v${String(policy.version)}` : ''} · ${tz}`}
        aside={
          <a className="btn btn--primary" href={formatRoute({ name: 'reports' })}>
            Сформировать отчёт
          </a>
        }
      />
      <div className="toolbar__group" role="group" aria-label="Фильтры парка">
        <FilterSelect label="Период" value={period} onChange={setPeriod} options={[{ value: '', label: 'Сегодня' }, { value: 'yesterday', label: 'Вчера' }, { value: 'all', label: 'Все дни плана' }]} />
        <FilterSelect label="Маршрут" value={route} onChange={setRoute} options={[{ value: '', label: 'Все' }, ...routes.map((r) => ({ value: r, label: `№ ${r}` }))]} />
      </div>
      <p className="subhead">
        Итог на {at}: рейсов завершено {finished.length} · зачтено {s.passed} · не зачтено {s.failed} · в пути {inProgress} (вне процента) · только просмотр
      </p>
      <div className="metrics metrics--eta">
        <Metric variant="dark" label="Зачтено рейсов" value={`${String(s.passed)} из ${String(finished.length)}`} note={`${String(pct(s.passed, finished.length))} % · окончательные решения${yesterday.length > 0 && period === '' ? ` · вчера ${String(yPass)} %` : ''}`} />
        <Metric label="Незачтено" value={s.failed} note={s.groups.map((g) => `${g.label.toLowerCase()} ${String(g.count)}`).join(' · ')} />
        <Metric label="Среднее отклонение от расписания" value={s.avgDelay === null ? '-' : `${s.avgDelay >= 0 ? '+' : ''}${(s.avgDelay / 60).toLocaleString('ru-RU', { maximumFractionDigits: 1 })} мин`} note={`по ${s.visits.toLocaleString('ru-RU')} прибытиям на остановки`} />
      </div>
      <Card title={`Причины незачёта · ${String(s.failed)}`} titleId="reasons-title">
        <div className="reason-grid">
          {s.groups.map((g) => (
            <button
              key={g.label}
              type="button"
              className="reason-pill"
              onClick={() => {
                navigate({ name: 'trips', query: { ...emptyTripsQuery, period: period === '' ? '' : period, result: 'FAIL', reason: g.codes[0] ?? '' } });
              }}
            >
              {g.label} · {g.count} {'->'} рейсы
            </button>
          ))}
          <span className="reason-pill reason-pill--static">Маршруты: {s.routes.map(([r, v]) => `${r} - ${String(pct(v.pass, v.all))} %`).join(' · ')} зачтено</span>
        </div>
      </Card>
      <div className="grid-policy grid-policy--even">
        <Card title={`Доля прибытий в окне ${policy ? windowText(policy) : 'допуска'} по часам`} titleId="hours-title">
          <HourChart points={s.byHour} />
        </Card>
        <Card title="Где чаще сходы" titleId="where-title">
          {fit.length > 0 ? <MapCanvas ariaLabel="Участки частых сходов" lines={lines} fit={fit} fitKey={`park:${route}:${period}`} height={260} /> : <Empty title="Сходов нет" text="За период подтверждённых сходов не было." icon="check" />}
          <p className="caption">Фиолетовые участки - подтверждённые сходы за период; чем ярче, тем чаще.{settings.routeLines ? ' Синие - трассы маршрутов.' : ' Трассы маршрутов скрыты в настройках.'}</p>
        </Card>
      </div>
    </>
  );
}

/** Выгрузка отчёта на этом устройстве: CSV-текст и та же таблица для печати в PDF. */
interface Export {
  id: string;
  name: string;
  format: 'CSV' | 'PDF';
  created: number;
  body: string;
  summary?: string[];
  table?: string[][];
}

/** Имя записи со списком выгрузок. */
const EXPORTS_KEY = 'transitlab.exports';

/** Срок действия выгрузки, мс. */
const EXPORT_TTL = 3600_000;

/** Выгрузки из хранилища сессии. */
function loadExports(): Export[] {
  try {
    return (JSON.parse(window.sessionStorage.getItem(EXPORTS_KEY) ?? '[]') as Export[]).filter((e) => Date.now() - e.created < EXPORT_TTL);
  } catch {
    return [];
  }
}

/**
 * Сохраняет список выгрузок в хранилище сессии; недоступное хранилище не
 * мешает скачиванию. Возвращает false, если браузер не дал сохранить.
 */
function saveExports(items: Export[]): boolean {
  try {
    window.sessionStorage.setItem(EXPORTS_KEY, JSON.stringify(items));
    return true;
  } catch {
    return false;
  }
}

/** Строка CSV. */
function csv(values: (string | number)[]): string {
  return values.map((v) => `"${String(v).replace(/"/g, '""')}"`).join(';');
}

/** Отчёт для печати в PDF: заголовок, итог и таблица; на экране скрыт, при печати виден только он. */
function PrintReport({ e }: { e: Export }) {
  const [head = [], ...rows] = e.table ?? [];
  return (
    <section className="print-report" aria-hidden="true">
      <h2 className="card__title">{e.name}</h2>
      <p className="muted">{(e.summary ?? []).join(' · ')}</p>
      <table className="table">
        <thead>
          <tr>
            {head.map((h) => (
              <th key={h} scope="col">
                {h}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((r) => (
            <tr key={r[0]}>
              {r.map((v, i) => (
                <td key={head[i] ?? String(i)}>{v}</td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </section>
  );
}

/** Отчёты и экспорт. */
export function ReportsScreen() {
  const { state, now } = useLive();
  const { caps } = useSession();
  const notify = useToast();
  const [type, setType] = useState('park');
  const [period, setPeriod] = useState('');
  const [format, setFormat] = useState<'CSV' | 'PDF'>('CSV');
  const [items, setItems] = useState<Export[]>(loadExports);
  const [printing, setPrinting] = useState<{ e: Export } | null>(null);
  const all = useMemo(() => sortedTrips(state.trips), [state.trips]);
  const { patterns } = usePatterns(all.map((t) => t.pattern_id));
  const trips = filterTrips(all, period, '', now, patterns);
  const names: Record<string, string> = { park: 'Работа парка', trips: 'Рейсы и решения', fails: 'Незачёты с причинами' };
  useEffect(() => {
    if (!printing) {
      return;
    }
    const done = () => {
      setPrinting(null);
    };
    window.addEventListener('afterprint', done);
    window.print();
    return () => {
      window.removeEventListener('afterprint', done);
    };
  }, [printing]);
  const build = () => {
    const finished = trips.filter((t) => t.lifecycle === 'FINISHED');
    const rows = type === 'fails' ? finished.filter((t) => t.result === 'FAIL') : type === 'trips' ? trips : finished;
    const head = ['Рейс', 'ТС', 'Маршрут', 'План начало', 'План конец', 'Состояние', 'Статус', 'Итог', 'Причины', 'Ревизия'];
    const table = [head, ...rows.map((t) => [t.trip_id, t.vehicle_id, routeNumber(patterns[t.pattern_id], t.pattern_id), t.planned_start, t.planned_end, t.lifecycle, t.status, t.result, t.reason_codes.join(', '), String(t.revision)])];
    const summary = [`Решения на ${formatTime(new Date(now).toISOString())}`, `завершено ${String(finished.length)}`, `зачтено ${String(finished.filter((t) => t.result === 'PASS').length)}`, `не зачтено ${String(finished.filter((t) => t.result === 'FAIL').length)}`, 'предварительные помечены статусом PROVISIONAL'];
    const body = [csv(summary), '', ...table.map(csv)].join('\r\n');
    const e: Export = { id: String(now), name: `${names[type] ?? 'Отчёт'} · ${new Date(now).toLocaleDateString('ru-RU').slice(0, 5)}`, format, created: now, body, summary, table };
    const next = [e, ...items].slice(0, 10);
    setItems(next);
    if (!saveExports(next)) {
      notify.warning('Выгрузка не сохранена в списке', { text: 'Браузер не дал сохранить её на этом устройстве; файл формируется без списка.' });
    }
    download(e);
  };
  const download = (e: Export) => {
    if (e.format === 'PDF') {
      notify.info('Отчёт открыт для печати', { text: `${e.name}: сохраните его как PDF в окне печати браузера.` });
      setPrinting({ e });
      return;
    }
    const url = URL.createObjectURL(new Blob([`\ufeff${e.body}\r\n`], { type: 'text/csv;charset=utf-8' }));
    const a = document.createElement('a');
    a.href = url;
    a.download = `${e.name.replace(/[^\p{L}\p{N}]+/gu, '-')}.csv`;
    a.click();
    URL.revokeObjectURL(url);
    notify.success('Отчёт сформирован', { text: `${e.name} · CSV, файл ${a.download}.` });
  };
  return (
    <>
      <PageHeader title="Отчёты и экспорт" subtitle={`Отчёты ${caps.role === 'manager' ? 'руководителя' : 'по рейсам'} и экспорт · данные на ${state.lastSyncAt ? formatTime(new Date(state.lastSyncAt).toISOString()).slice(0, 5) : '...'} (${timeZoneLabel(new Date(now))})`} />
      <div className="report-form">
        <label className="field">
          <span className="field__label">Тип отчёта</span>
          <select className="input" value={type} onChange={(e) => { setType(e.target.value); }}>
            <option value="park">Работа парка за период</option>
            <option value="trips">Рейсы и решения</option>
            <option value="fails">Незачёты с причинами</option>
          </select>
        </label>
        <label className="field">
          <span className="field__label">Период</span>
          <select className="input" value={period} onChange={(e) => { setPeriod(e.target.value); }}>
            <option value="">Сегодня, {new Date(now).toLocaleDateString('ru-RU')}</option>
            <option value="yesterday">Вчера</option>
            <option value="all">Все дни плана</option>
          </select>
        </label>
        <label className="field">
          <span className="field__label">Формат</span>
          <select className="input" value={format} onChange={(e) => { setFormat(e.target.value === 'PDF' ? 'PDF' : 'CSV'); }}>
            <option value="CSV">CSV (Excel)</option>
            <option value="PDF">PDF (печать браузера)</option>
          </select>
        </label>
        <button type="button" className="btn btn--primary" onClick={build}>
          Сформировать
        </button>
      </div>
      <Card title="Последние выгрузки" titleId="exports-title">
        {items.length === 0 ? (
          <Empty title="Выгрузок пока нет" text="Сформированные отчёты появятся здесь на час." icon="download" />
        ) : (
          <div className="table-wrap">
            <table className="table table--stack">
              <caption className="sr-only">Последние выгрузки</caption>
              <thead>
                <tr>
                  <th scope="col">Название</th>
                  <th scope="col">Формат</th>
                  <th scope="col">Создан</th>
                  <th scope="col">Статус</th>
                  <th scope="col">Действие</th>
                </tr>
              </thead>
              <tbody>
                {items.map((e, i) => (
                  <tr key={`${e.id}-${String(i)}`}>
                    <th scope="row">{e.name}</th>
                    <td className="num" data-label="Формат">
                      {e.format}
                    </td>
                    <td className="num" data-label="Создан">
                      {formatTime(new Date(e.created).toISOString()).slice(0, 5)}
                    </td>
                    <td data-label="Статус">
                      <Icon name="check" size={14} /> Готов · до {formatTime(new Date(e.created + EXPORT_TTL).toISOString()).slice(0, 5)}
                    </td>
                    <td data-label="Действие">
                      <button type="button" className="link-btn" onClick={() => { download(e); }}>
                        Скачать {e.format}
                      </button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        <p className="caption">В отчёт входят решения на момент формирования; предварительные помечены. Версии маршрутов и правил указаны в карточках рейсов.</p>
        <Notice tone="danger">Выгрузка хранится на этом устройстве один час. Доступ к данным соответствует роли пользователя.</Notice>
      </Card>
      {printing ? <PrintReport e={printing.e} /> : null}
    </>
  );
}
