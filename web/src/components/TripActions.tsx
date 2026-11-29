/**
 * Быстрые действия карточки рейса по роли: ручной зачёт и ручной незачёт
 * с обязательной причиной и отмена ручного решения (диспетчер), пересчёт
 * (инженер данных) и связь с водителем по контакту из плана. Права
 * проверяет сервер; успех и ошибки действий сообщаются всплывающими
 * уведомлениями, подсказки к полям формы остаются рядом с полями.
 */
import { useId, useRef, useState, type SyntheticEvent } from 'react';
import { actionErrorMessage } from '../api/client';
import type { ManualResult, TripCard } from '../api/types';
import { useSession } from '../app/context';
import { formatRoute, tripRoute } from '../app/router';
import {
  REASON_MAX,
  REASON_PRESETS,
  cardNeedsDecision,
  decisionNote,
  decisionSubmitLabel,
  decisionTitle,
  driverContact,
  rangeError,
  rangeResultText,
  reasonError,
  telHref,
  tripActions,
} from '../domain/decision';
import { localInputValue } from '../domain/zones';
import { resultView } from '../domain/verdict';
import { Icon } from './Icon';
import { useToast } from './Toasts';
import { Dialog } from './ui';

/** Открытый диалог: ручное решение с итогом или отмена ручного решения. */
type DialogState = { kind: 'decide'; result: ManualResult } | { kind: 'revoke' } | null;

/** Панель действий карточки card; onChanged вызывается после успешного изменения решения. */
export function TripActionsBar({ card, onChanged }: { card: TripCard; onChanged: () => void }) {
  const { caps, client } = useSession();
  const notify = useToast();
  const actions = tripActions(caps, card);
  const [dialog, setDialog] = useState<DialogState>(null);
  const [contactOpen, setContactOpen] = useState(false);
  const [recomputing, setRecomputing] = useState(false);
  const contactId = useId();
  const contact = driverContact(card);
  const phoneHref = contact ? telHref(contact.phone) : null;

  const recompute = () => {
    setRecomputing(true);
    client.recomputeTrip(card.trip_id).then(
      (res) => {
        setRecomputing(false);
        notify.success('Пересчёт выполнен', { text: res && !res.revised ? 'Решение не изменилось.' : 'Создана новая ревизия решения.' });
        onChanged();
      },
      (err: unknown) => {
        setRecomputing(false);
        notify.error('Пересчёт не выполнен', { text: actionErrorMessage(err), action: { label: 'Повторить', onClick: recompute } });
      },
    );
  };
  const done = (title: string, text: string) => {
    setDialog(null);
    notify.success(title, { text });
    onChanged();
  };

  return (
    <section className="stack stack--tight" aria-label="Действия по рейсу">
      {caps.decide && cardNeedsDecision(card) ? (
        <p className="banner banner--decision">
          <Icon name="alert" size={18} />
          Рейс ждёт решения диспетчера: выполнение не доказано данными ГЛОНАСС/GPS. Проверьте доказательства и примите ручное решение с причиной.
        </p>
      ) : null}
      <div className="actions-col">
        {actions.credit ? (
          <a className="btn btn--primary" href={formatRoute(tripRoute(card.trip_id, 'decision'))}>
            Ручной зачёт
          </a>
        ) : null}
        {actions.revoke ? (
          <button
            type="button"
            className="btn btn--outline"
            onClick={() => {
              setDialog({ kind: 'revoke' });
            }}
          >
            Отменить ручное решение
          </button>
        ) : null}
        {actions.recompute ? (
          <button type="button" className="btn btn--outline" onClick={recompute} disabled={recomputing}>
            {recomputing ? 'Пересчитываем...' : 'Пересчитать'}
          </button>
        ) : null}
        {actions.contact ? (
          <button
            type="button"
            className="btn btn--outline"
            aria-expanded={contactOpen}
            aria-controls={contactId}
            onClick={() => {
              setContactOpen((o) => !o);
            }}
          >
            Связаться с водителем
          </button>
        ) : null}
      </div>
      {actions.contact && contactOpen ? (
        <div className="contact" id={contactId}>
          {contact ? (
            <>
              <p className="contact__name">
                <Icon name="user" size={18} />
                {contact.name || 'Водитель рейса'}
                {card.vehicle_id ? `, ТС ${card.vehicle_id}` : ''}
              </p>
              {phoneHref ? (
                <a className="btn btn--primary" href={phoneHref}>
                  <Icon name="phone" size={18} />
                  Позвонить {contact.phone}
                </a>
              ) : (
                <p className="muted">Телефон в плане не указан.</p>
              )}
            </>
          ) : (
            <p className="muted">Контакт водителя не задан в плане рейса. Свяжитесь через диспетчерскую связь перевозчика.</p>
          )}
        </div>
      ) : null}
      <DecisionDialog
        card={card}
        state={dialog}
        onClose={() => {
          setDialog(null);
        }}
        onDone={done}
      />
    </section>
  );
}

/** Диалог ручного решения или его отмены для карточки card. */
function DecisionDialog({ card, state, onClose, onDone }: { card: TripCard; state: DialogState; onClose: () => void; onDone: (title: string, text: string) => void }) {
  const title = state?.kind === 'decide' ? decisionTitle(state.result, card.trip_id) : 'Отменить ручное решение?';
  return (
    <Dialog open={state !== null} title={title} onClose={onClose}>
      {state?.kind === 'decide' ? (
        <DecisionForm key={state.result} card={card} result={state.result} onCancel={onClose} onDone={onDone} />
      ) : state?.kind === 'revoke' ? (
        <RevokeForm card={card} onCancel={onClose} onDone={onDone} />
      ) : null}
    </Dialog>
  );
}

/** Форма ручного решения result: готовые причины, поле причины, счётчик и отправка. */
function DecisionForm({ card, result, onCancel, onDone }: { card: TripCard; result: ManualResult; onCancel: () => void; onDone: (title: string, text: string) => void }) {
  const { client } = useSession();
  const notify = useToast();
  const [text, setText] = useState('');
  const [touched, setTouched] = useState(false);
  const [busy, setBusy] = useState(false);
  const area = useRef<HTMLTextAreaElement | null>(null);
  const reasonId = useId();
  const errorId = useId();
  const noteId = useId();
  const error = touched ? reasonError(text) : null;
  const auto = resultView(card.verdict.result, card.lifecycle).label;

  const submit = (ev: SyntheticEvent) => {
    ev.preventDefault();
    setTouched(true);
    if (reasonError(text) !== null) {
      area.current?.focus();
      return;
    }
    setBusy(true);
    client.decide(card.trip_id, result, text.trim()).then(
      () => {
        setBusy(false);
        onDone(result === 'PASS' ? 'Ручной зачёт сохранён' : 'Ручной незачёт сохранён', 'Решение стало новой ревизией рейса.');
      },
      (err: unknown) => {
        setBusy(false);
        notify.error('Решение не сохранено', { text: actionErrorMessage(err) });
      },
    );
  };

  return (
    <form className="dialog__body" onSubmit={submit} noValidate>
      <p id={noteId}>
        Сейчас автоматический итог: <strong>{auto}</strong>. {decisionNote(card.lifecycle)}
      </p>
      <fieldset className="presets">
        <legend className="field__label">Готовые причины</legend>
        <div className="presets__list">
          {REASON_PRESETS[result].map((p) => (
            <button
              key={p}
              type="button"
              className="preset"
              onClick={() => {
                setText(p);
                setTouched(true);
                area.current?.focus();
              }}
            >
              {p}
            </button>
          ))}
        </div>
      </fieldset>
      <label className="field__label" htmlFor={reasonId}>
        Причина (обязательно)
      </label>
      <textarea
        ref={area}
        id={reasonId}
        className="input textarea"
        rows={4}
        maxLength={REASON_MAX}
        value={text}
        onChange={(e) => {
          setText(e.target.value);
        }}
        onBlur={() => {
          setTouched(true);
        }}
        aria-invalid={error ? true : undefined}
        aria-describedby={error ? `${errorId} ${noteId}` : noteId}
        required
      />
      <p className="field__counter">
        {text.length} / {REASON_MAX}
      </p>
      {error ? (
        <p className="field__error" id={errorId}>
          <Icon name="alert" size={16} />
          {error}
        </p>
      ) : null}
      <div className="dialog__actions">
        <button type="button" className="btn btn--outline" onClick={onCancel}>
          Отмена
        </button>
        <button type="submit" className={`btn ${result === 'PASS' ? 'btn--pass' : 'btn--danger'}`} disabled={busy}>
          {busy ? 'Сохраняем...' : decisionSubmitLabel(result)}
        </button>
      </div>
    </form>
  );
}

/** Подтверждение отмены ручного решения карточки card. */
function RevokeForm({ card, onCancel, onDone }: { card: TripCard; onCancel: () => void; onDone: (title: string, text: string) => void }) {
  const { client } = useSession();
  const notify = useToast();
  const [busy, setBusy] = useState(false);
  const auto = card.verdict.auto_result ? resultView(card.verdict.auto_result, card.lifecycle).label : null;
  const submit = (ev: SyntheticEvent) => {
    ev.preventDefault();
    setBusy(true);
    client.revokeDecision(card.trip_id, card.revision).then(
      () => {
        setBusy(false);
        onDone('Ручное решение отменено', 'Рейс вернулся к автоматическому итогу.');
      },
      (err: unknown) => {
        setBusy(false);
        notify.error('Ручное решение не отменено', { text: actionErrorMessage(err) });
      },
    );
  };
  return (
    <form className="dialog__body" onSubmit={submit}>
      <p>
        Рейс вернётся к автоматическому решению{auto ? ` (сейчас: ${auto})` : ''}. Отмена станет новой ревизией; прежнее ручное решение останется в истории.
      </p>
      <div className="dialog__actions">
        <button type="button" className="btn btn--outline" onClick={onCancel}>
          Оставить решение
        </button>
        <button type="submit" className="btn btn--primary" disabled={busy}>
          {busy ? 'Отменяем...' : 'Отменить решение'}
        </button>
      </div>
    </form>
  );
}

/**
 * Пересчёт за период для инженера данных: например, ТС было без связи,
 * координаты дошли на следующий день и загружены в историю - решения
 * рейсов периода пересчитываются, и всплывающее уведомление показывает,
 * у каких рейсов появилась новая ревизия. Ошибка периода показывается у
 * полей, ошибка сервера - всплывающим уведомлением.
 */
export function RecomputeRange() {
  const { client, caps } = useSession();
  const notify = useToast();
  const [open, setOpen] = useState(false);
  const [from, setFrom] = useState(() => localInputValue(Date.now() - 24 * 3600 * 1000));
  const [to, setTo] = useState(() => localInputValue(Date.now()));
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  if (!caps.recompute) {
    return null;
  }
  const submit = (ev: SyntheticEvent) => {
    ev.preventDefault();
    const bad = rangeError(from, to);
    setError(bad);
    if (bad) {
      return;
    }
    setBusy(true);
    client.recomputeRange(new Date(from).toISOString(), new Date(to).toISOString()).then(
      (res) => {
        setBusy(false);
        setOpen(false);
        notify.success('Пересчёт за период выполнен', { text: rangeResultText(res) });
      },
      (err: unknown) => {
        setBusy(false);
        notify.error('Пересчёт за период не выполнен', { text: actionErrorMessage(err) });
      },
    );
  };
  return (
    <div className="range">
      <button
        type="button"
        className="btn btn--primary"
        onClick={() => {
          setError(null);
          setOpen(true);
        }}
      >
        <Icon name="refresh" size={18} />
        Пересчитать период
      </button>
      <Dialog
        open={open}
        title="Пересчитать решения за период"
        onClose={() => {
          setOpen(false);
        }}
      >
        <form className="dialog__body" onSubmit={submit} noValidate>
          <p>Нужен после загрузки поздней истории: решения рейсов, чьи окна пересекают период, пересчитываются по всем сохранённым данным. Ручные решения диспетчера сохраняются.</p>
          <label className="field">
            <span className="field__label">С</span>
            <input
              className="input"
              type="datetime-local"
              value={from}
              onChange={(e) => {
                setFrom(e.target.value);
              }}
            />
          </label>
          <label className="field">
            <span className="field__label">По</span>
            <input
              className="input"
              type="datetime-local"
              value={to}
              onChange={(e) => {
                setTo(e.target.value);
              }}
            />
          </label>
          {error ? (
            <p className="field__error" role="alert">
              <Icon name="alert" size={16} />
              {error}
            </p>
          ) : null}
          <div className="dialog__actions">
            <button
              type="button"
              className="btn btn--outline"
              onClick={() => {
                setOpen(false);
              }}
            >
              Отмена
            </button>
            <button type="submit" className="btn btn--primary" disabled={busy}>
              {busy ? 'Пересчитываем...' : 'Пересчитать'}
            </button>
          </div>
        </form>
      </Dialog>
    </div>
  );
}
