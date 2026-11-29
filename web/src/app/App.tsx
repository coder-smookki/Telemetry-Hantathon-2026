/**
 * Корневой компонент: настройки устройства и всплывающие уведомления над
 * всем приложением (и над экраном входа), вход по ключу доступа или в
 * демо-режим, определение роли ключа, оболочка TL2 (рейл с разделами по
 * правам роли, настройками и профилем; верхняя полоса с партнёрами,
 * поиском, задержкой до сервера и уведомлениями; на телефоне - нижняя панель
 * с тремя разделами и меню «Ещё», где остальные разделы, профиль,
 * настройки, уведомления и выход) и экраны по маршруту hash-адреса. Обзор
 * во весь экран открывается без навигации и предназначен только для
 * чтения.
 */
import { useCallback, useEffect, useMemo, useState, type ReactNode, type SyntheticEvent } from 'react';
import { ApiClient } from '../api/client';
import { displayName, initials } from '../auth/profile';
import { capabilitiesFor, detectRole, homeRoute, uiRole, type UiRole } from '../auth/role';
import { browserSessionStore } from '../auth/session';
import { ConnectionStatus } from '../components/ConnectionStatus';
import { Icon } from '../components/Icon';
import { Logo, Partners, RailLogo } from '../components/Logo';
import { NoticeToasts, NotificationBell } from '../components/Notifications';
import { ToastProvider, ToastViewport } from '../components/Toasts';
import { Dialog, ErrorState, ListLink, Loading, NoAccess } from '../components/ui';
import { AuditScreen } from '../screens/Audit';
import { DemoScreen } from '../screens/Demo';
import { EtaScreen } from '../screens/Eta';
import { LinkLossScreen } from '../screens/LinkLoss';
import { ManualDecisionScreen } from '../screens/ManualDecision';
import { EvidenceScreen } from '../screens/Evidence';
import { Events } from '../screens/Events';
import { Overview } from '../screens/Overview';
import { MoreScreen, NotificationsScreen, ProfileScreen } from '../screens/Account';
import { ParkScreen, ReportsScreen } from '../screens/Park';
import { PoliciesScreen } from '../screens/Policies';
import { HelpScreen } from '../screens/Help';
import { SettingsScreen } from '../screens/Settings';
import { SignIn } from '../screens/SignIn';
import { SummaryScreen } from '../screens/Summary';
import { TripScreen } from '../screens/TripCard';
import { Trips } from '../screens/Trips';
import { Wallboard } from '../screens/Wallboard';
import { ZonesScreen } from '../screens/Zones';
import { navItems, PHONE_TABS, routeAllowed, type NavItem } from './access';
import { CityProvider } from './city';
import { LiveProvider, SessionProvider, useLive, useSession } from './context';
import { DataProvider } from './data';
import { emptyTripsQuery, formatRoute, navigate, parseRoute, type Route } from './router';
import { demoKey, demoTransport, isDemoKey, realTransport, DEMO_ENABLED, type Transport } from './transport';
import { useAsync } from './useAsync';
import { SettingsProvider } from './useSettings';

/** Текущий маршрут hash-адреса с подпиской на hashchange. */
function useRoute(): Route {
  const [route, setRoute] = useState(() => parseRoute(window.location.hash));
  useEffect(() => {
    const onChange = () => {
      setRoute(parseRoute(window.location.hash));
    };
    window.addEventListener('hashchange', onChange);
    return () => {
      window.removeEventListener('hashchange', onChange);
    };
  }, []);
  return route;
}

/** Транспорт сессии по ключу: настоящий сервер или генератор демо-данных; null - ещё не готов. */
function useTransport(apiKey: string | null): { transport: Transport | null; error: unknown } {
  const demo = apiKey !== null && isDemoKey(apiKey);
  const [loaded, setLoaded] = useState<{ transport: Transport | null; error: unknown }>({ transport: null, error: null });
  useEffect(() => {
    if (!demo) {
      return;
    }
    let alive = true;
    demoTransport().then(
      (t) => {
        if (alive) {
          setLoaded({ transport: t, error: null });
        }
      },
      (err: unknown) => {
        if (alive) {
          setLoaded({ transport: null, error: err });
        }
      },
    );
    return () => {
      alive = false;
    };
  }, [demo]);
  if (apiKey === null) {
    return { transport: null, error: null };
  }
  return demo ? loaded : { transport: realTransport, error: null };
}

/** Приложение: настройки устройства и всплывающие уведомления над экранами; область уведомлений - последней в документе. */
export function App() {
  return (
    <SettingsProvider>
      <ToastProvider>
        <Root />
        <ToastViewport />
      </ToastProvider>
    </SettingsProvider>
  );
}

/** Экран входа без ключа, проверка роли, затем оболочка с live-данными. */
function Root() {
  const store = useMemo(() => browserSessionStore(), []);
  const [apiKey, setApiKey] = useState<string | null>(() => {
    const saved = store.load();
    return saved && isDemoKey(saved) && !DEMO_ENABLED ? null : saved;
  });
  const [role, setRole] = useState<UiRole | null>(() => {
    const saved = store.loadRole();
    return saved ? uiRole(saved) : null;
  });
  const { transport, error } = useTransport(apiKey);
  const client = useMemo(() => (apiKey && transport ? new ApiClient(apiKey, '', transport.fetcher) : null), [apiKey, transport]);
  const signOut = useCallback(() => {
    store.clear();
    setApiKey(null);
    setRole(null);
  }, [store]);
  const signIn = useCallback(
    (key: string, remember: boolean, detected: UiRole) => {
      store.save(key, remember);
      store.saveRole(detected);
      setRole(detected);
      setApiKey(key);
    },
    [store],
  );
  const startDemo = useCallback(
    (r: UiRole) => {
      signIn(demoKey(r), true, r);
    },
    [signIn],
  );
  const acceptRole = useCallback(
    (r: UiRole) => {
      store.saveRole(r);
      setRole(r);
    },
    [store],
  );
  const session = useMemo(() => (client && role && transport ? { client, caps: capabilitiesFor(role), signOut, demo: transport.demo } : null), [client, role, signOut, transport]);
  if (apiKey === null) {
    return <SignIn onSignIn={signIn} onDemo={DEMO_ENABLED ? startDemo : null} />;
  }
  if (!client || !transport) {
    return (
      <main className="signin" id="main">
        <div className="signin__card">
          <Logo />
          {error ? <ErrorState error={error} onSignOut={signOut} /> : <Loading text="Запускаем генератор демо-данных" />}
        </div>
      </main>
    );
  }
  if (!session) {
    return <RoleCheck client={client} onRole={acceptRole} onSignOut={signOut} />;
  }
  return (
    <SessionProvider session={session}>
      <RoleRefresh client={client} role={session.caps.role} onRole={acceptRole} />
      <LiveProvider client={session.client} createSocket={transport.createSocket}>
        <DataProvider client={session.client}>
          <CityProvider>
            <Shell />
          </CityProvider>
        </DataProvider>
      </LiveProvider>
    </SessionProvider>
  );
}

/** Определение роли сохранённого ключа перед первым показом оболочки. */
function RoleCheck({ client, onRole, onSignOut }: { client: ApiClient; onRole: (r: UiRole) => void; onSignOut: () => void }) {
  const detected = useAsync('role', (signal) => detectRole(client, signal));
  useEffect(() => {
    if (detected.data) {
      onRole(detected.data);
    }
  }, [detected.data, onRole]);
  return (
    <main className="signin" id="main">
      <div className="signin__card">
        <Logo />
        {detected.error ? <ErrorState error={detected.error} onRetry={detected.reload} onSignOut={onSignOut} /> : <Loading text="Проверяем роль ключа" />}
      </div>
    </main>
  );
}

/** Повторная проверка роли сохранённого ключа в фоне: роль на сервере могла измениться. */
function RoleRefresh({ client, role, onRole }: { client: ApiClient; role: UiRole; onRole: (r: UiRole) => void }) {
  useEffect(() => {
    const ctrl = new AbortController();
    detectRole(client, ctrl.signal).then(
      (r) => {
        if (r !== role) {
          onRole(r);
        }
      },
      () => undefined,
    );
    return () => {
      ctrl.abort();
    };
  }, [client, role, onRole]);
  return null;
}

/** Заголовки вкладки браузера по маршрутам. */
const TITLES: Record<Route['name'], string> = {
  overview: 'Город в движении',
  trips: 'Рейсы',
  trip: 'Карточка рейса',
  evidence: 'Доказательства схода',
  vehicle: 'Разрыв наблюдений',
  events: 'События',
  policies: 'Правила зачёта',
  park: 'Работа парка',
  notifications: 'Уведомления',
  profile: 'Профиль',
  settings: 'Настройки',
  more: 'Ещё',
  reports: 'Отчёты и экспорт',
  zones: 'Зоны помех',
  summary: 'Сводка',
  audit: 'Журнал действий',
  help: 'Помощь',
  board: 'Обзор во весь экран',
  demo: 'Генератор демо-данных',
  'not-found': 'Страница не найдена',
};

/** Маршруты, которые на телефоне открываются из меню «Ещё», кроме разделов навигации. */
const MORE_ROUTES: Route['name'][] = ['profile', 'settings', 'help', 'notifications', 'more'];

/**
 * Меню «Ещё» для телефона (макеты M30 и M32): разделы, не поместившиеся в
 * нижнюю панель, профиль, настройки, уведомления, обзор во весь экран и
 * выход. Тот же состав открывается страницей по адресу "#/more".
 */
function MoreSheet({ open, onClose, items, route, name }: { open: boolean; onClose: () => void; items: NavItem[]; route: Route; name: string }) {
  const { caps, signOut } = useSession();
  return (
    <Dialog open={open} title={`Ещё · ${caps.label}`} onClose={onClose} sheet>
      <div className="dialog__body">
        <ul className="attention" aria-label="Разделы и настройки">
          {items.map((n) => (
            <li key={n.label}>
              <ListLink href={formatRoute(n.route)} icon={n.icon} tone="neutral" title={n.label} meta={TITLES[n.route.name]} current={n.match.includes(route.name)} onClick={onClose} />
            </li>
          ))}
          <li>
            <ListLink href={formatRoute({ name: 'profile' })} icon="user" tone="neutral" title="Профиль" meta={`${name || caps.label} · ${caps.label.toLowerCase()}`} current={route.name === 'profile'} onClick={onClose} />
          </li>
          <li>
            <ListLink href={formatRoute({ name: 'settings', section: '' })} icon="settings" tone="neutral" title="Настройки" meta="Оформление, уведомления, карта и данные на устройстве" current={route.name === 'settings'} onClick={onClose} />
          </li>
          <li>
            <ListLink href={formatRoute({ name: 'help' })} icon="question" tone="neutral" title="Помощь" meta="Где что находится и как выполнить задачу" current={route.name === 'help'} onClick={onClose} />
          </li>
          {caps.role !== 'manager' ? (
            <li>
              <ListLink href={formatRoute({ name: 'notifications' })} icon="bell" tone="neutral" title="Уведомления" meta="Сходы, потеря связи и рейсы на решение" current={route.name === 'notifications'} onClick={onClose} />
            </li>
          ) : null}
          <li>
            <ListLink href={formatRoute({ name: 'board' })} icon="fullscreen" tone="neutral" title="Обзор во весь экран" meta="Только чтение, для большого монитора" onClick={onClose} />
          </li>
        </ul>
        <button type="button" className="btn btn--outline btn--block" onClick={signOut}>
          <Icon name="logout" size={18} />
          Выйти
        </button>
      </div>
    </Dialog>
  );
}

/** Оболочка с рейлом, верхней полосой и экраном текущего маршрута. */
function Shell() {
  const route = useRoute();
  const { client, caps, demo, signOut } = useSession();
  const live = useLive();
  const [moreOpen, setMoreOpen] = useState(false);
  const closeMore = useCallback(() => {
    setMoreOpen(false);
  }, []);
  const me = useAsync('me', (signal) => client.me(signal));
  const nav = navItems(caps, demo !== null);
  const primary = nav.slice(0, PHONE_TABS);
  const rest = nav.slice(PHONE_TABS);
  const moreCurrent = MORE_ROUTES.includes(route.name) || (rest.some((n) => n.match.includes(route.name)) && !primary.some((n) => n.match.includes(route.name)));
  const name = displayName(me.data?.name, caps.label);
  useEffect(() => {
    document.title = `${TITLES[route.name]} - Transit lab`;
  }, [route.name]);
  useEffect(() => {
    const h = window.location.hash;
    if (homeRoute(caps.role) === 'summary' && (h === '' || h === '#' || h === '#/')) {
      window.location.replace(formatRoute({ name: 'park' }));
    }
  }, [caps.role]);
  if (route.name === 'board') {
    return live.state.connection === 'denied' ? <DeniedMain onSignOut={signOut} /> : <Wallboard />;
  }
  return (
    <div className="shell">
      <a
        className="skip-link"
        href="#main"
        onClick={(e) => {
          e.preventDefault();
          document.getElementById('main')?.focus();
        }}
      >
        К содержимому
      </a>
      <aside className="rail" aria-label="Разделы">
        <RailLogo />
        <nav aria-label="Основная навигация">
          <ul className="rail__nav">
            {nav.map((n) => (
              <li key={n.label}>
                <a className="rail-btn" href={formatRoute(n.route)} aria-current={n.match.includes(route.name) ? 'page' : undefined}>
                  <Icon name={n.icon} size={24} />
                  <span className="tip">{n.label}</span>
                </a>
              </li>
            ))}
          </ul>
        </nav>
        <div className="rail__foot">
          <a className="rail-btn" href={formatRoute({ name: 'settings', section: '' })} aria-current={route.name === 'settings' ? 'page' : undefined}>
            <Icon name="settings" size={24} />
            <span className="tip">Настройки</span>
          </a>
          <a className="rail-btn" href={formatRoute({ name: 'help' })} aria-current={route.name === 'help' ? 'page' : undefined}>
            <Icon name="question" size={24} />
            <span className="tip">Помощь</span>
          </a>
          <a className="avatar" href={formatRoute({ name: 'profile' })} aria-current={route.name === 'profile' ? 'page' : undefined}>
            <span aria-hidden="true">{initials(name)}</span>
            <span className="sr-only">
              Профиль: <span data-testid="role-badge">{caps.label}</span>
            </span>
            <span className="tip" aria-hidden="true">
              Профиль
            </span>
          </a>
        </div>
      </aside>
      <div className="shell__main">
        <TopBar notices={caps.role !== 'manager'} />
        <main id="main" tabIndex={-1} className="content">
          <RouteView route={route} />
        </main>
      </div>
      <nav className="bottom-nav" aria-label="Основная навигация (телефон)">
        {primary.map((n) => (
          <a key={n.label} className="bottom-nav__link" href={formatRoute(n.route)} aria-current={n.match.includes(route.name) ? 'page' : undefined}>
            <Icon name={n.icon} size={22} />
            <span>{n.label}</span>
          </a>
        ))}
        <button
          type="button"
          className={`bottom-nav__link bottom-nav__more ${moreCurrent ? 'bottom-nav__link--current' : ''}`}
          aria-haspopup="dialog"
          aria-expanded={moreOpen}
          onClick={() => {
            setMoreOpen(true);
          }}
        >
          <Icon name="more" size={22} />
          <span>Ещё</span>
        </button>
      </nav>
      <MoreSheet open={moreOpen} onClose={closeMore} items={rest} route={route} name={name} />
      {caps.role !== 'manager' ? <NoticeToasts /> : null}
    </div>
  );
}

/** Нет доступа к потоку данных: роль ключа не читает live-данные. */
function DeniedMain({ onSignOut }: { onSignOut: () => void }) {
  return (
    <main className="denied" id="main">
      <NoAccess onSignOut={onSignOut} />
    </main>
  );
}

/** Экран маршрута route с проверкой прав роли. */
function RouteView({ route }: { route: Route }): ReactNode {
  const { caps, signOut, demo } = useSession();
  const live = useLive();
  if (!routeAllowed(route, caps, demo !== null)) {
    const first = navItems(caps, demo !== null)[0];
    return (
      <div className="state state--empty">
        <h1 className="state__title">Раздел недоступен</h1>
        <p className="state__text">
          Роль «{caps.label}» не работает с этим разделом. <a href={first ? formatRoute(first.route) : '#/'}>Перейти к началу</a>
        </p>
      </div>
    );
  }
  if (live.state.connection === 'denied' && (route.name === 'overview' || route.name === 'events')) {
    return <NoAccess onSignOut={signOut} />;
  }
  switch (route.name) {
    case 'overview':
      return <Overview />;
    case 'trips':
      return <Trips query={route.query} />;
    case 'trip':
      return route.view === 'decision' ? <ManualDecisionScreen key={route.tripId} tripId={route.tripId} /> : route.view === 'eta' ? <EtaScreen key={route.tripId} tripId={route.tripId} /> : <TripScreen key={route.tripId} tripId={route.tripId} view={route.view} at={route.at} />;
    case 'evidence':
      return <EvidenceScreen key={`${route.tripId}/${route.eventId}`} tripId={route.tripId} eventId={route.eventId} />;
    case 'vehicle':
      return <LinkLossScreen key={route.deviceId} deviceId={route.deviceId} />;
    case 'events':
      return <Events query={route.query} />;
    case 'policies':
      return <PoliciesScreen />;
    case 'park':
      return <ParkScreen />;
    case 'notifications':
      return <NotificationsScreen />;
    case 'profile':
      return <ProfileScreen />;
    case 'settings':
      return <SettingsScreen section={route.section} />;
    case 'help':
      return <HelpScreen />;
    case 'more':
      return <MoreScreen />;
    case 'reports':
      return <ReportsScreen />;
    case 'zones':
      return <ZonesScreen />;
    case 'summary':
      return <SummaryScreen query={route.query} />;
    case 'audit':
      return <AuditScreen />;
    case 'demo':
      return <DemoScreen />;
    case 'board':
      return <Wallboard />;
    case 'not-found':
      return (
        <div className="state state--empty">
          <h1 className="state__title">Страница не найдена</h1>
          <p className="state__text">
            Адрес {route.path} не относится к приложению. <a href="#/">Перейти к началу</a>
          </p>
        </div>
      );
  }
}

/** Верхняя полоса: партнёры, поиск рейса или ТС, задержка до сервера с историей связи и уведомления; выход - в профиле, на телефоне - в меню «Ещё». */
function TopBar({ notices }: { notices: boolean }) {
  const [q, setQ] = useState('');
  const search = (ev: SyntheticEvent) => {
    ev.preventDefault();
    navigate({ name: 'trips', query: { ...emptyTripsQuery, q: q.trim() } });
  };
  return (
    <header className="topbar">
      <span className="topbar__brand">
        <RailLogo />
      </span>
      <Partners />
      <form className="search" role="search" aria-label="Поиск рейса" onSubmit={search}>
        <Icon name="search" size={18} />
        <label className="sr-only" htmlFor="global-search">
          Найти автобус, рейс или маршрут
        </label>
        <input
          id="global-search"
          type="search"
          placeholder="Найти автобус, рейс или маршрут"
          value={q}
          onChange={(e) => {
            setQ(e.target.value);
          }}
        />
      </form>
      <ConnectionStatus />
      {notices ? <NotificationBell /> : null}
    </header>
  );
}
