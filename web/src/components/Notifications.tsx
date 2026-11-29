/**
 * Уведомления диспетчера о событиях потока: колокольчик с числом новых в
 * верхней полосе, панель восьми последних уведомлений со ссылками на рейсы
 * и переходом к полному списку,
 * мост к всплывающим уведомлениям приложения. Какие события попадают в
 * колокольчик и всплывают, решает уровень уведомлений профиля;
 * всплывание и звук критических событий - настройки устройства.
 */
import { useEffect, useId, useMemo, useRef, useState } from 'react';
import { useLive } from '../app/context';
import { formatRoute, tripRoute } from '../app/router';
import { levelAllows } from '../app/settings';
import { playAlert } from '../app/sound';
import { noticeToast } from '../app/toasts';
import { useSettings } from '../app/useSettings';
import { formatTime } from '../domain/format';
import { unreadCount, type AppNotice, type NoticeKind } from '../live/notify';
import { Icon, type IconName } from './Icon';
import { useToastQueue } from './Toasts';

/** Уведомлений в выпадающей панели: остальные - на экране уведомлений. */
const PANEL_LIMIT = 8;

/** Значок вида уведомления. */
const KIND_ICON: Record<NoticeKind, IconName> = { deviation: 'alert', 'link-lost': 'offline', decision: 'question' };

/** Уведомления потока, которые проходят уровень уведомлений профиля (новые первыми). */
export function useVisibleNotices(): AppNotice[] {
  const { state } = useLive();
  const { settings } = useSettings();
  return useMemo(() => state.notices.filter((n) => levelAllows(settings.noticeLevel, n.kind)), [state.notices, settings.noticeLevel]);
}

/** Строка уведомления в панели. */
function NoticeItem({ n }: { n: AppNotice }) {
  const body = (
    <>
      <span className={`notice-item__icon notice-item__icon--${n.kind}`} aria-hidden="true">
        <Icon name={KIND_ICON[n.kind]} size={18} />
      </span>
      <span className="notice-item__body">
        <span className="notice-item__title">{n.title}</span>
        <span className="notice-item__text">{n.text}</span>
        <span className="notice-item__time">{formatTime(new Date(n.at).toISOString())}</span>
      </span>
    </>
  );
  return n.tripId ? (
    <a className="notice-item" href={formatRoute(tripRoute(n.tripId))}>
      {body}
    </a>
  ) : (
    <div className="notice-item">{body}</div>
  );
}

/** Колокольчик с числом новых уведомлений и панелью списка. */
export function NotificationBell() {
  const { state, markNoticesRead } = useLive();
  const { settings } = useSettings();
  const notices = useVisibleNotices();
  const [open, setOpen] = useState(false);
  const panelId = useId();
  const root = useRef<HTMLDivElement | null>(null);
  const unread = unreadCount(notices, state.noticesReadAt);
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
  return (
    <div className="notify" ref={root}>
      <button
        type="button"
        className="pill-btn notify__btn"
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
        <Icon name="bell" size={24} />
        {unread > 0 ? (
          <span className="notify__badge" aria-hidden="true">
            {unread > 99 ? '99+' : unread}
          </span>
        ) : null}
      </button>
      {open ? (
        <div className="notify__panel" id={panelId} role="region" aria-label="Уведомления">
          <p className="notify__head row row--between">
            Уведомления
            <a className="link-btn" href={formatRoute({ name: 'notifications' })}>
              Все уведомления
            </a>
          </p>
          {settings.noticeLevel === 'off' ? (
            <p className="muted">
              Уведомления о событиях выключены в профиле. <a href={formatRoute({ name: 'profile' })}>Изменить</a>
            </p>
          ) : notices.length === 0 ? (
            <p className="muted">Новых сходов, потерь связи и рейсов на решение нет. Уведомления приходят из потока данных в реальном времени.</p>
          ) : (
            <ul className="notify__list">
              {notices.slice(0, PANEL_LIMIT).map((n) => (
                <li key={n.id}>
                  <NoticeItem n={n} />
                </li>
              ))}
            </ul>
          )}
          {notices.length > PANEL_LIMIT ? (
            <p className="notify__rest">
              <a className="link-btn" href={formatRoute({ name: 'notifications' })}>
                Ещё {notices.length - PANEL_LIMIT} в списке уведомлений
              </a>
            </p>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}

/**
 * Мост событий потока к всплывающим уведомлениям приложения: новое
 * событие, которое проходит уровень профиля, всплывает (если всплывающие
 * уведомления включены), критическое подаёт звуковой сигнал (если включён
 * звук). События, полученные до появления моста, не всплывают.
 */
export function NoticeToasts() {
  const { state } = useLive();
  const { settings } = useSettings();
  const queue = useToastQueue();
  const seen = useRef<Set<string> | null>(null);
  useEffect(() => {
    const known = seen.current;
    seen.current = new Set(state.notices.map((n) => n.id));
    if (known === null) {
      return;
    }
    const allowed = state.notices.filter((n) => !known.has(n.id) && levelAllows(settings.noticeLevel, n.kind));
    if (allowed.length === 0) {
      return;
    }
    if (settings.popups) {
      for (const n of [...allowed].reverse()) {
        queue.show(noticeToast(n), settings.popupDuration);
      }
    }
    if (settings.sound && allowed.some((n) => n.kind !== 'decision')) {
      playAlert();
    }
  }, [state.notices, settings.noticeLevel, settings.popups, settings.popupDuration, settings.sound, queue]);
  return null;
}
