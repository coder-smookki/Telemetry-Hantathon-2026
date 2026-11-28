/**
 * Вход по ключу доступа. Ключ проверяется запросом первой страницы
 * рейсов: 401 - ключ неизвестен, 403 - роль без права чтения (например,
 * ingest), нет ответа - нет сети. Затем определяется роль ключа
 * (диспетчер, руководитель, инженер данных). Значение ключа никуда, кроме
 * заголовка запроса, не передаётся и в сообщениях не показывается.
 */
import { useId, useState, type SyntheticEvent } from 'react';
import { ApiClient, ApiError, verifyKey } from '../api/client';
import { detectRole, type UiRole } from '../auth/role';
import { Icon } from '../components/Icon';
import { Logo } from '../components/Logo';

/** Сообщение об ошибке входа по ошибке проверки ключа err. */
function signInError(err: unknown): string {
  if (err instanceof ApiError) {
    switch (err.kind) {
      case 'unauthenticated':
        return 'Ключ не принят: сервер его не знает. Проверьте, что ключ скопирован полностью.';
      case 'forbidden':
        return 'Ключ принят, но его роль не даёт права просматривать рейсы. Нужен ключ диспетчера, руководителя или инженера данных.';
      case 'offline':
        return 'Сервер недоступен: нет сети или сервис не запущен.';
      default:
        return 'Сервер не смог проверить ключ. Повторите попытку позже.';
    }
  }
  return 'Не удалось проверить ключ.';
}

/** Экран входа; onSignIn вызывается с проверенным ключом и признаком запоминания. */
export function SignIn({ onSignIn }: { onSignIn: (key: string, remember: boolean, role: UiRole) => void }) {
  const [key, setKey] = useState('');
  const [remember, setRemember] = useState(false);
  const [reveal, setReveal] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const keyId = useId();
  const hintId = useId();
  const errorId = useId();

  const submit = (ev: SyntheticEvent) => {
    ev.preventDefault();
    const value = key.trim();
    if (value === '') {
      setError('Введите ключ доступа.');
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
      <form className="signin__card" onSubmit={submit} noValidate aria-describedby={hintId}>
        <Logo />
        <h1 className="signin__title">Вход в Transit Lab</h1>
        <p className="signin__hint" id={hintId}>
          Ключ доступа выдаёт администратор. Ключ определяет роль и организацию: диспетчер видит рейсы, live-карту и принимает ручные решения, руководитель смотрит сводку, инженер данных пересчитывает решения.
        </p>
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
            onClick={() => {
              setReveal((r) => !r);
            }}
            aria-pressed={reveal}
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
          <span>Запомнить на этом устройстве (для большого экрана диспетчерской и постоянного рабочего места)</span>
        </label>
        {error ? (
          <p className="signin__error" id={errorId} role="alert">
            <Icon name="alert" size={18} />
            {error}
          </p>
        ) : null}
        <button type="submit" className="btn btn--primary btn--block btn--lg" disabled={busy}>
          {busy ? 'Проверяем ключ...' : 'Войти'}
        </button>
      </form>
    </main>
  );
}
