/**
 * Звуковой сигнал критического события (сход, потеря связи): короткий
 * двухтоновый сигнал Web Audio без звуковых файлов. Сигналы чаще одного
 * раза в ALERT_GAP_MS сливаются в один, чтобы пачка событий не звучала
 * подряд. Браузер может не дать звук без действия пользователя на
 * странице; тогда сигнал молча пропускается.
 */

/** Наименьший промежуток между сигналами, мс. */
const ALERT_GAP_MS = 2000;

/** Аудиоконтекст страницы: создаётся при первом сигнале. */
let context: AudioContext | null = null;

/** Момент последнего сигнала, мс эпохи. */
let lastAt = -Infinity;

/** Подаёт сигнал критического события; force - проверка звука из настроек без слияния; false - браузер не дал звук или сигнал был только что. */
export function playAlert(now = Date.now(), force = false): boolean {
  if ((!force && now - lastAt < ALERT_GAP_MS) || typeof AudioContext === 'undefined') {
    return false;
  }
  try {
    context ??= new AudioContext();
    const ctx = context;
    if (ctx.state === 'suspended') {
      ctx.resume().catch(() => undefined);
    }
    const t = ctx.currentTime;
    const osc = ctx.createOscillator();
    const gain = ctx.createGain();
    osc.type = 'sine';
    osc.frequency.setValueAtTime(880, t);
    osc.frequency.setValueAtTime(660, t + 0.16);
    gain.gain.setValueAtTime(0.0001, t);
    gain.gain.exponentialRampToValueAtTime(0.25, t + 0.02);
    gain.gain.exponentialRampToValueAtTime(0.0001, t + 0.38);
    osc.connect(gain).connect(ctx.destination);
    osc.start(t);
    osc.stop(t + 0.4);
    lastAt = now;
    return ctx.state !== 'closed';
  } catch {
    return false;
  }
}
