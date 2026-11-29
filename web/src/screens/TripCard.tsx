/**
 * Карточка рейса с вкладками (D03, D06, D07): «Обзор» - карта рейса,
 * решение с критериями A, B, C, действия по роли и сходы рейса;
 * «Остановки и зачёт» - решение и остановки «план и факт» со вставками
 * сходов; «События» - нарушения, разрывы данных, качество ГЛОНАСС/GPS,
 * стоянки и полнота; «Повтор» - воспроизведение трека по времени с
 * переходом к сходам и ссылкой на эпизод. Когда поток сообщает о новой
 * ревизии рейса или действие изменило решение, данные перечитываются без
 * мигания экрана. В демо-режиме рядом показан эталон генератора. В одну
 * колонку (телефон, планшет) решение идёт сразу после карты, остановки -
 * сразу после решения, а эталон генератора - в конце. Отчёт по рейсу и
 * ссылка на эпизод повтора подтверждаются всплывающими уведомлениями.
 */
import { useCallback, useEffect, useMemo, useState } from 'react';
import { isMissingEndpoint } from '../api/client';
import type { TripCard, TripSummary } from '../api/types';
import { useLive, useSession } from '../app/context';
import { usePattern, usePutCard } from '../app/data';
import { formatRoute, tripRoute, type TripView } from '../app/router';
import { useAsync } from '../app/useAsync';
import { Icon } from '../components/Icon';
import { TripActionsBar } from '../components/TripActions';
import { TripMap, useTripGeometry, tripLegend } from '../components/TripMap';
import { CoverageFacts, DeviationList, EventsTable, GapList, recomputedFrom, StopRows, usePolicy, VerdictPanel, windowText } from '../components/TripParts';
import { MapCanvas } from '../components/MapCanvas';
import { useToast } from '../components/Toasts';
import { Badge, Card, DemoBadge, ErrorState, Legend, Loading, PageHeader, VerdictPill } from '../components/ui';
import { formatClock, formatDateTime, formatTime, formatWindow, timeZoneLabel } from '../domain/format';
import { deviationNumber, deviations, stopProgress, terminals, tripTitle } from '../domain/trip';
import { lifecycleView, statusView } from '../domain/verdict';
import { tripLayers } from '../domain/tripMap';
import { toLngLat } from '../domain/geometry';

/** Вкладки карточки рейса. */
const TABS: { view: TripView; label: string }[] = [
  { view: 'overview', label: 'Обзор' },
  { view: 'stops', label: 'Остановки и зачёт' },
  { view: 'events', label: 'События' },
  { view: 'replay', label: 'Повтор' },
];

/** Подпись решения с окончательностью: "Незачёт · окончательный". */
function verdictLabel(c: TripCard): string {
  const base = c.verdict.manual ? (c.verdict.manual.result === 'PASS' ? 'Ручной зачёт' : 'Ручной незачёт') : c.result === 'PASS' ? 'Зачёт' : c.result === 'FAIL' ? 'Незачёт' : 'Неизвестно';
  return `${base} · ${statusView(c.status).label.toLowerCase()}`;
}

/** Подпись решения на карте по состоянию: "Предв. · Неизвестно", "Незачёт · недостаточно данных", "Незачёт · пересчитан". */
function stateLabel(c: TripCard, recomputed: boolean): string {
  const base = c.result === 'PASS' ? 'Зачёт' : c.result === 'FAIL' ? 'Незачёт' : 'Неизвестно';
  if (c.verdict.manual) {
    return verdictLabel(c);
  }
  if (c.status === 'PROVISIONAL') {
    return `Предв. · ${base}`;
  }
  if (recomputed) {
    return `${base} · пересчитан`;
  }
  return c.reason_codes.includes('INSUFFICIENT_EVIDENCE') ? `${base} · недостаточно данных` : verdictLabel(c);
}

/** Строка CSV из значений values. */
function csvRow(values: (string | number)[]): string {
  return values.map((v) => `"${String(v).replace(/"/g, '""')}"`).join(';');
}

/** Скачивает отчёт по рейсу в CSV (разделитель ";", кодировка UTF-8 с BOM для Excel) и возвращает имя файла. */
export function downloadTripReport(c: TripCard, title: string): string {
  const v = c.verdict;
  const lines = [
    csvRow(['Рейс', c.trip_id, title]),
    csvRow(['ТС', c.vehicle_id]),
    csvRow(['Итог', c.result, c.status, (v.reason_codes ?? []).join(', ')]),
    csvRow(['Критерии', `A ${v.criterion_a.state}`, `B ${v.criterion_b.state}`, `C ${v.criterion_c.state}`]),
    csvRow(['Ревизия', c.revision, v.change_reason ?? '']),
    '',
    csvRow(['№', 'Остановка', 'КП', 'План', 'Факт', 'Отклонение, с', 'Статус']),
    ...(v.stops ?? []).map((s) => csvRow([s.seq, s.name, s.is_checkpoint ? 'да' : '', s.planned_time ?? '', s.actual_time ?? '', s.delta_s ?? '', s.status])),
    '',
    csvRow(['Событие', 'Начало (не раньше)', 'Начало (не позже)', 'Конец (не раньше)', 'Конец (не позже)', 'Длительность, с', 'Удаление, м', 'Подтверждено']),
    ...[...(v.violations ?? []), ...(v.gaps ?? []), ...(v.quality_events ?? []), ...(v.dwells ?? [])].map((e) =>
      csvRow([e.type, e.start.earliest, e.start.latest, e.end.earliest, e.end.latest, e.observed_duration_s, e.max_distance_m ?? '', e.confirmed ? 'да' : 'нет']),
    ),
  ];
  const url = URL.createObjectURL(
    new Blob([`\ufeff${lines.join('\r\n')}\r\n`], {
      type: 'text/csv;charset=utf-8',
    }),
  );
  const a = document.createElement('a');
  a.href = url;
  a.download = `trip-${c.trip_id}-rev${String(c.revision)}.csv`;
  a.click();
  URL.revokeObjectURL(url);
  return a.download;
}

/** Итог дня по сводкам рейсов потока: завершено, зачтено, не зачтено, со сходом, в пути. */
function dayLine(trips: TripSummary[], at: number, readOnly: boolean): string {
  const day = new Date(at).toLocaleDateString('sv');
  const today = trips.filter((t) => new Date(t.planned_start).toLocaleDateString('sv') === day);
  const finished = today.filter((t) => t.lifecycle === 'FINISHED');
  const parts = [
    `рейсов завершено ${String(finished.length)}`,
    `зачтено ${String(finished.filter((t) => t.result === 'PASS').length)}`,
    `не зачтено ${String(finished.filter((t) => t.result === 'FAIL').length)}`,
    `со сходом ${String(today.filter((t) => t.reason_codes.includes('OFF_ROUTE')).length)}`,
    `в пути ${String(today.filter((t) => t.lifecycle === 'IN_PROGRESS').length)} (вне процента)`,
  ];
  return `Итог на ${formatTime(new Date(at).toISOString()).slice(0, 5)}: ${parts.join(' · ')}${readOnly ? ' · только просмотр' : ''}`;
}

/** Плановое и фактическое окно рейса: "План 10:00-10:28 · факт 10:01-10:29". */
function windows(c: TripCard, start: string, end: string): string {
  const stops = c.verdict.stops ?? [];
  const first = stops.find((s) => s.actual_time)?.actual_time;
  const last = stops.findLast((s) => s.actual_time)?.actual_time;
  if (c.lifecycle === 'IN_PROGRESS') {
    return `План ${formatWindow(start, end)}${first ? ` · в пути с ${formatClock(first)}` : ''}`;
  }
  return `План ${formatWindow(start, end)}${first ? ` · факт ${formatClock(first)}-${last && c.lifecycle === 'FINISHED' ? formatClock(last) : '...'}` : ''}`;
}

/** Экран рейса tripId на вкладке view; at - момент эпизода повтора из ссылки. */
export function TripScreen({ tripId, view, at }: { tripId: string; view: TripView; at: string }) {
  const { client, signOut, caps } = useSession();
  const { state, now } = useLive();
  const notify = useToast();
  const put = usePutCard();
  const summary = state.trips[tripId];
  const liveRevision = summary?.revision ?? 0;
  const card = useAsync(`trip:${tripId}`, (signal) => client.trip(tripId, signal), String(liveRevision));
  const revisions = useAsync(`revisions:${tripId}`, (signal) => client.revisions(tripId, signal), String(liveRevision));
  const pattern = usePattern(card.data?.pattern_id ?? summary?.pattern_id ?? '');
  const reloadCard = card.reload;
  const reloadRevisions = revisions.reload;
  const changed = useCallback(() => {
    reloadCard();
    reloadRevisions();
  }, [reloadCard, reloadRevisions]);
  useEffect(() => {
    if (card.data) {
      put(card.data);
    }
  }, [card.data, put]);
  const start = summary?.planned_start ?? card.data?.verdict.stops?.[0]?.planned_time ?? '';
  const end = summary?.planned_end ?? card.data?.verdict.stops?.at(-1)?.planned_time ?? '';
  const title = start
    ? tripTitle(
        {
          planned_start: start,
          planned_end: end,
          pattern_id: card.data?.pattern_id ?? summary?.pattern_id ?? '',
        },
        pattern,
      )
    : `Рейс ${tripId}`;
  const vehicle = card.data?.vehicle_id || summary?.vehicle_id || '';
  const subtitle = [vehicle || 'ТС не назначено', terminals(pattern), start ? new Date(start).toLocaleDateString('ru-RU') : '', tripId, `время местное, ${timeZoneLabel(new Date(now))}`].filter((s) => s !== '').join(' · ');
  const head = (
    <>
      <PageHeader
        title={`Рейс ${title}`}
        subtitle={subtitle}
        aside={
          card.data ? (
            <>
              {card.data.lifecycle === 'IN_PROGRESS' ? (
                <a className="btn btn--outline" href={formatRoute(tripRoute(tripId, 'eta'))}>
                  Прогноз прибытия
                </a>
              ) : null}
              <button
                type="button"
                className="btn btn--primary"
                onClick={() => {
                  if (card.data) {
                    notify.success('Отчёт по рейсу сформирован', { text: `Файл ${downloadTripReport(card.data, title)}: остановки, критерии и события ревизии ${String(card.data.revision)}.` });
                  }
                }}
              >
                Сформировать отчёт
              </button>
            </>
          ) : null
        }
      />
      <nav className="tabs tabs--trip" aria-label="Разделы рейса">
        {TABS.map((t) => (
          <a key={t.view} className="tab" href={formatRoute(tripRoute(tripId, t.view))} aria-current={t.view === view ? 'page' : undefined}>
            {t.label}
          </a>
        ))}
      </nav>
      <p className="subhead">{dayLine(Object.values(state.trips), now, !caps.decide && !caps.recompute)}</p>
    </>
  );
  if (card.loading) {
    return (
      <>
        {head}
        <Loading text="Загружаем карточку рейса" />
      </>
    );
  }
  if (!card.data) {
    return (
      <>
        {head}
        {card.error ? <ErrorState error={card.error} onRetry={card.reload} onSignOut={signOut} /> : null}
      </>
    );
  }
  const c = card.data;
  const stale = card.refreshing || liveRevision > c.revision;
  const devs = deviations(c.verdict);
  const verdictCard = (
    <Card title={`Решение по рейсу${c.status === 'PROVISIONAL' && c.lifecycle !== 'SCHEDULED' ? ' · предварительное' : ''}`} titleId="verdict-title">
      {view === 'stops' ? (
        <div className="row">
          <VerdictPill result={c.result} status={c.status} lifecycle={c.lifecycle} label={verdictLabel(c)} manual={Boolean(c.verdict.manual)} />
          <Badge>Правила зачёта v{c.verdict.policy_version}</Badge>
        </div>
      ) : null}
      <VerdictPanel card={c} revisions={revisions.data?.items ?? null} actions={<TripActionsBar card={c} onChanged={changed} />} now={now} />
    </Card>
  );
  const gapsOnly = devs.length === 0 && (c.verdict.gaps ?? []).length > 0;
  const deviationsCard = gapsOnly ? (
    <Card title={`Разрывы наблюдений · ${String((c.verdict.gaps ?? []).length)}`} titleId="gaps-title" className="card--deviations">
      <GapList card={c} />
    </Card>
  ) : (
    <Card title={`Сходы рейса · ${String(devs.length)}`} titleId="deviations-title" className="card--deviations">
      <DeviationList card={c} />
    </Card>
  );
  return (
    <>
      {head}
      <p className="sr-only" aria-live="polite">
        {stale ? 'Получена новая ревизия решения, обновляем карточку' : `Показана ревизия ${String(c.revision)}`}
      </p>
      {stale ? (
        <p className="banner banner--info">
          <Icon name="refresh" size={18} />
          Получена новая ревизия решения, обновляем карточку...
        </p>
      ) : null}
      {card.error ? <ErrorState error={card.error} onRetry={card.reload} onSignOut={signOut} /> : null}
      {view === 'overview' ? (
        <div className="grid-main grid-main--trip">
          <div className="stack">
            <Card label="Карта рейса" id="evidence">
              <div className="row">
                <Badge>
                  {lifecycleView(c.lifecycle).label}
                  {stopProgress(c.verdict) ? ` · ${stopProgress(c.verdict)}` : ''}
                </Badge>
                <VerdictPill result={c.result} status={c.status} lifecycle={c.lifecycle} label={stateLabel(c, recomputedFrom(c, revisions.data?.items ?? null) !== null)} manual={Boolean(c.verdict.manual)} />
                {start ? <span className="muted">{windows(c, start, end)}</span> : null}
              </div>
              <TripMap tripId={c.trip_id} verdict={c.verdict} height={340} />
            </Card>
            <TruthPanel tripId={c.trip_id} />
          </div>
          <div className="stack">
            {verdictCard}
            {deviationsCard}
          </div>
        </div>
      ) : null}
      {view === 'stops' ? (
        <div className="grid-side grid-side--trip">
          <div className="stack">
            {verdictCard}
            {deviationsCard}
          </div>
          <StopsCard card={c} />
        </div>
      ) : null}
      {view === 'events' ? <TripEvents card={c} /> : null}
      {view === 'replay' ? <Replay key={at} card={c} vehicle={vehicle} start={start} end={end} at={at} /> : null}
    </>
  );
}

/** Остановки «план и факт» с итогом посещения и правилами окна. */
function StopsCard({ card }: { card: TripCard }) {
  const { now } = useLive();
  const policy = usePolicy();
  const sc = card.verdict.stop_counts;
  const tone = card.verdict.criterion_b.state === 'FAIL' ? 'text-fail' : card.verdict.criterion_b.state === 'PASS' ? 'text-pass' : '';
  return (
    <Card title="Остановки · план и факт" titleId="stops-title">
      <div className="row row--between">
        <p className={`subhead ${tone}`}>
          Посещено {sc.visited} · в окне {sc.on_time} · нужно {sc.required}
        </p>
        <p className="caption">{[policy ? `Окно ${windowText(policy)} · радиус ${String(policy.stop_radius_m)} м (правила v${String(policy.version)})` : '', timeZoneLabel(new Date(now))].filter((s) => s !== '').join(' · ')}</p>
      </div>
      <StopRows card={card} />
    </Card>
  );
}

/** Вкладка «События»: нарушения, разрывы, качество ГЛОНАСС/GPS, стоянки и полнота данных. */
function TripEvents({ card }: { card: TripCard }) {
  const v = card.verdict;
  return (
    <div className="stack">
      <Card title="Нарушения и сходы" titleId="violations-title">
        <EventsTable events={v.violations ?? []} empty="Нарушений и сходов не зафиксировано." caption="Нарушения и сходы рейса" />
      </Card>
      <Card title="Разрывы данных и качество ГЛОНАСС/GPS" titleId="quality-title">
        <h3 className="subhead">Разрывы наблюдений</h3>
        <EventsTable events={v.gaps ?? []} empty={card.coverage.gap_count > 0 ? `Разрывов: ${String(card.coverage.gap_count)}; подробности сервер пока не передаёт.` : 'Разрывов не зафиксировано.'} caption="Разрывы наблюдений" />
        <h3 className="subhead">События качества ГЛОНАСС/GPS</h3>
        <EventsTable events={v.quality_events ?? []} empty="Выбросов координат, помех, подмены и недостоверной скорости не зафиксировано." caption="События качества ГЛОНАСС/GPS" />
        <h3 className="subhead">Полнота данных</h3>
        <CoverageFacts card={card} />
      </Card>
      <Card title="Длительные стоянки" titleId="dwells-title">
        <EventsTable events={v.dwells ?? []} empty="Длительных стоянок вне конечных не зафиксировано." caption="Длительные стоянки" />
      </Card>
    </div>
  );
}

/** Скорости повтора. */
const SPEEDS = [1, 4, 16, 64];

/** Время "ЧЧ:ММ:СС" от начала шкалы. */
function clock(ms: number): string {
  const s = Math.max(0, Math.round(ms / 1000));
  return [Math.floor(s / 3600), Math.floor((s % 3600) / 60), s % 60].map((n) => String(n).padStart(2, '0')).join(':');
}

/** Повтор рейса: карта на момент времени, проигрыватель, переходы к сходам и ссылка на эпизод; новый момент at в адресе (ссылка на эпизод) открывает повтор заново. */
function Replay({ card, vehicle, start, end, at }: { card: TripCard; vehicle: string; start: string; end: string; at: string }) {
  const { now } = useLive();
  const notify = useToast();
  const { pattern, track } = useTripGeometry(card.trip_id, card.verdict);
  const points = track.data?.items ?? [];
  const trackMissing = track.error !== null && isMissingEndpoint(track.error);
  const from = Math.min(Date.parse(start) || Infinity, points[0] ? Date.parse(points[0].event_time) : Infinity);
  const lastPoint = points.at(-1);
  const to = Math.max(Date.parse(end) || 0, lastPoint ? Date.parse(lastPoint.event_time) : 0);
  const [t, setT] = useState(() => (at ? Date.parse(at) : NaN));
  const [playing, setPlaying] = useState(false);
  const [speed, setSpeed] = useState(4);
  const [copied, setCopied] = useState<string | null>(null);
  const cur = Number.isNaN(t) ? from : Math.min(Math.max(t, from), to);
  useEffect(() => {
    if (!playing) {
      return;
    }
    const id = window.setInterval(() => {
      setT((prev) => {
        const next = (Number.isNaN(prev) ? from : prev) + 250 * speed;
        if (next >= to) {
          setPlaying(false);
          return to;
        }
        return next;
      });
    }, 250);
    return () => {
      window.clearInterval(id);
    };
  }, [playing, speed, from, to]);
  const devs = deviations(card.verdict);
  const layers = useMemo(() => (pattern.data ? tripLayers(pattern.data, track.data, card.verdict, cur, null) : null), [pattern.data, track.data, card.verdict, cur]);
  if (pattern.loading || track.loading) {
    return <Loading text="Загружаем трек рейса" />;
  }
  if (!pattern.data || !layers || !Number.isFinite(from) || to <= from) {
    return (
      <Card label="Повтор рейса">
        <p className="muted">Повтор доступен, когда сервер передаёт трассу маршрута и трек рейса.</p>
      </Card>
    );
  }
  const pos = layers.last?.pos;
  const markers = pos
    ? [
        ...layers.markers,
        {
          id: 'bus',
          lngLat: toLngLat(pos),
          label: vehicle || 'ТС',
          description: `ТС ${vehicle} в ${formatTime(new Date(cur).toISOString())}`,
          tone: 'bus' as const,
        },
      ]
    : layers.markers;
  const share = () => {
    const link = `${window.location.origin}${window.location.pathname}${formatRoute(tripRoute(card.trip_id, 'replay', new Date(cur).toISOString()))}`;
    const moment = formatTime(new Date(cur).toISOString());
    const failed = () => {
      setCopied(link);
      notify.warning('Ссылка не скопирована', { text: 'Браузер не дал доступ к буферу обмена: ссылка показана под кнопкой, скопируйте её вручную.' });
    };
    if (typeof navigator.clipboard === 'undefined') {
      failed();
      return;
    }
    navigator.clipboard.writeText(link).then(
      () => {
        setCopied(null);
        notify.success('Ссылка на эпизод скопирована', { text: `Эпизод с ${moment}. Откроется только пользователям с доступом к рейсу после входа.` });
      },
      failed,
    );
  };
  const played = ((cur - from) / (to - from)) * 100;
  return (
    <Card label="Повтор рейса">
      <div className="row">
        <Badge tone="info">{card.lifecycle === 'FINISHED' ? 'Запись · не live' : `Идёт рейс · данные до ${formatTime(card.last_received_at)}`}</Badge>
        <Legend items={tripLegend(true)} />
      </div>
      <MapCanvas ariaLabel={`Повтор рейса ${card.trip_id}`} lines={layers.lines} points={layers.points} markers={markers} fit={layers.fit} fitKey={`replay:${card.trip_id}`} height={400} />
      {trackMissing ? <p className="caption">Трек рейса сервер пока не передаёт: в повторе видны план, остановки и КП, положение ТС не показывается.</p> : null}
      <div className="player">
        <button
          type="button"
          className="player__btn"
          aria-label="В начало"
          onClick={() => {
            setT(from);
          }}
        >
          <Icon name="skip-back" size={24} />
        </button>
        <button
          type="button"
          className="player__btn"
          aria-label={playing ? 'Пауза' : 'Воспроизвести'}
          onClick={() => {
            if (!playing && cur >= to) {
              setT(from);
            }
            setPlaying((p) => !p);
          }}
        >
          <Icon name={playing ? 'pause' : 'play'} size={24} />
        </button>
        <span className="player__time">
          {clock(cur - from)} / {clock(to - from)}
        </span>
        <label className="filter">
          <span aria-hidden="true">×{speed}</span>
          <Icon name="chevron-down" size={16} />
          <select
            aria-label="Скорость повтора"
            value={speed}
            onChange={(e) => {
              setSpeed(Number(e.target.value));
            }}
          >
            {SPEEDS.map((s) => (
              <option key={s} value={s}>
                ×{s}
              </option>
            ))}
          </select>
        </label>
        <div className="timeline">
          <div className="timeline__events" aria-hidden="true">
            {devs.map((e) => {
              const a = ((Date.parse(e.start.earliest) - from) / (to - from)) * 100;
              const b = ((Date.parse(e.end.latest) - from) / (to - from)) * 100;
              return (
                <span
                  key={e.id}
                  className="timeline__event"
                  style={{
                    left: `${String(a)}%`,
                    width: `${String(Math.max(0.8, b - a))}%`,
                  }}
                />
              );
            })}
          </div>
          <input
            type="range"
            aria-label="Момент повтора"
            min={from}
            max={to}
            step={1000}
            value={cur}
            style={{ ['--played' as string]: `${String(played)}%` }}
            onChange={(e) => {
              setT(Number(e.target.value));
            }}
          />
        </div>
        <span className="muted">
          {formatTime(new Date(cur).toISOString())} ({timeZoneLabel(new Date(now))}) · шкала {formatWindow(new Date(from).toISOString(), new Date(to).toISOString())}
        </span>
      </div>
      <div className="row">
        {devs.map((e, i) => (
          <button
            key={e.id}
            type="button"
            className="btn btn--primary"
            onClick={() => {
              setPlaying(false);
              setT(Date.parse(e.start.earliest) - 10_000);
            }}
          >
            Сход {deviationNumber(i)} · {formatTime(e.start.latest)}
          </button>
        ))}
        <button type="button" className="btn btn--outline" onClick={share}>
          Поделиться эпизодом
        </button>
        <span className="caption">{copied ?? `Ссылка откроется только пользователям с доступом к рейсу после входа · с ${formatTime(new Date(cur).toISOString())}`}</span>
      </div>
    </Card>
  );
}

/** Эталон генератора по рейсу: только в демо-режиме, в решение не входит. */
function TruthPanel({ tripId }: { tripId: string }) {
  const { demo } = useSession();
  const { now } = useLive();
  const truth = demo ? demo.truth(tripId) : null;
  if (!demo || !truth) {
    return null;
  }
  const label = (r: string | null) => (r === 'PASS' ? 'Зачёт' : r === 'FAIL' ? 'Незачёт' : r === 'UNKNOWN' ? 'Недостаточно данных' : 'ещё нет');
  return (
    <Card title="Эталон генератора" titleId="truth-title" action={<DemoBadge>Только демо</DemoBadge>} className="card--truth">
      <p className="muted">
        Разметка заложена генератором до передачи точек и не участвует в решении. Ожидалось: {label(truth.expected)}; модуль контроля: {label(truth.actual)}.
      </p>
      <dl className="facts facts--pair facts--compact">
        <div>
          <dt>Заложено</dt>
          <dd>{truth.events.length > 0 ? truth.events.map((e) => `${e.label} в ${formatTime(new Date(e.start).toISOString())}`).join('; ') : 'событий нет'}</dd>
        </div>
        <div>
          <dt>Обнаружено</dt>
          <dd>{truth.detected.length > 0 ? truth.detected.map((d) => `${d.label}${d.matched ? ' - совпало' : ' - нет в эталоне'}`).join('; ') : 'событий нет'}</dd>
        </div>
      </dl>
      <p className="caption">Время сверки: {formatDateTime(new Date(now).toISOString())}</p>
    </Card>
  );
}
