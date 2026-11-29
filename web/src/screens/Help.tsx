/**
 * Раздел «Помощь»: оглавление со ссылками на разделы и карточки разделов
 * с вступлением, шагами и заметками. Доступен всем ролям.
 */
import type { MouseEvent } from 'react';
import { PageHeader } from '../components/ui';
import { HELP_SECTIONS } from './helpContent';

/** Якорь раздела помощи по его коду. */
export function helpAnchor(id: string): string {
  return `help-${id}`;
}

/** Прокручивает к разделу без смены hash-маршрута и переводит на него фокус. */
function jump(e: MouseEvent<HTMLAnchorElement>, id: string) {
  e.preventDefault();
  const el = document.getElementById(helpAnchor(id));
  el?.scrollIntoView({ block: 'start' });
  el?.focus({ preventScroll: true });
}

/** Экран помощи. */
export function HelpScreen() {
  return (
    <>
      <PageHeader title="Помощь" subtitle="Где что находится и как выполнить каждую задачу" />
      <div className="help">
        <nav className="help__toc card" aria-label="Оглавление помощи">
          <h2 className="card__title">Оглавление</h2>
          <ol className="help__toc-list">
            {HELP_SECTIONS.map((s) => (
              <li key={s.id}>
                <a
                  href={`#${helpAnchor(s.id)}`}
                  onClick={(e) => {
                    jump(e, s.id);
                  }}
                >
                  {s.title}
                </a>
              </li>
            ))}
          </ol>
        </nav>
        <div className="help__body stack">
          {HELP_SECTIONS.map((s) => (
            <section key={s.id} className="card help__section" id={helpAnchor(s.id)} tabIndex={-1} aria-labelledby={`${helpAnchor(s.id)}-title`}>
              <h2 className="card__title" id={`${helpAnchor(s.id)}-title`}>
                {s.title}
              </h2>
              <p className="prose">{s.intro}</p>
              {s.steps ? (
                <ol className="help__steps">
                  {s.steps.map((t) => (
                    <li key={t}>{t}</li>
                  ))}
                </ol>
              ) : null}
              {s.notes ? (
                <ul className="help__notes">
                  {s.notes.map((t) => (
                    <li key={t} className="caption">
                      {t}
                    </li>
                  ))}
                </ul>
              ) : null}
            </section>
          ))}
        </div>
      </div>
    </>
  );
}
