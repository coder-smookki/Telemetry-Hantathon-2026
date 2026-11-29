/**
 * Табло диспетчерской - обзор во весь экран для большого телевизора,
 * повешенного горизонтально или вертикально (табло - часть
 * диспетчерской, а не отдельная роль): тёмная схема высокой
 * контрастности. В верхней полосе - логотип, метка демо-данных,
 * задержка до сервера (слот WallboardStatus) и действия «Настроить», «Во весь
 * экран», «Выйти»; всё остальное - виджеты: часы, показатели, графики,
 * списки и карта сети. Кнопка «Настроить» открывает режим настройки:
 * добавить виджет из каталога, убрать, переставить перетаскиванием или
 * кнопками «Раньше» и «Позже», выбрать размер 1x1, 2x1 или 2x2, выбрать
 * набор «Диспетчерская» или «Руководитель» и сбросить раскладку к набору.
 * Раскладка хранится на этом устройстве. В обычном режиме рамок настройки
 * нет и данные только показываются; Esc выходит из полноэкранного режима
 * (в настройке - сначала из настройки).
 */
import { useCallback, useEffect, useRef, useState, type DragEvent } from 'react';
import { useSession } from '../app/context';
import { formatRoute, navigate, type Route } from '../app/router';
import type { Capabilities } from '../auth/role';
import { Icon } from '../components/Icon';
import { Logo } from '../components/Logo';
import { Dialog } from '../components/ui';
import {
  addWidget,
  browserStorage,
  hasWidget,
  loadLayout,
  moveWidget,
  moveWidgetTo,
  packRows,
  presetLayout,
  PRESET_IDS,
  PRESETS,
  removeWidget,
  resizeWidget,
  saveLayout,
  sizeLabel,
  widgetAllowed,
  widgetPosition,
  WIDGET_GROUPS,
  WIDGET_KINDS,
  WIDGET_SIZES,
  WIDGETS,
  type BoardLayout,
  type PresetId,
  type WidgetItem,
  type WidgetKind,
  type WidgetSize,
} from '../wallboard/layout';
import { WallboardStatus } from '../wallboard/WallboardStatus';
import { useBoardData, WidgetDenied, WidgetView, type BoardData } from '../wallboard/Widgets';
import '../wallboard/wallboard.css';

/** Выходит из полноэкранного режима браузера, если он включён. */
function exitFullscreen(): void {
  if (document.fullscreenElement && typeof document.exitFullscreen === 'function') {
    document.exitFullscreen().catch(() => undefined);
  }
}

/** Включает полноэкранный режим браузера для всей страницы. */
function enterFullscreen(): void {
  const el = document.documentElement;
  if (typeof el.requestFullscreen === 'function') {
    el.requestFullscreen().catch(() => undefined);
  }
}

/** Экран, на который табло возвращает роль: руководитель - работа парка, остальные - обзор. */
function homeOf(role: Capabilities['role']): Route {
  return role === 'manager' ? { name: 'park' } : { name: 'overview' };
}

/** Перетаскивание виджета: какой виджет несут и куда его положат (перед виджетом или после него). */
interface DragState {
  kind: WidgetKind;
  over: { kind: WidgetKind; before: boolean } | null;
}

/** Изменение, которое можно отменить кнопкой «Вернуть»: прежняя раскладка. */
interface Undo {
  layout: BoardLayout;
  label: string;
}

/** Рамка настройки виджета: имя, место, размер, перестановка кнопками и удаление. */
function EditChrome({ item, index, count, onMove, onResize, onRemove }: { item: WidgetItem; index: number; count: number; onMove: (step: number, action: string) => void; onResize: (size: WidgetSize) => void; onRemove: () => void }) {
  const name = WIDGETS[item.kind].name;
  const first = index === 0;
  const last = index === count - 1;
  return (
    <div className="wb-edit" role="group" aria-label={`Настройка виджета «${name}»`}>
      <div className="wb-edit__head">
        <span className="wb-edit__grip" aria-hidden="true" />
        <p className="wb-edit__name">{name}</p>
        <p className="wb-edit__pos">
          {index + 1} из {count}
        </p>
      </div>
      <div className="wb-edit__tools">
        <div className="wb-edit__sizes" role="group" aria-label={`Размер виджета «${name}»`}>
          {WIDGET_SIZES.map((s) => (
            <button
              key={s}
              type="button"
              className="wb-chip"
              aria-pressed={s === item.size}
              aria-label={`Размер ${s}`}
              title={`Размер ${sizeLabel(s)}`}
              data-action={`size-${s}`}
              onClick={() => {
                onResize(s);
              }}
            >
              {s}
            </button>
          ))}
        </div>
        <button
          type="button"
          className="wb-icon-btn"
          aria-label={`Переместить «${name}» раньше`}
          aria-disabled={first}
          data-action="earlier"
          onClick={() => {
            if (!first) {
              onMove(-1, 'earlier');
            }
          }}
        >
          <Icon name="back" size={20} />
        </button>
        <button
          type="button"
          className="wb-icon-btn"
          aria-label={`Переместить «${name}» позже`}
          aria-disabled={last}
          data-action="later"
          onClick={() => {
            if (!last) {
              onMove(1, 'later');
            }
          }}
        >
          <Icon name="forward" size={20} />
        </button>
        <button type="button" className="wb-icon-btn wb-icon-btn--danger" aria-label={`Убрать виджет «${name}»`} data-action="remove" onClick={onRemove}>
          <Icon name="cross" size={20} />
        </button>
      </div>
    </div>
  );
}

/** Ячейка сетки табло: виджет и, в режиме настройки, рамка настройки и цель перетаскивания. */
function WidgetCell({
  item,
  index,
  count,
  data,
  caps,
  editing,
  drag,
  onDrag,
  onDrop,
  onMove,
  onResize,
  onRemove,
}: {
  item: WidgetItem;
  index: number;
  count: number;
  data: BoardData;
  caps: Capabilities;
  editing: boolean;
  drag: DragState | null;
  onDrag: (next: DragState | null) => void;
  onDrop: (target: WidgetKind, before: boolean) => void;
  onMove: (step: number, action: string) => void;
  onResize: (size: WidgetSize) => void;
  onRemove: () => void;
}) {
  const titleId = `wb-title-${item.kind}`;
  const over = drag?.over?.kind === item.kind && drag.kind !== item.kind ? drag.over : null;
  const side = (e: DragEvent<HTMLElement>) => {
    const r = e.currentTarget.getBoundingClientRect();
    return e.clientX < r.left + r.width / 2;
  };
  const classes = ['wb-cell', `wb-cell--${item.size}`, editing ? 'wb-cell--edit' : '', drag?.kind === item.kind ? 'wb-cell--dragging' : '', over ? `wb-cell--drop-${over.before ? 'before' : 'after'}` : ''].filter((c) => c !== '');
  return (
    <li
      className={classes.join(' ')}
      data-kind={item.kind}
      draggable={editing}
      onDragStart={(e) => {
        if (!editing) {
          return;
        }
        e.dataTransfer.effectAllowed = 'move';
        e.dataTransfer.setData('text/plain', item.kind);
        onDrag({ kind: item.kind, over: null });
      }}
      onDragOver={(e) => {
        if (!drag) {
          return;
        }
        e.preventDefault();
        e.stopPropagation();
        e.dataTransfer.dropEffect = 'move';
        const before = side(e);
        if (drag.over?.kind !== item.kind || drag.over.before !== before) {
          onDrag({ ...drag, over: { kind: item.kind, before } });
        }
      }}
      onDrop={(e) => {
        if (!drag) {
          return;
        }
        e.preventDefault();
        e.stopPropagation();
        onDrop(item.kind, side(e));
      }}
      onDragEnd={() => {
        onDrag(null);
      }}
    >
      <div className="wb-cell__body" inert={editing}>
        {widgetAllowed(item.kind, caps) ? <WidgetView item={item} data={data} titleId={titleId} /> : <WidgetDenied item={item} roleLabel={caps.label} titleId={titleId} />}
      </div>
      {editing ? <EditChrome item={item} index={index} count={count} onMove={onMove} onResize={onResize} onRemove={onRemove} /> : null}
    </li>
  );
}

/** Каталог виджетов: группы, пояснения и добавление в конец табло; уже добавленные и недоступные роли отмечены. */
function Catalog({ open, layout, caps, onAdd, onClose }: { open: boolean; layout: BoardLayout; caps: Capabilities; onAdd: (kind: WidgetKind) => void; onClose: () => void }) {
  return (
    <Dialog open={open} title="Добавить виджет" onClose={onClose} wide>
      <div className="dialog__body wb-catalog">
        <p className="muted">Виджет появляется в конце табло. Порядок и размер меняются в режиме настройки.</p>
        {WIDGET_GROUPS.map((g) => (
          <section key={g.id} className="wb-catalog__group" aria-labelledby={`wb-cat-${g.id}`}>
            <h3 className="wb-catalog__title" id={`wb-cat-${g.id}`}>
              {g.label}
            </h3>
            <ul className="wb-catalog__list">
              {WIDGET_KINDS.filter((k) => WIDGETS[k].group === g.id).map((k) => {
                const meta = WIDGETS[k];
                const on = hasWidget(layout, k);
                return (
                  <li key={k} className="wb-catalog__item">
                    <div>
                      <p className="wb-catalog__name">{meta.name}</p>
                      <p className="wb-catalog__text">{meta.description}</p>
                    </div>
                    {widgetAllowed(k, caps) ? (
                      <button
                        type="button"
                        className={`btn btn--sm ${on ? 'btn--outline' : 'btn--primary'}`}
                        aria-disabled={on}
                        aria-label={on ? `«${meta.name}» уже на табло` : `Добавить «${meta.name}»`}
                        data-add={k}
                        onClick={() => {
                          if (!on) {
                            onAdd(k);
                          }
                        }}
                      >
                        {on ? 'На табло' : 'Добавить'}
                      </button>
                    ) : (
                      <span className="caption">Недоступно для роли «{caps.label}»</span>
                    )}
                  </li>
                );
              })}
            </ul>
          </section>
        ))}
      </div>
      <div className="dialog__body wb-catalog__foot">
        <div className="dialog__actions">
          <button type="button" className="btn btn--primary" onClick={onClose}>
            Готово
          </button>
        </div>
      </div>
    </Dialog>
  );
}

/** Экран табло. */
export function Wallboard() {
  const { caps } = useSession();
  const data = useBoardData();
  const [storage] = useState(browserStorage);
  const [layout, setLayout] = useState(() => loadLayout(storage));
  const [editing, setEditing] = useState(false);
  const [catalogOpen, setCatalogOpen] = useState(false);
  const [undo, setUndo] = useState<Undo | null>(null);
  const [saved, setSaved] = useState(true);
  const [announce, setAnnounce] = useState('');
  const [drag, setDrag] = useState<DragState | null>(null);
  const [fullscreen, setFullscreen] = useState(() => document.fullscreenElement !== null);
  const [canFullscreen] = useState(() => document.fullscreenEnabled);
  const [shape, setShape] = useState<{ cols: number; rows: number } | null>(null);
  const [grid, setGrid] = useState<HTMLOListElement | null>(null);
  const pendingFocus = useRef<string | null>(null);
  const role = caps.role;

  const leave = useCallback(() => {
    exitFullscreen();
    navigate(homeOf(role));
  }, [role]);

  const finishEdit = useCallback(() => {
    setEditing(false);
    setCatalogOpen(false);
    setUndo(null);
    setDrag(null);
    setAnnounce('Настройка табло закончена');
    pendingFocus.current = '[data-action="customize"]';
  }, []);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape' || e.defaultPrevented || catalogOpen) {
        return;
      }
      e.preventDefault();
      if (editing) {
        finishEdit();
      } else {
        leave();
      }
    };
    document.addEventListener('keydown', onKey);
    return () => {
      document.removeEventListener('keydown', onKey);
    };
  }, [catalogOpen, editing, finishEdit, leave]);

  useEffect(() => {
    const onChange = () => {
      const active = document.fullscreenElement !== null;
      setFullscreen(active);
      if (!active && !editing) {
        leave();
      }
    };
    document.addEventListener('fullscreenchange', onChange);
    return () => {
      document.removeEventListener('fullscreenchange', onChange);
    };
  }, [editing, leave]);

  useEffect(() => {
    if (!grid || typeof ResizeObserver === 'undefined') {
      return;
    }
    const ro = new ResizeObserver(() => {
      const css = getComputedStyle(grid);
      const cols = Math.max(1, css.gridTemplateColumns.split(' ').filter((t) => t !== '').length);
      const rows = Number.parseInt(css.getPropertyValue('--wb-rows'), 10);
      const next = { cols, rows: Number.isFinite(rows) && rows > 0 ? rows : 4 };
      setShape((prev) => (prev && prev.cols === next.cols && prev.rows === next.rows ? prev : next));
    });
    ro.observe(grid);
    return () => {
      ro.disconnect();
    };
  }, [grid]);

  useEffect(() => {
    const selector = pendingFocus.current;
    if (!selector) {
      return;
    }
    pendingFocus.current = null;
    // Элемент панели настройки может стать фокусируемым на кадр позже
    // рендера (панель появляется анимацией): повторяем до 10 кадров, пока
    // фокус не окажется на нём, иначе клавиатура теряет место.
    // Повторы не отменяются при следующем рендере: табло перерисовывается
    // с каждым обновлением данных, а попытки сами заканчиваются через 10 кадров.
    let tries = 0;
    const attempt = () => {
      const el = document.querySelector<HTMLElement>(selector);
      el?.focus();
      if ((!el || document.activeElement !== el) && tries < 10) {
        tries += 1;
        requestAnimationFrame(attempt);
      }
    };
    attempt();
  });

  const commit = (next: BoardLayout, message: string, undoable: boolean) => {
    if (next !== layout) {
      setUndo(undoable ? { layout, label: message } : null);
      setLayout(next);
      setSaved(saveLayout(storage, next));
    }
    setAnnounce(message);
  };
  const startEdit = () => {
    setEditing(true);
    setAnnounce('Режим настройки табло: добавляйте, убирайте и переставляйте виджеты; Esc или «Готово» - выход из настройки');
    pendingFocus.current = '[data-action="add"]';
  };
  const choosePreset = (value: string) => {
    const id = PRESET_IDS.find((p) => p === value);
    if (id) {
      commit(presetLayout(id), `Выбран набор «${PRESETS[id].label}»`, true);
    }
  };
  const restore = () => {
    if (undo) {
      setLayout(undo.layout);
      setSaved(saveLayout(storage, undo.layout));
      setUndo(null);
      setAnnounce('Изменение отменено');
    }
  };
  const move = (kind: WidgetKind, step: number, action: string) => {
    const next = moveWidget(layout, kind, step);
    pendingFocus.current = `[data-kind="${kind}"] [data-action="${action}"]`;
    commit(next, `«${WIDGETS[kind].name}»: место ${String(widgetPosition(next, kind))} из ${String(next.items.length)}`, false);
  };
  const remove = (kind: WidgetKind) => {
    const at = layout.items.findIndex((i) => i.kind === kind);
    const next = removeWidget(layout, kind);
    const neighbour = next.items[Math.min(at, next.items.length - 1)];
    pendingFocus.current = neighbour ? `[data-kind="${neighbour.kind}"] [data-action="remove"]` : '[data-action="add"]';
    commit(next, `Виджет «${WIDGETS[kind].name}» убран; вернуть - кнопка «Вернуть»`, true);
  };
  const drop = (target: WidgetKind | null, before: boolean) => {
    if (drag) {
      const next = moveWidgetTo(layout, drag.kind, target, before);
      commit(next, `«${WIDGETS[drag.kind].name}»: место ${String(widgetPosition(next, drag.kind))} из ${String(next.items.length)}`, false);
    }
    setDrag(null);
  };
  const onGridOver = (e: DragEvent<HTMLOListElement>) => {
    const last = layout.items.at(-1);
    if (!drag || !last || e.target !== e.currentTarget) {
      return;
    }
    e.preventDefault();
    if (drag.over?.kind !== last.kind || drag.over.before) {
      setDrag({ ...drag, over: { kind: last.kind, before: false } });
    }
  };
  const onGridDrop = (e: DragEvent<HTMLOListElement>) => {
    if (!drag || e.target !== e.currentTarget) {
      return;
    }
    e.preventDefault();
    drop(layout.items.at(-1)?.kind ?? null, false);
  };

  const overflow = shape !== null && packRows(layout.items, shape.cols) > shape.rows;
  const dim = data.fresh.kind === 'stale' || data.fresh.kind === 'offline';
  const note = overflow ? 'Виджеты не помещаются на экран: на табло появится прокрутка' : saved ? 'Раскладка сохраняется на этом устройстве' : 'Хранилище браузера недоступно: раскладка не сохранится после перезагрузки';
  return (
    <main className={`wb ${editing ? 'wb--edit' : ''} ${dim ? 'wb--stale' : ''}`} id="main" aria-label="Обзор во весь экран">
      {editing ? (
        <header className="wb-head wb-head--edit">
          <div className="wb-head__lead">
            <h1 className="wb-head__title">Настройка табло</h1>
            <p className={`wb-head__note ${overflow || !saved ? 'wb-head__note--warn' : ''}`}>{note}</p>
          </div>
          <div className="wb-head__tools">
            <label className="wb-select">
              <span>Набор</span>
              <select
                value={layout.preset}
                onChange={(e) => {
                  choosePreset(e.target.value);
                }}
              >
                {PRESET_IDS.map((id: PresetId) => (
                  <option key={id} value={id}>
                    {PRESETS[id].label}
                  </option>
                ))}
              </select>
            </label>
            <button
              type="button"
              className="wb-btn"
              data-action="add"
              onClick={() => {
                setCatalogOpen(true);
              }}
            >
              <Icon name="layers" size={20} />
              Добавить виджет
            </button>
            <button
              type="button"
              className="wb-btn"
              data-action="reset"
              onClick={() => {
                commit(presetLayout(layout.preset), `Раскладка сброшена к набору «${PRESETS[layout.preset].label}»`, true);
              }}
            >
              <Icon name="refresh" size={20} />
              Сбросить
            </button>
            {undo ? (
              <button type="button" className="wb-btn" data-action="undo" onClick={restore}>
                <Icon name="back" size={20} />
                Вернуть
              </button>
            ) : null}
            <button type="button" className="wb-btn wb-btn--primary" data-action="done" onClick={finishEdit}>
              <Icon name="check" size={20} />
              Готово
            </button>
          </div>
        </header>
      ) : (
        <header className="wb-head">
          <h1 className="sr-only">Обзор во весь экран</h1>
          <Logo inverse />
          <WallboardStatus />
          <span className="wb-head__spacer" />
          <div className="wb-head__actions">
            <button type="button" className="wb-btn wb-btn--ghost" aria-label="Настроить" title="Настроить табло" data-action="customize" onClick={startEdit}>
              <Icon name="settings" size={20} />
              <span className="wb-btn__label">Настроить</span>
            </button>
            {canFullscreen && !fullscreen ? (
              <button type="button" className="wb-btn wb-btn--ghost" aria-label="Во весь экран" title="Во весь экран" onClick={enterFullscreen}>
                <Icon name="fullscreen" size={20} />
                <span className="wb-btn__label">Во весь экран</span>
              </button>
            ) : null}
            <a className="wb-btn wb-btn--ghost" href={formatRoute(homeOf(role))} aria-label="Выйти из полноэкранного режима" title="Выйти из полноэкранного режима (Esc)" onClick={exitFullscreen}>
              <Icon name="logout" size={20} />
              <span className="wb-btn__label">Выйти</span>
            </a>
          </div>
        </header>
      )}
      <ol ref={setGrid} className="wb-grid" aria-label="Виджеты табло" onDragOver={onGridOver} onDrop={onGridDrop}>
        {layout.items.map((item, i) => (
          <WidgetCell
            key={item.kind}
            item={item}
            index={i}
            count={layout.items.length}
            data={data}
            caps={caps}
            editing={editing}
            drag={drag}
            onDrag={setDrag}
            onDrop={drop}
            onMove={(step, action) => {
              move(item.kind, step, action);
            }}
            onResize={(size) => {
              commit(resizeWidget(layout, item.kind, size), `«${WIDGETS[item.kind].name}»: размер ${sizeLabel(size)}`, false);
            }}
            onRemove={() => {
              remove(item.kind);
            }}
          />
        ))}
      </ol>
      {layout.items.length === 0 ? (
        <div className="wb-empty">
          <p className="wb-state__title">На табло нет виджетов</p>
          <p className="wb-state__text">{editing ? 'Нажмите «Добавить виджет» или выберите набор.' : 'Нажмите «Настроить», чтобы добавить виджеты или выбрать набор.'}</p>
        </div>
      ) : null}
      <p className="sr-only" role="status" aria-live="polite">
        {announce}
      </p>
      <Catalog
        open={catalogOpen}
        layout={layout}
        caps={caps}
        onAdd={(kind) => {
          commit(addWidget(layout, kind), `Виджет «${WIDGETS[kind].name}» добавлен в конец табло`, false);
        }}
        onClose={() => {
          setCatalogOpen(false);
          pendingFocus.current = '[data-action="add"]';
        }}
      />
    </main>
  );
}
