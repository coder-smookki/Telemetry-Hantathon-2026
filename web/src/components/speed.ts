/**
 * Расчёт эффекта «скоростной смены цифр» для SpeedText: текст делится на
 * числовые и прочие части, у нового текста отмечаются цифры, которые
 * изменились, с прежней цифрой, направлением (рост или снижение) и
 * задержкой каждой цифры. Анимация возможна только когда подписи и
 * единицы вокруг чисел не изменились («42 мс» -> «57 мс»); смена слов
 * («нет связи» -> «42 мс») показывается сразу. Модуль не трогает DOM.
 */

/** Часть текста: число (цифры с разделителями разрядов и дробной частью) или остальной текст. */
export interface SpeedRun {
  num: boolean;
  text: string;
}

/** Цифра, которая сменяется с анимацией: номер ячейки числа, прежний знак (пусто - цифры не было) и задержка, мс. */
export interface SpeedMark {
  cell: number;
  prev: string;
  delayMs: number;
}

/** План анимации: направление движения и сменяемые цифры; totalMs - когда закончится последняя. */
export interface SpeedPlan {
  dir: 'up' | 'down';
  marks: SpeedMark[];
  totalMs: number;
}

/** Длительность движения одной цифры (уход старой и приход новой), мс. */
export const SPEED_DIGIT_MS = 460;

/** Шаг задержки между соседними сменяемыми цифрами, мс. */
export const SPEED_STAGGER_MS = 45;

/** Наибольший общий разброс задержек, чтобы вся смена укладывалась в SPEED_MAX_MS. */
const SPEED_SPREAD_MS = 120;

/** Наибольшая длительность смены числа; обновления чаще этого показываются без анимации, мс. */
export const SPEED_MAX_MS = SPEED_DIGIT_MS + SPEED_SPREAD_MS;

/** Число: цифры, разряды через неразрывный или узкий пробел, дробная часть через запятую или точку. */
const NUMBER = /\d+(?:[\u00a0\u202f]\d{3})*(?:[.,]\d+)?/g;

/** Знак - цифра. */
function isDigit(ch: string | undefined): boolean {
  return ch !== undefined && ch >= '0' && ch <= '9';
}

/** Текст по частям: числа и текст между ними, в порядке следования; пустой текст - пустой список. */
export function speedRuns(text: string): SpeedRun[] {
  const runs: SpeedRun[] = [];
  let at = 0;
  for (const m of text.matchAll(NUMBER)) {
    if (m.index > at) {
      runs.push({ num: false, text: text.slice(at, m.index) });
    }
    runs.push({ num: true, text: m[0] });
    at = m.index + m[0].length;
  }
  if (at < text.length) {
    runs.push({ num: false, text: text.slice(at) });
  }
  return runs;
}

/** Значение числовой части («1 234,5» -> 1234.5). */
function runValue(run: string): number {
  return Number(run.replace(/[\u00a0\u202f]/g, '').replace(',', '.'));
}

/**
 * План смены prev -> next или null, если анимировать нечего: тексты равны,
 * изменились подписи, единицы или число частей, либо изменились только
 * разделители. Цифры сравниваются с выравниванием по правому краю числа
 * (9 -> 10: «0» сменяет «9», «1» появляется на пустом месте). Направление -
 * по первому изменившемуся числу; задержки идут слева направо.
 */
export function speedPlan(prev: string, next: string): SpeedPlan | null {
  if (prev === next) {
    return null;
  }
  const a = speedRuns(prev);
  const b = speedRuns(next);
  const sameFrame = a.length === b.length && a.every((r, i) => r.num === b[i]?.num && (r.num || r.text === b[i].text));
  if (!sameFrame) {
    return null;
  }
  const changed: { cell: number; prev: string }[] = [];
  let dir: 'up' | 'down' | null = null;
  let cell = 0;
  for (const [i, run] of b.entries()) {
    if (!run.num) {
      continue;
    }
    const before = a[i]?.text ?? '';
    const old = Array.from(before);
    const cur = Array.from(run.text);
    const shift = old.length - cur.length;
    for (const [j, ch] of cur.entries()) {
      const was = old[j + shift] ?? '';
      if (ch !== was && isDigit(ch) && (was === '' || isDigit(was))) {
        changed.push({ cell: cell + j, prev: was });
      }
    }
    if (dir === null && before !== run.text) {
      dir = runValue(run.text) < runValue(before) ? 'down' : 'up';
    }
    cell += cur.length;
  }
  if (changed.length === 0 || dir === null) {
    return null;
  }
  const step = changed.length > 1 ? Math.min(SPEED_STAGGER_MS, SPEED_SPREAD_MS / (changed.length - 1)) : 0;
  const marks = changed.map((c, k) => ({ ...c, delayMs: Math.round(k * step) }));
  return { dir, marks, totalMs: SPEED_DIGIT_MS + (marks[marks.length - 1]?.delayMs ?? 0) };
}

/** Условия показа анимации: предыдущая смена (мс, null - смен не было), текущий момент, сокращение движения и скрытая вкладка. */
export interface SpeedGate {
  lastChangeAt: number | null;
  now: number;
  reducedMotion: boolean;
  hidden: boolean;
}

/**
 * Анимацию можно показать: движение не отключено в системе, вкладка
 * видна и с прошлой смены прошло не меньше SPEED_MAX_MS - частые
 * обновления меняют число сразу, без мельтешения.
 */
export function speedAllowed(g: SpeedGate): boolean {
  if (g.reducedMotion || g.hidden) {
    return false;
  }
  return g.lastChangeAt === null || g.now - g.lastChangeAt >= SPEED_MAX_MS;
}

/**
 * Ключ смены для значений с дробной частью: числа округлены до целых
 * («4,2 мс» и «4,4 мс» дают «4 мс»). С ним анимация задержки идёт только
 * при смене округлённого значения, а не от каждого колебания десятых.
 */
export function roundedKey(text: string): string {
  return text.replace(NUMBER, (m) => String(Math.round(runValue(m))));
}
