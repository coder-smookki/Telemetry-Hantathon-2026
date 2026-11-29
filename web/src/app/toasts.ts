/**
 * Очередь всплывающих уведомлений (тостов) без привязки к React: виды
 * «успех», «ошибка», «предупреждение» и «справка», время показа по виду
 * и настройке устройства, не больше MAX_TOASTS одновременно (лишним
 * уходит самое старое), повтор с тем же ключом заменяет уведомление.
 * Таймер уведомления стоит, пока на нём указатель или фокус, и у всех
 * уведомлений, пока вкладка скрыта. Открытый модальный диалог забирает
 * показ себе: страница под ним недоступна, поэтому очередь помнит стопку
 * открытых диалогов. Уведомления о событиях потока строятся здесь же.
 */
import type { AppNotice } from '../live/notify';
import { formatRoute, tripRoute } from './router';
import { confirmationsAllowed, type Settings, type ToastDuration } from './settings';

/** Вид уведомления. */
export type ToastVariant = 'success' | 'error' | 'warning' | 'info';

/** Кнопка уведомления: действие onClick или переход по адресу href; нажатие закрывает уведомление. */
export interface ToastAction {
  label: string;
  onClick?: () => void;
  href?: string;
}

/** Новое уведомление: вид, заголовок, текст, кнопка действия и ключ для замены повтора. */
export interface ToastInput {
  variant: ToastVariant;
  title: string;
  text?: string;
  action?: ToastAction;
  key?: string;
}

/** Уведомление в очереди; durationMs null - показывается до закрытия. */
export interface Toast {
  id: string;
  variant: ToastVariant;
  title: string;
  text: string;
  action: ToastAction | null;
  durationMs: number | null;
  createdAt: number;
}

/** Состояние очереди для показа: уведомления (новые первыми) и открытый сверху диалог. */
export interface ToastState {
  items: readonly Toast[];
  layer: string | null;
}

/** Часы и таймеры очереди; в тестах подменяются. */
export interface ToastClock {
  now: () => number;
  setTimer: (fn: () => void, ms: number) => unknown;
  clearTimer: (handle: unknown) => void;
}

/** Сколько уведомлений видно одновременно. */
export const MAX_TOASTS = 4;

/** Время показа по виду при обычной настройке, мс: успех и справка короче, ошибка дольше. */
export const BASE_DURATION_MS: Readonly<Record<ToastVariant, number>> = { success: 4000, info: 4000, warning: 6000, error: 8000 };

/** Время показа уведомления вида variant при настройке duration, мс; null - до закрытия. */
export function toastDurationMs(variant: ToastVariant, duration: ToastDuration): number | null {
  switch (duration) {
    case 'sticky':
      return null;
    case 'long':
      return BASE_DURATION_MS[variant] * 2;
    case 'normal':
      return BASE_DURATION_MS[variant];
  }
}

/** Роль области уведомления для экранного диктора: успех и справка - вежливо, предупреждение и ошибка - сразу. */
export function toastRole(variant: ToastVariant): 'status' | 'alert' {
  return variant === 'success' || variant === 'info' ? 'status' : 'alert';
}

/** Уведомление о результате действия вида variant всплывает при настройках s: предупреждения и ошибки - всегда. */
export function actionToastAllowed(variant: ToastVariant, s: Pick<Settings, 'popups' | 'noticeLevel'>): boolean {
  return variant === 'warning' || variant === 'error' || confirmationsAllowed(s);
}

/** Всплывающее уведомление о событии потока n: сход - ошибка, потеря связи и рейс на решение - предупреждение. */
export function noticeToast(n: AppNotice): ToastInput {
  const vehicle = n.kind === 'link-lost' && n.deviceId ? { label: 'Открыть ТС', href: formatRoute({ name: 'vehicle', deviceId: n.deviceId }) } : null;
  const trip = n.tripId ? { label: 'Открыть рейс', href: formatRoute(tripRoute(n.tripId)) } : null;
  const action = vehicle ?? trip;
  return { key: `notice:${n.id}`, variant: n.kind === 'deviation' ? 'error' : 'warning', title: n.title, text: n.text, ...(action ? { action } : {}) };
}

/** Часы и таймеры браузера. */
const browserClock: ToastClock = {
  now: () => Date.now(),
  setTimer: (fn, ms) => setTimeout(fn, ms),
  clearTimer: (handle) => {
    clearTimeout(handle as ReturnType<typeof setTimeout>);
  },
};

/** Таймер уведомления: остаток времени, момент запуска и дескриптор (null - на паузе). */
interface Timer {
  remainingMs: number;
  startedAt: number;
  handle: unknown;
  running: boolean;
}

/** Очередь всплывающих уведомлений с таймерами, паузами и стопкой открытых диалогов. */
export class ToastQueue {
  private readonly clock: ToastClock;
  private items: Toast[] = [];
  private layers: string[] = [];
  private current: ToastState = { items: [], layer: null };
  private readonly timers = new Map<string, Timer>();
  private readonly holds = new Set<string>();
  private readonly toastHolds = new Map<string, Set<string>>();
  private readonly announced = new Set<string>();
  private readonly listeners = new Set<() => void>();
  private seq = 0;

  constructor(clock: ToastClock = browserClock) {
    this.clock = clock;
  }

  /** Подписка на изменения очереди. */
  subscribe = (fn: () => void): (() => void) => {
    this.listeners.add(fn);
    return () => {
      this.listeners.delete(fn);
    };
  };

  /** Текущее состояние (новый объект после каждого изменения). */
  state = (): ToastState => this.current;

  /** Показывает уведомление input со временем показа по настройке duration; возвращает его идентификатор. */
  show(input: ToastInput, duration: ToastDuration = 'normal'): string {
    const id = input.key ?? `toast-${String((this.seq += 1))}`;
    this.drop(id);
    const durationMs = toastDurationMs(input.variant, duration);
    const toast: Toast = { id, variant: input.variant, title: input.title, text: input.text ?? '', action: input.action ?? null, durationMs, createdAt: this.clock.now() };
    this.items = [toast, ...this.items];
    while (this.items.length > MAX_TOASTS) {
      const oldest = this.items.at(-1);
      if (!oldest) {
        break;
      }
      this.drop(oldest.id);
    }
    if (durationMs !== null) {
      this.timers.set(id, { remainingMs: durationMs, startedAt: this.clock.now(), handle: null, running: false });
      this.sync(id);
    }
    this.emit();
    return id;
  }

  /** Закрывает уведомление id. */
  dismiss(id: string): void {
    if (this.drop(id)) {
      this.emit();
    }
  }

  /** Закрывает все уведомления. */
  clear(): void {
    for (const t of [...this.items]) {
      this.drop(t.id);
    }
    this.emit();
  }

  /** Ставит на паузу таймеры всех уведомлений по причине reason (например, вкладка скрыта). */
  hold(reason: string): void {
    this.holds.add(reason);
    this.syncAll();
  }

  /** Снимает общую паузу reason; таймеры продолжают с оставшегося времени. */
  release(reason: string): void {
    this.holds.delete(reason);
    this.syncAll();
  }

  /** Ставит на паузу таймер уведомления id по причине reason (указатель или фокус на уведомлении). */
  pause(id: string, reason: string): void {
    if (!this.items.some((t) => t.id === id)) {
      return;
    }
    const set = this.toastHolds.get(id) ?? new Set<string>();
    set.add(reason);
    this.toastHolds.set(id, set);
    this.sync(id);
  }

  /** Снимает паузу reason с уведомления id. */
  resume(id: string, reason: string): void {
    this.toastHolds.get(id)?.delete(reason);
    this.sync(id);
  }

  /** Таймер уведомления id идёт. */
  isRunning(id: string): boolean {
    return this.timers.get(id)?.running ?? false;
  }

  /** Оставшееся время показа уведомления id, мс; null - до закрытия или уведомления нет. */
  remainingMs(id: string): number | null {
    const t = this.timers.get(id);
    if (!t) {
      return null;
    }
    return t.running ? Math.max(0, t.remainingMs - (this.clock.now() - t.startedAt)) : t.remainingMs;
  }

  /** Уведомление id уже объявлено экранным диктором (при переносе в диалог и обратно повторно не читается). */
  wasAnnounced(id: string): boolean {
    return this.announced.has(id);
  }

  /** Отмечает уведомление id объявленным. */
  markAnnounced(id: string): void {
    if (this.items.some((t) => t.id === id)) {
      this.announced.add(id);
    }
  }

  /** Открыт модальный диалог layer: уведомления показываются в нём. */
  pushLayer(layer: string): void {
    this.layers = [...this.layers.filter((l) => l !== layer), layer];
    this.emit();
  }

  /** Диалог layer закрыт. */
  removeLayer(layer: string): void {
    if (this.layers.includes(layer)) {
      this.layers = this.layers.filter((l) => l !== layer);
      this.emit();
    }
  }

  /** Убирает уведомление id с таймером и паузами; false - его не было. */
  private drop(id: string): boolean {
    const timer = this.timers.get(id);
    if (timer?.running) {
      this.clock.clearTimer(timer.handle);
    }
    this.timers.delete(id);
    this.toastHolds.delete(id);
    this.announced.delete(id);
    const before = this.items.length;
    this.items = this.items.filter((t) => t.id !== id);
    return this.items.length !== before;
  }

  /** Запускает или останавливает таймер уведомления id по общим паузам и паузам самого уведомления. */
  private sync(id: string): void {
    const t = this.timers.get(id);
    if (!t) {
      return;
    }
    const shouldRun = this.holds.size === 0 && (this.toastHolds.get(id)?.size ?? 0) === 0;
    const now = this.clock.now();
    if (shouldRun && !t.running) {
      t.startedAt = now;
      t.running = true;
      t.handle = this.clock.setTimer(() => {
        this.dismiss(id);
      }, t.remainingMs);
    } else if (!shouldRun && t.running) {
      this.clock.clearTimer(t.handle);
      t.remainingMs = Math.max(0, t.remainingMs - (now - t.startedAt));
      t.running = false;
      t.handle = null;
    }
  }

  /** Синхронизирует таймеры всех уведомлений. */
  private syncAll(): void {
    for (const id of this.timers.keys()) {
      this.sync(id);
    }
  }

  /** Публикует новое состояние подписчикам. */
  private emit(): void {
    this.current = { items: this.items, layer: this.layers.at(-1) ?? null };
    for (const fn of this.listeners) {
      fn();
    }
  }
}
