/**
 * Настройки этого устройства (шестерёнка рейла, на телефоне - «Ещё»):
 * оформление (высокий контраст, уменьшение анимации), уведомления
 * (всплывающие, время показа, звук критических событий, уровень из
 * профиля), карта (трассы маршрутов, подписи ТС), табло диспетчерской,
 * данные на этом устройстве (список хранимого свёрнут под «Что хранится»)
 * с очисткой после подтверждения и сведения о
 * приложении (версия, сборка, режим и проверка сервера API по /healthz).
 * Изменение применяется сразу и подтверждается всплывающим уведомлением.
 */
import { useEffect, useId, useState, type ReactNode } from 'react';
import { buildInfo, checkHealth, type Health } from '../app/about';
import { useLive, useSession } from '../app/context';
import { formatRoute, type SettingsSection } from '../app/router';
import { DURATION_OPTIONS, clearDeviceData, countDeviceData, noticeLevelLabel, type Settings } from '../app/settings';
import { playAlert } from '../app/sound';
import { useAsync } from '../app/useAsync';
import { browserLocalStorage, browserSessionStorage, useSettings } from '../app/useSettings';
import { Icon } from '../components/Icon';
import { useToast } from '../components/Toasts';
import { Card, Dialog, PageHeader } from '../components/ui';
import { formatTime, plural, timeZoneLabel } from '../domain/format';
import { openFullscreen } from './Overview';

/** Переключатель настройки: подпись, пояснение, необязательная кнопка extra под ним и переключатель справа. */
function Toggle({ label, hint, checked, disabled = false, extra, onChange }: { label: string; hint: string; checked: boolean; disabled?: boolean; extra?: ReactNode; onChange: (on: boolean) => void }) {
  const id = useId();
  const hintId = useId();
  return (
    <div className="setting">
      <div className="setting__text">
        <label className="setting__label" htmlFor={id}>
          {label}
        </label>
        <p className="setting__hint" id={hintId}>
          {hint}
        </p>
        {extra}
      </div>
      <span className="switch setting__control">
        <input
          id={id}
          type="checkbox"
          role="switch"
          checked={checked}
          disabled={disabled}
          aria-describedby={hintId}
          onChange={(e) => {
            onChange(e.target.checked);
          }}
        />
      </span>
    </div>
  );
}

/** Метка состояния сервера API в виде метки свежести данных верхней полосы. */
function HealthPill({ health, checking, demo }: { health: Health | null; checking: boolean; demo: boolean }) {
  const kind = checking || (!health && !demo) ? 'connecting' : !health ? 'idle' : health.ok ? 'live' : 'offline';
  const label = kind === 'connecting' ? 'Проверяем...' : !health ? 'Не используется' : health.ok ? `Работает · ${String(health.ms)} мс` : 'Не отвечает';
  return (
    <span className={`freshness freshness--${kind} freshness--inline`}>
      {kind === 'offline' ? <Icon name="offline" size={18} /> : <span className="freshness__dot" aria-hidden="true" />}
      <span className="freshness__value">{label}</span>
    </span>
  );
}

/** Экран настроек; section - раздел, к которому прокручивается экран. */
export function SettingsScreen({ section }: { section: SettingsSection | '' }) {
  const { caps, demo, signOut } = useSession();
  const { now } = useLive();
  const { settings, update, reset } = useSettings();
  const notify = useToast();
  const [confirm, setConfirm] = useState(false);
  const auto = useAsync(`health:${demo ? 'demo' : 'server'}`, () => (demo ? Promise.resolve(null) : checkHealth()));
  const [manual, setManual] = useState<Health | null>(null);
  const [checking, setChecking] = useState(false);
  const durationId = useId();
  const durationHintId = useId();
  const events = caps.role !== 'manager';
  const build = buildInfo();
  const health = manual ?? auto.data;
  const stored = countDeviceData([browserLocalStorage(), browserSessionStorage()]);
  useEffect(() => {
    if (section === '') {
      return;
    }
    const el = document.getElementById(`settings-${section}`);
    el?.scrollIntoView({ block: 'start' });
    el?.focus({ preventScroll: true });
  }, [section]);

  const apply = (patch: Partial<Settings>, title: string) => {
    if (update(patch)) {
      notify.success(title, { text: 'Сохранено на этом устройстве.', key: 'settings', always: true });
    } else {
      notify.warning(title, { text: 'Действует до перезагрузки: браузер не дал сохранить настройку на этом устройстве.', key: 'settings' });
    }
  };
  const recheck = () => {
    setChecking(true);
    void checkHealth().then((h) => {
      setChecking(false);
      setManual(h);
      if (h.ok) {
        notify.success('Сервер API работает', { text: `Ответ за ${String(h.ms)} мс.`, key: 'health' });
      } else {
        notify.error('Сервер API не отвечает', { text: h.detail, key: 'health', action: { label: 'Повторить', onClick: recheck } });
      }
    });
  };
  const testSound = () => {
    if (!playAlert(Date.now(), true)) {
      notify.warning('Браузер не воспроизвёл звук', { text: 'Проверьте громкость устройства и разрешение сайту воспроизводить звук.', key: 'sound' });
    }
  };
  const clear = () => {
    const removed = clearDeviceData([browserLocalStorage(), browserSessionStorage()]);
    setConfirm(false);
    reset();
    signOut();
    notify.success('Данные на этом устройстве удалены', { text: `Удалено записей: ${String(removed)}. Войдите снова по ключу доступа.`, always: true });
  };
  const built = build.builtAt ? new Date(build.builtAt).toLocaleString('ru-RU', { day: '2-digit', month: '2-digit', year: 'numeric', hour: '2-digit', minute: '2-digit' }) : '';
  const buildText = [build.commit || 'коммит не указан', built, import.meta.env.DEV ? 'режим разработки' : ''].filter((s) => s !== '').join(' · ');

  return (
    <>
      <PageHeader title="Настройки" subtitle="Хранятся на этом устройстве и применяются сразу" />
      <div className="settings-grid">
        <div className="stack">
          <Card title="Оформление" titleId="settings-appearance-title" id="settings-appearance" className="settings-card">
            <Toggle
              label="Высокий контраст"
              hint="Тёмный вторичный текст, чёткие границы и заметный фокус для больших мониторов диспетчерской."
              checked={settings.highContrast}
              onChange={(on) => {
                apply({ highContrast: on }, on ? 'Высокий контраст включён' : 'Высокий контраст выключен');
              }}
            />
            <Toggle
              label="Уменьшить анимацию"
              hint="Без плавных появлений, переходов и движения камеры карты. Если выключено, приложение следует настройке системы."
              checked={settings.reducedMotion}
              onChange={(on) => {
                apply({ reducedMotion: on }, on ? 'Анимация уменьшена' : 'Анимация как в системе');
              }}
            />
            <p className="caption">Время на экранах: местное, {timeZoneLabel(new Date(now))}.</p>
          </Card>
          <Card title="Уведомления" titleId="settings-notifications-title" id="settings-notifications" className="settings-card">
            <Toggle
              label="Всплывающие уведомления"
              hint="События и ответы на ваши действия в углу экрана: на компьютере справа сверху, на телефоне над нижней панелью. Ошибки действий показываются всегда."
              checked={settings.popups}
              onChange={(on) => {
                apply({ popups: on }, on ? 'Всплывающие уведомления включены' : 'Всплывающие уведомления выключены');
              }}
            />
            <div className="setting setting--stack">
              <label className="setting__label" htmlFor={durationId}>
                Время показа
              </label>
              <select
                id={durationId}
                className="input"
                value={settings.popupDuration}
                disabled={!settings.popups}
                aria-describedby={durationHintId}
                onChange={(e) => {
                  const option = DURATION_OPTIONS.find((o) => o.value === e.target.value);
                  if (option) {
                    apply({ popupDuration: option.value }, `Время показа: ${option.label.toLowerCase()}`);
                  }
                }}
              >
                {DURATION_OPTIONS.map((o) => (
                  <option key={o.value} value={o.value}>
                    {o.label}
                  </option>
                ))}
              </select>
              <p className="setting__hint" id={durationHintId}>
                Успех и справка - короче, ошибка - дольше. Пока указатель или фокус на уведомлении, оно не исчезает.
              </p>
            </div>
            {events ? (
              <>
                <Toggle
                  label="Звук при критических событиях"
                  hint="Короткий сигнал при сходе с маршрута и потере связи с ТС. Браузер даёт звук после первого нажатия на странице."
                  checked={settings.sound}
                  extra={
                    <button type="button" className="btn btn--outline btn--sm setting__extra" onClick={testSound}>
                      Проверить звук
                    </button>
                  }
                  onChange={(on) => {
                    if (on) {
                      playAlert(Date.now(), true);
                    }
                    apply({ sound: on }, on ? 'Звук критических событий включён' : 'Звук критических событий выключен');
                  }}
                />
                <div className="setting">
                  <div className="setting__text">
                    <p className="setting__label">События</p>
                    <p className="setting__hint">{noticeLevelLabel(settings.noticeLevel)}. Какие события приходят в колокольчик и всплывают, выбирается в профиле.</p>
                  </div>
                  <a className="btn btn--outline btn--sm setting__control" href={formatRoute({ name: 'profile' })}>
                    Изменить
                  </a>
                </div>
              </>
            ) : null}
          </Card>
        </div>
        <div className="stack">
          <Card title="Карта" titleId="settings-map-title" id="settings-map" className="settings-card">
            <Toggle
              label="Трассы маршрутов на картах"
              hint="Линии маршрутов на обзоре, в работе парка и на экране потери связи. На карте рейса план показывается всегда: это часть доказательств."
              checked={settings.routeLines}
              onChange={(on) => {
                apply({ routeLines: on }, on ? 'Трассы маршрутов показаны' : 'Трассы маршрутов скрыты');
              }}
            />
            <Toggle
              label="Подписи ТС на карте"
              hint="Номера ТС у меток. Без подписей большой парк не сливается в одно пятно; ТС с незачётом и без связи подписаны всегда."
              checked={settings.vehicleLabels}
              onChange={(on) => {
                apply({ vehicleLabels: on }, on ? 'Подписи ТС показаны' : 'Подписи ТС скрыты');
              }}
            />
          </Card>
          <Card title="Табло диспетчерской" titleId="settings-board-title" id="settings-board" className="settings-card">
            <p className="prose">Обзор во весь экран для монитора диспетчерской: часы, свежесть данных, главные счётчики и рейсы, требующие внимания. Только чтение, без навигации.</p>
            <button type="button" className="btn btn--primary btn--block" onClick={openFullscreen}>
              <Icon name="fullscreen" size={18} />
              Открыть табло
            </button>
            <p className="caption">Для постоянного рабочего места отметьте при входе «Запомнить на этом устройстве». Выход с табло - ссылка внизу экрана.</p>
          </Card>
          <Card title="Данные на этом устройстве" titleId="settings-data-title" id="settings-data" className="settings-card">
            <p className="caption">
              Сейчас {plural(stored, 'хранится', 'хранятся', 'хранится')} {stored} {plural(stored, 'запись', 'записи', 'записей')} приложения. Данные на сервере очистка не меняет.
            </p>
            <details className="settings-more">
              <summary>Что хранится</summary>
              <ul className="settings-list">
                <li>ключ доступа, если при входе отмечено «Запомнить на этом устройстве» (иначе - до закрытия вкладки);</li>
                <li>эти настройки и уровень уведомлений профиля;</li>
                <li>последние выгрузки отчётов (на час) и параметры генератора демо-данных;</li>
                <li>фильтры и раскладки экранов, если приложение их запомнило.</li>
              </ul>
            </details>
            <button
              type="button"
              className="btn btn--danger-outline btn--block settings-clear"
              onClick={() => {
                setConfirm(true);
              }}
            >
              Очистить сохранённые данные на этом устройстве
            </button>
          </Card>
          <Card title="О приложении" titleId="settings-about-title" id="settings-about" className="settings-card">
            <dl className="facts facts--compact">
              <div>
                <dt>Версия</dt>
                <dd>Transit lab {build.version || 'нет данных'}</dd>
              </div>
              <div>
                <dt>Сборка</dt>
                <dd>{buildText}</dd>
              </div>
              <div>
                <dt>Режим</dt>
                <dd>{demo ? 'Маршруты городов Югры, Москвы и Санкт-Петербурга, по умолчанию Сургут' : `Сервер ${window.location.host}`}</dd>
              </div>
              <div>
                <dt>Сервер API (/healthz)</dt>
                <dd className="settings-health">
                  <HealthPill health={health ?? null} checking={checking || (!demo && auto.loading)} demo={demo !== null} />
                  <span className="caption">
                    {health ? `${health.ok ? '' : `${health.detail} · `}проверено ${formatTime(new Date(health.at).toISOString())}` : demo ? 'В демо-пространстве данные генерирует браузер; кнопка проверит сервер по этому адресу.' : ''}
                  </span>
                </dd>
              </div>
            </dl>
            <button type="button" className="btn btn--outline btn--block" onClick={recheck} disabled={checking}>
              <Icon name="refresh" size={18} />
              {checking ? 'Проверяем...' : 'Проверить сервер'}
            </button>
          </Card>
        </div>
      </div>
      <Dialog
        open={confirm}
        title="Очистить данные на этом устройстве?"
        onClose={() => {
          setConfirm(false);
        }}
      >
        <div className="dialog__body">
          <p>Будут удалены ключ доступа, настройки, предпочтения уведомлений, выгрузки отчётов, параметры генератора демо-данных и сохранённые фильтры. Вы выйдете из приложения и войдёте снова по ключу доступа. Данные на сервере не меняются.</p>
          <div className="dialog__actions">
            <button
              type="button"
              className="btn btn--outline"
              onClick={() => {
                setConfirm(false);
              }}
            >
              Отмена
            </button>
            <button type="button" className="btn btn--danger" onClick={clear}>
              Очистить и выйти
            </button>
          </div>
        </div>
      </Dialog>
    </>
  );
}
