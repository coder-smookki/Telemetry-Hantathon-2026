/**
 * Значки интерфейса. Основной набор - значки TL2 дизайн-системы (coolicons,
 * файлы SVG в assets/tl2): файл служит маской, а цвет берётся из текущего
 * цвета текста, поэтому один значок работает на светлом и тёмном фоне и в
 * режиме высокой контрастности. Служебные значки, которых нет в наборе
 * TL2, нарисованы линиями 24x24. Значки декоративные и скрыты от экранного
 * диктора: смысл всегда передаётся текстом рядом.
 */
import arrowLeft from '../assets/tl2/icon-arrow-left.svg';
import arrowRight from '../assets/tl2/icon-arrow-right.svg';
import bell from '../assets/tl2/icon-bell-check.svg';
import bus from '../assets/tl2/icon-bus.svg';
import check from '../assets/tl2/icon-check.svg';
import chevronDown from '../assets/tl2/icon-chevron-down.svg';
import chevronRight from '../assets/tl2/icon-chevron-right.svg';
import circleAlert from '../assets/tl2/icon-circle-alert-24.svg';
import circleCheck from '../assets/tl2/icon-circle-check-24.svg';
import circleHelp from '../assets/tl2/icon-circle-help.svg';
import clock from '../assets/tl2/icon-clock.svg';
import download from '../assets/tl2/icon-download.svg';
import ellipsis from '../assets/tl2/icon-ellipsis.svg';
import fileText from '../assets/tl2/icon-file-text.svg';
import flask from '../assets/tl2/icon-flask.svg';
import history from '../assets/tl2/icon-history.svg';
import layers from '../assets/tl2/icon-layers.svg';
import logout from '../assets/tl2/icon-logout.svg';
import maximize from '../assets/tl2/icon-maximize.svg';
import message from '../assets/tl2/icon-message.svg';
import monitor from '../assets/tl2/icon-monitor-ondark.svg';
import moon from '../assets/tl2/icon-moon.svg';
import pause from '../assets/tl2/icon-pause.svg';
import play from '../assets/tl2/icon-play.svg';
import refresh from '../assets/tl2/icon-refresh.svg';
import route from '../assets/tl2/icon-route.svg';
import satellite from '../assets/tl2/icon-satellite.svg';
import search from '../assets/tl2/icon-search.svg';
import settings from '../assets/tl2/icon-settings.svg';
import shieldCheck from '../assets/tl2/icon-shield-check.svg';
import skipBack from '../assets/tl2/icon-skip-back.svg';
import skipForward from '../assets/tl2/icon-skip-forward.svg';
import sliders from '../assets/tl2/icon-sliders.svg';
import triangle from '../assets/tl2/icon-triangle-warning.svg';
import wifiOff from '../assets/tl2/icon-wifi-off.svg';
import x from '../assets/tl2/icon-x.svg';
import type { Glyph } from '../domain/verdict';

/** Имя значка. */
export type IconName =
  | Glyph
  | 'overview'
  | 'trips'
  | 'events'
  | 'board'
  | 'back'
  | 'forward'
  | 'chevron'
  | 'chevron-down'
  | 'logout'
  | 'offline'
  | 'refresh'
  | 'bus'
  | 'signal'
  | 'locate'
  | 'key'
  | 'bluetooth'
  | 'zone'
  | 'chart'
  | 'list'
  | 'fullscreen'
  | 'contrast'
  | 'phone'
  | 'search'
  | 'user'
  | 'gauge'
  | 'bell'
  | 'settings'
  | 'policy'
  | 'layers'
  | 'more'
  | 'circle-check'
  | 'circle-alert'
  | 'play'
  | 'pause'
  | 'skip-back'
  | 'skip-forward'
  | 'download'
  | 'route'
  | 'sliders'
  | 'demo'
  | 'info';

/** Значки TL2: файл SVG для маски. */
const MASKS: Partial<Record<IconName, string>> = {
  check,
  cross: x,
  question: circleHelp,
  clock,
  alert: triangle,
  overview: monitor,
  trips: bus,
  bus,
  events: triangle,
  back: arrowLeft,
  forward: arrowRight,
  chevron: chevronRight,
  'chevron-down': chevronDown,
  logout,
  offline: wifiOff,
  refresh,
  zone: satellite,
  chart: fileText,
  list: history,
  fullscreen: maximize,
  contrast: moon,
  phone: message,
  search,
  bell,
  settings,
  policy: shieldCheck,
  layers,
  more: ellipsis,
  'circle-check': circleCheck,
  'circle-alert': circleAlert,
  play,
  pause,
  'skip-back': skipBack,
  'skip-forward': skipForward,
  download,
  route,
  sliders,
  demo: flask,
};

/** Линейные значки, которых нет в наборе TL2. */
const PATHS: Partial<Record<IconName, string>> = {
  dot: 'M12 15a3 3 0 1 0 0-6 3 3 0 0 0 0 6z',
  minus: 'M6 12h12',
  board: 'M3 4.5h18v12H3zM8 20.5h8M12 16.5v4',
  signal: 'M8.89 11.49A4.4 4.4 0 0 1 15.11 11.49M5.78 8.38A8.8 8.8 0 0 1 18.22 8.38M11.4 14.6a0.6 0.6 0 1 0 1.2 0 0.6 0.6 0 1 0-1.2 0',
  locate: 'M12 5a7 7 0 1 0 0 14 7 7 0 1 0 0-14M12 2.5V5M12 19v2.5M2.5 12H5M19 12h2.5M11.25 12a0.75 0.75 0 1 0 1.5 0 0.75 0.75 0 1 0-1.5 0',
  key: 'M15.5 7.5a3 3 0 1 1-4.2 4.2L4 19v2h3v-2h2v-2h2l1.3-1.3a3 3 0 0 1 3.2-8.2z',
  bluetooth: 'M7 7.5l10 9-5 4.5V3l5 4.5-10 9',
  user: 'M12 12a4 4 0 1 0 0-8 4 4 0 0 0 0 8zM4.5 20.5a7.5 7.5 0 0 1 15 0',
  gauge: 'M4.2 16.5A9 9 0 1 1 19.8 16.5M12 13l3.5-4.5M12 13h.01',
  info: 'M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18zM12 11v5.5M12 7.5h.01',
};

/** Значок name размером size пикселей; скрыт от вспомогательных технологий. */
export function Icon({ name, size = 20, className = '' }: { name: IconName; size?: number; className?: string }) {
  const mask = MASKS[name];
  if (mask) {
    return <span className={`icon ${className}`} aria-hidden="true" style={{ width: size, height: size, maskImage: `url("${mask}")`, WebkitMaskImage: `url("${mask}")` }} />;
  }
  return (
    <svg className={`icon ${className}`} width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth={1.6} strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" focusable="false">
      <path d={PATHS[name] ?? PATHS.dot} />
    </svg>
  );
}
