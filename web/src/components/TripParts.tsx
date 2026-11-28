/**
 * Части карточки рейса: панель решения с критериями A, B, C и ручным
 * решением диспетчера, таблица остановок (план, факт, отклонение, статус,
 * подтверждение Bluetooth-маяком, пробег по одометру), таблица событий
 * (нарушения, разрывы, качество ГЛОНАСС/GPS, стоянки), полнота данных и
 * история ревизий с причинами пересмотра и ручными решениями (кто, когда,
 * почему).
 */
import { useState } from 'react';
import type { ControlEvent, StopVisit, TripCard, Verdict } from '../api/types';
import { beaconConfirmed } from '../domain/evidence';
import { formatDateTime, formatDelta, formatDistance, formatDuration, formatTime, plural } from '../domain/format';
import {
  CRITERIA,
  criterionView,
  eventDuration,
  eventKind,
  explainVerdict,
  manualView,
  parseChangeReason,
  reasonText,
  resultView,
  statusPhrase,
  statusView,
  stopStatusView,
  triView,
  verdictResultView,
  type CriterionKey,
} from '../domain/verdict';
import { Icon } from './Icon';
import { Chip, Empty, Tag } from './ui';

/** Панель решения: итог, статус, объяснение, критерии и причины. */
export function VerdictPanel({ card }: { card: TripCard }) {
  const v = card.verdict;
  const result = verdictResultView(v);
  const criteria: [CriterionKey, Verdict['criterion_a']][] = [
    ['A', v.criterion_a],
    ['B', v.criterion_b],
    ['C', v.criterion_c],
  ];
  return (
    <div className="verdict">
      <div className={`verdict__result verdict__result--${result.tone}`}>
        <Icon name={result.glyph} size={32} />
        <div>
          <p className="verdict__label">{result.label}</p>
          <p className="verdict__status">
            {statusPhrase(v.status)}, ревизия {v.revision}
          </p>
        </div>
      </div>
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
      <ul className="verdict__explain">
        {explainVerdict(v).map((line) => (
          <li key={line}>{line}</li>
        ))}
      </ul>
      <h3 className="subhead">Критерии</h3>
      <ul className="criteria">
        {criteria.map(([key, c]) => (
          <li key={key} className="criteria__item">
            <span className="criteria__key" aria-hidden="true">
              {key}
            </span>
            <span className="criteria__body">
              <span className="criteria__title">
                <span className="sr-only">Критерий {key}: </span>
                {CRITERIA[key].title}
              </span>
              <span className="criteria__hint">{CRITERIA[key].hint}</span>
              {c.reasons && c.reasons.length > 0 ? <span className="criteria__reasons">{c.reasons.map(reasonText).join('; ')}</span> : null}
            </span>
            <Chip view={criterionView(c)} size="sm" />
          </li>
        ))}
      </ul>
      <p className="verdict__formula">
        Итог = объединение A и B ({triView(v.combined).label}) и C ({criterionView(v.criterion_c).label}).
      </p>
      {v.reason_codes && v.reason_codes.length > 0 ? (
        <>
          <h3 className="subhead">Причины</h3>
          <ul className="reasons">
            {v.reason_codes.map((c) => (
              <li key={c}>
                <Tag tone="fail">{reasonText(c)}</Tag>
              </li>
            ))}
          </ul>
        </>
      ) : null}
      <dl className="facts">
        <div>
          <dt>Рассчитано</dt>
          <dd>{formatDateTime(card.evaluated_at)}</dd>
        </div>
        <div>
          <dt>Данные до</dt>
          <dd>{formatDateTime(card.input_watermark)}</dd>
        </div>
        <div>
          <dt>Политика</dt>
          <dd>
            {v.policy_id} v{v.policy_version}
          </dd>
        </div>
        <div>
          <dt>Алгоритм</dt>
          <dd>{v.algorithm_version}</dd>
        </div>
      </dl>
    </div>
  );
}

/** Пробег по одометру от предыдущей остановки рядом с длиной трассы по плану, например "9,0 км (план 6,0 км, +50 %)". */
export function odometerText(s: Pick<StopVisit, 'leg_odometer_m' | 'leg_route_m'>): string {
  if (typeof s.leg_odometer_m !== 'number') {
    return 'нет данных';
  }
  const odo = formatDistance(s.leg_odometer_m);
  if (typeof s.leg_route_m !== 'number' || s.leg_route_m <= 0) {
    return odo;
  }
  const diff = Math.round(((s.leg_odometer_m - s.leg_route_m) / s.leg_route_m) * 100);
  const sign = diff > 0 ? '+' : diff < 0 ? '-' : '';
  return `${odo} (план ${formatDistance(s.leg_route_m)}, ${sign}${String(Math.abs(diff))} %)`;
}

/**
 * Таблица остановок рейса: план, факт, отклонение, статус и расстояние;
 * посещение, подтверждённое Bluetooth-маяком, отмечено значком; колонка
 * одометра появляется, когда сервер передаёт пробег между остановками.
 * detourSeqs - остановки, перед которыми сервер нашёл объезд по одометру.
 */
export function StopsTable({ stops, detourSeqs = [] }: { stops: StopVisit[]; detourSeqs?: number[] }) {
  if (stops.length === 0) {
    return <Empty title="Остановок нет" text="В варианте маршрута не заданы остановки." />;
  }
  const visited = stops.filter((s) => s.actual_time).length;
  const beacons = stops.filter(beaconConfirmed).length;
  const odometer = stops.some((s) => typeof s.leg_odometer_m === 'number');
  return (
    <>
      <p className="muted">
        Посещено {visited} из {stops.length}
        {beacons > 0 ? `, из них Bluetooth-маяком подтверждено ${String(beacons)}` : ''}. КП - контрольный пункт.
      </p>
      <div className="table-wrap">
        <table className="table table--stops">
          <caption className="sr-only">План и факт по остановкам</caption>
          <thead>
            <tr>
              <th scope="col">№</th>
              <th scope="col">Остановка</th>
              <th scope="col">План</th>
              <th scope="col">Факт</th>
              <th scope="col">Отклонение</th>
              <th scope="col">Статус</th>
              <th scope="col">Ближе всего</th>
              {odometer ? <th scope="col">Одометр от предыдущей</th> : null}
            </tr>
          </thead>
          <tbody>
            {stops.map((s) => (
              <tr key={`${String(s.seq)}-${s.stop_id}`} className={detourSeqs.includes(s.seq) ? 'row--warn' : undefined}>
                <td className="num">{String(s.seq).padStart(2, '0')}</td>
                <th scope="row">
                  {s.name || s.stop_id}
                  {s.is_checkpoint ? (
                    <span className="badge-cp" title="Контрольный пункт">
                      КП
                    </span>
                  ) : null}
                </th>
                <td>{formatTime(s.planned_time)}</td>
                <td>
                  {formatTime(s.actual_time)}
                  {beaconConfirmed(s) ? (
                    <span className="beacon" title={s.beacon_id ? `Маяк ${s.beacon_id}` : 'Bluetooth-маяк остановки'}>
                      <Icon name="bluetooth" size={14} />
                      маяк{s.beacon_time ? ` ${formatTime(s.beacon_time)}` : ''}
                    </span>
                  ) : null}
                </td>
                <td>{formatDelta(s.delta_s)}</td>
                <td>
                  <Chip view={stopStatusView(s.status)} size="sm" />
                </td>
                <td>{formatDistance(s.min_distance_m)}</td>
                {odometer ? (
                  <td>
                    {odometerText(s)}
                    {detourSeqs.includes(s.seq) ? <span className="cell-sub cell-sub--fail">объезд по одометру</span> : null}
                  </td>
                ) : null}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </>
  );
}

/** Таблица событий events с заголовком колонок; пустой список - сообщение empty. */
export function EventsTable({ events, empty, caption }: { events: ControlEvent[]; empty: string; caption: string }) {
  if (events.length === 0) {
    return <p className="muted">{empty}</p>;
  }
  return (
    <div className="table-wrap">
      <table className="table">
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
          {events.map((e, i) => (
            <tr key={e.id}>
              <td className="num">{String(i + 1).padStart(2, '0')}</td>
              <th scope="row">
                {eventKind(e.type).label}
                {e.confirmed ? null : <span className="cell-sub">не подтверждено</span>}
                {e.note ? <span className="cell-sub">{e.note}</span> : null}
              </th>
              <td>
                {formatTime(e.start.earliest)}
                {e.start.latest !== e.start.earliest ? <span className="cell-sub">не позже {formatTime(e.start.latest)}</span> : null}
              </td>
              <td>
                {formatTime(e.end.latest)}
                {e.end.latest !== e.end.earliest ? <span className="cell-sub">не раньше {formatTime(e.end.earliest)}</span> : null}
              </td>
              <td>{eventDuration(e)}</td>
              <td>{e.max_distance_m !== undefined && e.max_distance_m > 0 ? formatDistance(e.max_distance_m) : 'нет данных'}</td>
              <td>{e.route_from_m !== undefined && e.route_to_m !== undefined ? `${formatDistance(e.route_from_m)} - ${formatDistance(e.route_to_m)}` : 'нет данных'}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

/** Полнота наблюдений рейса. */
export function CoverageFacts({ card }: { card: TripCard }) {
  const c = card.coverage;
  return (
    <dl className="facts facts--grid">
      <div>
        <dt>Точек использовано</dt>
        <dd>
          {c.usable_points} из {c.total_points}
        </dd>
      </div>
      <div>
        <dt>Покрыто наблюдениями</dt>
        <dd>{formatDuration(c.observed_s)}</dd>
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

/** Сколько последних ревизий показывается до раскрытия всей истории. */
const REVISIONS_SHOWN = 5;

/** История ревизий от новой к старой с причинами пересмотра; длинная история раскрывается кнопкой. */
export function RevisionHistory({ items, current }: { items: Verdict[]; current: number }) {
  const [expanded, setExpanded] = useState(false);
  if (items.length === 0) {
    return <p className="muted">Ревизий нет.</p>;
  }
  const ordered = [...items].sort((a, b) => b.revision - a.revision);
  const shown = expanded ? ordered : ordered.slice(0, REVISIONS_SHOWN);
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
      <ol className="revisions" aria-label="Ревизии решения, сначала новые">
        {shown.map((r) => {
          const reason = parseChangeReason(r.change_reason);
          return (
            <li key={r.revision} className={`revisions__item ${r.revision === current ? 'revisions__item--current' : ''} ${r.manual ? 'revisions__item--manual' : ''}`}>
              <div className="revisions__head">
                <span className="revisions__num">Ревизия {r.revision}</span>
                {r.revision === current ? <Tag>текущая</Tag> : null}
                <Chip view={verdictResultView(r)} size="sm" />
                <Chip view={statusView(r.status)} size="sm" />
              </div>
              <p className="revisions__time">{formatDateTime(r.evaluated_at)}</p>
              {r.manual ? (
                <p className="revisions__manual">
                  <strong>Ручное решение:</strong> {r.manual.decided_by || 'диспетчер'}, {formatDateTime(r.manual.decided_at)}. Причина: «{r.manual.reason}»
                  {r.auto_result ? `. Автоматически: ${resultView(r.auto_result, r.lifecycle).label}` : ''}
                </p>
              ) : null}
              {reason.triggers.length > 0 ? <p className="revisions__trigger">Повод: {reason.triggers.join(', ')}</p> : null}
              {reason.changes.length > 0 ? (
                <ul className="revisions__changes">
                  {reason.changes.map((c) => (
                    <li key={c}>{c}</li>
                  ))}
                </ul>
              ) : null}
            </li>
          );
        })}
      </ol>
      {ordered.length > REVISIONS_SHOWN ? (
        <button
          type="button"
          className="btn btn--outline btn--block"
          aria-expanded={expanded}
          onClick={() => {
            setExpanded((e) => !e);
          }}
        >
          {expanded ? 'Свернуть историю' : `Показать все ревизии (${ordered.length})`}
        </button>
      ) : null}
    </>
  );
}
