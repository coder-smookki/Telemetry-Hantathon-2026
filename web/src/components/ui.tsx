/**
 * Общие элементы интерфейса TL2: метка состояния, бейдж, решение по рейсу
 * (TL2/Verdict), панель, показатель, фильтр-чип со списком, вкладки,
 * сегментный переключатель, строка-ссылка с плиткой значка, справка,
 * легенда карты, модальный диалог, переключатель страниц, кнопка
 * «Показать ещё» и состояния загрузки, пустого результата, ошибки и
 * отсутствия доступа. Состояние всегда передаётся
 * текстом и значком, а не только цветом.
 */
import { useEffect, useId, useRef, type ReactNode } from 'react';
import { ApiError, errorMessage } from '../api/client';
import type { Lifecycle, Tri, VerdictStatus } from '../api/types';
import { lowerFirst, plural } from '../domain/format';
import { PAGE_SIZES, pageNumbers, type Page } from '../domain/paging';
import type { StateView, Tone } from '../domain/verdict';
import { Icon, type IconName } from './Icon';
import { SpeedText } from './SpeedText';
import { ToastViewport, useToastLayer } from './Toasts';

/** Метка состояния: значок и текст в плашке тона view.tone. */
export function Chip({ view, size = 'md', title }: { view: StateView; size?: 'sm' | 'md'; title?: string }) {
  return (
    <span className={`chip chip--${view.tone} chip--${size}`} title={title}>
      <Icon name={view.glyph} size={14} />
      <span>{view.label}</span>
    </span>
  );
}

/** Нейтральная метка с произвольным текстом и тоном. */
export function Tag({ children, tone = 'neutral' }: { children: ReactNode; tone?: Tone }) {
  return <span className={`chip chip--${tone} chip--sm`}>{children}</span>;
}

/** Тон бейджа TL2/Badge. */
export type BadgeTone = 'neutral' | 'success' | 'danger' | 'warning' | 'info' | 'live' | 'stale' | 'nolink' | 'dark' | 'demo' | 'sandbox';

/** Бейдж TL2/Badge с необязательным значком. */
export function Badge({ children, tone = 'neutral', icon, size = 'md' }: { children: ReactNode; tone?: BadgeTone; icon?: IconName; size?: 'sm' | 'md' }) {
  return (
    <span className={`badge badge--${tone} ${size === 'sm' ? 'badge--sm' : ''}`}>
      {icon ? <Icon name={icon} size={14} /> : null}
      <span>{children}</span>
    </span>
  );
}

/** Метка демо-данных: единственный бейдж, которым помечаются синтетические данные. */
export function DemoBadge({ children = 'Демо-данные' }: { children?: ReactNode }) {
  return (
    <Badge tone="demo" icon="demo">
      {children}
    </Badge>
  );
}

/**
 * Решение по рейсу (TL2/Verdict): окончательное - заливка, предварительное -
 * пунктирная рамка и часы. label - текст; без него берётся итог.
 */
export function VerdictPill({ result, status, lifecycle, label, manual = false }: { result: Tri; status: VerdictStatus; lifecycle: Lifecycle; label?: string; manual?: boolean }) {
  const scheduled = lifecycle === 'SCHEDULED' && result === 'UNKNOWN';
  const tone = scheduled ? 'neutral' : result === 'PASS' ? 'pass' : result === 'FAIL' ? 'fail' : 'unknown';
  const provisional = status === 'PROVISIONAL' && !scheduled;
  const base = scheduled ? 'Не начат' : result === 'PASS' ? (manual ? 'Ручной зачёт' : 'Зачёт') : result === 'FAIL' ? (manual ? 'Ручной незачёт' : 'Незачёт') : 'Неизвестно';
  const text = label ?? (provisional ? `Предв. · ${base}` : base);
  const icon: IconName = provisional || scheduled ? 'clock' : result === 'PASS' ? 'circle-check' : 'circle-alert';
  return (
    <span className={`verdict-pill verdict-pill--${tone} ${provisional ? 'verdict-pill--provisional' : ''}`}>
      <Icon name={icon} size={16} />
      <span>{text}</span>
    </span>
  );
}

/**
 * Панель с заголовком title, необязательным действием action и
 * содержимым; с id панель принимает фокус программно (переход к ней по
 * кнопке).
 */
export function Card({ title, action, children, className = '', titleId, id, label }: { title?: ReactNode; action?: ReactNode; children: ReactNode; className?: string; titleId?: string; id?: string; label?: string }) {
  return (
    <section className={`card ${className}`} aria-labelledby={title ? titleId : undefined} aria-label={!title ? label : undefined} id={id} tabIndex={id ? -1 : undefined}>
      {title || action ? (
        <header className="card__head">
          {title ? (
            <h2 className="card__title" id={titleId}>
              {title}
            </h2>
          ) : null}
          {action}
        </header>
      ) : null}
      {children}
    </section>
  );
}

/** Показатель TL2/Metric: подпись, крупное значение и пояснение; variant - оформление. Число или строка в value меняются со «скоростной» сменой цифр (SpeedText). */
export function Metric({ label, value, note, variant = 'light' }: { label: string; value: ReactNode; note: string; variant?: 'dark' | 'accent' | 'light' }) {
  return (
    <div className={`metric metric--${variant}`}>
      <p className="metric__label">{label}</p>
      <p className="metric__value">{typeof value === 'string' || typeof value === 'number' ? <SpeedText text={String(value)} /> : value}</p>
      <p className="metric__note">{note}</p>
    </div>
  );
}

/** Вариант фильтра: значение и подпись. */
export interface Option {
  value: string;
  label: string;
}

/**
 * Фильтр-чип TL2/Chip Dropdown: видна подпись «Название: значение»,
 * выбор - штатным списком браузера (доступен с клавиатуры и на телефоне).
 * Значение пишется со строчной буквы, кроме аббревиатур; keepCase -
 * значения показываются как есть (имена пользователей).
 */
export function FilterSelect({ label, value, options, onChange, disabled = false, keepCase = false }: { label: string; value: string; options: Option[]; onChange: (v: string) => void; disabled?: boolean; keepCase?: boolean }) {
  const current = options.find((o) => o.value === value) ?? options[0];
  return (
    <span className={`filter ${value !== '' ? 'filter--active' : ''}`}>
      <span className="filter__text" aria-hidden="true">
        {label}: {current ? (keepCase ? current.label : lowerFirst(current.label)) : ''}
      </span>
      <Icon name="chevron-down" size={16} />
      <select
        aria-label={label}
        value={value}
        disabled={disabled}
        onChange={(e) => {
          onChange(e.target.value);
        }}
      >
        {options.map((o) => (
          <option key={o.value} value={o.value}>
            {o.label}
          </option>
        ))}
      </select>
    </span>
  );
}

/** Вкладка-фильтр: кнопка с признаком выбора. */
export interface TabItem {
  id: string;
  label: string;
}

/** Вкладки-фильтры TL2/Tab: выбранная - чёрная заливка. */
export function TabButtons({ items, value, onChange, label }: { items: TabItem[]; value: string; onChange: (id: string) => void; label: string }) {
  return (
    <div className="tabs" role="group" aria-label={label}>
      {items.map((t) => (
        <button
          key={t.id}
          type="button"
          className="tab"
          aria-pressed={t.id === value}
          onClick={() => {
            onChange(t.id);
          }}
        >
          {t.label}
        </button>
      ))}
    </div>
  );
}

/** Сегментный переключатель TL2/Segmented. */
export function Segmented({ items, value, onChange, label }: { items: TabItem[]; value: string; onChange: (id: string) => void; label: string }) {
  return (
    <div className="segmented" role="group" aria-label={label}>
      {items.map((t) => (
        <button
          key={t.id}
          type="button"
          className="segmented__btn"
          aria-pressed={t.id === value}
          onClick={() => {
            onChange(t.id);
          }}
        >
          {t.label}
        </button>
      ))}
    </div>
  );
}

/** Тон плитки значка строки списка. */
export type TileTone = 'fail' | 'warn' | 'neutral' | 'info';

/** Строка-ссылка списка: плитка со значком, заголовок, пояснение и шеврон. */
export function ListLink({ href, icon, tone, title, meta, current = false, onClick }: { href?: string; icon: IconName; tone: TileTone; title: ReactNode; meta: ReactNode; current?: boolean; onClick?: () => void }) {
  const body = (
    <>
      <span className={`attention__icon attention__icon--${tone}`} aria-hidden="true">
        <Icon name={icon} size={24} />
      </span>
      <span className="attention__body">
        <span className="attention__title">{title}</span>
        <span className="attention__meta">{meta}</span>
      </span>
      <Icon name="chevron" size={24} className="attention__chev" />
    </>
  );
  if (href) {
    return (
      <a className="attention__item" href={href} aria-current={current ? 'true' : undefined} onClick={onClick}>
        {body}
      </a>
    );
  }
  return (
    <button type="button" className="attention__item" aria-current={current ? 'true' : undefined} onClick={onClick}>
      {body}
    </button>
  );
}

/** Справка на голубой подложке со значком. */
export function Notice({ children, tone = 'info', round = false }: { children: ReactNode; tone?: 'info' | 'warn' | 'danger'; round?: boolean }) {
  return (
    <div className={`notice notice--${tone} ${round ? 'notice--round' : ''}`}>
      <Icon name={tone === 'info' ? 'question' : 'circle-alert'} size={24} />
      <p>{children}</p>
    </div>
  );
}

/** Элемент легенды карты: образец (картинка или плашка) и подпись. */
export interface LegendItem {
  label: string;
  image?: string;
  swatch?: string;
}

/** Легенда карты TL2/MapLegend; цвет дублируется формой образца и подписью. */
export function Legend({ items }: { items: LegendItem[] }) {
  return (
    <ul className="legend" aria-label="Обозначения карты">
      {items.map((i) => (
        <li key={i.label}>
          {i.image ? <img src={i.image} alt="" width={24} height={14} /> : <span className={`legend__swatch legend__swatch--${i.swatch ?? 'active'}`} aria-hidden="true" />}
          {i.label}
        </li>
      ))}
    </ul>
  );
}

/**
 * Переключатель страниц длинного списка: «1-20 из 134», номера страниц с
 * пропусками, назад и вперёд, выбор размера страницы. noun - формы слова
 * после «из» для 1, 2 и 5 («события», «событий», «событий»). Список не
 * длиннее наименьшей страницы переключателя не получает.
 */
export function Pager({ page, noun, onPage, onSize, label }: { page: Page; noun: [string, string, string]; onPage: (n: number) => void; onSize?: (size: number) => void; label: string }) {
  if (page.total <= PAGE_SIZES[0]) {
    return null;
  }
  const go = (n: number) => () => {
    onPage(n);
  };
  return (
    <nav className="pager" aria-label={label}>
      <p className="pager__range" aria-live="polite">
        {page.total === 0 ? 0 : page.from + 1}-{page.to} из {page.total} {plural(page.total, ...noun)}
      </p>
      {page.pages > 1 ? (
        <span className="pager__pages">
          <button type="button" className="pager__btn" disabled={page.page <= 1} onClick={go(page.page - 1)} aria-label="Предыдущая страница">
            <Icon name="chevron" size={16} className="pager__back" />
          </button>
          {pageNumbers(page.page, page.pages).map((n, i) =>
            n === null ? (
              <span key={`gap${String(i)}`} className="pager__gap" aria-hidden="true">
                ...
              </span>
            ) : (
              <button key={n} type="button" className="pager__btn" data-page={n} aria-current={n === page.page ? 'page' : undefined} aria-label={`Страница ${String(n)}`} onClick={go(n)}>
                {n}
              </button>
            ),
          )}
          <button type="button" className="pager__btn" disabled={page.page >= page.pages} onClick={go(page.page + 1)} aria-label="Следующая страница">
            <Icon name="chevron" size={16} />
          </button>
        </span>
      ) : null}
      {onSize ? (
        <FilterSelect
          label="На странице"
          value={String(page.size)}
          onChange={(v) => {
            onSize(Number(v));
          }}
          options={PAGE_SIZES.map((n) => ({ value: String(n), label: String(n) }))}
        />
      ) : null}
    </nav>
  );
}

/**
 * Подвал списка с «Показать ещё»: сколько показано из total (noun - формы
 * после «из», как у Pager) и кнопка,
 * добавляющая step строк. Пока показано всё, кнопки нет; весь список
 * помещается сразу - подвала нет.
 */
export function ShowMore({ shown, total, step, onMore, noun }: { shown: number; total: number; step: number; onMore: () => void; noun: [string, string, string] }) {
  if (total <= step) {
    return null;
  }
  return (
    <div className="table-foot">
      <p className="caption" aria-live="polite">
        Показано {shown} из {total} {plural(total, ...noun)}
      </p>
      {total > shown ? (
        <button type="button" className="btn btn--outline btn--sm" onClick={onMore}>
          Показать ещё {Math.min(step, total - shown)}
        </button>
      ) : null}
    </div>
  );
}

/** Состояние загрузки с текстом text; объявляется экранным диктором. */
export function Loading({ text = 'Загружаем данные' }: { text?: string }) {
  return (
    <div className="state state--loading" role="status" aria-live="polite">
      <span className="spinner" aria-hidden="true" />
      <span>{text}...</span>
    </div>
  );
}

/** Пустой результат: заголовок и пояснение. */
export function Empty({ title, text, icon = 'dot' }: { title: string; text?: string; icon?: IconName }) {
  return (
    <div className="state state--empty">
      <Icon name={icon} size={28} />
      <p className="state__title">{title}</p>
      {text ? <p className="state__text">{text}</p> : null}
    </div>
  );
}

/** Ошибка загрузки error с кнопкой повтора onRetry и, для отозванного ключа, кнопкой входа onSignOut. */
export function ErrorState({ error, onRetry, onSignOut }: { error: unknown; onRetry?: () => void; onSignOut?: () => void }) {
  const kind = error instanceof ApiError ? error.kind : 'server';
  if (kind === 'forbidden') {
    return <NoAccess onSignOut={onSignOut} />;
  }
  return (
    <div className="state state--error" role="alert">
      <Icon name={kind === 'offline' ? 'offline' : 'alert'} size={28} />
      <p className="state__title">{kind === 'offline' ? 'Нет сети' : 'Не удалось загрузить данные'}</p>
      <p className="state__text">{errorMessage(error)}</p>
      <div className="state__actions">
        {kind === 'unauthenticated' && onSignOut ? (
          <button type="button" className="btn btn--primary" onClick={onSignOut}>
            Войти заново
          </button>
        ) : null}
        {onRetry && kind !== 'unauthenticated' ? (
          <button type="button" className="btn btn--outline" onClick={onRetry}>
            <Icon name="refresh" size={18} />
            Повторить
          </button>
        ) : null}
      </div>
    </div>
  );
}

/** Нет доступа: роль ключа не позволяет читать рейсы и ТС. */
export function NoAccess({ onSignOut }: { onSignOut?: (() => void) | undefined }) {
  return (
    <div className="state state--error" role="alert">
      <Icon name="key" size={28} />
      <p className="state__title">Нет доступа</p>
      <p className="state__text">Ключ принят, но его роль не позволяет просматривать рейсы и ТС. Нужен ключ диспетчера, руководителя или инженера данных.</p>
      {onSignOut ? (
        <div className="state__actions">
          <button type="button" className="btn btn--primary" onClick={onSignOut}>
            Войти с другим ключом
          </button>
        </div>
      ) : null}
    </div>
  );
}

/** Заголовок страницы с подзаголовком и необязательным блоком справа. */
export function PageHeader({ title, subtitle, aside }: { title: ReactNode; subtitle?: ReactNode; aside?: ReactNode }) {
  return (
    <header className="page-head">
      <div className="page-head__text">
        <h1 className="page-head__title">{title}</h1>
        {subtitle ? <p className="page-head__subtitle">{subtitle}</p> : null}
      </div>
      {aside ? <div className="page-head__aside">{aside}</div> : null}
    </header>
  );
}

/**
 * Модальный диалог на элементе dialog: фокус удерживается внутри, Esc и
 * кнопка закрытия вызывают onClose, после закрытия фокус возвращается к
 * элементу, который открыл диалог. wide - широкий диалог для таблиц,
 * sheet - на телефоне панель у нижнего края экрана (меню «Ещё»). Пока
 * диалог открыт, всплывающие уведомления показываются внутри него:
 * страница под ним недоступна.
 */
export function Dialog({ open, title, onClose, children, wide = false, sheet = false }: { open: boolean; title: string; onClose: () => void; children: ReactNode; wide?: boolean; sheet?: boolean }) {
  const ref = useRef<HTMLDialogElement | null>(null);
  const opener = useRef<Element | null>(null);
  const titleId = useId();
  const layer = useToastLayer(open);
  useEffect(() => {
    const d = ref.current;
    if (!d) {
      return;
    }
    if (open && !d.open) {
      opener.current = document.activeElement;
      d.showModal();
    }
    if (!open && d.open) {
      d.close();
    }
  }, [open]);
  useEffect(() => {
    const d = ref.current;
    return () => {
      if (d?.open) {
        d.close();
      }
    };
  }, []);
  return (
    <dialog
      ref={ref}
      className={`dialog ${wide ? 'dialog--wide' : ''} ${sheet ? 'dialog--sheet' : ''}`}
      aria-labelledby={titleId}
      onCancel={(e) => {
        e.preventDefault();
        onClose();
      }}
      onClose={() => {
        const el = opener.current;
        if (el instanceof HTMLElement) {
          el.focus();
        }
      }}
    >
      <div className="dialog__head">
        <h2 className="dialog__title" id={titleId}>
          {title}
        </h2>
        <button type="button" className="icon-btn icon-btn--ghost" aria-label="Закрыть" onClick={onClose}>
          <Icon name="cross" />
        </button>
      </div>
      {open ? children : null}
      {open ? <ToastViewport layer={layer} /> : null}
    </dialog>
  );
}
