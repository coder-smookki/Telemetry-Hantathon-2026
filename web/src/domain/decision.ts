/**
 * Ручное решение диспетчера и действия карточки рейса: какие кнопки видит
 * роль, проверка причины и готовые формулировки. Решение всегда остаётся
 * за сервером: он создаёт новую ревизию и проверяет права; здесь только
 * то, что нужно показать и отправить.
 */
import type { DriverContact, ManualResult, TripCard } from '../api/types';
import type { Capabilities } from '../auth/role';
import { needsDecision } from '../live/notify';
import { codePoints, reasonCharsError } from './zones';

/** Наименьшая и наибольшая длина причины ручного решения, символов. */
export const REASON_MIN = 3;
export const REASON_MAX = 500;

/** Готовые причины ручного решения по ситуациям, которые назвал заказчик. */
export const REASON_PRESETS: Record<ManualResult, string[]> = {
  PASS: [
    'Погрешность ГЛОНАСС/GPS: трасса вдоль воды, автобус шёл по маршруту',
    'Посещения остановок подтверждены Bluetooth-маяками',
    'Объезд согласован: ДТП или дорожные работы',
    'Помехи ГЛОНАСС/GPS в районе, пробег по одометру совпадает с планом',
  ],
  FAIL: ['Сход подтверждён водителем', 'Рейс прерван: поломка ТС', 'Объезд не согласован с диспетчерской'],
};

/** Ошибка причины ручного решения text; null, если причина подходит. */
export function reasonError(text: string): string | null {
  const t = text.trim();
  if (t.length === 0) {
    return 'Укажите причину: она сохранится в истории решения.';
  }
  if (t.length < REASON_MIN) {
    return `Причина слишком короткая: нужно не меньше ${String(REASON_MIN)} символов.`;
  }
  if (codePoints(t) > REASON_MAX) {
    return `Причина слишком длинная: не больше ${String(REASON_MAX)} символов.`;
  }
  return reasonCharsError(t);
}

/** Действия карточки рейса, доступные роли. */
export interface TripActions {
  credit: boolean;
  fail: boolean;
  revoke: boolean;
  recompute: boolean;
  contact: boolean;
  check: boolean;
}

/**
 * Действия карточки card для прав caps: ручной зачёт и незачёт - диспетчеру
 * для начатого рейса без ручного решения (то же решение повторно не
 * предлагается), отмена - диспетчеру при ручном решении, пересчёт -
 * инженеру данных, связь с водителем - диспетчеру; «Проверить» (переход
 * к доказательствам) - всем.
 */
export function tripActions(caps: Capabilities, card: Pick<TripCard, 'lifecycle' | 'result' | 'verdict'>): TripActions {
  const started = card.lifecycle !== 'SCHEDULED';
  const manual = card.verdict.manual ?? null;
  return {
    credit: caps.decide && started && manual === null,
    fail: caps.decide && started && manual === null,
    revoke: caps.decide && manual !== null,
    recompute: caps.recompute,
    contact: caps.contact,
    check: true,
  };
}

/** Рейс ждёт решения диспетчера (по карточке). */
export function cardNeedsDecision(card: Pick<TripCard, 'lifecycle' | 'result' | 'reason_codes' | 'verdict'>): boolean {
  return !card.verdict.manual && needsDecision(card);
}

/** Заголовок диалога ручного решения result для рейса tripId. */
export function decisionTitle(result: ManualResult, tripId: string): string {
  return result === 'PASS' ? `Ручной зачёт рейса ${tripId}` : `Ручной незачёт рейса ${tripId}`;
}

/** Подпись кнопки подтверждения диалога ручного решения. */
export function decisionSubmitLabel(result: ManualResult): string {
  return result === 'PASS' ? 'Зачесть рейс' : 'Не засчитывать рейс';
}

/** Пояснение диалога: что произойдёт после ручного решения рейса в состоянии lifecycle. */
export function decisionNote(lifecycle: TripCard['lifecycle']): string {
  const base = 'Решение станет новой ревизией с вашей причиной; автоматический итог сохранится рядом. Новые данные и пересчёт не меняют ручное решение, пока его не отменят.';
  return lifecycle === 'IN_PROGRESS' ? `Рейс ещё в пути. ${base}` : base;
}

/** Контакт водителя из карточки: имя и телефон; null, если в плане его нет. */
export function driverContact(card: { driver?: DriverContact | null }): { name: string; phone: string } | null {
  const name = card.driver?.name?.trim() ?? '';
  const phone = card.driver?.phone?.trim() ?? '';
  if (name === '' && phone === '') {
    return null;
  }
  return { name, phone };
}

/** Ссылка tel: для телефона phone; null, если в номере нет цифр. */
export function telHref(phone: string): string | null {
  const digits = phone.replace(/[^\d+]/g, '');
  return /\d/.test(digits) ? `tel:${digits}` : null;
}

/** Наибольшая длина периода пересчёта: 7 суток. */
export const RECOMPUTE_MAX_MS = 7 * 24 * 3600 * 1000;

/** Ошибка периода пересчёта from-to (значения datetime-local); null, если период подходит. */
export function rangeError(from: string, to: string): string | null {
  const a = Date.parse(from);
  const b = Date.parse(to);
  if (Number.isNaN(a) || Number.isNaN(b)) {
    return 'Укажите начало и конец периода.';
  }
  if (b <= a) {
    return 'Конец периода должен быть позже начала.';
  }
  if (b - a > RECOMPUTE_MAX_MS) {
    return 'Период не длиннее 7 суток: пересчитывайте по частям.';
  }
  return null;
}

/** Итог пересчёта за период для строки состояния. */
export function rangeResultText(res: { trips: string[]; revised: string[] } | null): string {
  if (!res) {
    return 'Пересчёт выполнен.';
  }
  if (res.revised.length === 0) {
    return `Пересчитано рейсов: ${String(res.trips.length)}; решения не изменились.`;
  }
  const shown = res.revised.slice(0, 5).join(', ');
  const more = res.revised.length > 5 ? ` и ещё ${String(res.revised.length - 5)}` : '';
  return `Пересчитано рейсов: ${String(res.trips.length)}; новая ревизия у ${String(res.revised.length)}: ${shown}${more}.`;
}
