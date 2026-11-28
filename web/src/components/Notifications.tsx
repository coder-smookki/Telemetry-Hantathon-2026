/**
 * Уведомления диспетчера: колокольчик с числом новых в верхней полосе,
 * панель последних уведомлений со ссылками на рейсы и всплывающие
 * уведомления в углу экрана. По желанию пользователя, когда вкладка
 * свёрнута, уведомление дублируется системным уведомлением браузера.
 */
import { useEffect, useId, useRef, useState } from 'react';
import { useLive } from '../app/context';
import { formatRoute } from '../app/router';
import { formatTime } from '../domain/format';
import { unreadCount, visibleToasts, type AppNotice, type NoticeKind } from '../live/notify';
import { Icon, type IconName } from './Icon';

/** Значок вида уведомления. */
const KIND_ICON: Record<NoticeKind, IconName> = { deviation: 'alert', 'link-lost': 'offline', decision: 'question' };

/** Имя записи с согласием на системные уведомления. */
const SYSTEM_NOTICES_KEY = 'transitlab.systemNotices';

/** Пользователь включил системные уведомления на этом устройстве. */
function systemNoticesEnabled(): boolean {
  try {
    return window.localStorage.getItem(SYSTEM_NOTICES_KEY) === 'on';
  } catch {
    return false;
  }
}

/** Сохраняет согласие на системные уведомления. */
function setSystemNotices(on: boolean): void {
  try {
    if (on) {
      window.localStorage.setItem(SYSTEM_NOTICES_KEY, 'on');
    } else {
      window.localStorage.removeItem(SYSTEM_NOTICES_KEY);
    }
  } catch {
    return;
  }
}

/** Браузер поддерживает системные уведомления. */
function systemNoticesSupported(): boolean {
  return typeof window !== 'undefined' && 'Notification' in window;
}

/** Строка уведомления в панели. */
function NoticeItem({ n }: { n: AppNotice }) {
  const body = (
    <>
      <span className={`notice__icon notice__icon--${n.kind}`} aria-hidden="true">
        <Icon name={KIND_ICON[n.kind]} size={18} />
      </span>
      <span className="notice__body">
        <span className="notice__title">{n.title}</span>
        <span className="notice__text">{n.text}</span>
        <span className="notice__time">{formatTime(new Date(n.at).toISOString())}</span>
      </span>
    </>
  );
  return n.tripId ? (
    <a className="notice" href={formatRoute({ name: 'trip', tripId: n.tripId })}>
      {body}
    </a>
  ) : (
    <div className="notice">{body}</div>
  );
}

/** Колокольчик с числом новых уведомлений и панелью списка. */
export function NotificationBell() {
  const { state, markNoticesRead } = useLive();
  const [open, setOpen] = useState(false);
  const [system, setSystem] = useState(systemNoticesEnabled);
  const panelId = useId();
  const root = useRef<HTMLDivElement | null>(null);
  const unread = unreadCount(state.notices, state.noticesReadAt);
  useEffect(() => {
    if (!open) {
      return;
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setOpen(false);
      }
    };
    const onClick = (e: MouseEvent) => {
      if (root.current && e.target instanceof Node && !root.current.contains(e.target)) {
        setOpen(false);
      }
    };
    document.addEventListener('keydown', onKey);
    document.addEventListener('mousedown', onClick);
    return () => {
      document.removeEventListener('keydown', onKey);
      document.removeEventListener('mousedown', onClick);
    };
  }, [open]);
  const toggleSystem = (on: boolean) => {
    if (!on) {
      setSystem(false);
      setSystemNotices(false);
      return;
    }
    if (!systemNoticesSupported()) {
      return;
    }
    void Notification.requestPermission().then((perm) => {
      const granted = perm === 'granted';
      setSystem(granted);
      setSystemNotices(granted);
    });
  };
  return (
    <div className="notify" ref={root}>
      <button
        type="button"
        className="icon-btn notify__btn"
        aria-expanded={open}
        aria-controls={panelId}
        aria-label={unread > 0 ? `Уведомления: новых ${String(unread)}` : 'Уведомления'}
        onClick={() => {
          setOpen((o) => !o);
          if (!open) {
            markNoticesRead();
          }
        }}
      >
        <Icon name="bell" />
        {unread > 0 ? (
          <span className="notify__badge" aria-hidden="true">
            {unread > 99 ? '99+' : unread}
          </span>
        ) : null}
      </button>
      {open ? (
        <div className="notify__panel" id={panelId} role="region" aria-label="Уведомления">
          <p className="notify__head">Уведомления</p>
          {state.notices.length === 0 ? (
            <p className="muted">Новых сходов, потерь связи и рейсов на решение нет. Уведомления приходят из потока данных в реальном времени.</p>
          ) : (
            <ul className="notify__list">
              {state.notices.slice(0, 30).map((n) => (
                <li key={n.id}>
                  <NoticeItem n={n} />
                </li>
              ))}
            </ul>
          )}
          {systemNoticesSupported() ? (
            <label className="checkbox notify__system">
              <input
                type="checkbox"
                checked={system}
                onChange={(e) => {
                  toggleSystem(e.target.checked);
                }}
              />
              <span>Системные уведомления, когда вкладка свёрнута</span>
            </label>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}

/** Всплывающие уведомления в углу экрана; новые объявляются экранным диктором. */
export function ToastStack() {
  const { state, now } = useLive();
  const [dismissed, setDismissed] = useState<ReadonlySet<string>>(() => new Set());
  const lastSystem = useRef<string | null>(null);
  const toasts = visibleToasts(state.notices, dismissed, now);
  const newest = state.notices[0];
  useEffect(() => {
    if (!newest || newest.id === lastSystem.current) {
      return;
    }
    lastSystem.current = newest.id;
    if (!systemNoticesSupported() || !systemNoticesEnabled() || Notification.permission !== 'granted' || document.visibilityState !== 'hidden') {
      return;
    }
    try {
      new Notification(newest.title, { body: newest.text, tag: newest.id });
    } catch {
      return;
    }
  }, [newest]);
  return (
    <div className="toasts" role="region" aria-label="Новые уведомления" aria-live="polite" aria-relevant="additions">
      {toasts.map((t) => (
        <div key={t.id} className={`toast toast--${t.kind}`}>
          <span className={`notice__icon notice__icon--${t.kind}`} aria-hidden="true">
            <Icon name={KIND_ICON[t.kind]} size={18} />
          </span>
          <div className="toast__body">
            <p className="toast__title">{t.title}</p>
            <p className="toast__text">{t.text}</p>
            {t.tripId ? (
              <a className="toast__link" href={formatRoute({ name: 'trip', tripId: t.tripId })}>
                Открыть рейс
              </a>
            ) : null}
          </div>
          <button
            type="button"
            className="icon-btn toast__close"
            aria-label={`Закрыть уведомление: ${t.title}`}
            onClick={() => {
              setDismissed((d) => new Set([...d, t.id]));
            }}
          >
            <Icon name="cross" size={18} />
          </button>
        </div>
      ))}
    </div>
  );
}
