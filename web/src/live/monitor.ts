/**
 * Наблюдатель связи с сервером, общий для страницы: проверяет /healthz
 * каждые 5 с, пока вкладка видна и индикатор связи показан на экране
 * (одна проверка за раз, ответа ждём 5 с, после отказов подряд интервал
 * растёт до 30 с, поэтому без сети нагрузки нет), записывает неудачные
 * запросы API клиента и перерывы потока изменений и хранит историю за
 * час в sessionStorage, чтобы перезагрузка страницы её не теряла. Для
 * настоящего сервера и демо-сервера в браузере истории раздельные.
 */
import type { ApiFailure } from '../api/client';
import {
  STREAM_CONNECT_GRACE_MS,
  addApiError,
  addProbe,
  emptyHistory,
  parseHistory,
  pauseProbes,
  pruneHistory,
  serializeHistory,
  streamDown,
  streamPause,
  streamUp,
  type ConnectionHistory,
  type StreamPhase,
} from './connection';
import type { ConnectionState } from './store';

/** Сколько ждать ответа проверки, мс. */
export const PROBE_TIMEOUT_MS = 5000;

/**
 * Интервалы до следующей проверки после 0-3, 4, 5 и 6 и более отказов
 * подряд, мс: первые отказы перепроверяются через обычные 5 с, чтобы
 * короткий перерыв не выглядел длиннее, чем был, дальше интервал растёт
 * до 30 с.
 */
const BACKOFF_MS = [5000, 5000, 5000, 5000, 10_000, 20_000, 30_000];

/** Не чаще одного сохранения истории в хранилище за этот интервал, мс. */
const SAVE_EVERY_MS = 1000;

/** Интервал до следующей проверки после failures отказов подряд. */
export function probeDelayMs(failures: number): number {
  return BACKOFF_MS[Math.min(Math.max(0, failures), BACKOFF_MS.length - 1)] ?? 30_000;
}

/** Источник проверок: клиент API с проверкой /healthz и подпиской на неудачные запросы. */
export interface HealthSource {
  health(signal: AbortSignal): Promise<void>;
  onFailure(fn: (failure: ApiFailure) => void): () => void;
}

/** Состояние потока изменений из live-данных. */
export interface StreamInput {
  connection: ConnectionState;
  hasSnapshot: boolean;
  disconnectedAt: number | null;
}

/** Снимок наблюдателя: история связи, состояние потока и начало его первого подключения. */
export interface MonitorSnapshot {
  history: ConnectionHistory;
  stream: StreamPhase;
  connectingSince: number | null;
}

/** Обработчики событий страницы: смена видимости вкладки, сеть вернулась, страница закрывается. */
export interface PageEvents {
  visibility: () => void;
  online: () => void;
  hide: () => void;
}

/** Хранилище истории (sessionStorage). */
export interface HistoryStorage {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
}

/** Окружение наблюдателя: часы, таймер высокой точности, таймеры, видимость вкладки, хранилище и события страницы; в тестах подменяется. */
export interface MonitorEnv {
  now: () => number;
  perf: () => number;
  setTimer: (fn: () => void, ms: number) => unknown;
  clearTimer: (handle: unknown) => void;
  visible: () => boolean;
  storage: HistoryStorage | null;
  storageKey: string;
  listen: (events: PageEvents) => () => void;
}

/** Вид ошибки API для истории: код ответа 5xx, 'network' или 'timeout'. */
function failureKind(f: ApiFailure): string {
  return f.kind === 'server' ? String(f.status) : f.kind;
}

/**
 * Наблюдатель связи. Компоненты подключают его вызовом attach с клиентом
 * API и сообщают состояние потока вызовом stream; проверки идут, пока
 * подключён хотя бы один компонент. Снимок меняется только при изменении,
 * поэтому подходит для useSyncExternalStore.
 */
export class ConnectionMonitor {
  private readonly env: MonitorEnv;
  private snap: MonitorSnapshot;
  private readonly listeners = new Set<() => void>();
  private readonly sources = new Map<HealthSource, { refs: number; off: () => void }>();
  private source: HealthSource | null = null;
  private running = false;
  private timer: unknown = null;
  private saveTimer: unknown = null;
  private inFlight: AbortController | null = null;
  private failures = 0;
  private unlisten: (() => void) | null = null;

  constructor(env: MonitorEnv) {
    this.env = env;
    this.snap = { history: this.restore(), stream: 'unknown', connectingSince: null };
  }

  /** Подписка на изменения снимка; возвращает отписку. */
  readonly subscribe = (fn: () => void): (() => void) => {
    this.listeners.add(fn);
    return () => {
      this.listeners.delete(fn);
    };
  };

  /** Текущий снимок: новый объект только после изменения. */
  readonly snapshot = (): MonitorSnapshot => this.snap;

  /** Наблюдатель запущен: подключён хотя бы один компонент. */
  get active(): boolean {
    return this.running;
  }

  /**
   * Подключает компонент с источником source: на неудачные запросы клиента
   * наблюдатель подписывается один раз, проверки ходят через последний
   * подключённый источник. Возвращает отключение.
   */
  attach(source: HealthSource): () => void {
    let entry = this.sources.get(source);
    if (!entry) {
      entry = { refs: 0, off: source.onFailure(this.recordFailure) };
      this.sources.set(source, entry);
    }
    entry.refs += 1;
    this.source = source;
    this.start();
    let attached = true;
    return () => {
      if (attached) {
        attached = false;
        this.release(source);
      }
    };
  }

  /**
   * Состояние потока изменений input. Обрыв после того, как поток работал
   * (есть снимок), открывает перерыв с момента отключения; возврат к open -
   * переподключение. Первое подключение без снимка становится перерывом,
   * только если длится дольше STREAM_CONNECT_GRACE_MS. Нет доступа и
   * остановленный поток не наблюдаются.
   */
  stream(input: StreamInput): void {
    if (!this.running) {
      return;
    }
    const at = this.env.now();
    const phase = this.snap.stream;
    switch (input.connection) {
      case 'open':
        if (phase === 'down') {
          this.update((h) => streamUp(h, at), { stream: 'up', connectingSince: null });
        } else {
          this.update((h) => h, { stream: 'up', connectingSince: null });
        }
        return;
      case 'connecting':
      case 'reconnecting':
      case 'offline':
        if (input.hasSnapshot) {
          if (phase !== 'down') {
            const from = Math.min(at, input.disconnectedAt ?? at);
            this.update((h) => streamDown(h, from), { stream: 'down', connectingSince: null });
          }
        } else if (phase === 'unknown' || phase === 'up') {
          this.update((h) => h, { stream: 'connecting', connectingSince: at });
        }
        return;
      default:
        this.update((h) => streamPause(h, at), { stream: 'unknown', connectingSince: null });
    }
  }

  /** Сохраняет историю в хранилище сразу (при скрытии и закрытии страницы, при остановке). */
  readonly flush = (): void => {
    if (this.saveTimer !== null) {
      this.env.clearTimer(this.saveTimer);
      this.saveTimer = null;
    }
    const now = this.env.now();
    try {
      this.env.storage?.setItem(this.env.storageKey, serializeHistory(pruneHistory(this.snap.history, now), now));
    } catch {
      return;
    }
  };

  /** История из хранилища; без хранилища или при ошибке чтения - пустая. */
  private restore(): ConnectionHistory {
    try {
      return parseHistory(this.env.storage?.getItem(this.env.storageKey) ?? null, this.env.now());
    } catch {
      return emptyHistory;
    }
  }

  /** Отключает один компонент с источником source; последний отключённый останавливает наблюдатель. */
  private release(source: HealthSource): void {
    const entry = this.sources.get(source);
    if (!entry) {
      return;
    }
    entry.refs -= 1;
    if (entry.refs > 0) {
      return;
    }
    entry.off();
    this.sources.delete(source);
    if (this.source === source) {
      this.abortProbe();
      this.source = [...this.sources.keys()].pop() ?? null;
    }
    if (this.sources.size === 0) {
      this.stop();
    } else {
      this.schedule(0);
    }
  }

  /** Запускает проверки и подписку на события страницы; повторный вызов ничего не делает. */
  private start(): void {
    if (this.running) {
      return;
    }
    this.running = true;
    this.failures = 0;
    this.unlisten = this.env.listen({ visibility: this.onVisibility, online: this.onOnline, hide: this.flush });
    this.schedule(0);
  }

  /** Останавливает проверки: перерывы закрываются, поток больше не наблюдается, история сохраняется. */
  private stop(): void {
    if (!this.running) {
      return;
    }
    this.running = false;
    this.unlisten?.();
    this.unlisten = null;
    this.cancelTimer();
    this.abortProbe();
    const at = this.env.now();
    this.update((h) => streamPause(pauseProbes(h), at), { stream: 'unknown', connectingSince: null });
    this.flush();
  }

  /** Меняет историю функцией change и поля снимка patch; подписчики узнают только о настоящем изменении. */
  private update(change: (h: ConnectionHistory) => ConnectionHistory, patch: Partial<Omit<MonitorSnapshot, 'history'>> = {}): void {
    const history = change(this.snap.history);
    const next: MonitorSnapshot = { ...this.snap, ...patch, history };
    const historyChanged = history !== this.snap.history;
    if (!historyChanged && next.stream === this.snap.stream && next.connectingSince === this.snap.connectingSince) {
      return;
    }
    this.snap = next;
    for (const fn of this.listeners) {
      fn();
    }
    if (historyChanged) {
      this.scheduleSave();
    }
  }

  /** Сохранение не чаще раза в SAVE_EVERY_MS. */
  private scheduleSave(): void {
    if (this.saveTimer !== null) {
      return;
    }
    this.saveTimer = this.env.setTimer(() => {
      this.saveTimer = null;
      this.flush();
    }, SAVE_EVERY_MS);
  }

  /** Планирует проверку через delay мс, если наблюдатель запущен, вкладка видна и другой проверки нет. */
  private schedule(delay: number): void {
    this.cancelTimer();
    if (!this.running || this.inFlight !== null || this.source === null || !this.env.visible()) {
      return;
    }
    this.timer = this.env.setTimer(() => {
      this.timer = null;
      void this.probe();
    }, delay);
  }

  /** Отменяет запланированную проверку. */
  private cancelTimer(): void {
    if (this.timer !== null) {
      this.env.clearTimer(this.timer);
      this.timer = null;
    }
  }

  /** Прерывает идущую проверку без записи результата. */
  private abortProbe(): void {
    const ctrl = this.inFlight;
    this.inFlight = null;
    ctrl?.abort();
  }

  /**
   * Одна проверка /healthz: задержка измеряется таймером высокой точности,
   * без ответа за PROBE_TIMEOUT_MS проверка прерывается и считается
   * отказом. Прерванная остановкой или скрытием вкладки проверка не
   * записывается. Затем планируется следующая с учётом отказов подряд.
   */
  private async probe(): Promise<void> {
    const source = this.source;
    if (!this.running || this.inFlight !== null || source === null || !this.env.visible()) {
      return;
    }
    const ctrl = new AbortController();
    this.inFlight = ctrl;
    const timeout = this.env.setTimer(() => {
      ctrl.abort();
    }, PROBE_TIMEOUT_MS);
    const start = this.env.now();
    const t0 = this.env.perf();
    const ms = await source.health(ctrl.signal).then(
      () => this.env.perf() - t0,
      () => null,
    );
    this.env.clearTimer(timeout);
    if (this.inFlight !== ctrl) {
      return;
    }
    this.inFlight = null;
    const end = this.env.now();
    const result = ctrl.signal.aborted ? null : ms;
    this.failures = result === null ? this.failures + 1 : 0;
    this.update((h) => pruneHistory(addProbe(h, { start, end, ms: result }), end));
    this.heartbeat(end);
    this.schedule(probeDelayMs(this.failures));
  }

  /** Первое подключение потока длится дольше STREAM_CONNECT_GRACE_MS: с его начала считается перерыв потока. */
  private heartbeat(at: number): void {
    const { stream, connectingSince } = this.snap;
    if (stream === 'connecting' && connectingSince !== null && at - connectingSince >= STREAM_CONNECT_GRACE_MS) {
      this.update((h) => streamDown(h, connectingSince), { stream: 'down', connectingSince: null });
    }
  }

  /** Вкладка скрыта - проверки на паузе, перерыв без ответа закрыт, история сохранена; снова видна - проверка сразу. */
  private readonly onVisibility = (): void => {
    if (!this.running) {
      return;
    }
    if (this.env.visible()) {
      this.schedule(0);
      return;
    }
    this.cancelTimer();
    this.abortProbe();
    this.update(pauseProbes);
    this.flush();
  };

  /** Сеть вернулась: проверка сразу, не дожидаясь интервала. */
  private readonly onOnline = (): void => {
    if (this.running) {
      this.schedule(0);
    }
  };

  /** Неудачный запрос API клиента: записывается с видом ошибки. */
  private readonly recordFailure = (f: ApiFailure): void => {
    if (!this.running) {
      return;
    }
    const at = this.env.now();
    const kind = failureKind(f);
    this.update((h) => pruneHistory(addApiError(h, at, kind), at));
  };
}

/** sessionStorage вкладки; null, если браузер запрещает хранилище. */
function sessionStore(): HistoryStorage | null {
  try {
    return window.sessionStorage;
  } catch {
    return null;
  }
}

/** Окружение наблюдателя в браузере для истории с ключом хранилища storageKey. */
function browserEnv(storageKey: string): MonitorEnv {
  const storage = sessionStore();
  return {
    now: () => Date.now(),
    perf: () => performance.now(),
    setTimer: (fn, ms) => window.setTimeout(fn, ms),
    clearTimer: (h) => {
      window.clearTimeout(h as number);
    },
    visible: () => document.visibilityState !== 'hidden',
    storage,
    storageKey,
    listen: (events) => {
      document.addEventListener('visibilitychange', events.visibility);
      window.addEventListener('online', events.online);
      window.addEventListener('pagehide', events.hide);
      return () => {
        document.removeEventListener('visibilitychange', events.visibility);
        window.removeEventListener('online', events.online);
        window.removeEventListener('pagehide', events.hide);
      };
    },
  };
}

/** Режим наблюдателя: настоящий сервер или демо-сервер в браузере. */
export type MonitorMode = 'server' | 'demo';

/** Наблюдатели страницы по режиму. */
const monitors = new Map<MonitorMode, ConnectionMonitor>();

/** Наблюдатель связи страницы для режима mode; создаётся при первом обращении и восстанавливает историю вкладки. */
export function connectionMonitor(mode: MonitorMode): ConnectionMonitor {
  let m = monitors.get(mode);
  if (!m) {
    m = new ConnectionMonitor(browserEnv(`transitlab.connection.${mode}`));
    monitors.set(mode, m);
  }
  return m;
}
