/**
 * Число со «скоростной» сменой цифр: при обновлении значения каждая
 * изменившаяся цифра уходит в сторону с размытием и наклоном, новая
 * приходит с другой стороны (рост - справа налево, снижение - слева
 * направо), цифры сменяются по очереди с небольшим шагом. Подписи и
 * единицы рядом с числом не двигаются, ширина не скачет (табличные
 * цифры). Первая отрисовка, частые обновления (чаще SPEED_MAX_MS),
 * скрытая вкладка и системная настройка «уменьшить движение» дают
 * мгновенную смену. В тексте элемента всегда только итоговое значение:
 * прежняя цифра рисуется псевдоэлементом без текста для чтения с экрана,
 * aria-live выключен.
 */
import { useEffect, useLayoutEffect, useRef } from 'react';
import { speedAllowed, speedPlan, speedRuns } from './speed';

/** Свойства SpeedText. */
export interface SpeedTextProps {
  /** Показываемый текст: число с подписью или единицей («42 мс», «3/4», «12»). */
  text: string;
  /** Анимация идёт только при смене этого ключа (по умолчанию - сам текст); например, округлённое значение задержки. */
  motionKey?: string;
  className?: string;
}

/** Классы ячейки цифры на время анимации. */
const RUN_CLASSES = ['spd__c--run', 'spd__c--up', 'spd__c--down'];

/** Системная настройка «уменьшить движение» включена. */
function reducedMotion(): boolean {
  return typeof window.matchMedia === 'function' && window.matchMedia('(prefers-reduced-motion: reduce)').matches;
}

/** Снимает с ячеек числа отметки анимации. */
function clearMarks(root: HTMLElement): void {
  for (const el of root.querySelectorAll<HTMLElement>('.spd__c--run')) {
    el.classList.remove(...RUN_CLASSES);
    delete el.dataset.prev;
    el.style.removeProperty('--spd-delay');
  }
}

/** Части текста для отрисовки: у числа - его знаки со сквозным номером ячейки, как в SpeedPlan. */
function speedCells(text: string): { text: string; cells: { at: number; ch: string }[] | null }[] {
  let at = 0;
  return speedRuns(text).map((run) => {
    if (!run.num) {
      return { text: run.text, cells: null };
    }
    const cells = Array.from(run.text).map((ch, j) => ({ at: at + j, ch }));
    at += cells.length;
    return { text: run.text, cells };
  });
}

/** Текст со «скоростной» сменой цифр; см. описание модуля. */
export function SpeedText({ text, motionKey, className }: SpeedTextProps) {
  const root = useRef<HTMLSpanElement | null>(null);
  const shown = useRef({ text, key: motionKey ?? text });
  const lastChangeAt = useRef<number | null>(null);
  const timer = useRef<number | undefined>(undefined);
  const key = motionKey ?? text;
  useLayoutEffect(() => {
    const before = shown.current;
    if (before.text === text) {
      return;
    }
    shown.current = { text, key };
    const el = root.current;
    if (!el) {
      return;
    }
    const now = performance.now();
    const allowed = key !== before.key && speedAllowed({ lastChangeAt: lastChangeAt.current, now, reducedMotion: reducedMotion(), hidden: document.visibilityState === 'hidden' });
    lastChangeAt.current = now;
    window.clearTimeout(timer.current);
    clearMarks(el);
    const plan = allowed ? speedPlan(before.text, text) : null;
    if (!plan) {
      return;
    }
    const cells = el.querySelectorAll<HTMLElement>('.spd__c');
    el.getBoundingClientRect();
    for (const m of plan.marks) {
      const c = cells[m.cell];
      if (!c) {
        continue;
      }
      c.dataset.prev = m.prev;
      c.style.setProperty('--spd-delay', `${String(m.delayMs)}ms`);
      c.classList.add('spd__c--run', `spd__c--${plan.dir}`);
    }
    timer.current = window.setTimeout(() => {
      clearMarks(el);
    }, plan.totalMs + 40);
  }, [text, key]);
  useEffect(
    () => () => {
      window.clearTimeout(timer.current);
    },
    [],
  );
  return (
    <span ref={root} className={className ? `spd ${className}` : 'spd'} aria-live="off">
      {speedCells(text).map((run, i) =>
        run.cells ? (
          <span key={i} className="spd__n">
            {run.cells.map((c) => (
              <span key={c.at} className="spd__c">
                <span className="spd__g">{c.ch}</span>
              </span>
            ))}
          </span>
        ) : (
          <span key={i} className="spd__t">
            {run.text}
          </span>
        ),
      )}
    </span>
  );
}

/** Свойства SpeedNumber. */
export interface SpeedNumberProps {
  value: number;
  /** Запись числа (по умолчанию String); подписи и единицы в записи не анимируются. */
  format?: (value: number) => string;
  className?: string;
}

/** Число со «скоростной» сменой цифр: `<SpeedNumber value={n} format={(v) => `${v} %`} />`. */
export function SpeedNumber({ value, format = String, className }: SpeedNumberProps) {
  return <SpeedText text={format(value)} className={className} />;
}
