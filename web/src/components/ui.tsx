/**
 * Общие элементы интерфейса: метка состояния, карточка, показатель,
 * модальный диалог, состояния загрузки, пустого результата, ошибки и
 * отсутствия доступа. Состояние всегда передаётся текстом и значком, а не
 * только цветом.
 */
import { useEffect, useId, useRef, type ReactNode } from 'react';
import { ApiError, errorMessage } from '../api/client';
import type { StateView, Tone } from '../domain/verdict';
import { Icon, type IconName } from './Icon';

/** Метка состояния: значок и текст в цветной плашке тона view.tone. */
export function Chip({ view, size = 'md', title }: { view: StateView; size?: 'sm' | 'md'; title?: string }) {
  return (
    <span className={`chip chip--${view.tone} chip--${size}`} title={title}>
      <Icon name={view.glyph} size={size === 'sm' ? 14 : 16} />
      <span>{view.label}</span>
    </span>
  );
}

/** Нейтральная метка с произвольным текстом и тоном. */
export function Tag({ children, tone = 'neutral' }: { children: ReactNode; tone?: Tone }) {
  return <span className={`chip chip--${tone} chip--sm`}>{children}</span>;
}

/**
 * Карточка с заголовком title, необязательным действием action и
 * содержимым; с id карточка принимает фокус программно (переход к ней по
 * кнопке).
 */
export function Card({ title, action, children, className = '', titleId, id }: { title?: ReactNode; action?: ReactNode; children: ReactNode; className?: string; titleId?: string; id?: string }) {
  return (
    <section className={`card ${className}`} aria-labelledby={title ? titleId : undefined} id={id} tabIndex={id ? -1 : undefined}>
      {title || action ? (
        <header className="card__head">
          {title ? (
            <h2 className="card__title" id={titleId}>
              {title}
            </h2>
          ) : null}
          {action}
        </header>
      ) : null}
      {children}
    </section>
  );
}

/** Показатель с подписью, большим значением и пояснением; variant задаёт оформление карточки. */
export function Metric({ label, value, note, variant = 'light' }: { label: string; value: ReactNode; note: string; variant?: 'dark' | 'accent' | 'light' }) {
  return (
    <div className={`metric metric--${variant}`}>
      <p className="metric__label">{label}</p>
      <p className="metric__value">{value}</p>
      <p className="metric__note">{note}</p>
    </div>
  );
}

/** Состояние загрузки с текстом text; объявляется экранным диктором. */
export function Loading({ text = 'Загружаем данные' }: { text?: string }) {
  return (
    <div className="state state--loading" role="status" aria-live="polite">
      <span className="spinner" aria-hidden="true" />
      <span>{text}...</span>
    </div>
  );
}

/** Пустой результат: заголовок и пояснение. */
export function Empty({ title, text, icon = 'dot' }: { title: string; text?: string; icon?: IconName }) {
  return (
    <div className="state state--empty">
      <Icon name={icon} size={28} />
      <p className="state__title">{title}</p>
      {text ? <p className="state__text">{text}</p> : null}
    </div>
  );
}

/** Ошибка загрузки error с кнопкой повтора onRetry и, для отозванного ключа, кнопкой входа onSignOut. */
export function ErrorState({ error, onRetry, onSignOut }: { error: unknown; onRetry?: () => void; onSignOut?: () => void }) {
  const kind = error instanceof ApiError ? error.kind : 'server';
  if (kind === 'forbidden') {
    return <NoAccess onSignOut={onSignOut} />;
  }
  const icon: IconName = kind === 'offline' ? 'offline' : 'alert';
  return (
    <div className="state state--error" role="alert">
      <Icon name={icon} size={28} />
      <p className="state__title">{kind === 'offline' ? 'Нет сети' : 'Не удалось загрузить данные'}</p>
      <p className="state__text">{errorMessage(error)}</p>
      <div className="state__actions">
        {kind === 'unauthenticated' && onSignOut ? (
          <button type="button" className="btn btn--primary" onClick={onSignOut}>
            Войти заново
          </button>
        ) : null}
        {onRetry && kind !== 'unauthenticated' ? (
          <button type="button" className="btn btn--outline" onClick={onRetry}>
            <Icon name="refresh" size={18} />
            Повторить
          </button>
        ) : null}
      </div>
    </div>
  );
}

/** Нет доступа: роль ключа не позволяет читать рейсы и ТС. */
export function NoAccess({ onSignOut }: { onSignOut?: (() => void) | undefined }) {
  return (
    <div className="state state--error" role="alert">
      <Icon name="key" size={28} />
      <p className="state__title">Нет доступа</p>
      <p className="state__text">Ключ принят, но его роль не позволяет просматривать рейсы и ТС. Нужен ключ диспетчера, руководителя или инженера данных.</p>
      {onSignOut ? (
        <div className="state__actions">
          <button type="button" className="btn btn--primary" onClick={onSignOut}>
            Войти с другим ключом
          </button>
        </div>
      ) : null}
    </div>
  );
}

/** Заголовок страницы с подзаголовком и необязательным блоком справа. */
export function PageHeader({ title, subtitle, aside }: { title: ReactNode; subtitle?: ReactNode; aside?: ReactNode }) {
  return (
    <header className="page-head">
      <div>
        <h1 className="page-head__title">{title}</h1>
        {subtitle ? <p className="page-head__subtitle">{subtitle}</p> : null}
      </div>
      {aside ? <div className="page-head__aside">{aside}</div> : null}
    </header>
  );
}

/**
 * Модальный диалог на элементе dialog: фокус удерживается внутри, Esc и
 * кнопка закрытия вызывают onClose, после закрытия фокус возвращается к
 * элементу, который открыл диалог.
 */
export function Dialog({ open, title, onClose, children, wide = false }: { open: boolean; title: string; onClose: () => void; children: ReactNode; wide?: boolean }) {
  const ref = useRef<HTMLDialogElement | null>(null);
  const opener = useRef<Element | null>(null);
  const titleId = useId();
  useEffect(() => {
    const d = ref.current;
    if (!d) {
      return;
    }
    if (open && !d.open) {
      opener.current = document.activeElement;
      d.showModal();
    }
    if (!open && d.open) {
      d.close();
    }
  }, [open]);
  useEffect(() => {
    const d = ref.current;
    return () => {
      if (d?.open) {
        d.close();
      }
    };
  }, []);
  return (
    <dialog
      ref={ref}
      className={`dialog ${wide ? 'dialog--wide' : ''}`}
      aria-labelledby={titleId}
      onCancel={(e) => {
        e.preventDefault();
        onClose();
      }}
      onClose={() => {
        const el = opener.current;
        if (el instanceof HTMLElement) {
          el.focus();
        }
      }}
    >
      <div className="dialog__head">
        <h2 className="dialog__title" id={titleId}>
          {title}
        </h2>
        <button type="button" className="icon-btn dialog__close" aria-label="Закрыть" onClick={onClose}>
          <Icon name="cross" />
        </button>
      </div>
      {open ? children : null}
    </dialog>
  );
}

/** Сообщение о результате действия: успех или ошибка; объявляется экранным диктором. */
export function ActionStatus({ status }: { status: { tone: 'pass' | 'fail'; text: string } | null }) {
  return (
    <p className={`action-status ${status ? `action-status--${status.tone}` : ''}`} role="status" aria-live="polite">
      {status ? (
        <>
          <Icon name={status.tone === 'pass' ? 'check' : 'alert'} size={18} />
          {status.text}
        </>
      ) : null}
    </p>
  );
}
