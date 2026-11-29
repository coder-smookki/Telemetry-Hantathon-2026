/**
 * Логотип «Transit lab» (TL2/Logo): компактный знак-автобус для рейла и
 * полный вариант со словом для входа и табло; блок партнёров верхней
 * полосы (T1 Group и КАИ). Логотип ведёт на обзор.
 */
import logoCompact from '../assets/tl2/logo-compact.svg';
import partnerKai from '../assets/tl2/partner-kai.svg';
import partnerLink from '../assets/tl2/partner-link.svg';
import partnerTone from '../assets/tl2/partner-tone.svg';

/** Полный логотип; inverse - вариант для тёмного фона табло. */
export function Logo({ inverse = false }: { inverse?: boolean }) {
  return (
    <a className={`logo ${inverse ? 'logo--inverse' : ''}`} href="#/" aria-label="Transit lab, на главную">
      <img src={logoCompact} alt="" width={16} height={20} />
      <span>
        Transit <span className="logo__accent">lab</span>
      </span>
    </a>
  );
}

/** Компактный знак для рейла. */
export function RailLogo() {
  return (
    <a className="rail__logo" href="#/" aria-label="Transit lab, на главную">
      <img src={logoCompact} alt="" width={16} height={20} />
    </a>
  );
}

/** Партнёры проекта в верхней полосе: заказчик T1 Group и команда КАИ. */
export function Partners() {
  return (
    <div className="partners" aria-label="Партнёры проекта">
      <span className="partners__item">
        <img src={partnerTone} alt="T1 Group" width={42} height={15} />
      </span>
      <span className="partners__link" aria-hidden="true">
        <img src={partnerLink} alt="" width={21.5} height={16.5} />
      </span>
      <span className="partners__item">
        <img src={partnerKai} alt="КАИ" width={25} height={15} />
      </span>
    </div>
  );
}
