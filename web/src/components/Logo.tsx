/**
 * Логотип Transit Lab: значок автобуса и надпись; ведёт на обзор.
 */
import { Icon } from './Icon';

/** Логотип; inverse - вариант для тёмного фона табло. */
export function Logo({ inverse = false }: { inverse?: boolean }) {
  return (
    <a className={`logo ${inverse ? 'logo--inverse' : ''}`} href="#/" aria-label="Transit Lab, на главную">
      <Icon name="bus" size={24} className="logo__mark" />
      <span>
        Transit <span className="logo__accent">lab</span>
      </span>
    </a>
  );
}
