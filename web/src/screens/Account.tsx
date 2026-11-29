/**
 * Уведомления (D27), профиль с предпочтениями (D28 на компьютере, M32 на
 * телефоне) и раздел «Ещё» нижней панели телефона. Уведомления - те же
 * события потока, что в колокольчике, по уровню уведомлений профиля:
 * потеря связи, подтверждённый сход, рейс ждёт решения; новые сверху, с
 * категорией и переходом к рейсу или ТС, вкладками по виду и
 * «Показать ещё» для длинного списка. Профиль - данные ключа из
 * GET /api/v1/me: имя (для ключа, названного по роли, - название роли),
 * организация, роль (назначает администратор), права, уровень
 * уведомлений на этом устройстве, рабочее место роли и выход. «Ещё» -
 * профиль, разделы, не поместившиеся в нижнюю панель, уведомления,
 * настройки и выход.
 */
import { useId, useState, type ReactNode } from 'react';
import { navItems, PHONE_TABS } from '../app/access';
import { useLive, useSession } from '../app/context';
import { formatRoute, tripRoute, type Route } from '../app/router';
import { NOTICE_LEVELS, noticeLevelLabel, type NoticeLevel } from '../app/settings';
import { useAsync } from '../app/useAsync';
import { useLimit } from '../app/useLimit';
import { PHONE_QUERY, useMediaQuery } from '../app/useMediaQuery';
import { useSettings } from '../app/useSettings';
import { displayName, initials, organizationTitle, permissionLabels, workplace } from '../auth/profile';
import { Icon, type IconName } from '../components/Icon';
import { useVisibleNotices } from '../components/Notifications';
import { useToast } from '../components/Toasts';
import { Badge, Card, Empty, ListLink, PageHeader, ShowMore, TabButtons, Tag, type BadgeTone, type TileTone } from '../components/ui';
import { formatTime, plural } from '../domain/format';
import type { AppNotice } from '../live/notify';
import { unreadCount } from '../live/notify';

/** Вид уведомления: значок, тон плитки, категория и тон категории. */
function look(n: AppNotice): { icon: IconName; tone: TileTone; category: string; badge: BadgeTone } {
  switch (n.kind) {
    case 'link-lost':
      return { icon: 'offline', tone: 'warn', category: 'Качество данных', badge: 'warning' };
    case 'deviation':
      return { icon: 'alert', tone: 'fail', category: 'Нарушение', badge: 'danger' };
    default:
      return { icon: 'clock', tone: 'neutral', category: 'Справочно', badge: 'neutral' };
  }
}

/** Вкладки уведомлений по виду события. */
const NOTICE_TABS: { id: '' | AppNotice['kind']; label: string }[] = [
  { id: '', label: 'Все' },
  { id: 'deviation', label: 'Сходы' },
  { id: 'link-lost', label: 'Потеря связи' },
  { id: 'decision', label: 'Ждут решения' },
];

/** Уведомлений, видимых сразу и добавляемых «Показать ещё». */
const NOTICES_STEP = 20;

/** Экран уведомлений: события по уровню уведомлений профиля. */
export function NotificationsScreen() {
  const { state, markNoticesRead } = useLive();
  const { settings } = useSettings();
  const all = useVisibleNotices();
  const [kind, setKind] = useState('');
  const notices = all.filter((n) => kind === '' || n.kind === kind);
  const [limit, more] = useLimit(NOTICES_STEP, kind);
  const unread = unreadCount(all, state.noticesReadAt);
  return (
    <>
      <PageHeader
        title="Уведомления"
        subtitle={
          <>
            Новые сверху · {unread} {plural(unread, 'непрочитанное', 'непрочитанных', 'непрочитанных')} ·{' '}
            <button type="button" className="link-btn" onClick={markNoticesRead} disabled={unread === 0}>
              Отметить все прочитанными
            </button>{' '}
            · <a href={formatRoute({ name: 'settings', section: 'notifications' })}>Настройки уведомлений</a>
          </>
        }
      />
      <Card title="Сегодня" titleId="notices-title">
        <p className="muted">
          Показаны события по уровню профиля «{noticeLevelLabel(settings.noticeLevel)}». <a href={formatRoute({ name: 'profile' })}>Изменить</a>
        </p>
        {all.length > 0 ? <TabButtons label="Вид уведомлений" value={kind} onChange={setKind} items={NOTICE_TABS.map((t) => ({ id: t.id, label: `${t.label} · ${String(t.id === '' ? all.length : all.filter((n) => n.kind === t.id).length)}` }))} /> : null}
        {notices.length === 0 ? (
          settings.noticeLevel === 'off' ? (
            <Empty title="Уведомления о событиях выключены" text="Включите их в профиле: колокольчик и этот список снова начнут собирать события." icon="bell" />
          ) : all.length > 0 ? (
            <Empty title="Таких уведомлений нет" text="Выберите другую вкладку." icon="bell" />
          ) : (
            <Empty title="Уведомлений нет" text="Здесь появятся сходы, потеря связи с ТС и рейсы, которые ждут решения." icon="bell" />
          )
        ) : (
          <ul className="attention">
            {notices.slice(0, limit).map((n) => {
              const l = look(n);
              return (
                <li key={n.id}>
                  <ListLink
                    href={n.kind === 'link-lost' && n.deviceId ? formatRoute({ name: 'vehicle', deviceId: n.deviceId }) : n.tripId ? formatRoute(tripRoute(n.tripId)) : undefined}
                    icon={l.icon}
                    tone={l.tone}
                    title={n.title}
                    meta={
                      <>
                        <span>
                          {formatTime(new Date(n.at).toISOString())} · {n.text}
                        </span>
                        <span className="row">
                          <Badge tone={l.badge} size="sm">
                            {l.category}
                          </Badge>
                          {n.at > state.noticesReadAt ? <Badge size="sm">новое</Badge> : null}
                        </span>
                      </>
                    }
                  />
                </li>
              );
            })}
          </ul>
        )}
        <ShowMore shown={Math.min(limit, notices.length)} total={notices.length} step={NOTICES_STEP} onMore={more} noun={['уведомления', 'уведомлений', 'уведомлений']} />
      </Card>
    </>
  );
}

/** Данные профиля ключа для экранов профиля и «Ещё». */
function useProfile() {
  const { client, caps } = useSession();
  const me = useAsync('me', (signal) => client.me(signal));
  const name = displayName(me.data?.name, caps.label);
  const org = me.data ? organizationTitle(me.data.tenant_id) : me.error ? 'нет данных' : 'загружаем...';
  const keyName = me.data?.name.trim() ?? '';
  return { me, name, org, keyName: keyName !== '' && keyName !== name ? keyName : '', perms: me.data ? permissionLabels(me.data.permissions) : [] };
}

/** Экран профиля и предпочтений: D28 на компьютере и планшете, M32 на телефоне. */
export function ProfileScreen() {
  const { caps, signOut, demo } = useSession();
  const { settings, update } = useSettings();
  const notify = useToast();
  const phone = useMediaQuery(PHONE_QUERY);
  const profile = useProfile();
  const [level, setLevel] = useState<NoticeLevel>(settings.noticeLevel);
  const save = () => {
    if (update({ noticeLevel: level })) {
      notify.success('Предпочтения сохранены', { text: `Уведомления: ${noticeLevelLabel(level)}. Действует на этом устройстве.`, key: 'profile', always: true });
    } else {
      notify.warning('Предпочтения действуют до перезагрузки', { text: 'Браузер не дал сохранить их на этом устройстве.', key: 'profile' });
    }
  };
  const place = workplace(caps.role);
  const roleText = `Вам назначена одна роль - ${caps.label}. Другие роли выдаёт администратор.${demo ? ' В демо-пространстве роль выбирается при входе.' : ''}`;
  const levelField = <LevelField value={level} saved={settings.noticeLevel} onChange={setLevel} hideLabel={phone} />;
  const saveButton = (
    <button type="button" className="btn btn--primary btn--block" onClick={save}>
      Сохранить предпочтения
    </button>
  );
  const workplaceButton = (
    <a className="btn btn--primary btn--block" href={formatRoute(place.route)}>
      {place.label}
    </a>
  );
  const rights =
    profile.perms.length > 0 ? (
      <div className="profile__rights">
        <p className="caption">Права ключа</p>
        <p className="row">
          {profile.perms.map((p) => (
            <Tag key={p}>{p}</Tag>
          ))}
        </p>
      </div>
    ) : null;
  if (phone) {
    return (
      <>
        <PageHeader title="Профиль" />
        <Card label="Профиль" className="profile-m">
          <div className="profile-m__head">
            <span className="profile-m__avatar" aria-hidden="true">
              {initials(profile.name)}
            </span>
            <span className="profile-m__who">
              <span className="profile-m__name">{profile.name}</span>
              <span className="profile-m__meta">
                {profile.org} · {caps.label.toLowerCase()}
              </span>
            </span>
          </div>
          <ul className="profile-m__rows">
            <Disclosure icon="policy" title="Роль" meta={`${caps.label} · назначает администратор`}>
              <p>{roleText}</p>
              {profile.keyName ? <p className="caption">Имя ключа: {profile.keyName}</p> : null}
              {rights}
              {workplaceButton}
            </Disclosure>
            <Disclosure icon="bell" title="Уведомления" meta={noticeLevelLabel(settings.noticeLevel)}>
              {levelField}
              {saveButton}
              <a className="link-btn" href={formatRoute({ name: 'settings', section: 'notifications' })}>
                Всплывающие уведомления и звук
              </a>
            </Disclosure>
          </ul>
          <button type="button" className="btn btn--outline btn--block" onClick={signOut}>
            Выйти из аккаунта
          </button>
        </Card>
      </>
    );
  }
  return (
    <>
      <PageHeader title="Профиль и предпочтения" subtitle="Настройки отображения и уведомлений" />
      <div className="grid-policy profile">
        <Card title={profile.name} titleId="profile-title">
          <dl className="facts">
            <div>
              <dt>Организация</dt>
              <dd>{profile.org}</dd>
            </div>
            <div>
              <dt>Роль (назначает администратор)</dt>
              <dd>{caps.label}</dd>
            </div>
            {profile.keyName ? (
              <div>
                <dt>Имя ключа доступа</dt>
                <dd>{profile.keyName}</dd>
              </div>
            ) : null}
          </dl>
          {levelField}
          {saveButton}
          <button type="button" className="btn btn--outline btn--block" onClick={signOut}>
            Выйти
          </button>
        </Card>
        <Card title="Доступные рабочие места" titleId="workplaces-title">
          <p className="prose">{roleText}</p>
          {workplaceButton}
          {rights}
        </Card>
      </div>
    </>
  );
}

/** Поле уровня уведомлений с пояснением выбранного варианта и отметкой несохранённого изменения; hideLabel - подпись только для диктора (её повторяет строка профиля на телефоне). */
function LevelField({ value, saved, onChange, hideLabel = false }: { value: NoticeLevel; saved: NoticeLevel; onChange: (v: NoticeLevel) => void; hideLabel?: boolean }) {
  const id = useId();
  const hintId = useId();
  const hint = NOTICE_LEVELS.find((o) => o.value === value)?.hint ?? '';
  return (
    <div className="field">
      <label className={hideLabel ? 'sr-only' : 'field__label'} htmlFor={id}>
        Уведомления
      </label>
      <select
        id={id}
        className="input"
        value={value}
        aria-describedby={hintId}
        onChange={(e) => {
          onChange(NOTICE_LEVELS.find((o) => o.value === e.target.value)?.value ?? 'all');
        }}
      >
        {NOTICE_LEVELS.map((o) => (
          <option key={o.value} value={o.value}>
            {o.label}
          </option>
        ))}
      </select>
      <span className={`field__hint ${value !== saved ? 'field__hint--changed' : ''}`} id={hintId}>
        {hint}
        {value !== saved ? ' Не сохранено.' : ''}
      </span>
    </div>
  );
}

/** Строка профиля на телефоне (M32): значок, заголовок, пояснение и шеврон; нажатие раскрывает подробности. */
function Disclosure({ icon, title, meta, children }: { icon: IconName; title: string; meta: string; children: ReactNode }) {
  const [open, setOpen] = useState(false);
  const panelId = useId();
  return (
    <li>
      <button
        type="button"
        className="profile-m__row"
        aria-expanded={open}
        aria-controls={panelId}
        onClick={() => {
          setOpen((o) => !o);
        }}
      >
        <span className="profile-m__icon" aria-hidden="true">
          <Icon name={icon} size={22} />
        </span>
        <span className="profile-m__text">
          <span className="profile-m__title">{title}</span>
          <span className="profile-m__sub">{meta}</span>
        </span>
        <Icon name="chevron" size={22} className="profile-m__chev" />
      </button>
      {open ? (
        <div className="profile-m__panel" id={panelId}>
          {children}
        </div>
      ) : null}
    </li>
  );
}

/** Подписи разделов на экране «Ещё». */
const SECTION_NOTES: Partial<Record<Route['name'], string>> = {
  overview: 'Город в движении: карта и требующие внимания',
  trips: 'Рейсы и решения по ним',
  events: 'Очередь событий диспетчера',
  policies: 'Правила зачёта и их версии',
  zones: 'Зоны помех ГЛОНАСС/GPS',
  reports: 'Отчёты и экспорт',
  audit: 'Журнал действий',
  demo: 'Генератор демо-данных',
  park: 'Работа парка за период',
};

/** Раздел «Ещё» нижней панели телефона: профиль, остальные разделы, уведомления, настройки и выход. */
export function MoreScreen() {
  const { caps, signOut, demo } = useSession();
  const { state } = useLive();
  const notices = useVisibleNotices();
  const profile = useProfile();
  const rest = navItems(caps, demo !== null).slice(PHONE_TABS);
  const unread = unreadCount(notices, state.noticesReadAt);
  return (
    <>
      <PageHeader title="Ещё" />
      <Card label="Профиль">
        <a className="more-profile" href={formatRoute({ name: 'profile' })}>
          <span className="profile-m__avatar more-profile__avatar" aria-hidden="true">
            {initials(profile.name)}
          </span>
          <span className="profile-m__who">
            <span className="profile-m__name">{profile.name}</span>
            <span className="profile-m__meta">
              {profile.org} · {caps.label.toLowerCase()}
            </span>
          </span>
          <Icon name="chevron" size={22} className="profile-m__chev" />
        </a>
      </Card>
      <Card title="Разделы" titleId="more-sections-title">
        <ul className="attention">
          {rest.map((n) => (
            <li key={n.label}>
              <ListLink href={formatRoute(n.route)} icon={n.icon} tone="neutral" title={n.label} meta={SECTION_NOTES[n.route.name] ?? ''} />
            </li>
          ))}
          {caps.role !== 'manager' ? (
            <li>
              <ListLink href={formatRoute({ name: 'notifications' })} icon="bell" tone="neutral" title="Уведомления" meta={unread > 0 ? `Новых: ${String(unread)}` : 'Новых нет'} />
            </li>
          ) : null}
          <li>
            <ListLink href={formatRoute({ name: 'settings', section: '' })} icon="settings" tone="neutral" title="Настройки" meta="Оформление, уведомления, карта и данные на устройстве" />
          </li>
        </ul>
      </Card>
      <button type="button" className="btn btn--outline btn--block" onClick={signOut}>
        Выйти из аккаунта
      </button>
    </>
  );
}
