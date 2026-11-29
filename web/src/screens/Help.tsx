/**
 * Раздел «Помощь»: вступление с плитками быстрого старта, липкое оглавление
 * с подсветкой текущего раздела и карточки разделов. В карточке шаги стоят
 * рядом со снимком экрана, номера меток на снимке совпадают с номерами шагов;
 * где снимок не подходит, нарисована схема. На телефоне разделы сворачиваются.
 * Доступен всем ролям.
 */
import { useEffect, useState, type CSSProperties, type MouseEvent, type ReactNode } from 'react';
import { Icon } from '../components/Icon';
import { PageHeader } from '../components/ui';
import { PHONE_QUERY, useMediaQuery } from '../app/useMediaQuery';
import { HELP_LATENCY, HELP_ROLES, HELP_ROLE_ROWS, HELP_SECTIONS, HELP_TILES, splitFaq, type HelpSection, type HelpShot } from './helpContent';

/** Якорь раздела помощи по его коду. */
export function helpAnchor(id: string): string {
  return `help-${id}`;
}

/** Прокручивает к разделу без смены hash-маршрута, раскрывает свёрнутый раздел и переводит на него фокус. */
function jump(e: MouseEvent<HTMLAnchorElement>, id: string) {
  e.preventDefault();
  const el = document.getElementById(helpAnchor(id));
  if (el instanceof HTMLDetailsElement) {
    el.open = true;
  }
  el?.scrollIntoView({ block: 'start' });
  el?.focus({ preventScroll: true });
}

/** Код раздела, который сейчас в верхней части окна; null до первой прокрутки или без IntersectionObserver. */
function useActiveSection(): string | null {
  const [active, setActive] = useState<string | null>(null);
  useEffect(() => {
    if (typeof IntersectionObserver !== 'function') {
      return undefined;
    }
    const visible = new Map<string, number>();
    const io = new IntersectionObserver(
      (entries) => {
        for (const en of entries) {
          const id = en.target.id.replace(/^help-/, '');
          if (en.isIntersecting) {
            visible.set(id, en.boundingClientRect.top);
          } else {
            visible.delete(id);
          }
        }
        const first = HELP_SECTIONS.find((s) => visible.has(s.id));
        if (first) {
          setActive(first.id);
        }
      },
      { rootMargin: '-10% 0px -55% 0px' },
    );
    for (const s of HELP_SECTIONS) {
      const el = document.getElementById(helpAnchor(s.id));
      if (el) {
        io.observe(el);
      }
    }
    return () => {
      io.disconnect();
    };
  }, []);
  return active;
}

/** Снимок экрана с метками шагов; метки скрыты от чтения с экрана, текст шагов рядом. */
function Shot({ shot }: { shot: HelpShot }) {
  return (
    <figure className={`help-shot ${shot.phone ? 'help-shot--phone' : ''}`}>
      <div className="help-shot__frame">
        <img className="help-shot__img" src={shot.src} width={shot.width} height={shot.height} alt={shot.alt} loading="lazy" decoding="async" />
        {shot.marks.map((m) => (
          <span key={m.n} className="help-shot__mark" aria-hidden="true" style={{ '--x': `${String(m.x)}%`, '--y': `${String(m.y)}%` } as CSSProperties}>
            {m.n}
          </span>
        ))}
      </div>
    </figure>
  );
}

/** Схема формулы вердикта (A ИЛИ B) И C с итогами «Зачёт» и «Незачёт». */
function Formula() {
  return (
    <figure className="help-formula">
      <svg viewBox="0 0 620 230" role="img" aria-labelledby="help-formula-title">
        <title id="help-formula-title">Формула вердикта: (A ИЛИ B) И C. Рейс зачтён, если выполнен A или B и одновременно выполнен C</title>
        <rect className="hf-group" x="10" y="20" width="290" height="150" rx="22" />
        <text className="hf-cap" x="155" y="44" textAnchor="middle">
          хотя бы одно
        </text>
        <rect className="hf-box" x="30" y="60" width="100" height="90" rx="18" />
        <text className="hf-letter" x="80" y="104" textAnchor="middle">
          A
        </text>
        <text className="hf-sub" x="80" y="130" textAnchor="middle">
          пункты
        </text>
        <text className="hf-op" x="155" y="110" textAnchor="middle">
          ИЛИ
        </text>
        <rect className="hf-box" x="180" y="60" width="100" height="90" rx="18" />
        <text className="hf-letter" x="230" y="104" textAnchor="middle">
          B
        </text>
        <text className="hf-sub" x="230" y="130" textAnchor="middle">
          остановки
        </text>
        <text className="hf-op hf-op--and" x="330" y="112" textAnchor="middle">
          И
        </text>
        <rect className="hf-box hf-box--c" x="360" y="60" width="100" height="90" rx="18" />
        <text className="hf-letter" x="410" y="104" textAnchor="middle">
          C
        </text>
        <text className="hf-sub" x="410" y="130" textAnchor="middle">
          без схода
        </text>
        <path className="hf-line" d="M462 105 H490 M490 70 V140 M490 70 H508 M490 140 H508" />
        <rect className="hf-pass" x="510" y="52" width="92" height="36" rx="18" />
        <text className="hf-res hf-res--pass" x="556" y="75" textAnchor="middle">
          Зачёт
        </text>
        <rect className="hf-fail" x="510" y="122" width="92" height="36" rx="18" />
        <text className="hf-res hf-res--fail" x="556" y="145" textAnchor="middle">
          Незачёт
        </text>
        <text className="hf-cap" x="556" y="42" textAnchor="middle">
          всё выполнено
        </text>
        <text className="hf-cap" x="556" y="178" textAnchor="middle">
          иначе
        </text>
        <text className="hf-note" x="310" y="214" textAnchor="middle">
          Объезд и сход дальше порога нарушают C, даже если A и B выполнены
        </text>
      </svg>
    </figure>
  );
}

/** Таблица ролей: что доступно руководителю, диспетчеру и инженеру данных. */
function Roles() {
  return (
    <div className="help-roles" role="region" aria-label="Что доступно ролям" tabIndex={0}>
      <table className="help-roles__table">
        <caption className="sr-only">Что доступно каждой роли</caption>
        <thead>
          <tr>
            <th scope="col">Возможность</th>
            {HELP_ROLES.map((r) => (
              <th key={r} scope="col">
                {r}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {HELP_ROLE_ROWS.map((row) => (
            <tr key={row.label}>
              <th scope="row">{row.label}</th>
              {row.allowed.map((ok, i) => (
                <td key={HELP_ROLES[i]}>
                  <span className={`help-roles__mark ${ok ? 'help-roles__mark--yes' : ''}`}>
                    <Icon name={ok ? 'check' : 'minus'} size={16} />
                    <span className="sr-only">{ok ? 'есть' : 'нет'}</span>
                  </span>
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

/** Цвета столбиков задержки с правилами. */
function Latency() {
  return (
    <ul className="help-latency" aria-label="Цвета столбиков задержки">
      {HELP_LATENCY.map((l) => (
        <li key={l.tone} className="help-latency__item">
          <span className={`help-latency__bar help-latency__bar--${l.tone}`} aria-hidden="true" />
          <span>
            <strong>{l.label}</strong>
            <span className="caption">{l.rule}</span>
          </span>
        </li>
      ))}
    </ul>
  );
}

/** Частые вопросы: вопрос и ответ в отдельной карточке. */
function Faq({ items }: { items: readonly string[] }) {
  return (
    <ul className="help-faq">
      {items.map((t) => {
        const { q, a } = splitFaq(t);
        return (
          <li key={t} className="help-faq__item">
            <span className="help-faq__icon" aria-hidden="true">
              <Icon name="question" size={18} />
            </span>
            <span>
              <strong className="help-faq__q">{q}</strong>
              <span className="help-faq__a">{a}</span>
            </span>
          </li>
        );
      })}
    </ul>
  );
}

/** Шаги раздела; номер шага совпадает с меткой на снимке. */
function Steps({ steps, marked }: { steps: readonly string[]; marked: ReadonlySet<number> }) {
  return (
    <ol className="help-steps">
      {steps.map((t, i) => (
        <li key={t} className="help-steps__item">
          <span className={`help-steps__num ${marked.has(i + 1) ? 'help-steps__num--marked' : ''}`} aria-hidden="true">
            {i + 1}
          </span>
          <span>{t}</span>
        </li>
      ))}
    </ol>
  );
}

/** Содержимое карточки раздела: текст, шаги, метки состояний, заметки и картинка. */
function SectionBody({ s }: { s: HelpSection }) {
  const marked = new Set((s.shot?.marks ?? []).map((m) => m.n));
  const visual: ReactNode = s.shot ? <Shot shot={s.shot} /> : s.diagram === 'formula' ? <Formula /> : s.diagram === 'roles' ? <Roles /> : null;
  const text = (
    <div className="help-sec__text">
      <p className="help-sec__intro">{s.intro}</p>
      {s.chips ? (
        <ul className="help-chips" aria-label="Метки">
          {s.chips.map((c) => (
            <li key={c.label} className={`chip chip--${c.tone} chip--sm`}>
              {c.label}
            </li>
          ))}
        </ul>
      ) : null}
      {s.steps && s.diagram !== 'faq' ? <Steps steps={s.steps} marked={marked} /> : null}
      {s.diagram === 'latency' ? <Latency /> : null}
      {s.notes ? (
        <ul className="help-notes">
          {s.notes.map((t) => (
            <li key={t}>
              <Icon name="info" size={16} />
              <span>{t}</span>
            </li>
          ))}
        </ul>
      ) : null}
    </div>
  );
  return (
    <div className={`help-sec__body ${visual ? 'help-sec__body--split' : ''} ${s.shot?.phone ? 'help-sec__body--phone' : ''}`}>
      {text}
      {visual ? <div className="help-sec__visual">{visual}</div> : null}
      {s.diagram === 'faq' && s.steps ? <Faq items={s.steps} /> : null}
    </div>
  );
}

/** Заголовок карточки раздела со значком. */
function SectionTitle({ s }: { s: HelpSection }) {
  return (
    <h2 className="help-sec__title" id={`${helpAnchor(s.id)}-title`}>
      <span className="help-sec__icon" aria-hidden="true">
        <Icon name={s.icon} size={20} />
      </span>
      {s.title}
    </h2>
  );
}

/** Экран помощи. */
export function HelpScreen() {
  const phone = useMediaQuery(PHONE_QUERY);
  const active = useActiveSection();
  return (
    <>
      <PageHeader title="Помощь" subtitle="Где что находится и как выполнить каждую задачу" />
      <section className="help-hero card" aria-labelledby="help-hero-title">
        <div className="help-hero__lead">
          <h2 className="help-hero__title" id="help-hero-title">
            С чего начать
          </h2>
          <p className="help-hero__text">Выберите задачу или раздел. На снимках цифры показывают, куда нажимать, в том же порядке, что и шаги рядом.</p>
        </div>
        <ul className="help-tiles">
          {HELP_TILES.map((t) => (
            <li key={t.target}>
              <a
                className="help-tile"
                href={`#${helpAnchor(t.target)}`}
                onClick={(e) => {
                  jump(e, t.target);
                }}
              >
                <span className="help-tile__icon" aria-hidden="true">
                  <Icon name={t.icon} size={22} />
                </span>
                <span className="help-tile__title">{t.title}</span>
                <span className="help-tile__line">{t.line}</span>
              </a>
            </li>
          ))}
        </ul>
      </section>
      <div className="help">
        <nav className="help__toc" aria-label="Оглавление помощи">
          <h2 className="help__toc-title">Оглавление</h2>
          <ol className="help__toc-list">
            {HELP_SECTIONS.map((s) => (
              <li key={s.id}>
                <a
                  href={`#${helpAnchor(s.id)}`}
                  aria-current={active === s.id ? 'true' : undefined}
                  onClick={(e) => {
                    jump(e, s.id);
                  }}
                >
                  <Icon name={s.icon} size={16} />
                  <span>{s.title}</span>
                </a>
              </li>
            ))}
          </ol>
        </nav>
        <div className="help__body">
          {HELP_SECTIONS.map((s) =>
            phone ? (
              <details key={s.id} className="card help-sec help-sec--fold" id={helpAnchor(s.id)} tabIndex={-1}>
                <summary className="help-sec__summary">
                  <SectionTitle s={s} />
                  <Icon name="chevron-down" size={20} className="help-sec__chevron" />
                </summary>
                <SectionBody s={s} />
              </details>
            ) : (
              <section key={s.id} className="card help-sec" id={helpAnchor(s.id)} tabIndex={-1} aria-labelledby={`${helpAnchor(s.id)}-title`}>
                <SectionTitle s={s} />
                <SectionBody s={s} />
              </section>
            ),
          )}
        </div>
      </div>
    </>
  );
}
