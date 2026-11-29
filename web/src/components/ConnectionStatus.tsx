/**
 * Индикатор связи с сервером: задержка последней проверки («● 42 мс»),
 * цвет точки по текущему состоянию и панель «Связь с сервером» по
 * нажатию: текущая задержка, медиана и p95 за час, число минут с
 * проблемами и полоса из 60 минутных столбиков с подсказками (наведение
 * или фокус; стрелки, Home и End переводят фокус между столбиками). На
 * компьютере и планшете панель открывается под индикатором, на телефоне -
 * у нижнего края экрана; закрывается по Esc и нажатию вне панели.
 * Цифры задержки сменяются со «скоростной» анимацией (SpeedText) только
 * при смене округлённого до целых миллисекунд значения; «мс» не двигается.
 * Компактный вариант показывает только точку и задержку; тёмная тема с
 * крупным шрифтом - для шапки обзора во весь экран.
 */
import { useCallback, useEffect, useId, useMemo, useRef, useState, useSyncExternalStore, type KeyboardEvent as ReactKeyboardEvent, type MouseEvent as ReactMouseEvent, type ReactNode } from 'react';
import { useLive, useSession } from '../app/context';
import { formatClock } from '../domain/format';
import { aggregate, bucketStatus, bucketTooltip, formatMs, hourStats, lastDelay, pillView, type BucketStatus, type MinuteBucket, type PillView } from '../live/connection';
import { connectionMonitor, type MonitorSnapshot } from '../live/monitor';
import { Icon } from './Icon';
import { roundedKey } from './speed';
import { SpeedText } from './SpeedText';

/** Свойства индикатора связи. */
export interface ConnectionStatusProps {
  /** Только точка и задержка («42 мс») без слов состояния; верхняя полоса на телефоне и так показывает компактный вид. */
  compact?: boolean;
  /** Оформление: light - верхняя полоса, dark - тёмная шапка обзора во весь экран с крупным шрифтом для ТВ. */
  theme?: 'light' | 'dark';
  /** Открывать панель «Связь с сервером» по нажатию; false - только показ, без кнопки. */
  interactive?: boolean;
}

/** Ширина экрана телефона: панель открывается у нижнего края экрана. */
const PHONE_QUERY = '(max-width: 767px)';

/** Подписка на смену ширины экрана. */
function subscribePhone(fn: () => void): () => void {
  const m = window.matchMedia(PHONE_QUERY);
  m.addEventListener('change', fn);
  return () => {
    m.removeEventListener('change', fn);
  };
}

/** Экран узкий, как у телефона. */
function phoneNow(): boolean {
  return window.matchMedia(PHONE_QUERY).matches;
}

/** Состояние связи для индикатора: снимок наблюдателя, вид, момент и демо-режим; подключает наблюдатель к клиенту сессии. */
function useConnection(): { snap: MonitorSnapshot; view: PillView; now: number; demo: boolean } {
  const { client, demo } = useSession();
  const { state, online, now } = useLive();
  const isDemo = demo !== null;
  const monitor = useMemo(() => connectionMonitor(isDemo ? 'demo' : 'server'), [isDemo]);
  const snap = useSyncExternalStore(monitor.subscribe, monitor.snapshot);
  useEffect(() => monitor.attach(client), [monitor, client]);
  const { connection, hasSnapshot, disconnectedAt } = state;
  useEffect(() => {
    monitor.stream({ connection, hasSnapshot, disconnectedAt });
  }, [monitor, connection, hasSnapshot, disconnectedAt]);
  const view = pillView({ history: snap.history, now, stream: snap.stream, connectingSince: snap.connectingSince, denied: connection === 'denied', online, demo: isDemo });
  return { snap, view, now, demo: isDemo };
}

/**
 * Закрытие всплывающей панели по Esc (onEscape) и нажатию вне элемента root
 * (onOutside), пока active. Esc ловится на фазе погружения и отмечается
 * обработанным (preventDefault), чтобы внешние обработчики Esc - например,
 * выход с табло - его пропустили.
 */
function useDismiss(active: boolean, onEscape: () => void, onOutside: () => void, root: { current: HTMLElement | null }): void {
  useEffect(() => {
    if (!active) {
      return;
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        onEscape();
      }
    };
    const onPointer = (e: PointerEvent) => {
      if (root.current && e.target instanceof Node && !root.current.contains(e.target)) {
        onOutside();
      }
    };
    document.addEventListener('keydown', onKey, true);
    document.addEventListener('pointerdown', onPointer);
    return () => {
      document.removeEventListener('keydown', onKey, true);
      document.removeEventListener('pointerdown', onPointer);
    };
  }, [active, onEscape, onOutside, root]);
}

/**
 * Индикатор задержки до сервера с панелью «Связь с сервером». Для табло:
 * `<ConnectionStatus compact theme="dark" />`, без панели - с
 * interactive={false}.
 */
export function ConnectionStatus({ compact = false, theme = 'light', interactive = true }: ConnectionStatusProps) {
  const { snap, view, now } = useConnection();
  const [open, setOpen] = useState(false);
  const phone = useSyncExternalStore(subscribePhone, phoneNow);
  const root = useRef<HTMLDivElement | null>(null);
  const button = useRef<HTMLButtonElement | null>(null);
  const panelId = useId();
  const titleId = useId();
  const close = useCallback(() => {
    setOpen(false);
  }, []);
  const closeAndFocus = useCallback(() => {
    setOpen(false);
    button.current?.focus();
  }, []);
  useDismiss(open && !phone, closeAndFocus, close, root);
  const hidden = interactive ? undefined : true;
  const text = compact ? (
    <span className="conn__text" aria-hidden={hidden}>
      <SpeedText text={view.short} motionKey={roundedKey(view.short)} />
    </span>
  ) : (
    <>
      <span className="conn__text conn__text--full" aria-hidden={hidden}>
        <SpeedText text={view.label} motionKey={roundedKey(view.label)} />
      </span>
      <span className="conn__text conn__text--short" aria-hidden={hidden}>
        <SpeedText text={view.short} motionKey={roundedKey(view.short)} />
      </span>
    </>
  );
  const dot = <span className={`conn__dot conn__dot--${view.tone}`} aria-hidden="true" />;
  const pillClass = `conn__pill conn__pill--${view.tone}`;
  const panel = open ? <ConnectionPanel snap={snap} view={view} now={now} titleId={titleId} onClose={closeAndFocus} /> : null;
  return (
    <div className={`conn conn--${theme}${compact ? ' conn--compact' : ''}`} ref={root} data-tone={view.tone} data-stream={snap.stream}>
      {interactive ? (
        <button
          ref={button}
          type="button"
          className={pillClass}
          aria-label={`${view.description}. Открыть статистику связи`}
          aria-haspopup="dialog"
          aria-expanded={open}
          aria-controls={open ? panelId : undefined}
          onClick={() => {
            setOpen((o) => !o);
          }}
        >
          {dot}
          {text}
        </button>
      ) : (
        <span className={pillClass} title={view.description}>
          {dot}
          {text}
          <span className="sr-only">{view.description}</span>
        </span>
      )}
      <span className="sr-only" role="status">
        {view.announce}
      </span>
      {panel && !phone ? (
        <div className="conn__popover" id={panelId} role="dialog" aria-labelledby={titleId}>
          {panel}
        </div>
      ) : null}
      {panel && phone ? (
        <ConnectionSheet id={panelId} titleId={titleId} onClose={closeAndFocus}>
          {panel}
        </ConnectionSheet>
      ) : null}
    </div>
  );
}

/** Нажатие пришлось на фон модального диалога, а не на его панель. */
function outsideDialog(e: ReactMouseEvent<HTMLDialogElement>): boolean {
  const r = e.currentTarget.getBoundingClientRect();
  return e.target === e.currentTarget && (e.clientX < r.left || e.clientX > r.right || e.clientY < r.top || e.clientY > r.bottom);
}

/**
 * Панель у нижнего края экрана телефона: модальный dialog; Esc, нажатие на
 * фон и кнопка закрытия вызывают onClose. Esc отмечается обработанным
 * (preventDefault), чтобы внешние обработчики Esc его пропустили.
 */
function ConnectionSheet({ id, titleId, onClose, children }: { id: string; titleId: string; onClose: () => void; children: ReactNode }) {
  const ref = useRef<HTMLDialogElement | null>(null);
  useEffect(() => {
    const d = ref.current;
    const opener = document.activeElement;
    if (d && !d.open) {
      d.showModal();
    }
    return () => {
      if (d?.open) {
        d.close();
      }
      if (opener instanceof HTMLElement) {
        opener.focus();
      }
    };
  }, []);
  return (
    <dialog
      ref={ref}
      id={id}
      className="dialog dialog--sheet conn-sheet"
      aria-labelledby={titleId}
      onCancel={(e) => {
        e.preventDefault();
        onClose();
      }}
      onKeyDown={(e) => {
        if (e.key === 'Escape') {
          e.preventDefault();
          onClose();
        }
      }}
      onClick={(e) => {
        if (outsideDialog(e)) {
          onClose();
        }
      }}
    >
      {children}
    </dialog>
  );
}

/** Подписи статусов минут для легенды. */
const STATUS_LABEL: Record<BucketStatus, string> = {
  ok: 'норма',
  warn: 'замедление или сбой',
  bad: 'нет связи или ошибки сервера',
  empty: 'нет данных',
};

/** Порядок статусов в легенде. */
const LEGEND: BucketStatus[] = ['ok', 'warn', 'bad', 'empty'];

/** Содержимое панели «Связь с сервером»: заголовок, состояние, показатели за час, полоса минут и легенда. */
function ConnectionPanel({ snap, view, now, titleId, onClose }: { snap: MonitorSnapshot; view: PillView; now: number; titleId: string; onClose: () => void }) {
  const buckets = useMemo(() => aggregate(snap.history, now), [snap.history, now]);
  const stats = useMemo(() => hourStats(snap.history, buckets, now), [snap.history, buckets, now]);
  const delay = lastDelay(snap.history);
  const current = view.kind === 'no-link' ? 'нет связи' : delay !== null ? formatMs(delay) : 'нет данных';
  return (
    <div className="conn-panel">
      <div className="conn-panel__head">
        <h2 className="conn-panel__title" id={titleId}>
          Связь с сервером
        </h2>
        <button type="button" className="icon-btn icon-btn--ghost" aria-label="Закрыть" onClick={onClose}>
          <Icon name="cross" />
        </button>
      </div>
      <p className="conn-panel__state">
        <span className={`conn__dot conn__dot--${view.tone}`} aria-hidden="true" />
        {view.description}
      </p>
      <dl className="conn-stats">
        <div>
          <dt>Сейчас</dt>
          <dd>{current}</dd>
        </div>
        <div>
          <dt>Медиана за час</dt>
          <dd>{stats.median !== null ? formatMs(stats.median) : 'нет данных'}</dd>
        </div>
        <div>
          <dt>p95 за час</dt>
          <dd>{stats.p95 !== null ? formatMs(stats.p95) : 'нет данных'}</dd>
        </div>
        <div>
          <dt>Минут с проблемами</dt>
          <dd>{stats.problemMinutes}</dd>
        </div>
      </dl>
      <MinuteBars buckets={buckets} typical={stats.median} />
      <ul className="conn-legend" aria-label="Обозначения столбиков">
        {LEGEND.map((s) => (
          <li key={s}>
            <span className={`conn-legend__swatch conn-legend__swatch--${s}`} aria-hidden="true" />
            {STATUS_LABEL[s]}
          </li>
        ))}
      </ul>
    </div>
  );
}

/** Время «ЧЧ:ММ» момента at в поясе браузера. */
function clockAt(at: number): string {
  return formatClock(new Date(at).toISOString());
}

/** Полоса минутных столбиков за час с подсказкой при наведении и фокусе; стрелки, Home и End переводят фокус. */
function MinuteBars({ buckets, typical }: { buckets: readonly MinuteBucket[]; typical: number | null }) {
  const [active, setActive] = useState(buckets.length - 1);
  const [hover, setHover] = useState<number | null>(null);
  const [focused, setFocused] = useState(false);
  const list = useRef<HTMLOListElement | null>(null);
  const texts = buckets.map((b) => bucketTooltip(b, typical));
  const shown = hover ?? (focused ? active : null);
  const focusAt = (i: number) => {
    const next = Math.min(buckets.length - 1, Math.max(0, i));
    setActive(next);
    const el = list.current?.children.item(next);
    if (el instanceof HTMLElement) {
      el.focus();
    }
  };
  const onKey = (e: ReactKeyboardEvent<HTMLOListElement>) => {
    const moves: Record<string, number> = { ArrowLeft: active - 1, ArrowRight: active + 1, Home: 0, End: buckets.length - 1 };
    const next = moves[e.key];
    if (next !== undefined) {
      e.preventDefault();
      focusAt(next);
    }
  };
  const at = shown === null ? 0 : ((shown + 0.5) / buckets.length) * 100;
  const first = buckets[0];
  const middle = buckets[Math.floor(buckets.length / 2)];
  return (
    <div className="conn-bars">
      <div className="conn-bars__lane" aria-hidden="true">
        {shown !== null ? (
          <p className="conn-tip" style={{ left: `${at.toFixed(2)}%`, transform: `translateX(-${at.toFixed(2)}%)` }}>
            {texts[shown]}
          </p>
        ) : (
          <p className="conn-bars__hint">Наведите на столбик или нажмите на него</p>
        )}
      </div>
      <ol
        ref={list}
        className="conn-bars__list"
        role="list"
        aria-label="Минуты последнего часа, от ранних к текущей"
        onKeyDown={onKey}
        onMouseLeave={() => {
          setHover(null);
        }}
      >
        {buckets.map((b, i) => (
          <li
            key={i}
            className={`conn-bar conn-bar--${bucketStatus(b)}`}
            tabIndex={i === active ? 0 : -1}
            aria-label={texts[i]}
            onFocus={() => {
              setActive(i);
              setFocused(true);
            }}
            onBlur={() => {
              setFocused(false);
            }}
            onMouseEnter={() => {
              setHover(i);
            }}
          />
        ))}
      </ol>
      <div className="conn-bars__axis" aria-hidden="true">
        <span>{first ? clockAt(first.start) : ''}</span>
        <span>{middle ? clockAt(middle.start) : ''}</span>
        <span>сейчас</span>
      </div>
    </div>
  );
}
