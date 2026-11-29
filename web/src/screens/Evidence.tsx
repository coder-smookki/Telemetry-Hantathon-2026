/**
 * Доказательства схода (D05): участок схода на карте с подписями начала и
 * возврата, объяснение, почему это сход (порог, удержание, число точек),
 * правила, вариант маршрута, состав данных (исходные и досланные точки),
 * другие источники (маяки и одометр), пакет доказательств с SHA-256 и
 * назначение разбора. Сход не выдумывается: всё берётся из карточки и
 * трека рейса.
 */
import { useState } from 'react';
import { actionErrorMessage, isMissingEndpoint } from '../api/client';
import type { TripCard } from '../api/types';
import { useLive, useSession } from '../app/context';
import { usePattern } from '../app/data';
import { formatRoute, tripRoute } from '../app/router';
import { useAsync } from '../app/useAsync';
import { Icon } from '../components/Icon';
import { useToast } from '../components/Toasts';
import { TripMap } from '../components/TripMap';
import { usePolicy } from '../components/TripParts';
import { Badge, Card, Dialog, ErrorState, Loading, PageHeader } from '../components/ui';
import { formatDistance, formatDuration, formatTime, formatWindow, timeZoneLabel } from '../domain/format';
import { coveragePct, deviationNumber, deviations, durationRange, eventLeg, routeLabel, stopNumber } from '../domain/trip';

/** Шестнадцатеричная строка SHA-256 текста text. */
async function sha256(text: string): Promise<string> {
  const digest = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(text));
  return [...new Uint8Array(digest)].map((b) => b.toString(16).padStart(2, '0')).join('');
}

/** Экран доказательств схода eventId рейса tripId. */
export function EvidenceScreen({ tripId, eventId }: { tripId: string; eventId: string }) {
  const { client, signOut, caps } = useSession();
  const { now } = useLive();
  const notify = useToast();
  const card = useAsync(`trip:${tripId}`, (signal) => client.trip(tripId, signal));
  const track = useAsync(`track:${tripId}`, (signal) => client.track(tripId, signal).catch((err: unknown) => (isMissingEndpoint(err) ? null : Promise.reject(err instanceof Error ? err : new Error(String(err))))));
  const pattern = usePattern(card.data?.pattern_id ?? '');
  const policy = usePolicy();
  const [pkg, setPkg] = useState<{ hash: string; at: number } | null>(null);
  const [assign, setAssign] = useState(false);
  if (card.loading) {
    return <Loading text="Загружаем доказательства" />;
  }
  if (!card.data) {
    return card.error ? <ErrorState error={card.error} onRetry={card.reload} onSignOut={signOut} /> : null;
  }
  const c: TripCard = card.data;
  const v = c.verdict;
  const all = (v.violations ?? []).filter((e) => e.type === 'OFF_ROUTE');
  const e = all.find((x) => x.id === eventId);
  const confirmed = deviations(v);
  const index = e ? confirmed.indexOf(e) : -1;
  const stops = v.stops ?? [];
  const start = stops[0]?.planned_time ?? '';
  const end = stops.at(-1)?.planned_time ?? '';
  const tripLabel = `Рейс ${formatWindow(start, end)}`;
  if (!e) {
    return (
      <>
        <PageHeader title="Сход не найден" subtitle={`${tripLabel} · ${c.trip_id}`} />
        <a className="tab tab--back" href={formatRoute(tripRoute(tripId))}>
          <Icon name="back" size={16} />
          {tripLabel}
        </a>
      </>
    );
  }
  const leg = eventLeg(e, stops);
  const num = index >= 0 ? deviationNumber(index) : '';
  const pts = track.data?.items.filter((p) => Date.parse(p.event_time) >= Date.parse(e.start.earliest) && Date.parse(p.event_time) <= Date.parse(e.end.latest)) ?? [];
  const late = pts.filter((p) => p.received_at && Date.parse(p.received_at) - Date.parse(p.event_time) > 60_000).length;
  const estimated = pts.filter((p) => p.source_kind === 'dead_reckoning' || p.source_kind === 'wifi').length;
  const overCount = e.evidence?.length ?? pts.length;
  const pct = coveragePct(c.coverage);
  const threshold = policy ? `${String(policy.trace_threshold_m)} м` : 'порога';
  const download = async () => {
    const body = JSON.stringify({ trip: c, event: e, track: track.data, pattern, generated_at: new Date().toISOString() }, null, 2);
    const hash = await sha256(body);
    const url = URL.createObjectURL(new Blob([body], { type: 'application/json' }));
    const a = document.createElement('a');
    a.href = url;
    a.download = `evidence-${c.trip_id}-${e.id}.json`;
    a.click();
    URL.revokeObjectURL(url);
    const stamp = new Date();
    setPkg({ hash, at: stamp.getTime() });
    notify.success('Пакет доказательств сформирован', { text: `Файл ${a.download}, SHA-256 ${hash.slice(0, 4)}...${hash.slice(-4)}.` });
  };
  const beaconLines = leg ? [leg.from, leg.to].filter((s) => s !== undefined).map((s) => `Маяк на ост. ${stopNumber(s.seq)} ${s.name} - ${s.method === 'beacon' ? `соединение ${formatTime(s.beacon_time ?? s.actual_time)}` : 'нет данных'}`) : [];
  const odo = leg?.to && typeof leg.to.leg_odometer_m === 'number' ? `Одометр на участке ${stopNumber(leg.from.seq)}-${stopNumber(leg.to.seq)} - факт ${formatDistance(leg.to.leg_odometer_m)}${typeof leg.to.leg_route_m === 'number' ? ` · план ${formatDistance(leg.to.leg_route_m)}` : ''}` : 'Одометр на участке - нет данных';
  return (
    <>
      <PageHeader
        title={`Доказательства схода ${num}`.trim()}
        subtitle={[tripLabel, routeLabel(pattern, c.pattern_id), c.vehicle_id, `событие ${e.id}`, `время местное, ${timeZoneLabel(new Date(now))}`].filter((s) => s !== '').join(' · ')}
        aside={
          <a className="btn btn--outline" href={formatRoute(tripRoute(tripId, 'replay', e.start.earliest))}>
            Открыть повтор
          </a>
        }
      />
      <div className="row">
        <a className="tab tab--back" href={formatRoute(tripRoute(tripId))}>
          <Icon name="back" size={16} />
          {tripLabel}
        </a>
        <Badge tone={e.confirmed ? 'danger' : 'warning'}>{e.confirmed ? 'Подтверждённый сход' : 'Не подтверждён: короче удержания'}</Badge>
        <Badge tone={c.coverage.gap_count === 0 ? 'success' : 'warning'} icon={c.coverage.gap_count === 0 ? 'check' : 'alert'}>
          {pct === null ? 'Покрытие неизвестно' : `Покрытие ${String(pct)} %`} · {c.coverage.gap_count === 0 ? 'пробелов нет' : `пробелов ${String(c.coverage.gap_count)}`}
        </Badge>
      </div>
      <div className="grid-evidence">
        <Card title={`Участок схода${leg ? ` · ${stopNumber(leg.from.seq)} ${leg.from.name}${leg.to ? ` -> ${stopNumber(leg.to.seq)} ${leg.to.name}` : ''}` : ''}`} titleId="leg-title">
          <TripMap tripId={c.trip_id} verdict={v} focus={e.id} height={360} />
          <p className="muted">
            Начало: между {formatTime(e.start.earliest)} и {formatTime(e.start.latest)} · возврат: между {formatTime(e.end.earliest)} и {formatTime(e.end.latest)} · за порогом {overCount} точек, шаг 5-30 с
          </p>
        </Card>
        <Card title={e.confirmed ? 'Почему это сход' : 'Почему это не сход'} titleId="why-title">
          <p className="prose">
            Трек был дальше {threshold} от маршрута {formatDuration(e.observed_duration_s)} ({overCount} точек, максимум {formatDistance(e.max_distance_m)}){leg?.to ? ` на участке ${stopNumber(leg.from.seq)}-${stopNumber(leg.to.seq)}` : ''}.{' '}
            {policy ? `Нужно не меньше ${String(policy.trace_hold_s)} с и ${String(policy.trace_min_points)} точек - ${e.confirmed ? 'выполнено' : 'не выполнено'}.` : ''} {e.confirmed ? 'Сход отменяет зачёт даже при пройденных остановках.' : 'Короткий выход за порог в «Сходы» не считается и зачёт не отменяет.'}
          </p>
          <dl className="facts facts--pair">
            <div>
              <dt>Макс. расстояние</dt>
              <dd className="text-danger">{formatDistance(e.max_distance_m)}</dd>
            </div>
            <div>
              <dt>Длительность</dt>
              <dd>{durationRange(e)}</dd>
            </div>
          </dl>
          <hr className="divider" />
          <dl className="facts">
            <div>
              <dt>Правила зачёта</dt>
              <dd>{policy ? `v${String(policy.version)} · ${policy.profile} · порог > ${String(policy.trace_threshold_m)} м · удержание ${String(policy.trace_hold_s)} с · от ${String(policy.trace_min_points)} точек` : `${v.policy_id} v${String(v.policy_version)}`}</dd>
            </div>
            <div>
              <dt>Маршрут</dt>
              <dd>
                {routeLabel(pattern, c.pattern_id)} · версия плана {v.plan_version}
              </dd>
            </div>
            <div>
              <dt>Алгоритм</dt>
              <dd>{v.algorithm_version}</dd>
            </div>
            <div>
              <dt>Данные</dt>
              <dd>
                {track.data ? `исходные точки ${String(pts.length)} · досланные ${String(late)}${late > 0 ? ' (измерение и получение разные)' : ''} · оценочных участков ${estimated > 0 ? String(estimated) : 'нет'}` : 'трек рейса сервер пока не передаёт'}
              </dd>
            </div>
          </dl>
          <div className="sources">
            <p className="sources__title">Другие источники</p>
            {beaconLines.map((l) => (
              <p key={l} className="sources__line">
                {l}
              </p>
            ))}
            <p className="sources__line">{odo}</p>
          </div>
          <button type="button" className="btn btn--primary btn--block" onClick={() => void download()}>
            <Icon name="download" size={18} />
            Скачать пакет доказательств
          </button>
          <p className="caption">
            {pkg ? `Пакет: SHA-256 ${pkg.hash.slice(0, 4)}...${pkg.hash.slice(-4)} · сформирован ${formatTime(new Date(pkg.at).toISOString())} · правила v${String(v.policy_version)} · ревизия ${String(c.revision)}` : 'Пакет: карточка, ревизия, событие и трек рейса в JSON с контрольной суммой SHA-256.'}
          </p>
          {caps.decide ? (
            <button
              type="button"
              className="btn btn--outline btn--block"
              onClick={() => {
                setAssign(true);
              }}
            >
              Назначить разбор
            </button>
          ) : null}
        </Card>
      </div>
      <AssignDialog
        open={assign}
        id={`${c.trip_id}:${e.id}`}
        onClose={() => {
          setAssign(false);
        }}
      />
    </>
  );
}

/** Диалог назначения разбора события id: кому и с каким комментарием; итог - всплывающее уведомление. */
export function AssignDialog({ open, id, onClose }: { open: boolean; id: string; onClose: () => void }) {
  const { client } = useSession();
  const notify = useToast();
  const [who, setWho] = useState('');
  const [note, setNote] = useState('');
  const [busy, setBusy] = useState(false);
  const submit = () => {
    const assignee = who.trim();
    setBusy(true);
    client.takeEvent(id, assignee, note.trim()).then(
      () => {
        setBusy(false);
        setWho('');
        setNote('');
        notify.success('Разбор назначен', { text: assignee ? `Событие в работе у: ${assignee}.` : 'Событие в работе у вас.' });
        onClose();
      },
      (err: unknown) => {
        setBusy(false);
        if (isMissingEndpoint(err)) {
          notify.warning('Назначение недоступно', { text: 'Сервер пока не хранит обработку событий.' });
        } else {
          notify.error('Разбор не назначен', { text: actionErrorMessage(err) });
        }
      },
    );
  };
  return (
    <Dialog open={open} title="Назначить разбор" onClose={onClose}>
      <div className="dialog__body">
        <label className="field">
          <span className="field__label">Кому (пусто - себе)</span>
          <input
            className="input"
            value={who}
            maxLength={80}
            onChange={(ev) => {
              setWho(ev.target.value);
            }}
          />
        </label>
        <label className="field">
          <span className="field__label">Комментарий</span>
          <textarea
            className="input textarea"
            value={note}
            maxLength={500}
            onChange={(ev) => {
              setNote(ev.target.value);
            }}
          />
        </label>
        <div className="dialog__actions">
          <button type="button" className="btn btn--outline" onClick={onClose}>
            Отмена
          </button>
          <button type="button" className="btn btn--primary" onClick={submit} disabled={busy}>
            {busy ? 'Назначаем...' : 'Назначить'}
          </button>
        </div>
      </div>
    </Dialog>
  );
}
