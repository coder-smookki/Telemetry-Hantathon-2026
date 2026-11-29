/**
 * Состояние связи в верхней полосе табло: компактная плашка с цветной
 * точкой - зелёная (поток живой), жёлтая (подключение или
 * переподключение), красная (данные устарели, нет сети или нет доступа).
 * Видимого текста нет: по решению владельца здесь будет только задержка до
 * сервера в миллисекундах, которую измеряет общий компонент состояния
 * связи; до его появления точка показывает свежесть потока. Это
 * единственное место табло, где выводится состояние связи в полосе, -
 * слот для замены общим компонентом.
 */
import { useLive } from '../app/context';
import { freshnessView, type FreshnessKind } from '../live/freshness';

/** Цвет точки по виду свежести потока: хорошо, средне, плохо. */
const TONES: Record<FreshnessKind, 'good' | 'middling' | 'bad'> = {
  live: 'good',
  connecting: 'middling',
  stale: 'bad',
  offline: 'bad',
  denied: 'bad',
};

/** Плашка состояния связи табло: цветная точка, текст - только для экранного диктора и во всплывающей подсказке. */
export function WallboardStatus() {
  const { state, online, now } = useLive();
  const fresh = freshnessView(state, online, now);
  return (
    <p className={`wb-status wb-status--${TONES[fresh.kind]}`} role="status" title={`${fresh.label}: ${fresh.detail}`}>
      <span className="wb-status__dot" aria-hidden="true" />
      <span className="sr-only">Поток данных: {fresh.label.toLowerCase()}</span>
    </p>
  );
}
