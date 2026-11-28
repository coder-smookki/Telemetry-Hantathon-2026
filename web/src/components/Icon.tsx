/**
 * Набор значков интерфейса (линейные SVG 24x24). Значки декоративные и
 * скрыты от экранного диктора: смысл всегда передаётся текстом рядом.
 */
import type { Glyph } from '../domain/verdict';

/** Имя значка. */
export type IconName =
  | Glyph
  | 'overview'
  | 'trips'
  | 'events'
  | 'board'
  | 'back'
  | 'chevron'
  | 'logout'
  | 'offline'
  | 'refresh'
  | 'bus'
  | 'signal'
  | 'key';

/** Контуры значков. */
const PATHS: Record<IconName, string> = {
  check: 'M5 12.5l4.5 4.5L19 7.5',
  cross: 'M6.5 6.5l11 11M17.5 6.5l-11 11',
  question: 'M9.2 9.2a2.9 2.9 0 1 1 4.3 2.6c-.9.5-1.5 1.1-1.5 2.2M12 17.6v.2',
  clock: 'M12 7v5l3 2M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0z',
  dot: 'M12 15a3 3 0 1 0 0-6 3 3 0 0 0 0 6z',
  minus: 'M6 12h12',
  alert: 'M12 8.5v4.5M12 16.4v.2M10.3 3.9L2.6 17.5A2 2 0 0 0 4.3 20.5h15.4a2 2 0 0 0 1.7-3L13.7 3.9a2 2 0 0 0-3.4 0z',
  overview: 'M4 5.5A1.5 1.5 0 0 1 5.5 4h13A1.5 1.5 0 0 1 20 5.5v9a1.5 1.5 0 0 1-1.5 1.5h-13A1.5 1.5 0 0 1 4 14.5zM8 20h8',
  trips: 'M6 7a2 2 0 1 0 0-4 2 2 0 0 0 0 4zM18 21a2 2 0 1 0 0-4 2 2 0 0 0 0 4zM8 5h8.5a3.5 3.5 0 0 1 0 7h-9a3.5 3.5 0 0 0 0 7H16',
  events: 'M6 16V11a6 6 0 1 1 12 0v5l1.5 2h-15zM10 20.5a2 2 0 0 0 4 0',
  board: 'M3 4.5h18v12H3zM8 20.5h8M12 16.5v4',
  back: 'M19 12H5M11 6l-6 6 6 6',
  chevron: 'M9 6l6 6-6 6',
  logout: 'M15 4h3a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2h-3M10 16l4-4-4-4M14 12H4',
  offline: 'M3 3l18 18M8.5 16.4a5 5 0 0 1 7 0M5 12.9a10 10 0 0 1 5-2.7M19 12.9a10 10 0 0 0-2.4-1.7M2 9.3a15 15 0 0 1 4.2-2.6M22 9.3A15 15 0 0 0 11 5.1M12 20h.01',
  refresh: 'M20 11a8 8 0 1 0-2.3 5.7M20 4v7h-7',
  bus: 'M6 17V6a3 3 0 0 1 3-3h6a3 3 0 0 1 3 3v11M6 17h12M6 17v2.5M18 17v2.5M6 11h12M9 14h.01M15 14h.01',
  signal: 'M5 19a9 9 0 0 1 14 0M8.5 15.5a5 5 0 0 1 7 0M12 12h.01',
  key: 'M15.5 7.5a3 3 0 1 1-4.2 4.2L4 19v2h3v-2h2v-2h2l1.3-1.3a3 3 0 0 1 3.2-8.2z',
};

/** Значок name размером size пикселей; скрыт от вспомогательных технологий. */
export function Icon({ name, size = 20, className }: { name: IconName; size?: number; className?: string }) {
  return (
    <svg className={className} width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={1.8} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" focusable="false">
      <path d={PATHS[name]} />
    </svg>
  );
}
