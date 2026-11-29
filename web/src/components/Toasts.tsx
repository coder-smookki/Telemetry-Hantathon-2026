/**
 * Всплывающие уведомления (тосты): поставщик очереди, хук для экранов,
 * область показа и уведомление со значком вида, заголовком, текстом,
 * кнопкой действия и кнопкой закрытия. Успех и справка объявляются
 * экранным диктором вежливо (role="status"), предупреждение и ошибка -
 * сразу (role="alert"); текст вставляется в уже показанную область, чтобы
 * объявление было надёжным. Уведомления не забирают фокус; таймер стоит,
 * пока на уведомлении указатель или фокус и пока вкладка скрыта. Пока
 * открыт модальный диалог, уведомления показываются внутри него:
 * страница под диалогом недоступна.
 */
import { createContext, useContext, useEffect, useId, useMemo, useState, useSyncExternalStore, type FocusEvent, type ReactNode } from 'react';
import { ToastQueue, actionToastAllowed, toastRole, type Toast, type ToastAction, type ToastVariant } from '../app/toasts';
import { useSettingsStore } from '../app/useSettings';
import { Icon, type IconName } from './Icon';

const ToastContext = createContext<ToastQueue | null>(null);

/** Значок вида уведомления. */
const VARIANT_ICON: Record<ToastVariant, IconName> = { success: 'circle-check', error: 'circle-alert', warning: 'alert', info: 'info' };

/** Поставщик очереди уведомлений; пока вкладка скрыта, таймеры всех уведомлений стоят. */
export function ToastProvider({ children }: { children: ReactNode }) {
  const queue = useMemo(() => new ToastQueue(), []);
  useEffect(() => {
    const sync = () => {
      if (document.visibilityState === 'hidden') {
        queue.hold('hidden');
      } else {
        queue.release('hidden');
      }
    };
    sync();
    document.addEventListener('visibilitychange', sync);
    return () => {
      document.removeEventListener('visibilitychange', sync);
      queue.release('hidden');
    };
  }, [queue]);
  return <ToastContext.Provider value={queue}>{children}</ToastContext.Provider>;
}

/** Очередь уведомлений; вне ToastProvider - ошибка программы. */
export function useToastQueue(): ToastQueue {
  const queue = useContext(ToastContext);
  if (!queue) {
    throw new Error('useToastQueue outside ToastProvider');
  }
  return queue;
}

/** Дополнение уведомления: текст, кнопка действия, ключ замены повтора и признак показа при любых настройках. */
export interface ToastExtra {
  text?: string;
  action?: ToastAction;
  key?: string;
  always?: boolean;
}

/** Уведомления о результате действий экрана по видам. */
export interface Notify {
  success: (title: string, extra?: ToastExtra) => void;
  info: (title: string, extra?: ToastExtra) => void;
  warning: (title: string, extra?: ToastExtra) => void;
  error: (title: string, extra?: ToastExtra) => void;
}

/**
 * Уведомления о результате действий: успех и справка всплывают по
 * настройкам устройства и уровню профиля, предупреждение и ошибка -
 * всегда; always - ответ на изменение самих настроек.
 */
export function useToast(): Notify {
  const queue = useToastQueue();
  const settings = useSettingsStore();
  return useMemo(() => {
    const show = (variant: ToastVariant) => (title: string, extra: ToastExtra = {}) => {
      const s = settings.snapshot();
      if (!extra.always && !actionToastAllowed(variant, s)) {
        return;
      }
      queue.show({ variant, title, text: extra.text, action: extra.action, key: extra.key }, s.popupDuration);
    };
    return { success: show('success'), info: show('info'), warning: show('warning'), error: show('error') };
  }, [queue, settings]);
}

/** Регистрирует открытый модальный диалог: пока он открыт, уведомления показываются в нём; возвращает идентификатор слоя. */
export function useToastLayer(open: boolean): string {
  const queue = useContext(ToastContext);
  const id = useId();
  useEffect(() => {
    if (!open || !queue) {
      return;
    }
    queue.pushLayer(id);
    return () => {
      queue.removeLayer(id);
    };
  }, [open, queue, id]);
  return id;
}

/** Область всплывающих уведомлений; layer - диалог, внутри которого она показана (null - страница). */
export function ToastViewport({ layer = null }: { layer?: string | null }) {
  const queue = useToastQueue();
  const state = useSyncExternalStore(queue.subscribe, queue.state);
  if (state.layer !== layer || state.items.length === 0) {
    return null;
  }
  return (
    <section className={`toasts ${layer ? 'toasts--dialog' : ''}`} aria-label="Всплывающие уведомления">
      {state.items.map((t) => (
        <ToastView key={t.id} toast={t} queue={queue} />
      ))}
    </section>
  );
}

/** Кнопка действия уведомления: переход по ссылке или действие; нажатие закрывает уведомление. */
function ToastActionButton({ action, onDone }: { action: ToastAction; onDone: () => void }) {
  if (action.href) {
    return (
      <a className="toast__action" href={action.href} onClick={onDone}>
        {action.label}
      </a>
    );
  }
  return (
    <button
      type="button"
      className="toast__action"
      onClick={() => {
        onDone();
        action.onClick?.();
      }}
    >
      {action.label}
    </button>
  );
}

/** Уведомление toast очереди queue; текст появляется кадром позже пустой области, чтобы диктор его объявил. */
function ToastView({ toast, queue }: { toast: Toast; queue: ToastQueue }) {
  const [shown, setShown] = useState(() => queue.wasAnnounced(toast.id));
  useEffect(() => {
    const frame = window.requestAnimationFrame(() => {
      queue.markAnnounced(toast.id);
      setShown(true);
    });
    return () => {
      window.cancelAnimationFrame(frame);
    };
  }, [queue, toast.id]);
  const role = toastRole(toast.variant);
  const close = () => {
    queue.dismiss(toast.id);
  };
  const onBlur = (e: FocusEvent<HTMLDivElement>) => {
    if (!(e.relatedTarget instanceof Node && e.currentTarget.contains(e.relatedTarget))) {
      queue.resume(toast.id, 'focus');
    }
  };
  return (
    <div
      className={`toast toast--${toast.variant}`}
      onMouseEnter={() => {
        queue.pause(toast.id, 'pointer');
      }}
      onMouseLeave={() => {
        queue.resume(toast.id, 'pointer');
      }}
      onFocus={() => {
        queue.pause(toast.id, 'focus');
      }}
      onBlur={onBlur}
    >
      <span className={`toast__icon toast__icon--${toast.variant}`} aria-hidden="true">
        <Icon name={VARIANT_ICON[toast.variant]} size={20} />
      </span>
      <div className="toast__main">
        <div className="toast__body" role={role} aria-live={role === 'status' ? 'polite' : 'assertive'} aria-atomic="true">
          {shown ? (
            <>
              <p className="toast__title">{toast.title}</p>
              {toast.text ? <p className="toast__text">{toast.text}</p> : null}
            </>
          ) : null}
        </div>
        {toast.action ? <ToastActionButton action={toast.action} onDone={close} /> : null}
      </div>
      <button type="button" className="toast__close" aria-label={`Закрыть уведомление: ${toast.title}`} onClick={close}>
        <Icon name="cross" size={18} />
      </button>
    </div>
  );
}
