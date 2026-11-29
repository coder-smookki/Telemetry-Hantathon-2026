/**
 * Части карточки рейса TL2: решение по рейсу с критериями A, B, C
 * (TL2/CriterionRow), итоговой формулой, ручным решением и историей;
 * список сходов рейса; остановки «план и факт» (TL2/StopRow) со вставками
 * сходов между остановками; таблица событий; полнота данных; история
 * ревизий с причинами пересмотра и ручными решениями (кто, когда, почему).
 * Длинные части сворачиваются: у остановок есть вкладка «Отклонения и
 * сходы», таблица событий и история ревизий показывают начало списка с
 * кнопкой «Показать ещё».
 */
import { useState, type ReactNode } from 'react';
import { isMissingEndpoint } from '../api/client';
import type { ControlEvent, Criterion, PolicyVersion, StopVisit, TripCard, Verdict } from '../api/types';
import { useSession } from '../app/context';
import { formatRoute, tripRoute } from '../app/router';
import { useAsync } from '../app/useAsync';
import { useLimit } from '../app/useLimit';
import { beaconConfirmed } from '../domain/evidence';
import { formatDateTime, formatDelta, formatDistance, formatDuration, formatTime, plural } from '../domain/format';
import { candidates, coveragePct, deviationNumber, deviations, durationRange, eventSpan, legText, stopNumber } from '../domain/trip';
import { eventDuration, eventKind, manualView, parseChangeReason, resultView, statusView, triView, verdictResultView } from '../domain/verdict';
import { Icon } from './Icon';
import { Badge, Chip, Dialog, Empty, ListLink, Segmented, ShowMore, Tag, VerdictPill } from './ui';

/** Действующие правила зачёта из GET /api/v1/policy; null, пока сервер их не отдаёт. */
export function usePolicy(): PolicyVersion | null {
  const { client } = useSession();
  const book = useAsync('policy', (signal) =>
    client.policy(signal).catch((err: unknown) => {
      if (isMissingEndpoint(err)) {
        return null;
      }
      throw err;
    }),
  );
  return book.data?.active ?? null;
}

/** Окно допуска по правилам: "-10/+15 мин". */
export function windowText(p: PolicyVersion): string {
  return `-${String(Math.round(p.early_tolerance_s / 60))}/+${String(Math.round(p.late_tolerance_s / 60))} мин`;
}

/** Значок и тон состояния критерия. */
function criterionLook(c: Criterion): { icon: 'circle-check' | 'cross' | 'question' | 'minus'; tone: string; label: string } {
  if (!c.enabled) {
    return { icon: 'minus', tone: 'neutral', label: 'отключён' };
  }
  const t = triView(c.state);
  return { icon: c.state === 'PASS' ? 'circle-check' : c.state === 'FAIL' ? 'cross' : 'question', tone: t.tone, label: t.label };
}

/** Строка критерия TL2/CriterionRow: значок, название, состояние и пояснение. */
function CriterionRow({ name, c, hint }: { name: string; c: Criterion; hint: string }) {
  const look = criterionLook(c);
  return (
    <li className="criteria__item">
      <Icon name={look.icon} size={24} className={`criteria__icon criteria__icon--${look.tone}`} />
      <span className="criteria__body">
        <span className="criteria__head">
          <span className="criteria__title">{name}</span>
          <span className={`criteria__state criteria__state--${look.tone}`}>{look.label}</span>
        </span>
        <span className="criteria__hint">{hint}</span>
      </span>
    </li>
  );
}

/** Пояснение критерия A по контрольным пунктам. */
function hintA(v: Verdict): string {
  const cps = (v.stops ?? []).filter((s) => s.is_checkpoint);
  if (cps.length === 0) {
    return 'Контрольные пункты не заданы в плане маршрута.';
  }
  const ok = cps.filter((s) => s.status === 'ON_TIME').length;
  if (ok === cps.length) {
    return `${String(ok)} из ${String(cps.length)} в окне`;
  }
  return cps
    .map((s) => `${stopNumber(s.seq)} ${s.name} ${s.status === 'ON_TIME' && s.actual_time ? `в окне ${formatTime(s.actual_time)}` : s.status === 'UNKNOWN' ? '- нет точек' : s.status === 'PENDING' ? '- ожидается' : `- ${stopStatusWord(s)}`}`)
    .join(' · ');
}

/** Пояснение критерия B по остановкам. */
function hintB(v: Verdict, p: PolicyVersion | null): string {
  const sc = v.stop_counts;
  const unknown = (v.stops ?? []).filter((s) => s.status === 'UNKNOWN').length;
  const tail = p ? ` (${String(p.stop_min_pct)} %)` : '';
  return `${String(sc.on_time)} из ${String(sc.total)} в окне${unknown > 0 ? `, ${String(unknown)} без данных` : ''}, нужно ${String(sc.required)}${tail}`;
}

/** Пояснение критерия C по трассе; now - текущее время для потери связи. */
function hintC(card: TripCard, p: PolicyVersion | null, now: number): string {
  const v = card.verdict;
  const devs = deviations(v);
  const threshold = p ? ` > ${String(p.trace_threshold_m)} м` : '';
  const late = (card.change_reason ?? '').startsWith('late data') ? ' · по досланным точкам' : '';
  if (devs.length === 1 && devs[0]) {
    const e = devs[0];
    return `сход ${formatDistance(e.max_distance_m)}${threshold} · ${formatTime(e.start.latest)}-${formatTime(e.end.earliest)}${late}`;
  }
  if (devs.length > 1) {
    const max = Math.max(...devs.map((e) => e.max_distance_m ?? 0));
    return `${String(devs.length)} ${plural(devs.length, 'подтверждённый сход', 'подтверждённых схода', 'подтверждённых сходов')} с маршрута, наибольший ${formatDistance(max)}${threshold}`;
  }
  if (v.criterion_c.state === 'UNKNOWN') {
    if (card.lifecycle === 'IN_PROGRESS' && card.last_received_at) {
      return `нет связи с ${formatTime(card.last_received_at)} (${formatDuration((now - Date.parse(card.last_received_at)) / 1000)})`;
    }
    const gap = (v.gaps ?? []).reduce((m, g) => Math.max(m, g.observed_duration_s), 0);
    return gap > 0 ? `пробел ${formatDuration(gap)} > 300 с` : 'данных недостаточно, чтобы доказать проезд без схода';
  }
  return 'сходов с маршрута не обнаружено';
}

/** Слово статуса непосещённой остановки. */
function stopStatusWord(s: StopVisit): string {
  return s.status === 'MISSED' ? 'пропущен' : s.status === 'PENDING' ? 'ожидается' : 'нет данных';
}

/** Ревизия, после которой изменился итог: пересчёт или досланные точки; null, если итог не менялся. */
export function recomputedFrom(card: TripCard, revisions: Verdict[] | null): Verdict | null {
  const reason = card.change_reason ?? '';
  if (!revisions || !(reason.startsWith('recompute') || reason.startsWith('late data'))) {
    return null;
  }
  const prev = [...revisions].filter((r) => r.revision < card.revision).sort((a, b) => b.revision - a.revision)[0];
  return prev && prev.result !== card.result ? prev : null;
}

/** Мета-строка решения по состоянию рейса: в пути, недостаточно данных, пересчитан или обычная. */
export function verdictMeta(card: TripCard, revisions: Verdict[] | null = null): string {
  const v = card.verdict;
  const pct = coveragePct(card.coverage);
  const cov = pct === null ? '' : `покрытие ${String(pct)} % (${card.lifecycle === 'IN_PROGRESS' ? 'порог' : 'нужно'} 80 %)`;
  const rules = `правила v${String(v.policy_version)}`;
  if (card.lifecycle === 'IN_PROGRESS') {
    return ['Пересчитывается по мере поступления точек', card.last_event_time ? `данные по ${formatTime(card.last_event_time)}` : 'точек ещё нет', cov, rules].filter((s) => s !== '').join(' · ');
  }
  const prev = recomputedFrom(card, revisions);
  if (prev) {
    return [`Ревизия ${String(card.revision)} · пересчитан ${card.evaluated_at ? formatTime(card.evaluated_at).slice(0, 5) : ''}`, `было: ${resultView(prev.result, prev.lifecycle).label} (ревизия ${String(prev.revision)}, ${formatTime(prev.evaluated_at).slice(0, 5)})`, (card.change_reason ?? '').startsWith('late data') ? 'досланы точки' : 'пересчёт', rules].join(' · ');
  }
  if ((v.reason_codes ?? []).includes('INSUFFICIENT_EVIDENCE')) {
    const gap = [...(v.gaps ?? [])].sort((a, b) => b.observed_duration_s - a.observed_duration_s)[0];
    return [`Ревизия ${String(card.revision)} · окончательный · ${card.evaluated_at ? formatTime(card.evaluated_at).slice(0, 5) : ''}`, cov, gap ? `пробел ${formatTime(gap.start.earliest).slice(0, 5)}-${formatTime(gap.end.latest).slice(0, 5)} (${formatDuration(gap.observed_duration_s)})` : '', 'если данные придут - пересчитаем'].filter((s) => s !== '').join(' · ');
  }
  return [
    `Ревизия ${String(card.revision)}`,
    card.evaluated_at ? `рассчитано ${formatTime(card.evaluated_at)}` : 'ещё не рассчитано',
    `правила зачёта v${String(v.policy_version)}`,
    `план ${v.plan_version}`,
    pct === null ? '' : `покрытие ${String(pct)} %`,
    card.last_event_time ? `последняя точка ${formatTime(card.last_event_time)} (получена ${formatTime(card.last_received_at)})` : '',
  ]
    .filter((s) => s !== '')
    .join(' · ');
}

/** Итоговая формула по состоянию рейса. */
function formula(card: TripCard, op: string, label: string): ReactNode {
  const v = card.verdict;
  if (card.lifecycle === 'IN_PROGRESS') {
    return (
      <>
        Итог пока: (A {op} B) И C {'->'} <span className="verdict__label">{label}</span> · окончательно - после завершения рейса
      </>
    );
  }
  if ((v.reason_codes ?? []).includes('INSUFFICIENT_EVIDENCE')) {
    return (
      <>
        Итог: после завершения неизвестно {'->'} <span className="verdict__label">{label}</span>: недостаточно данных · правила v{v.policy_version}
      </>
    );
  }
  return (
    <>
      Итог: (A {op} B) И C {'->'} <span className="verdict__label">{label}</span> · {statusView(v.status).label.toLowerCase()} · правила зачёта v{v.policy_version}
    </>
  );
}

/** Решение по рейсу: мета-строка, критерии, формула, ручное решение, история и действия. */
export function VerdictPanel({ card, revisions, actions, now }: { card: TripCard; revisions: Verdict[] | null; actions: ReactNode; now: number }) {
  const v = card.verdict;
  const policy = usePolicy();
  const [history, setHistory] = useState(false);
  const [compare, setCompare] = useState(false);
  const prev = recomputedFrom(card, revisions);
  const current = revisions?.find((r) => r.revision === card.revision) ?? v;
  const op = (policy?.combine ?? 'OR') === 'OR' ? 'ИЛИ' : 'И';
  const result = verdictResultView(v);
  return (
    <>
      <p className="meta-line">{verdictMeta(card, revisions)}</p>
      {v.manual ? (
        <div className="manual" aria-label="Ручное решение диспетчера">
          <p className="manual__head">
            <Tag tone={manualView(v.manual).tone}>{manualView(v.manual).label}</Tag>
            <span>
              {v.manual.decided_by || 'диспетчер'}, {formatDateTime(v.manual.decided_at)}
            </span>
          </p>
          <p className="manual__reason">Причина: «{v.manual.reason}»</p>
          <p className="manual__auto">Автоматическое решение: {v.auto_result ? resultView(v.auto_result, v.lifecycle).label : 'не передано сервером'}</p>
        </div>
      ) : null}
      <ul className="criteria" aria-label="Критерии зачёта">
        <CriterionRow name="A · КП" c={v.criterion_a} hint={hintA(v)} />
        <CriterionRow name="B · Остановки" c={v.criterion_b} hint={hintB(v, policy)} />
        <CriterionRow name="C · Трасса" c={v.criterion_c} hint={hintC(card, policy, now)} />
      </ul>
      <p className="verdict-formula">{formula(card, op, result.label)}</p>
      {revisions ? (
        <button
          type="button"
          className="link-btn"
          onClick={() => {
            setHistory(true);
          }}
        >
          История решения ({revisions.length}) ›
        </button>
      ) : null}
      {prev ? (
        <Badge tone="warning">
          Пересчитан · {resultView(prev.result, prev.lifecycle).label} {'->'} {resultView(card.result, card.lifecycle).label}
        </Badge>
      ) : null}
      {actions}
      {prev ? (
        <button
          type="button"
          className="btn btn--outline btn--block"
          onClick={() => {
            setCompare(true);
          }}
        >
          Сравнить ревизии {prev.revision} и {card.revision}
        </button>
      ) : null}
      <Dialog
        open={compare}
        wide
        title={prev ? `Ревизии ${String(prev.revision)} и ${String(card.revision)}` : 'Сравнение ревизий'}
        onClose={() => {
          setCompare(false);
        }}
      >
        <div className="dialog__body">{prev ? <RevisionCompare a={prev} b={current} /> : null}</div>
      </Dialog>
      <Dialog
        open={history}
        wide
        title="История решения"
        onClose={() => {
          setHistory(false);
        }}
      >
        <div className="dialog__body">{revisions ? <RevisionHistory items={revisions} current={card.revision} /> : null}</div>
      </Dialog>
    </>
  );
}

/** Сравнение двух ревизий: итог, статус, критерии, причины, остановки и сходы. */
function RevisionCompare({ a, b }: { a: Verdict; b: Verdict }) {
  const rows: [string, string, string][] = [
    ['Итог', resultView(a.result, a.lifecycle).label, resultView(b.result, b.lifecycle).label],
    ['Статус', statusView(a.status).label, statusView(b.status).label],
    ['A · КП', triView(a.criterion_a.state).label, triView(b.criterion_a.state).label],
    ['B · Остановки', triView(a.criterion_b.state).label, triView(b.criterion_b.state).label],
    ['C · Трасса', triView(a.criterion_c.state).label, triView(b.criterion_c.state).label],
    ['Остановок в окне', `${String(a.stop_counts.on_time)} из ${String(a.stop_counts.total)}`, `${String(b.stop_counts.on_time)} из ${String(b.stop_counts.total)}`],
    ['Сходов', String(deviations(a).length), String(deviations(b).length)],
    ['Точек', String(a.coverage.usable_points), String(b.coverage.usable_points)],
    ['Причины', (a.reason_codes ?? []).join(', ') || '-', (b.reason_codes ?? []).join(', ') || '-'],
    ['Рассчитано', formatDateTime(a.evaluated_at), formatDateTime(b.evaluated_at)],
  ];
  return (
    <div className="table-wrap">
      <table className="table">
        <caption className="sr-only">Сравнение ревизий</caption>
        <thead>
          <tr>
            <th scope="col">Поле</th>
            <th scope="col">Ревизия {a.revision}</th>
            <th scope="col">Ревизия {b.revision}</th>
          </tr>
        </thead>
        <tbody>
          {rows.map(([k, x, y]) => (
            <tr key={k} className={x !== y ? 'row--warn' : ''}>
              <th scope="row">{k}</th>
              <td>{x}</td>
              <td>{y}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

/** Разрывы наблюдений рейса: интервалы без точек ГЛОНАСС/GPS. */
export function GapList({ card }: { card: TripCard }) {
  const gaps = card.verdict.gaps ?? [];
  const [limit, more] = useLimit(SHORT_STEP, String(gaps.length));
  if (gaps.length === 0) {
    return <Empty title="Разрывов нет" text="Точки ГЛОНАСС/GPS приходили без длинных пауз." icon="check" />;
  }
  return (
    <>
      <ul className="attention">
        {gaps.slice(0, limit).map((g) => (
          <li key={g.id}>
            <ListLink
              href={formatRoute(tripRoute(card.trip_id, 'events'))}
              icon="offline"
              tone="warn"
              title={`Разрыв наблюдений ГЛОНАСС/GPS · ${card.vehicle_id}`}
              meta={`${formatTime(g.start.earliest).slice(0, 5)}-${formatTime(g.end.latest).slice(0, 5)} · ${formatDuration(g.observed_duration_s)} без точек`}
            />
          </li>
        ))}
      </ul>
      <ShowMore shown={Math.min(limit, gaps.length)} total={gaps.length} step={SHORT_STEP} onMore={more} noun={['разрыва', 'разрывов', 'разрывов']} />
    </>
  );
}

/** Строк коротких списков рейса (разрывы, отклонения не-сходы), видимых сразу. */
const SHORT_STEP = 5;

/** Сходы рейса: подтверждённые сходы и выходы за порог, которые сходом не считаются. */
export function DeviationList({ card }: { card: TripCard }) {
  const v = card.verdict;
  const policy = usePolicy();
  const stops = v.stops ?? [];
  const devs = deviations(v);
  const cands = candidates(v);
  const [limit, more] = useLimit(SHORT_STEP, String(cands.length));
  if (devs.length === 0 && cands.length === 0) {
    return <Empty title="Сходов нет" text="Трек не выходил за порог схода." icon="check" />;
  }
  return (
    <>
      <ul className="attention">
        {devs.map((e, i) => (
          <li key={e.id}>
            <ListLink
              href={formatRoute({ name: 'evidence', tripId: card.trip_id, eventId: e.id })}
              icon="alert"
              tone="fail"
              title={`Сход ${deviationNumber(i)} · ${formatDistance(e.max_distance_m)}`}
              meta={[eventSpan(e), formatDuration(e.observed_duration_s), legText(e, stops), 'подтверждён'].filter((s) => s !== '').join(' · ')}
            />
          </li>
        ))}
        {cands.slice(0, limit).map((e) => (
          <li key={e.id}>
            <ListLink
              href={formatRoute({ name: 'evidence', tripId: card.trip_id, eventId: e.id })}
              icon="clock"
              tone="neutral"
              title={`Отклонение ${formatDistance(e.max_distance_m)} - не сход`}
              meta={`${formatTime(e.start.latest)}-${formatTime(e.end.earliest)} · короче удержания${policy ? ` ${String(policy.trace_hold_s)} с` : ''} · в «Сходы» не считается`}
            />
          </li>
        ))}
      </ul>
      <ShowMore shown={Math.min(limit, cands.length)} total={cands.length} step={SHORT_STEP} onMore={more} noun={['отклонения', 'отклонений', 'отклонений']} />
    </>
  );
}

/** Тон номера и статуса остановки. */
function stopTone(s: StopVisit): string {
  switch (s.status) {
    case 'ON_TIME':
    case 'VISITED_NO_SCHEDULE':
      return 'pass';
    case 'EARLY':
    case 'LATE':
    case 'MISSED':
      return 'fail';
    case 'UNKNOWN':
      return 'unknown';
    default:
      return 'neutral';
  }
}

/** Подпись статуса остановки: "Вовремя", "Вовремя · +1 мин", "Позже окна +17 мин". */
function stopStatusText(s: StopVisit): string {
  const min = s.delta_s !== undefined ? Math.round(s.delta_s / 60) : 0;
  switch (s.status) {
    case 'ON_TIME':
      return min >= 1 ? `Вовремя · +${String(min)} мин` : min <= -1 ? `Вовремя · ${String(min)} мин` : 'Вовремя';
    case 'LATE':
      return `Позже окна +${String(min)} мин`;
    case 'EARLY':
      return `Раньше окна ${String(min)} мин`;
    case 'MISSED':
      return 'Пропущена';
    case 'PENDING':
      return 'Ожидается';
    case 'VISITED_NO_SCHEDULE':
      return 'Посещена, нет плана';
    default:
      return 'Нет данных';
  }
}

/** Отклонение факта от плана "+0:40". */
function deltaClock(s: number | undefined): string {
  if (s === undefined) {
    return '';
  }
  const sign = s < 0 ? '-' : '+';
  const a = Math.abs(Math.round(s));
  return `${sign}${String(Math.floor(a / 60))}:${String(a % 60).padStart(2, '0')}`;
}

/** Строка остановки TL2/StopRow. */
function StopRow({ s }: { s: StopVisit }) {
  const tone = stopTone(s);
  const meta = [
    `План ${s.planned_time ? formatTime(s.planned_time).slice(0, 5) : '-'}`,
    s.actual_time ? `факт ${formatTime(s.actual_time)}` : '',
    deltaClock(s.delta_s),
    s.min_distance_m !== undefined ? formatDistance(s.min_distance_m) : '',
    beaconConfirmed(s) ? `маяк${s.beacon_time ? ` ${formatTime(s.beacon_time)}` : ''}` : '',
  ].filter((x) => x !== '');
  return (
    <li className="stop">
      <span className={`stop__num stop__num--${tone}`}>{stopNumber(s.seq)}</span>
      <span className="stop__body">
        <span className="stop__title">
          {s.name || s.stop_id}
          {s.is_checkpoint ? (
            <span className="badge-cp" title="Контрольный пункт">
              КП
            </span>
          ) : null}
        </span>
        <span className="stop__meta">{meta.join(' · ')}</span>
      </span>
      <span className={`stop__status stop__status--${tone}`}>
        <Icon name={tone === 'pass' ? 'circle-check' : tone === 'fail' ? 'circle-alert' : 'clock'} size={16} />
        {stopStatusText(s)}
      </span>
    </li>
  );
}

/** Остановки рейса «план и факт» со вставками сходов после остановки, на которой они начались. */
export function StopRows({ card }: { card: TripCard }) {
  const v = card.verdict;
  const stops = v.stops ?? [];
  const devs = deviations(v);
  const [only, setOnly] = useState('');
  if (stops.length === 0) {
    return <Empty title="Остановок нет" text="В варианте маршрута не заданы остановки." />;
  }
  const off = stops.filter((s) => offPlan(s) || devs.some((e) => e.stop_seq === s.seq));
  const filtered = only === 'off' && off.length > 0;
  return (
    <>
      {stops.length > STOPS_FILTER_FROM && off.length > 0 && off.length < stops.length ? (
        <Segmented
          label="Какие остановки показать"
          value={filtered ? 'off' : ''}
          onChange={setOnly}
          items={[
            { id: '', label: `Все · ${String(stops.length)}` },
            { id: 'off', label: `Отклонения и сходы · ${String(off.length)}` },
          ]}
        />
      ) : null}
      <ul className="stops" aria-label="Остановки: план и факт">
        {(filtered ? off : stops).map((s) => (
          <StopGroup key={`${String(s.seq)}-${s.stop_id}`} s={s} devs={devs} all={devs} stops={stops} tripId={card.trip_id} />
        ))}
      </ul>
    </>
  );
}

/** С какого числа остановок появляется вкладка «Отклонения и сходы». */
const STOPS_FILTER_FROM = 8;

/** Остановка вне окна плана или без отметки: позже, раньше, пропущена, нет точек. */
function offPlan(s: StopVisit): boolean {
  return s.status !== 'ON_TIME' && s.status !== 'PENDING' && s.status !== 'VISITED_NO_SCHEDULE';
}

/** Остановка и сходы, начавшиеся после неё. */
function StopGroup({ s, devs, all, stops, tripId }: { s: StopVisit; devs: ControlEvent[]; all: ControlEvent[]; stops: StopVisit[]; tripId: string }) {
  const after = devs.filter((e) => e.stop_seq === s.seq);
  return (
    <>
      <StopRow s={s} />
      {after.map((e) => (
        <li key={e.id}>
          <a className="deviation-inline" href={formatRoute({ name: 'evidence', tripId, eventId: e.id })}>
            <Icon name="alert" size={18} />
            Сход {deviationNumber(all.indexOf(e))} · {formatDistance(e.max_distance_m)} · {formatDuration(e.observed_duration_s)} · {formatTime(e.start.latest)}-{formatTime(e.end.earliest)} · {legText(e, stops).replace('участок ', 'между ').replace('->', ' и ')} · Открыть доказательства ›
          </a>
        </li>
      ))}
    </>
  );
}

/** Таблица событий events с заголовком колонок (на телефоне - карточки); пустой список - сообщение empty. */
export function EventsTable({ events, empty, caption }: { events: ControlEvent[]; empty: string; caption: string }) {
  const [limit, more] = useLimit(EVENTS_STEP, String(events.length));
  if (events.length === 0) {
    return <p className="muted">{empty}</p>;
  }
  return (
    <>
      <div className="table-wrap">
        <table className="table table--stack">
          <caption className="sr-only">{caption}</caption>
          <thead>
            <tr>
              <th scope="col">№</th>
              <th scope="col">Событие</th>
              <th scope="col">Начало</th>
              <th scope="col">Конец</th>
              <th scope="col">Длительность</th>
              <th scope="col">Макс. удаление</th>
              <th scope="col">Участок трассы</th>
            </tr>
          </thead>
          <tbody>
            {events.slice(0, limit).map((e, i) => (
              <tr key={e.id}>
                <td className="num" data-label="№">{String(i + 1).padStart(2, '0')}</td>
                <th scope="row">
                  {eventKind(e.type).label}
                  {e.confirmed ? null : <span className="cell-sub">не подтверждено</span>}
                  {e.note ? <span className="cell-sub">{e.note}</span> : null}
                </th>
                <td data-label="Начало">
                  {formatTime(e.start.earliest)}
                  {e.start.latest !== e.start.earliest ? <span className="cell-sub">не позже {formatTime(e.start.latest)}</span> : null}
                </td>
                <td data-label="Конец">
                  {formatTime(e.end.latest)}
                  {e.end.latest !== e.end.earliest ? <span className="cell-sub">не раньше {formatTime(e.end.earliest)}</span> : null}
                </td>
                <td data-label="Длительность">{eventDuration(e)}</td>
                <td data-label="Макс. удаление">{e.max_distance_m !== undefined && e.max_distance_m > 0 ? formatDistance(e.max_distance_m) : 'нет данных'}</td>
                <td data-label="Участок трассы">{e.route_from_m !== undefined && e.route_to_m !== undefined ? `${formatDistance(e.route_from_m)} - ${formatDistance(e.route_to_m)}` : 'нет данных'}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <ShowMore shown={Math.min(limit, events.length)} total={events.length} step={EVENTS_STEP} onMore={more} noun={['события', 'событий', 'событий']} />
    </>
  );
}

/** Строк таблицы событий, видимых сразу и добавляемых «Показать ещё». */
const EVENTS_STEP = 20;

/** Ревизий в истории, видимых сразу и добавляемых «Показать ещё». */
const REVISIONS_STEP = 5;

/** Полнота наблюдений рейса. */
export function CoverageFacts({ card }: { card: TripCard }) {
  const c = card.coverage;
  const pct = coveragePct(c);
  return (
    <dl className="facts facts--grid facts--compact">
      <div>
        <dt>Точек использовано</dt>
        <dd>
          {c.usable_points} из {c.total_points}
        </dd>
      </div>
      <div>
        <dt>Покрыто наблюдениями</dt>
        <dd>
          {formatDuration(c.observed_s)}
          {pct === null ? '' : ` (${String(pct)} %)`}
        </dd>
      </div>
      <div>
        <dt>Без данных</dt>
        <dd>{formatDuration(c.unknown_s)}</dd>
      </div>
      <div>
        <dt>Разрывов</dt>
        <dd>{c.gap_count}</dd>
      </div>
      <div>
        <dt>Последняя точка (измерение)</dt>
        <dd>{formatDateTime(card.last_event_time)}</dd>
      </div>
      <div>
        <dt>Последняя точка (приём)</dt>
        <dd>{formatDateTime(card.last_received_at)}</dd>
      </div>
    </dl>
  );
}

/** История ревизий от новой к старой с причинами пересмотра. */
export function RevisionHistory({ items, current }: { items: Verdict[]; current: number }) {
  const [limit, more] = useLimit(REVISIONS_STEP, String(items.length));
  if (items.length === 0) {
    return <p className="muted">Ревизий нет.</p>;
  }
  const ordered = [...items].sort((a, b) => b.revision - a.revision);
  const resultChanges = ordered.filter((r, i) => {
    const older = ordered[i + 1];
    return older !== undefined && older.result !== r.result;
  }).length;
  const manual = ordered.filter((r) => r.manual).length;
  return (
    <>
      <p className="muted">
        Всего ревизий: {ordered.length}, итог менялся {resultChanges} {plural(resultChanges, 'раз', 'раза', 'раз')}
        {manual > 0 ? `, ручных решений: ${String(manual)}` : ''}.
      </p>
      <ol className="attention" aria-label="Ревизии решения, сначала новые">
        {ordered.slice(0, limit).map((r) => {
          const reason = parseChangeReason(r.change_reason);
          return (
            <li key={r.revision} className={`revisions__item ${r.revision === current ? 'revisions__item--current' : ''} ${r.manual ? 'revisions__item--manual' : ''}`}>
              <div className="row">
                <span className="strong">Ревизия {r.revision}</span>
                {r.revision === current ? <Badge size="sm">текущая</Badge> : null}
                <VerdictPill result={r.result} status={r.status} lifecycle={r.lifecycle} manual={Boolean(r.manual)} />
                <span className="caption">{formatDateTime(r.evaluated_at)}</span>
              </div>
              {r.manual ? (
                <p className="caption">
                  <strong>Ручное решение:</strong> {r.manual.decided_by || 'диспетчер'}, {formatDateTime(r.manual.decided_at)}. Причина: «{r.manual.reason}»
                  {r.auto_result ? `. Автоматически: ${resultView(r.auto_result, r.lifecycle).label}` : ''}
                </p>
              ) : null}
              {reason.triggers.length > 0 ? <p className="caption">Повод: {reason.triggers.join(', ')}</p> : null}
              {reason.changes.length > 0 ? <p className="caption">{reason.changes.join('; ')}</p> : null}
            </li>
          );
        })}
      </ol>
      <ShowMore shown={Math.min(limit, ordered.length)} total={ordered.length} step={REVISIONS_STEP} onMore={more} noun={['ревизии', 'ревизий', 'ревизий']} />
    </>
  );
}

/** Отклонение остановки от плана для таблиц. */
export function stopDelta(s: StopVisit): string {
  return formatDelta(s.delta_s);
}

/** Метка состояния для статуса рейса (используется списками). */
export function StatusChip({ v }: { v: Pick<Verdict, 'status'> }) {
  return <Chip view={statusView(v.status)} size="sm" />;
}

/** Длительность события с верхней границей. */
export function eventDurationRange(e: ControlEvent): string {
  return durationRange(e);
}
