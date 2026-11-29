/**
 * Раскладка табло диспетчерской: виды виджетов с названиями для каталога,
 * размеры 1x1, 2x1 и 2x2 (столбцы x ряды сетки), наборы «Диспетчерская» и
 * «Руководитель», проверка сохранённой раскладки и операции настройки:
 * добавить, убрать, переставить и изменить размер. Каждый вид виджета
 * встречается на табло не больше одного раза. Раскладка хранится на
 * устройстве (localStorage) под ключом с номером версии формата; запись,
 * которая не проходит проверку, заменяется набором по умолчанию.
 */
import type { Capabilities } from '../auth/role';
import type { StorageLike } from '../auth/session';

/** Виды виджетов в порядке каталога. */
export const WIDGET_KINDS = [
  'kpi-online',
  'kpi-attention',
  'kpi-in-progress',
  'kpi-failing',
  'kpi-decisions',
  'kpi-finished',
  'kpi-passed',
  'kpi-pass-share',
  'kpi-deviations',
  'kpi-stale',
  'chart-hours',
  'chart-decisions',
  'chart-deviations',
  'chart-delays',
  'chart-recent',
  'chart-link',
  'list-attention',
  'list-events',
  'map',
  'clock',
] as const;

/** Вид виджета. */
export type WidgetKind = (typeof WIDGET_KINDS)[number];

/** Размеры виджета: столбцы x ряды сетки. */
export const WIDGET_SIZES = ['1x1', '2x1', '2x2'] as const;

/** Размер виджета. */
export type WidgetSize = (typeof WIDGET_SIZES)[number];

/** Виджет на табло: вид и размер. */
export interface WidgetItem {
  kind: WidgetKind;
  size: WidgetSize;
}

/** Наборы виджетов. */
export const PRESET_IDS = ['dispatcher', 'manager'] as const;

/** Набор виджетов. */
export type PresetId = (typeof PRESET_IDS)[number];

/** Раскладка табло: набор, от которого она начата, и виджеты по порядку. */
export interface BoardLayout {
  preset: PresetId;
  items: WidgetItem[];
}

/** Группа каталога виджетов. */
export type WidgetGroup = 'kpi' | 'chart' | 'list' | 'other';

/** Описание вида виджета для табло и каталога. */
export interface WidgetMeta {
  title: string;
  name: string;
  description: string;
  group: WidgetGroup;
  size: WidgetSize;
}

/** Группы каталога по порядку. */
export const WIDGET_GROUPS: { id: WidgetGroup; label: string }[] = [
  { id: 'kpi', label: 'Показатели' },
  { id: 'chart', label: 'Графики' },
  { id: 'list', label: 'Списки' },
  { id: 'other', label: 'Карта и время' },
];

/**
 * Виды виджетов: заголовок на табло, уникальное имя для каталога, рамки
 * настройки и объявлений, пояснение, группа и размер при добавлении.
 * Показатели «Рейсов в пути», «Рейсов с незачётом», «Ждут решения», «Зачтено из
 * завершённых» и «ТС без свежих данных» - счётчики прежнего табло.
 */
export const WIDGETS: Record<WidgetKind, WidgetMeta> = {
  'kpi-online': { title: 'На линии', name: 'На линии', description: 'ТС, которые сейчас выполняют рейс, из всех ТС с данными.', group: 'kpi', size: '1x1' },
  'kpi-attention': { title: 'Требуют внимания', name: 'Требуют внимания (показатель)', description: 'Незачёт, потеря связи, нехватка данных и рейсы, ждущие решения диспетчера.', group: 'kpi', size: '1x1' },
  'kpi-in-progress': { title: 'Рейсов в пути', name: 'Рейсов в пути', description: 'Начатые рейсы с предварительным решением.', group: 'kpi', size: '1x1' },
  'kpi-failing': { title: 'Рейсов с незачётом', name: 'Рейсов с незачётом', description: 'Рейсы с незачётом в пути и завершённые, без ручного решения диспетчера.', group: 'kpi', size: '1x1' },
  'kpi-decisions': { title: 'Ждут решения', name: 'Ждут решения', description: 'Завершённые рейсы, итог которых решает диспетчер: не хватает данных или были помехи ГЛОНАСС/GPS.', group: 'kpi', size: '1x1' },
  'kpi-finished': { title: 'Завершено сегодня', name: 'Завершено сегодня', description: 'Завершённые рейсы дня: зачёт и незачёт.', group: 'kpi', size: '1x1' },
  'kpi-passed': { title: 'Зачтено из завершённых', name: 'Зачтено из завершённых', description: 'Зачтённые рейсы и все завершённые рейсы дня, например 41/45.', group: 'kpi', size: '1x1' },
  'kpi-pass-share': { title: 'Доля зачёта', name: 'Доля зачёта', description: 'Доля зачтённых среди завершённых рейсов дня с решением «Зачёт» или «Незачёт».', group: 'kpi', size: '1x1' },
  'kpi-deviations': { title: 'Сходы за день', name: 'Сходы за день', description: 'Подтверждённые сходы с маршрута и объезды по одометру в рейсах дня.', group: 'kpi', size: '1x1' },
  'kpi-stale': { title: 'ТС без свежих данных', name: 'ТС без свежих данных', description: 'ТС, от которых нет новых точек дольше порога свежести.', group: 'kpi', size: '1x1' },
  'chart-hours': { title: 'Рейсы по часам', name: 'Рейсы по часам', description: 'Рейсы дня по часу планового начала: завершено, в пути, запланировано.', group: 'chart', size: '2x1' },
  'chart-decisions': { title: 'Решения по маршрутам', name: 'Решения по маршрутам', description: 'Зачёт, незачёт и не определено по начатым рейсам дня на каждом маршруте.', group: 'chart', size: '2x2' },
  'chart-deviations': { title: 'Сходы по маршрутам', name: 'Сходы по маршрутам', description: 'Подтверждённые сходы и объезды за день на каждом маршруте.', group: 'chart', size: '2x2' },
  'chart-delays': { title: 'Опоздания по маршрутам', name: 'Опоздания по маршрутам', description: 'Рейсы дня, где остановка или контрольный пункт пройдены позже или раньше окна допуска.', group: 'chart', size: '2x1' },
  'chart-recent': { title: 'Сходы за 2 часа', name: 'Сходы за последние 2 часа', description: 'Подтверждённые сходы и объезды по 15 минут за последние два часа.', group: 'chart', size: '2x1' },
  'chart-link': { title: 'Связь с ТС', name: 'Связь с ТС', description: 'ТС на связи, с устаревшими данными и ТС плана дня без данных.', group: 'chart', size: '1x1' },
  'list-attention': { title: 'Требуют внимания', name: 'Требуют внимания (список)', description: 'Рейсы с незачётом, потерей связи, нехваткой данных и ждущие решения.', group: 'list', size: '2x2' },
  'list-events': { title: 'Последние события', name: 'Последние события', description: 'Новые сходы, разрывы данных ГЛОНАСС/GPS, потери связи и стоянки.', group: 'list', size: '2x1' },
  map: { title: 'Карта сети', name: 'Карта сети', description: 'ТС на линии, трассы маршрутов и зоны помех ГЛОНАСС/GPS.', group: 'other', size: '2x2' },
  clock: { title: 'Часы и свежесть данных', name: 'Часы и свежесть данных', description: 'Местное время, дата и состояние потока данных.', group: 'other', size: '1x1' },
};

/**
 * Наборы виджетов: название и раскладка. Каждый набор занимает ровно 16
 * клеток: четыре ряда по четыре столбца на горизонтальном экране и восемь
 * рядов по два столбца на вертикальном. «Диспетчерская» - часы, счётчики
 * прежнего табло, карта, очередь внимания и рейсы по часам;
 * «Руководитель» - показатели дня, решения, сходы и опоздания по маршрутам.
 */
export const PRESETS: Record<PresetId, { label: string; items: WidgetItem[] }> = {
  dispatcher: {
    label: 'Диспетчерская',
    items: [
      { kind: 'clock', size: '1x1' },
      { kind: 'kpi-in-progress', size: '1x1' },
      { kind: 'kpi-failing', size: '1x1' },
      { kind: 'kpi-decisions', size: '1x1' },
      { kind: 'map', size: '2x2' },
      { kind: 'list-attention', size: '2x2' },
      { kind: 'chart-hours', size: '2x1' },
      { kind: 'kpi-passed', size: '1x1' },
      { kind: 'kpi-stale', size: '1x1' },
    ],
  },
  manager: {
    label: 'Руководитель',
    items: [
      { kind: 'clock', size: '1x1' },
      { kind: 'kpi-finished', size: '1x1' },
      { kind: 'kpi-pass-share', size: '1x1' },
      { kind: 'kpi-deviations', size: '1x1' },
      { kind: 'chart-decisions', size: '2x2' },
      { kind: 'chart-deviations', size: '2x2' },
      { kind: 'chart-hours', size: '2x1' },
      { kind: 'chart-delays', size: '2x1' },
    ],
  },
};

/** Набор по умолчанию. */
export const DEFAULT_PRESET: PresetId = 'dispatcher';

/** Версия формата сохранённой раскладки. */
export const LAYOUT_VERSION = 1;

/** Имя записи с раскладкой табло; номер версии формата входит в имя. */
export const LAYOUT_KEY = `transitlab.wallboard.v${String(LAYOUT_VERSION)}`;

/** Раскладка набора id (копия, которую можно менять). */
export function presetLayout(id: PresetId): BoardLayout {
  return { preset: id, items: PRESETS[id].items.map((i) => ({ ...i })) };
}

/** Значение входит в список list. */
function oneOf<T extends string>(list: readonly T[], value: unknown): value is T {
  return typeof value === 'string' && (list as readonly string[]).includes(value);
}

/** Значение - обычный объект (не массив и не null). */
function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

/**
 * Проверяет разобранную запись раскладки: версия формата, известный набор,
 * виджеты известных видов и размеров без повторов. Пустой список виджетов
 * допустим (пользователь убрал всё). Любое нарушение - null.
 */
export function parseLayout(value: unknown): BoardLayout | null {
  if (!isRecord(value) || value.version !== LAYOUT_VERSION || !oneOf(PRESET_IDS, value.preset) || !Array.isArray(value.items)) {
    return null;
  }
  const items: WidgetItem[] = [];
  const seen = new Set<WidgetKind>();
  for (const raw of value.items as unknown[]) {
    if (!isRecord(raw) || !oneOf(WIDGET_KINDS, raw.kind) || !oneOf(WIDGET_SIZES, raw.size) || seen.has(raw.kind)) {
      return null;
    }
    seen.add(raw.kind);
    items.push({ kind: raw.kind, size: raw.size });
  }
  return { preset: value.preset, items };
}

/** Раскладка из текста записи; пустая, повреждённая или неверная запись даёт набор по умолчанию. */
export function decodeLayout(text: string | null): BoardLayout {
  if (text === null) {
    return presetLayout(DEFAULT_PRESET);
  }
  let value: unknown;
  try {
    value = JSON.parse(text);
  } catch {
    return presetLayout(DEFAULT_PRESET);
  }
  return parseLayout(value) ?? presetLayout(DEFAULT_PRESET);
}

/** Текст записи раскладки l с версией формата. */
export function encodeLayout(l: BoardLayout): string {
  return JSON.stringify({ version: LAYOUT_VERSION, preset: l.preset, items: l.items.map((i) => ({ kind: i.kind, size: i.size })) });
}

/** Раскладка из хранилища storage; без хранилища или при ошибке чтения - набор по умолчанию. */
export function loadLayout(storage: StorageLike | null): BoardLayout {
  try {
    return decodeLayout(storage?.getItem(LAYOUT_KEY) ?? null);
  } catch {
    return presetLayout(DEFAULT_PRESET);
  }
}

/** Сохраняет раскладку l в хранилище storage; false - хранилища нет или запись запрещена. */
export function saveLayout(storage: StorageLike | null, l: BoardLayout): boolean {
  if (!storage) {
    return false;
  }
  try {
    storage.setItem(LAYOUT_KEY, encodeLayout(l));
    return true;
  } catch {
    return false;
  }
}

/** Постоянное хранилище браузера; null, если обращение к нему запрещено. */
export function browserStorage(): StorageLike | null {
  try {
    return window.localStorage;
  } catch {
    return null;
  }
}

/** Виджет kind уже есть на табло l. */
export function hasWidget(l: BoardLayout, kind: WidgetKind): boolean {
  return l.items.some((i) => i.kind === kind);
}

/** Добавляет виджет kind в конец с размером по умолчанию; повтор не добавляется. */
export function addWidget(l: BoardLayout, kind: WidgetKind): BoardLayout {
  return hasWidget(l, kind) ? l : { ...l, items: [...l.items, { kind, size: WIDGETS[kind].size }] };
}

/** Убирает виджет kind. */
export function removeWidget(l: BoardLayout, kind: WidgetKind): BoardLayout {
  return hasWidget(l, kind) ? { ...l, items: l.items.filter((i) => i.kind !== kind) } : l;
}

/** Меняет размер виджета kind на size. */
export function resizeWidget(l: BoardLayout, kind: WidgetKind, size: WidgetSize): BoardLayout {
  return { ...l, items: l.items.map((i) => (i.kind === kind ? { ...i, size } : i)) };
}

/** Сдвигает виджет kind на step мест (отрицательный - раньше); за краями списка не сдвигает. */
export function moveWidget(l: BoardLayout, kind: WidgetKind, step: number): BoardLayout {
  const from = l.items.findIndex((i) => i.kind === kind);
  const to = Math.max(0, Math.min(l.items.length - 1, from + step));
  if (from < 0 || to === from) {
    return l;
  }
  const items = [...l.items];
  const [moved] = items.splice(from, 1);
  if (!moved) {
    return l;
  }
  items.splice(to, 0, moved);
  return { ...l, items };
}

/**
 * Переносит виджет kind перед виджетом target (before) или после него;
 * target = null - в конец. Перенос на своё место ничего не меняет.
 */
export function moveWidgetTo(l: BoardLayout, kind: WidgetKind, target: WidgetKind | null, before: boolean): BoardLayout {
  const moved = l.items.find((i) => i.kind === kind);
  if (!moved || target === kind) {
    return l;
  }
  const rest = l.items.filter((i) => i.kind !== kind);
  const at = target === null ? rest.length : rest.findIndex((i) => i.kind === target);
  if (at < 0) {
    return l;
  }
  const items = [...rest];
  items.splice(target === null || before ? at : at + 1, 0, moved);
  return items.every((i, n) => i.kind === l.items[n]?.kind) ? l : { ...l, items };
}

/** Место виджета kind по порядку с единицы; 0 - его нет на табло. */
export function widgetPosition(l: BoardLayout, kind: WidgetKind): number {
  return l.items.findIndex((i) => i.kind === kind) + 1;
}

/** Столбцы и ряды сетки, которые занимает виджет размера size. */
export function sizeSpan(size: WidgetSize): { cols: number; rows: number } {
  const [cols = 1, rows = 1] = size.split('x').map(Number);
  return { cols, rows };
}

/** Клетки сетки, занятые виджетами: ряд -> столбцы. */
type Taken = Map<number, Set<number>>;

/** Прямоугольник w x h с левым верхним углом (r, c) свободен в занятых клетках taken. */
function fits(taken: Taken, r: number, c: number, w: number, h: number): boolean {
  for (let dr = 0; dr < h; dr += 1) {
    for (let dc = 0; dc < w; dc += 1) {
      if (taken.get(r + dr)?.has(c + dc)) {
        return false;
      }
    }
  }
  return true;
}

/** Отмечает занятым прямоугольник w x h с левым верхним углом (r, c). */
function occupy(taken: Taken, r: number, c: number, w: number, h: number): void {
  for (let dr = 0; dr < h; dr += 1) {
    const row = taken.get(r + dr) ?? new Set<number>();
    for (let dc = 0; dc < w; dc += 1) {
      row.add(c + dc);
    }
    taken.set(r + dr, row);
  }
}

/** Первое место (ряд, столбец) сверху слева, где прямоугольник w x h свободен в сетке из cols столбцов. */
function firstFit(taken: Taken, cols: number, w: number, h: number): [number, number] {
  for (let r = 0; ; r += 1) {
    for (let c = 0; c + w <= cols; c += 1) {
      if (fits(taken, r, c, w, h)) {
        return [r, c];
      }
    }
  }
}

/**
 * Сколько рядов сетки из cols столбцов займут виджеты items при плотной
 * автоматической раскладке браузера (grid-auto-flow: row dense): каждый
 * виджет встаёт в первое свободное место сверху слева, ширина больше
 * числа столбцов урезается до него.
 */
export function packRows(items: WidgetItem[], cols: number): number {
  const width = Math.max(1, Math.floor(cols));
  const taken: Taken = new Map();
  let rows = 0;
  for (const item of items) {
    const span = sizeSpan(item.size);
    const w = Math.min(span.cols, width);
    const [r, c] = firstFit(taken, width, w, span.rows);
    occupy(taken, r, c, w, span.rows);
    rows = Math.max(rows, r + span.rows);
  }
  return rows;
}

/** Подпись размера для людей: "2 на 1". */
export function sizeLabel(size: WidgetSize): string {
  const { cols, rows } = sizeSpan(size);
  return `${String(cols)} на ${String(rows)}`;
}

/**
 * Виджет kind доступен роли caps. Очередь событий не открыта руководителю
 * (как раздел «События»), поэтому и виджет «Последние события» ему не
 * показывается; остальные виджеты строятся из данных, которые роль и так
 * читает.
 */
export function widgetAllowed(kind: WidgetKind, caps: Pick<Capabilities, 'role'>): boolean {
  return kind === 'list-events' ? caps.role !== 'manager' : true;
}
