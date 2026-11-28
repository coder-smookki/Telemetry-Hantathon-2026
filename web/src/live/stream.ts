/**
 * Подключение к потоку изменений WebSocket /api/v1/ws. Ключ передаётся в
 * параметре api_key (браузерный WebSocket не задаёт заголовки), при
 * переподключении передаётся последний курсор: сервер досылает изменения
 * и сообщение resumed или присылает новый снимок с resync = true.
 * Повторные неудачи проверяются запросом REST, чтобы отличить отозванный
 * ключ от потери сети.
 */
import { ApiError, type ApiClient } from '../api/client';
import { parseStreamMessage, reconnectDelayMs, type LiveAction } from './store';

/** Минимальный интерфейс WebSocket, нужный подключению; в тестах подменяется. */
export interface SocketLike {
  onopen: ((ev: Event) => void) | null;
  onmessage: ((ev: MessageEvent) => void) | null;
  onclose: ((ev: CloseEvent) => void) | null;
  onerror: ((ev: Event) => void) | null;
  close(code?: number, reason?: string): void;
}

/** Окружение подключения: фабрика сокетов, адрес страницы, таймеры, часы и признак сети. */
export interface StreamEnv {
  createSocket: (url: string) => SocketLike;
  location: { protocol: string; host: string };
  setTimer: (fn: () => void, ms: number) => unknown;
  clearTimer: (handle: unknown) => void;
  now: () => number;
  isOnline: () => boolean;
}

/** Число неудачных попыток подряд, после которого ключ проверяется запросом REST. */
const PROBE_AFTER_FAILURES = 2;

/** Подключение к потоку изменений с переподключением и продолжением по курсору. */
export class StreamConnection {
  private readonly client: ApiClient;
  private readonly dispatch: (a: LiveAction) => void;
  private readonly env: StreamEnv;
  private socket: SocketLike | null = null;
  private timer: unknown = null;
  private cursor: string | null = null;
  private failures = 0;
  private stopped = true;

  constructor(client: ApiClient, dispatch: (a: LiveAction) => void, env: StreamEnv) {
    this.client = client;
    this.dispatch = dispatch;
    this.env = env;
  }

  /** Подключение остановлено вызовом stop или отказом в доступе. */
  private isStopped(): boolean {
    return this.stopped;
  }

  /** Последний курсор потока, полученный от сервера. */
  get lastCursor(): string | null {
    return this.cursor;
  }

  /** Начинает подключение; повторный вызов без stop ничего не делает. */
  start(): void {
    if (!this.stopped) {
      return;
    }
    this.stopped = false;
    this.connect();
  }

  /** Закрывает соединение и отменяет переподключение. */
  stop(): void {
    this.stopped = true;
    if (this.timer !== null) {
      this.env.clearTimer(this.timer);
      this.timer = null;
    }
    const s = this.socket;
    this.socket = null;
    if (s) {
      s.onclose = null;
      s.close(1000, 'client closed');
    }
  }

  /** Сеть вернулась: переподключиться сразу, не дожидаясь таймера. */
  online(): void {
    if (this.stopped || this.socket !== null) {
      return;
    }
    if (this.timer !== null) {
      this.env.clearTimer(this.timer);
      this.timer = null;
    }
    this.connect();
  }

  /**
   * Открывает сокет с последним курсором. Прежний сокет, если он ещё есть,
   * отключается и закрывается; события сокета, который уже не текущий,
   * игнорируются, поэтому одновременно живёт не больше одного соединения.
   */
  private connect(): void {
    if (this.stopped) {
      return;
    }
    const prev = this.socket;
    if (prev) {
      prev.onopen = null;
      prev.onmessage = null;
      prev.onclose = null;
      prev.onerror = null;
      prev.close(1000, 'replaced');
    }
    this.dispatch({ type: 'connection', state: this.failures === 0 && this.cursor === null ? 'connecting' : 'reconnecting', at: this.env.now() });
    const socket = this.env.createSocket(this.client.streamUrl(this.env.location, this.cursor ?? undefined));
    this.socket = socket;
    socket.onopen = () => {
      if (this.socket !== socket) {
        return;
      }
      this.failures = 0;
      this.dispatch({ type: 'connection', state: 'open', at: this.env.now() });
    };
    socket.onmessage = (ev: MessageEvent) => {
      if (this.socket !== socket || typeof ev.data !== 'string') {
        return;
      }
      const m = parseStreamMessage(ev.data);
      if (m) {
        this.cursor = m.cursor;
        this.dispatch({ type: 'message', message: m, receivedAt: this.env.now() });
      }
    };
    socket.onerror = () => undefined;
    socket.onclose = () => {
      if (this.socket !== socket) {
        return;
      }
      this.socket = null;
      this.failures += 1;
      void this.afterClose();
    };
  }

  /** Решает, что делать после закрытия сокета: нет сети, нет доступа или переподключение. */
  private async afterClose(): Promise<void> {
    if (this.stopped) {
      return;
    }
    if (!this.env.isOnline()) {
      this.dispatch({ type: 'connection', state: 'offline', at: this.env.now() });
      this.schedule();
      return;
    }
    if (this.failures >= PROBE_AFTER_FAILURES) {
      try {
        await this.client.vehicles();
      } catch (err) {
        if (err instanceof ApiError && (err.kind === 'unauthenticated' || err.kind === 'forbidden')) {
          this.stopped = true;
          this.dispatch({ type: 'connection', state: 'denied', at: this.env.now() });
          return;
        }
        if (err instanceof ApiError && err.kind === 'offline') {
          this.dispatch({ type: 'connection', state: 'offline', at: this.env.now() });
          this.schedule();
          return;
        }
      }
    }
    if (this.isStopped() || this.socket !== null) {
      return;
    }
    this.dispatch({ type: 'connection', state: 'reconnecting', at: this.env.now() });
    this.schedule();
  }

  /** Планирует следующую попытку подключения по шкале задержек; при открытом сокете ничего не делает. */
  private schedule(): void {
    if (this.stopped || this.timer !== null || this.socket !== null) {
      return;
    }
    this.timer = this.env.setTimer(() => {
      this.timer = null;
      this.connect();
    }, reconnectDelayMs(Math.max(0, this.failures - 1)));
  }
}
