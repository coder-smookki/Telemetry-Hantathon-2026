/**
 * Настройки этого устройства: оформление (высокий контраст, уменьшение
 * анимации), всплывающие уведомления (включение, время показа, звук
 * критических событий), уровень уведомлений из профиля и карта (трассы
 * маршрутов, подписи ТС). Хранятся в localStorage под ключом с номером
 * версии формата; при чтении каждое поле проверяется отдельно, неверное
 * или отсутствующее заменяется значением по умолчанию, лишние поля
 * (например, прежняя настройка системных уведомлений браузера) не
 * читаются, запись другой версии не читается. Записи прежних версий
 * клиента (контраст и уровень по отдельности) переносятся при первом
 * чтении; они и запись системных уведомлений удаляются при первом
 * сохранении.
 */
import type { StorageLike } from '../auth/session';
import type { NoticeKind } from '../live/notify';

/** Уровень уведомлений профиля: какие события приходят в колокольчик и всплывают и показываются ли ответы на действия. */
export type NoticeLevel = 'all' | 'critical-replies' | 'critical' | 'off';

/** Время показа всплывающих уведомлений: обычное, увеличенное вдвое или до закрытия. */
export type ToastDuration = 'normal' | 'long' | 'sticky';

/** Настройки устройства. */
export interface Settings {
  highContrast: boolean;
  reducedMotion: boolean;
  popups: boolean;
  popupDuration: ToastDuration;
  sound: boolean;
  noticeLevel: NoticeLevel;
  routeLines: boolean;
  vehicleLabels: boolean;
}

/** Хранилище с перебором записей (Web Storage). */
export interface EnumerableStorage extends StorageLike {
  readonly length: number;
  key(index: number): string | null;
}

/** Версия формата записи настроек. */
export const SETTINGS_VERSION = 1;

/** Имя записи настроек в localStorage; версия формата входит в имя. */
export const SETTINGS_KEY = `transitlab.settings.v${String(SETTINGS_VERSION)}`;

/** Префикс всех записей приложения в хранилищах браузера. */
export const STORAGE_PREFIX = 'transitlab.';

/** Записи прежних версий клиента: контраст и уровень переносятся в настройки, системные уведомления браузера больше не поддерживаются и только удаляются. */
const LEGACY_KEYS = { contrast: 'transitlab.contrast', level: 'transitlab.noticeLevel', system: 'transitlab.systemNotices' } as const;

/** Настройки по умолчанию: обычный контраст, анимация по системе, всплывающие уведомления обо всех событиях без звука. */
export const DEFAULT_SETTINGS: Settings = {
  highContrast: false,
  reducedMotion: false,
  popups: true,
  popupDuration: 'normal',
  sound: false,
  noticeLevel: 'all',
  routeLines: true,
  vehicleLabels: true,
};

/** Уровни уведомлений с подписями и пояснениями. */
export const NOTICE_LEVELS: readonly { value: NoticeLevel; label: string; hint: string }[] = [
  { value: 'all', label: 'Все события', hint: 'Сходы, потеря связи, рейсы, которые ждут решения, и ответы на ваши действия.' },
  { value: 'critical-replies', label: 'Критические события и ответы', hint: 'Сходы и потеря связи с ТС, ответы на ваши действия. Рейсы на решение видны в очереди событий.' },
  { value: 'critical', label: 'Только критические', hint: 'Сходы и потеря связи с ТС. Об итогах ваших действий сообщаются только ошибки.' },
  { value: 'off', label: 'Выключены', hint: 'Колокольчик и всплывающие уведомления молчат о событиях. Ошибки ваших действий показываются всегда.' },
];

/** Варианты времени показа всплывающих уведомлений. */
export const DURATION_OPTIONS: readonly { value: ToastDuration; label: string }[] = [
  { value: 'normal', label: 'Обычное (4-8 с)' },
  { value: 'long', label: 'Увеличенное (8-16 с)' },
  { value: 'sticky', label: 'До закрытия' },
];

/** Значение value из списка allowed, иначе fallback. */
function pick<T extends string>(value: unknown, allowed: readonly T[], fallback: T): T {
  return typeof value === 'string' && (allowed as readonly string[]).includes(value) ? (value as T) : fallback;
}

/** Логическое значение value, иначе fallback. */
function flag(value: unknown, fallback: boolean): boolean {
  return typeof value === 'boolean' ? value : fallback;
}

/**
 * Настройки из разобранной записи raw. Запись без поля version или
 * другой версии даёт настройки по умолчанию; в записи своей версии каждое
 * поле проверяется отдельно.
 */
export function parseSettings(raw: unknown): Settings {
  if (typeof raw !== 'object' || raw === null || !('version' in raw) || raw.version !== SETTINGS_VERSION) {
    return { ...DEFAULT_SETTINGS };
  }
  const r = raw as Record<string, unknown>;
  const d = DEFAULT_SETTINGS;
  return {
    highContrast: flag(r.highContrast, d.highContrast),
    reducedMotion: flag(r.reducedMotion, d.reducedMotion),
    popups: flag(r.popups, d.popups),
    popupDuration: pick(r.popupDuration, DURATION_OPTIONS.map((o) => o.value), d.popupDuration),
    sound: flag(r.sound, d.sound),
    noticeLevel: pick(r.noticeLevel, NOTICE_LEVELS.map((o) => o.value), d.noticeLevel),
    routeLines: flag(r.routeLines, d.routeLines),
    vehicleLabels: flag(r.vehicleLabels, d.vehicleLabels),
  };
}

/** Настройки из записей прежних версий клиента; прежний уровень «критические» означал сходы и потерю связи. */
function legacySettings(storage: StorageLike): Settings {
  const level = storage.getItem(LEGACY_KEYS.level);
  return {
    ...DEFAULT_SETTINGS,
    highContrast: storage.getItem(LEGACY_KEYS.contrast) === 'high',
    noticeLevel: level === 'off' ? 'off' : level === 'critical' ? 'critical-replies' : DEFAULT_SETTINGS.noticeLevel,
  };
}

/** Читает настройки из хранилища storage; недоступное хранилище или повреждённая запись дают настройки по умолчанию. */
export function loadSettings(storage: StorageLike | null): Settings {
  if (!storage) {
    return { ...DEFAULT_SETTINGS };
  }
  try {
    const text = storage.getItem(SETTINGS_KEY);
    return text === null ? legacySettings(storage) : parseSettings(JSON.parse(text));
  } catch {
    return { ...DEFAULT_SETTINGS };
  }
}

/** Сохраняет настройки s и удаляет записи прежних версий; false - хранилище недоступно или переполнено. */
export function saveSettings(storage: StorageLike | null, s: Settings): boolean {
  if (!storage) {
    return false;
  }
  try {
    storage.setItem(SETTINGS_KEY, JSON.stringify({ version: SETTINGS_VERSION, ...s }));
    for (const key of Object.values(LEGACY_KEYS)) {
      storage.removeItem(key);
    }
    return true;
  } catch {
    return false;
  }
}

/** Имена записей приложения в хранилище storage. */
function appKeys(storage: EnumerableStorage): string[] {
  const keys: string[] = [];
  for (let i = 0; i < storage.length; i += 1) {
    const key = storage.key(i);
    if (key?.startsWith(STORAGE_PREFIX)) {
      keys.push(key);
    }
  }
  return keys;
}

/** Число записей приложения в хранилищах stores (ключ, настройки, выгрузки, фильтры, параметры демо). */
export function countDeviceData(stores: (EnumerableStorage | null)[]): number {
  let n = 0;
  for (const s of stores) {
    try {
      n += s ? appKeys(s).length : 0;
    } catch {
      continue;
    }
  }
  return n;
}

/** Удаляет все записи приложения из хранилищ stores и возвращает их число; чужие записи не трогает. */
export function clearDeviceData(stores: (EnumerableStorage | null)[]): number {
  let removed = 0;
  for (const s of stores) {
    try {
      for (const key of s ? appKeys(s) : []) {
        s?.removeItem(key);
        removed += 1;
      }
    } catch {
      continue;
    }
  }
  return removed;
}

/** Событие вида kind проходит уровень уведомлений level: попадает в колокольчик и может всплыть. */
export function levelAllows(level: NoticeLevel, kind: NoticeKind): boolean {
  switch (level) {
    case 'all':
      return true;
    case 'critical-replies':
    case 'critical':
      return kind !== 'decision';
    case 'off':
      return false;
  }
}

/** Подтверждения успешных действий всплывают: уведомления включены, а уровень профиля оставляет ответы. */
export function confirmationsAllowed(s: Pick<Settings, 'popups' | 'noticeLevel'>): boolean {
  return s.popups && (s.noticeLevel === 'all' || s.noticeLevel === 'critical-replies');
}

/** Подпись уровня уведомлений level. */
export function noticeLevelLabel(level: NoticeLevel): string {
  return NOTICE_LEVELS.find((o) => o.value === level)?.label ?? level;
}

/**
 * Настройки устройства с подпиской на изменения: изменение сразу
 * сохраняется в хранилище; если записать не удалось, настройки действуют
 * до перезагрузки страницы.
 */
export class SettingsStore {
  private current: Settings;
  private readonly storage: StorageLike | null;
  private readonly listeners = new Set<() => void>();

  constructor(storage: StorageLike | null) {
    this.storage = storage;
    this.current = loadSettings(storage);
  }

  /** Подписка на изменения настроек. */
  subscribe = (fn: () => void): (() => void) => {
    this.listeners.add(fn);
    return () => {
      this.listeners.delete(fn);
    };
  };

  /** Текущие настройки (новый объект после каждого изменения). */
  snapshot = (): Settings => this.current;

  /** Меняет настройки на patch и сохраняет их; false - на устройстве сохранить не удалось. */
  update(patch: Partial<Settings>): boolean {
    this.current = { ...this.current, ...patch };
    const saved = saveSettings(this.storage, this.current);
    this.emit();
    return saved;
  }

  /** Перечитывает настройки из хранилища, например после изменения в другой вкладке. */
  reload(): void {
    this.current = loadSettings(this.storage);
    this.emit();
  }

  /** Возвращает настройки по умолчанию без записи: после очистки данных устройства записей нет. */
  reset(): void {
    this.current = { ...DEFAULT_SETTINGS };
    this.emit();
  }

  /** Сообщает подписчикам об изменении. */
  private emit(): void {
    for (const fn of this.listeners) {
      fn();
    }
  }
}
