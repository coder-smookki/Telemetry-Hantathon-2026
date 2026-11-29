/**
 * Ручное решение по рейсу (D21): слева текущее автоматическое решение с
 * картой рейса и коротким обоснованием (исходный трек и доказательства не
 * меняются), справа новое решение - итог, обязательная причина из списка,
 * комментарий, ссылка на документ с контрольной суммой SHA-256, итог
 * будущей ревизии и история решения с черновиком новой ревизии. Решение
 * сохраняется сервером как новая ревизия; прежние ревизии остаются. После
 * сохранения открывается карточка рейса, итог сообщает всплывающее
 * уведомление.
 */
import { useState } from 'react';
import { actionErrorMessage } from '../api/client';
import type { ManualResult, TripCard, Verdict } from '../api/types';
import { useSession } from '../app/context';
import { usePattern } from '../app/data';
import { formatRoute, navigate, tripRoute } from '../app/router';
import { useAsync } from '../app/useAsync';
import { useToast } from '../components/Toasts';
import { TripMap } from '../components/TripMap';
import { Badge, Card, Empty, ErrorState, Loading, Notice, PageHeader, Segmented } from '../components/ui';
import { REASON_MAX, REASON_PRESETS } from '../domain/decision';
import { formatDistance, formatTime, formatWindow, timeZoneLabel } from '../domain/format';
import { deviationNumber, deviations, routeLabel } from '../domain/trip';
import { resultView, statusView } from '../domain/verdict';

/** Вариант причины «Другое»: текст причины задаёт комментарий. */
const OTHER = 'Другое';

/** Шестнадцатеричная строка SHA-256 содержимого файла file. */
async function fileHash(file: File): Promise<string> {
  const digest = await crypto.subtle.digest('SHA-256', await file.arrayBuffer());
  return [...new Uint8Array(digest)].map((b) => b.toString(16).padStart(2, '0')).join('');
}

/** Короткое имя "Анна К." по полному имени. */
function shortName(name: string): string {
  const [first = '', last = ''] = name.split(/\s+/);
  return last ? `${first} ${last.charAt(0)}.` : first;
}

/** Причина ручного решения из пресета, комментария и ссылки на документ. */
export function composeReason(preset: string, comment: string, doc: string): string {
  return [preset === OTHER ? '' : preset, comment.trim(), doc].filter((s) => s !== '').join('. ');
}

/** Обоснование текущего решения по критериям: что не выполнено и что выполнено. */
export function currentBasis(v: Verdict): string {
  const devs = deviations(v);
  const failed = [v.criterion_a, v.criterion_b, v.criterion_c].map((c, i) => ({ c, name: ['A', 'B', 'C'][i] ?? '' }));
  const first = devs[0];
  const trace = first ? `C · трасса: сход ${deviationNumber(0)}, ${formatDistance(first.max_distance_m)}, ${formatTime(first.start.latest)}-${formatTime(first.end.earliest)}.` : '';
  const ok = failed.filter((x) => x.c.state === 'PASS').map((x) => x.name);
  const bad = failed.filter((x) => x.c.state !== 'PASS' && !(x.name === 'C' && first)).map((x) => `${x.name}: ${x.c.state === 'FAIL' ? 'не выполнен' : 'неизвестно'}`);
  return [trace, bad.join(', '), ok.length > 0 ? `${ok.join(' и ')} ${ok.length > 1 ? 'выполнены' : 'выполнен'}.` : '', 'Исходный трек и доказательства не меняются.'].filter((s) => s !== '').join(' ');
}

/** Экран ручного решения по рейсу tripId. */
export function ManualDecisionScreen({ tripId }: { tripId: string }) {
  const { client, caps, signOut } = useSession();
  const notify = useToast();
  const card = useAsync(`trip:${tripId}`, (signal) => client.trip(tripId, signal));
  const revisions = useAsync(`revisions:${tripId}`, (signal) => client.revisions(tripId, signal));
  const me = useAsync('me', (signal) => client.me(signal));
  const pattern = usePattern(card.data?.pattern_id ?? '');
  const [result, setResult] = useState<ManualResult>('PASS');
  const [preset, setPreset] = useState('');
  const [comment, setComment] = useState('');
  const [doc, setDoc] = useState('');
  const [busy, setBusy] = useState(false);
  if (card.loading) {
    return <Loading text="Загружаем рейс" />;
  }
  if (!card.data) {
    return card.error ? <ErrorState error={card.error} onRetry={card.reload} onSignOut={signOut} /> : null;
  }
  const c: TripCard = card.data;
  const v = c.verdict;
  const stops = v.stops ?? [];
  const start = stops[0]?.planned_time ?? '';
  const end = stops.at(-1)?.planned_time ?? '';
  const name = me.data?.name ?? caps.label;
  const word = result === 'PASS' ? 'зачёт' : 'незачёт';
  const reason = composeReason(preset, comment, doc);
  const tooLong = reason.length > REASON_MAX;
  const ready = preset !== '' && (preset !== OTHER || comment.trim().length >= 3) && !tooLong;
  const first = deviations(v)[0];
  const head = <PageHeader title={`Ручной ${word} · рейс ${formatWindow(start, end)}`} subtitle={[routeLabel(pattern, c.pattern_id).replace(/^м/, 'М'), c.vehicle_id, `${name}, ${caps.label.toLowerCase()}`, `время местное, ${timeZoneLabel(new Date())}`].join(' · ')} />;
  if (!caps.decide) {
    return (
      <>
        {head}
        <Card label="Ручное решение">
          <Empty title="Ручное решение принимает диспетчер" text={`Роль «${caps.label}» видит решение и историю, но не меняет итог рейса.`} icon="key" />
        </Card>
      </>
    );
  }
  const save = () => {
    setBusy(true);
    client.decide(tripId, result, reason).then(
      () => {
        notify.success(`Ручной ${word} сохранён`, { text: `Рейс ${tripId}: создана ревизия ${String(c.revision + 1)}, прежние сохранены.` });
        navigate(tripRoute(tripId));
      },
      (err: unknown) => {
        setBusy(false);
        notify.error('Решение не сохранено', { text: actionErrorMessage(err) });
      },
    );
  };
  const history = [...(revisions.data?.items ?? [])].sort((a, b) => b.revision - a.revision);
  return (
    <>
      {head}
      <div className="grid-policy">
        <Card title={`Сейчас: ${resultView(c.result, c.lifecycle).label} · ${c.status === 'FINAL' ? 'оконч.' : 'предв.'} · ревизия ${String(c.revision)}`} titleId="now-title">
          <TripMap tripId={c.trip_id} verdict={v} focus={first?.id ?? null} height={240} legend={false} />
          <div className="row">
            <Badge>{v.manual ? 'Ручное решение' : 'Автоматическое решение'}</Badge>
            <Badge>Правила зачёта v{v.policy_version}</Badge>
          </div>
          <p className="muted">{currentBasis(v)}</p>
          <a className="btn btn--outline btn--block" href={first ? formatRoute({ name: 'evidence', tripId, eventId: first.id }) : formatRoute(tripRoute(tripId, 'events'))}>
            Открыть доказательства
          </a>
        </Card>
        <Card title="Новое решение" titleId="new-title">
          {v.manual ? <Notice tone="warn">По рейсу уже есть ручное решение: сначала отмените его в карточке рейса.</Notice> : null}
          <div className="field">
            <span className="field__label">Итог ручного решения</span>
            <Segmented
              label="Итог после ручного решения"
              value={result}
              onChange={(id) => {
                setResult(id === 'FAIL' ? 'FAIL' : 'PASS');
                setPreset('');
              }}
              items={[
                { id: 'PASS', label: 'Зачёт' },
                { id: 'FAIL', label: 'Незачёт' },
              ]}
            />
          </div>
          <label className="field">
            <span className="field__label">Причина (обязательно)</span>
            <select
              className="input"
              value={preset}
              onChange={(e) => {
                setPreset(e.target.value);
              }}
            >
              <option value="" disabled>
                Выберите причину
              </option>
              {[...REASON_PRESETS[result], OTHER].map((p) => (
                <option key={p} value={p}>
                  {p}
                </option>
              ))}
            </select>
          </label>
          <label className="field">
            <span className="field__label">Комментарий{preset === OTHER ? ' (обязательно)' : ''}</span>
            <textarea
              className="input textarea"
              value={comment}
              maxLength={REASON_MAX}
              onChange={(e) => {
                setComment(e.target.value);
              }}
            />
            <span className="field__counter">
              {reason.length} / {REASON_MAX}
            </span>
          </label>
          <label className="btn btn--outline btn--block">
            {doc ? 'Заменить документ' : 'Приложить документ'}
            <input
              type="file"
              className="sr-only"
              onChange={(e) => {
                const f = e.target.files?.[0];
                if (f) {
                  void fileHash(f).then((h) => {
                    setDoc(`Документ ${f.name} (SHA-256 ${h.slice(0, 16)})`);
                  });
                }
              }}
            />
          </label>
          {doc ? <p className="caption">{doc}. Файл остаётся у диспетчерской, в решение записывается его имя и контрольная сумма.</p> : null}
          <Notice>
            Будет создана ревизия {c.revision + 1} · ручной {word} · {shortName(name)}. Ревизии 1-{c.revision} сохранятся; изменение попадёт в журнал и уведомления.
          </Notice>
          <div className="row">
            <button type="button" className="btn btn--primary" style={{ flex: 1 }} disabled={!ready || busy || Boolean(v.manual)} onClick={save}>
              {busy ? 'Сохраняем...' : `Сохранить ручной ${word}`}
            </button>
            <a className="btn btn--outline" href={formatRoute(tripRoute(tripId))}>
              Отмена
            </a>
          </div>
          <hr className="divider" />
          <h3 className="card__title">История решения</h3>
          <ul className="stack stack--tight" aria-label="История решения">
            <li>
              <p className="caption">Сейчас · {shortName(name)}, {caps.label.toLowerCase()}</p>
              <p className="subhead">
                Черновик ревизии {c.revision + 1} · ручной {word} (не сохранён)
              </p>
            </li>
            {history.map((r) => (
              <li key={r.revision}>
                <p className="caption">
                  {formatTime(r.evaluated_at).slice(0, 5)} · {r.manual ? r.manual.decided_by || 'диспетчер' : 'система'}
                </p>
                <p className="subhead">
                  Ревизия {r.revision}: {statusView(r.status).label.toLowerCase()} {resultView(r.result, r.lifecycle).label}
                  {deviations(r).length > 0 ? ` (C: сход ${deviationNumber(0)})` : ''}
                </p>
              </li>
            ))}
          </ul>
        </Card>
      </div>
    </>
  );
}
