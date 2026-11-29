/**
 * Вход в Transit lab (D22, состояния D22b): слева тёмная панель с
 * логотипом, обещанием продукта и схемой рейса, справа форма входа по
 * ключу доступа организации. Ключ проверяется запросом первой страницы
 * рейсов: 401 - ключ не найден, 403 - роль без права чтения, нет ответа -
 * сервис недоступен. Затем определяется роль ключа. Значение ключа
 * никуда, кроме заголовка запроса, не передаётся и в сообщениях не
 * показывается. Демо-пространство открывает действующую маршрутную сеть
 * Казани со смоделированным движением ТС.
 */
import { useId, useState, type SyntheticEvent } from 'react';
import { ApiClient, ApiError, verifyKey } from '../api/client';
import { detectRole, type UiRole } from '../auth/role';
import { Icon } from '../components/Icon';
import { Logo } from '../components/Logo';
import { DemoBadge, FilterSelect } from '../components/ui';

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

/** Схема рейса для панели входа: план, факт, сход и автобусы на синтетических улицах. */
function HeroMap() {
  return (
    <svg className="signin-hero__map" viewBox="0 0 404 176" role="img" aria-label="Схема рейса: план, фактический трек и сход с маршрута">
      <rect width="404" height="176" fill="#E8EDEB" />
      {[18, 58, 98, 138].map((y) => [16, 70, 124, 178, 232, 286, 340].map((x) => <rect key={`${String(x)}-${String(y)}`} x={x} y={y} width="40" height="22" rx="3" fill="#D9DEDC" />))}
      <path d="M0 48H404M0 88H404M0 128H404M60 0V176M174 0V176M288 0V176" stroke="#FFFFFF" strokeWidth="6" />
      <rect x="318" y="0" width="86" height="44" fill="#BCD7EF" />
      <path d="M0 150Q40 140 60 176H0Z" fill="#CFE5C7" />
      <path d="M200 32V64H282V32Z" fill="none" stroke="#175CD3" strokeOpacity="0.55" strokeWidth="5" strokeLinejoin="round" />
      <path d="M56 140V96H120V64H200M282 64H352" fill="none" stroke="#007A6B" strokeWidth="4" strokeLinejoin="round" />
      <path d="M200 64L240 52L282 64" fill="none" stroke="#ED1C24" strokeWidth="5" strokeLinejoin="round" />
      <circle cx="56" cy="140" r="3.5" fill="#fff" stroke="#175CD3" strokeWidth="2" />
      <circle cx="120" cy="64" r="3.5" fill="#fff" stroke="#175CD3" strokeWidth="2" />
      <circle cx="352" cy="64" r="3.5" fill="#fff" stroke="#175CD3" strokeWidth="2" />
      <rect x="216" y="40" width="48" height="18" rx="9" fill="#C4232F" />
      <text x="240" y="53" textAnchor="middle" fill="#fff" fontSize="11" fontWeight="600">
        А027
      </text>
      <rect x="40" y="112" width="40" height="18" rx="9" fill="#222" />
      <text x="60" y="125" textAnchor="middle" fill="#fff" fontSize="11" fontWeight="600">
        А014
      </text>
      <text x="98" y="112" fill="#222" fontSize="11">
        Площадь
      </text>
      <text x="318" y="82" fill="#222" fontSize="11">
        Вокзал
      </text>
      <text x="10" y="170" fill="#222" fontSize="10">
        Центральная
      </text>
      <text x="394" y="170" textAnchor="end" fill="#595959" fontSize="9">
        © OpenStreetMap
      </text>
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
        {onDemo ? <DemoBadge>Демо · сеть Казани, движение смоделировано</DemoBadge> : null}
      </header>
      <div className="signin__grid">
        <section className="signin-hero" aria-label="О продукте">
          <Logo inverse />
          <p className="signin-hero__title">Движение под контролем</p>
          <p className="signin-hero__text">От позиции автобуса - к понятному решению по рейсу.</p>
          <p className="signin-hero__roles">Диспетчер · руководитель · инженер данных</p>
          <HeroMap />
        </section>
        <form className="signin__card" onSubmit={submit} noValidate aria-labelledby="signin-form-title">
          <h2 className="card__title" id="signin-form-title">
            Вход
          </h2>
          <p className="muted">Укажи ключ доступа организации - откроется экран твоей роли.</p>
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
              placeholder="ключ из письма администратора"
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
          <p className="caption">После входа откроется экран твоей роли: диспетчер - «Город в движении», руководитель - «Работа парка», инженер данных - «Город в движении». Можно установить как приложение: меню браузера {'->'} «Установить Transit lab».</p>
        </form>
      </div>
    </main>
  );
}
