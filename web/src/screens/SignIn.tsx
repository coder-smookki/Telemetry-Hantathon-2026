/**
 * Вход в Transit lab (D22, состояния D22b): слева тёмная панель с
 * логотипом, обещанием продукта и схемой рейса, справа форма входа по
 * ключу доступа организации. Ключ проверяется запросом первой страницы
 * рейсов: 401 - ключ не найден, 403 - роль без права чтения, нет ответа -
 * сервис недоступен. Затем определяется роль ключа. Значение ключа
 * никуда, кроме заголовка запроса, не передаётся и в сообщениях не
 * показывается. Демо-пространство открывает маршруты пяти городов
 * (по умолчанию Ханты-Мансийск; Мегион, Приобье, Москва, Санкт-Петербург)
 * со смоделированным движением ТС.
 */
import { useId, useState, type SyntheticEvent } from 'react';
import { ApiClient, ApiError, verifyKey } from '../api/client';
import { detectRole, type UiRole } from '../auth/role';
import { Icon } from '../components/Icon';
import { Logo } from '../components/Logo';
import { FilterSelect } from '../components/ui';
import { HERO_VIEW, heroArt } from './signinHero';

/** Ошибка входа: тон плашки и текст. */
interface SignInError {
  tone: 'danger' | 'warn';
  text: string;
  retry: boolean;
}

/** Ошибка входа по ошибке проверки ключа err. */
function signInError(err: unknown): SignInError {
  if (err instanceof ApiError) {
    switch (err.kind) {
      case 'unauthenticated':
        return { tone: 'danger', text: 'Ключ не найден - проверьте, что он скопирован полностью.', retry: false };
      case 'forbidden':
        return { tone: 'warn', text: 'Роль не назначена - ключ не даёт права просматривать рейсы. Обратитесь к администратору организации.', retry: false };
      case 'offline':
        return { tone: 'warn', text: 'Сервис входа недоступен: нет сети или сервер не отвечает.', retry: true };
      default:
        return { tone: 'warn', text: 'Сервис входа недоступен: сервер не смог проверить ключ.', retry: true };
    }
  }
  return { tone: 'warn', text: 'Не удалось проверить ключ.', retry: true };
}

/** Иллюстрация панели входа: трасса с остановками, пройденная часть, автобус на линии и сход с возвратом на трассу. */
const ART = heroArt();

/** Линии сетки фона иллюстрации, шаг 25 единиц viewBox. */
const GRID = {
  x: Array.from({ length: HERO_VIEW.width / 25 - 1 }, (_, i) => (i + 1) * 25),
  y: Array.from({ length: HERO_VIEW.height / 25 - 1 }, (_, i) => (i + 1) * 25),
};

/** Схема рейса для панели входа (чистый SVG, не карта): план, пройденный путь, сход и автобус. */
function HeroArt() {
  return (
    <svg className="signin-hero__art" viewBox={`0 0 ${String(HERO_VIEW.width)} ${String(HERO_VIEW.height)}`} role="img" aria-label="Схема рейса: маршрут с остановками, автобус на линии и сход с маршрута">
      <g className="signin-hero__grid" aria-hidden="true">
        {GRID.x.map((x) => (
          <line key={`x${String(x)}`} x1={x} y1={0} x2={x} y2={HERO_VIEW.height} />
        ))}
        {GRID.y.map((y) => (
          <line key={`y${String(y)}`} x1={0} y1={y} x2={HERO_VIEW.width} y2={y} />
        ))}
      </g>
      <path className="signin-hero__plan" d={ART.route} />
      <path className="signin-hero__done" d={ART.travelled} />
      <path className="signin-hero__dev-glow" d={ART.deviation} />
      <path className="signin-hero__dev" d={ART.deviation} />
      {ART.stops.map((s) => (
        <circle key={`${String(s.point.x)}-${String(s.point.y)}`} className={`signin-hero__stop${s.passed ? ' signin-hero__stop--passed' : ''}`} cx={s.point.x} cy={s.point.y} r={s.terminal ? 6.5 : 5} />
      ))}
      <circle className="signin-hero__halo" cx={ART.bus.x} cy={ART.bus.y} r={16} />
      <circle className="signin-hero__bus" cx={ART.bus.x} cy={ART.bus.y} r={9} />
      <circle className="signin-hero__bus-core" cx={ART.bus.x} cy={ART.bus.y} r={3} />
    </svg>
  );
}

/** Экран входа; onSignIn вызывается с проверенным ключом и признаком запоминания, onDemo - вход в демо-пространство (null - запрещён сборкой). */
export function SignIn({ onSignIn, onDemo }: { onSignIn: (key: string, remember: boolean, role: UiRole) => void; onDemo: ((role: UiRole) => void) | null }) {
  const [demoRole, setDemoRole] = useState<UiRole>('dispatcher');
  const [key, setKey] = useState('');
  const [remember, setRemember] = useState(false);
  const [reveal, setReveal] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<SignInError | null>(null);
  const keyId = useId();
  const errorId = useId();

  const submit = (ev?: SyntheticEvent) => {
    ev?.preventDefault();
    const value = key.trim();
    if (value === '') {
      setError({ tone: 'danger', text: 'Введите ключ доступа.', retry: false });
      return;
    }
    setBusy(true);
    setError(null);
    const client = new ApiClient(value);
    verifyKey(client)
      .then(() => detectRole(client))
      .then(
        (role) => {
          setBusy(false);
          onSignIn(value, remember, role);
        },
        (err: unknown) => {
          setBusy(false);
          setError(signInError(err));
        },
      );
  };

  return (
    <main className="signin" id="main">
      <header className="page-head signin__head">
        <div className="page-head__text">
          <h1 className="page-head__title">Вход в Transit lab</h1>
          <p className="page-head__subtitle">Вход по ключу доступа организации. Роль определяет сервер.</p>
        </div>
      </header>
      <div className="signin__grid">
        <section className="signin-hero" aria-label="О продукте">
          <Logo inverse />
          <p className="signin-hero__title">Движение под контролем</p>
          <p className="signin-hero__text">От позиции автобуса - к понятному решению по рейсу.</p>
          <p className="signin-hero__roles">Диспетчер · руководитель · инженер данных</p>
          <HeroArt />
        </section>
        <form className="signin__card" onSubmit={submit} noValidate aria-labelledby="signin-form-title">
          <h2 className="card__title" id="signin-form-title">
            Вход
          </h2>
          <p className="muted">Укажи ключ доступа из письма администратора - откроется экран твоей роли.</p>
          <label className="field__label" htmlFor={keyId}>
            Ключ доступа
          </label>
          <div className="field__row">
            <input
              id={keyId}
              className="input"
              type={reveal ? 'text' : 'password'}
              autoComplete="off"
              spellCheck={false}
              value={key}
              onChange={(e) => {
                setKey(e.target.value);
              }}
              aria-invalid={error ? true : undefined}
              aria-describedby={error ? errorId : undefined}
            />
            <button
              type="button"
              className="btn btn--outline"
              aria-pressed={reveal}
              onClick={() => {
                setReveal((r) => !r);
              }}
            >
              {reveal ? 'Скрыть' : 'Показать'}
            </button>
          </div>
          <label className="checkbox">
            <input
              type="checkbox"
              checked={remember}
              onChange={(e) => {
                setRemember(e.target.checked);
              }}
            />
            Запомнить на этом устройстве
          </label>
          {error ? (
            <p className={`notice notice--${error.tone}`} id={errorId} role="alert">
              <Icon name="circle-alert" size={20} />
              <span>
                {error.text}
                {error.retry ? (
                  <>
                    {' '}
                    <button
                      type="button"
                      className="link-btn"
                      onClick={() => {
                        submit();
                      }}
                    >
                      Повторить
                    </button>
                  </>
                ) : null}
              </span>
            </p>
          ) : null}
          <button type="submit" className="btn btn--primary btn--block btn--lg" disabled={busy}>
            {busy ? 'Проверяем ключ...' : 'Войти'}
          </button>
          {onDemo ? (
            <div className="signin__demo">
              <p className="signin__or">или демо-пространство</p>
              <div>
                <FilterSelect
                  label="Роль в демо"
                  value={demoRole}
                  onChange={(v) => {
                    setDemoRole(v === 'manager' ? 'manager' : v === 'engineer' ? 'engineer' : 'dispatcher');
                  }}
                  options={[
                    { value: 'dispatcher', label: 'Диспетчер' },
                    { value: 'manager', label: 'Руководитель' },
                    { value: 'engineer', label: 'Инженер данных' },
                  ]}
                />
              </div>
              <button
                type="button"
                className="btn btn--outline btn--block btn--lg"
                onClick={() => {
                  onDemo(demoRole);
                }}
              >
                Открыть демо-пространство
              </button>
            </div>
          ) : null}
        </form>
      </div>
    </main>
  );
}
