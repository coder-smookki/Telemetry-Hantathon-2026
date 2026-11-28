/**
 * Корневой компонент: вход по ключу доступа, определение роли ключа,
 * оболочка с навигацией по правам роли (боковая панель на широком экране,
 * нижняя панель на телефоне), верхняя полоса с поиском рейса, свежестью
 * данных и уведомлениями, всплывающие уведомления, режим высокой
 * контрастности и экраны по маршруту hash-адреса. Обзор во весь экран
 * открывается без навигации и предназначен только для чтения.
 */
import { useCallback, useEffect, useMemo, useState, type ReactNode, type SyntheticEvent } from 'react';
import { ApiClient } from '../api/client';
import { capabilitiesFor, detectRole, homeRoute, uiRole, type UiRole } from '../auth/role';
import { browserSessionStore } from '../auth/session';
import { Icon, type IconName } from '../components/Icon';
import { Logo } from '../components/Logo';
import { NotificationBell, ToastStack } from '../components/Notifications';
import { ErrorState, Loading, NoAccess } from '../components/ui';
import { timeZoneLabel } from '../domain/format';
import { freshnessView } from '../live/freshness';
import { AuditScreen } from '../screens/Audit';
import { Events } from '../screens/Events';
import { Overview } from '../screens/Overview';
import { SignIn } from '../screens/SignIn';
import { SummaryScreen } from '../screens/Summary';
import { TripCardScreen } from '../screens/TripCard';
import { Trips } from '../screens/Trips';
import { Wallboard } from '../screens/Wallboard';
import { ZonesScreen } from '../screens/Zones';
import { navItems, routeAllowed } from './access';
import { LiveProvider, SessionProvider, useLive, useSession } from './context';
import { emptyTripsQuery, formatRoute, navigate, parseRoute, type Route } from './router';
import { useAsync } from './useAsync';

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

/** Имя записи с режимом высокой контрастности. */
const CONTRAST_KEY = 'transitlab.contrast';

/** Режим высокой контрастности: значение и переключатель; сохраняется на устройстве. */
function useContrast(): [boolean, () => void] {
  const [high, setHigh] = useState(() => {
    try {
      return window.localStorage.getItem(CONTRAST_KEY) === 'high';
    } catch {
      return false;
    }
  });
  useEffect(() => {
    document.documentElement.dataset.contrast = high ? 'high' : 'normal';
    try {
      if (high) {
        window.localStorage.setItem(CONTRAST_KEY, 'high');
      } else {
        window.localStorage.removeItem(CONTRAST_KEY);
      }
    } catch {
      return;
    }
  }, [high]);
  const toggle = useCallback(() => {
    setHigh((h) => !h);
  }, []);
  return [high, toggle];
}

/** Приложение: экран входа без ключа, проверка роли, затем оболочка с live-данными. */
export function App() {
  const store = useMemo(() => browserSessionStore(), []);
  const [apiKey, setApiKey] = useState<string | null>(() => store.load());
  const [role, setRole] = useState<UiRole | null>(() => {
    const saved = store.loadRole();
    return saved ? uiRole(saved) : null;
  });
  const client = useMemo(() => (apiKey ? new ApiClient(apiKey) : null), [apiKey]);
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
  const acceptRole = useCallback(
    (r: UiRole) => {
      store.saveRole(r);
      setRole(r);
    },
    [store],
  );
  const session = useMemo(() => (client && role ? { client, caps: capabilitiesFor(role), signOut } : null), [client, role, signOut]);
  if (!client) {
    return <SignIn onSignIn={signIn} />;
  }
  if (!session) {
    return <RoleCheck client={client} onRole={acceptRole} onSignOut={signOut} />;
  }
  return (
    <SessionProvider session={session}>
      <RoleRefresh client={client} role={session.caps.role} onRole={acceptRole} />
      <LiveProvider client={session.client}>
        <Shell />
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
  overview: 'Обзор',
  trips: 'Рейсы',
  trip: 'Карточка рейса',
  events: 'События',
  zones: 'Зоны помех',
  summary: 'Сводка',
  audit: 'Журнал действий',
  board: 'Обзор во весь экран',
  'not-found': 'Страница не найдена',
};

/** Оболочка с навигацией и экраном текущего маршрута. */
function Shell() {
  const route = useRoute();
  const { signOut, caps } = useSession();
  const live = useLive();
  const [highContrast, toggleContrast] = useContrast();
  const nav = navItems(caps);
  useEffect(() => {
    document.title = `${TITLES[route.name]} - Transit Lab`;
  }, [route.name]);
  useEffect(() => {
    const h = window.location.hash;
    if (homeRoute(caps.role) === 'summary' && (h === '' || h === '#' || h === '#/')) {
      window.location.replace(formatRoute({ name: 'summary', date: '' }));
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
      <aside className="sidebar" aria-label="Разделы">
        <Logo />
        <nav aria-label="Основная навигация">
          <ul className="nav">
            {nav.map((n) => (
              <li key={n.label}>
                <a className="nav__link" href={formatRoute(n.route)} aria-current={n.match.includes(route.name) ? 'page' : undefined}>
                  <Icon name={n.icon} />
                  <span>{n.label}</span>
                </a>
              </li>
            ))}
          </ul>
        </nav>
        <div className="sidebar__foot">
          <button type="button" className="btn btn--outline btn--block btn--sm" aria-pressed={highContrast} onClick={toggleContrast}>
            <Icon name="contrast" size={18} />
            Высокий контраст
          </button>
          <p className="sidebar__note">Время на экранах: местное, {timeZoneLabel(new Date(live.now))}</p>
          <div className="role-card">
            <span className="role-card__avatar" aria-hidden="true">
              <Icon name="user" size={20} />
            </span>
            <span className="role-card__body">
              <span className="role-card__label">Роль ключа</span>
              <span className="role-card__role" data-testid="role-badge">
                {caps.label}
              </span>
            </span>
          </div>
          <button type="button" className="btn btn--outline btn--block" onClick={signOut}>
            <Icon name="logout" size={18} />
            Выйти
          </button>
        </div>
      </aside>
      <div className="shell__main">
        <TopBar onSignOut={signOut} highContrast={highContrast} onToggleContrast={toggleContrast} notices={caps.role !== 'manager'} />
        <main id="main" tabIndex={-1} className="content">
          <RouteView route={route} />
        </main>
      </div>
      <nav className="bottom-nav" aria-label="Основная навигация (телефон)">
        {nav.map((n) => (
          <a key={n.label} className="bottom-nav__link" href={formatRoute(n.route)} aria-current={n.match.includes(route.name) ? 'page' : undefined}>
            <Icon name={n.icon} size={22} />
            <span>{n.label}</span>
          </a>
        ))}
      </nav>
      {caps.role !== 'manager' ? <ToastStack /> : null}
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
  const { caps, signOut } = useSession();
  const live = useLive();
  if (!routeAllowed(route, caps)) {
    const first = navItems(caps)[0];
    return (
      <div className="state state--empty">
        <p className="state__title">Раздел недоступен</p>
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
      return <TripCardScreen key={route.tripId} tripId={route.tripId} />;
    case 'events':
      return <Events />;
    case 'zones':
      return <ZonesScreen />;
    case 'summary':
      return <SummaryScreen date={route.date} />;
    case 'audit':
      return <AuditScreen />;
    case 'board':
      return <Wallboard />;
    case 'not-found':
      return (
        <div className="state state--empty">
          <p className="state__title">Страница не найдена</p>
          <p className="state__text">
            Адрес {route.path} не относится к приложению. <a href="#/">Перейти к началу</a>
          </p>
        </div>
      );
  }
}

/** Верхняя полоса: поиск рейса или ТС, свежесть данных, уведомления, контрастность и выход. */
function TopBar({ onSignOut, highContrast, onToggleContrast, notices }: { onSignOut: () => void; highContrast: boolean; onToggleContrast: () => void; notices: boolean }) {
  const [q, setQ] = useState('');
  const search = (ev: SyntheticEvent) => {
    ev.preventDefault();
    navigate({ name: 'trips', query: { ...emptyTripsQuery, q: q.trim() } });
  };
  return (
    <header className="topbar">
      <div className="topbar__brand">
        <Logo />
      </div>
      <form className="topbar__search" role="search" aria-label="Поиск рейса" onSubmit={search}>
        <Icon name="search" size={18} />
        <label className="sr-only" htmlFor="global-search">
          Найти рейс или ТС
        </label>
        <input
          id="global-search"
          className="topbar__input"
          type="search"
          placeholder="Найти рейс или ТС"
          value={q}
          onChange={(e) => {
            setQ(e.target.value);
          }}
        />
      </form>
      <FreshnessBadge />
      {notices ? <NotificationBell /> : null}
      <button type="button" className="icon-btn topbar__contrast" aria-pressed={highContrast} aria-label="Высокая контрастность" onClick={onToggleContrast}>
        <Icon name="contrast" />
      </button>
      <button type="button" className="icon-btn topbar__logout" onClick={onSignOut} aria-label="Выйти">
        <Icon name="logout" />
      </button>
    </header>
  );
}

/** Метка свежести данных потока; при отсутствии сети и устаревших данных - заметная полоса. */
export function FreshnessBadge() {
  const { state, online, now } = useLive();
  const f = freshnessView(state, online, now);
  const icon: IconName = f.kind === 'offline' ? 'offline' : f.kind === 'live' ? 'signal' : f.kind === 'stale' ? 'alert' : 'clock';
  return (
    <div className={`freshness freshness--${f.kind}`}>
      <Icon name={icon} size={18} />
      <span className="freshness__label" role="status">
        {f.label}
      </span>
      <span className="freshness__detail">{f.detail}</span>
    </div>
  );
}
