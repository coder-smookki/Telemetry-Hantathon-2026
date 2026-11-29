/**
 * Воспроизводимый генератор случайных чисел демо-парка (mulberry32): одно
 * и то же зерно даёт один и тот же парк, расписание и события.
 */

/** Случайный генератор со значениями в [0, 1). */
export type Rng = () => number;

/** Генератор с зерном seed. */
export function makeRng(seed: number): Rng {
  let a = seed >>> 0;
  return () => {
    a = (a + 0x6d2b79f5) >>> 0;
    let t = a;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

/** Равномерное число в [min, max). */
export function uniform(r: Rng, min: number, max: number): number {
  return min + (max - min) * r();
}

/** Целое число в [min, max]. */
export function int(r: Rng, min: number, max: number): number {
  return Math.floor(uniform(r, min, max + 1));
}

/** Нормальное число со средним 0 и СКО 1 (преобразование Бокса - Мюллера). */
export function gauss(r: Rng): number {
  const u = Math.max(1e-12, r());
  return Math.sqrt(-2 * Math.log(u)) * Math.cos(2 * Math.PI * r());
}

/** Событие с вероятностью pct процентов. */
export function chance(r: Rng, pct: number): boolean {
  return r() * 100 < pct;
}

/** Зерно, производное от базового seed и номера n. */
export function derive(seed: number, n: number): number {
  return (Math.imul(seed ^ 0x9e3779b9, 0x85ebca6b) + Math.imul(n + 1, 0xc2b2ae35)) >>> 0;
}
