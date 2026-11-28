/**
 * Корневой компонент: вход по ключу доступа, оболочка с навигацией
 * (боковая панель на широком экране, нижняя панель на телефоне), полоса
 * свежести данных и экраны по маршруту hash-адреса. Табло открывается
 * без навигации и предназначено только для чтения.
 */
import { useCallback, useEffect, useMemo, useState, type ReactNode } from 'react';
import { ApiClient } from '../api/client';
import { browserSessionStore } from '../auth/session';
import { Icon, type IconName } from '../components/Icon';
import { Logo } from '../components/Logo';
import { NoAccess } from '../components/ui';
import { timeZoneLabel } from '../domain/format';
import { freshnessView } from '../live/freshness';
import { Events } from '../screens/Events';
import { Overview } from '../screens/Overview';
import { SignIn } from '../screens/SignIn';
import { TripCardScreen } from '../screens/TripCard';
import { Trips } from '../screens/Trips';
import { Wallboard } from '../screens/Wallboard';
import { LiveProvider, SessionProvider, useLive, useSession } from './context';
import { formatRoute, parseRoute, type Route } from './router';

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

/** Приложение: экран входа без ключа, иначе оболочка с live-данными. */
export function App() {
  const store = useMemo(() => browserSessionStore(), []);
  const [apiKey, setApiKey] = useState<string | null>(() => store.load());
  const client = useMemo(() => (apiKey ? new ApiClient(apiKey) : null), [apiKey]);
  const signOut = useCallback(() => {
    store.clear();
    setApiKey(null);
  }, [store]);
  const signIn = useCallback(
    (key: string, remember: boolean) => {
      store.save(key, remember);
      setApiKey(key);
    },
    [store],
  );
  const session = useMemo(() => (client ? { client, signOut } : null), [client, signOut]);
  if (!session) {
    return <SignIn onSignIn={signIn} />;
  }
  return (
    <SessionProvider session={session}>
      <LiveProvider client={session.client}>
        <Shell />
      </LiveProvider>
    </SessionProvider>
  );
}

/** Пункты навигации. */
const NAV: { route: Route; label: string; icon: IconName; match: Route['name'][] }[] = [
  { route: { name: 'overview' }, label: 'Обзор', icon: 'overview', match: ['overview'] },
  { route: { name: 'trips', query: { lifecycle: '', result: '', status: '', q: '' } }, label: 'Рейсы', icon: 'trips', match: ['trips', 'trip'] },
  { route: { name: 'events' }, label: 'События', icon: 'events', match: ['events'] },
  { route: { name: 'board' }, label: 'Табло', icon: 'board', match: ['board'] },
];

/** Оболочка с навигацией и экраном текущего маршрута. */
function Shell() {
  const route = useRoute();
  const { signOut } = useSession();
  const live = useLive();
  useEffect(() => {
    const titles: Record<Route['name'], string> = {
      overview: 'Обзор',
      trips: 'Рейсы',
      trip: 'Карточка рейса',
      events: 'События',
      board: 'Табло',
      'not-found': 'Страница не найдена',
    };
    document.title = `${titles[route.name]} - Transit Lab`;
  }, [route.name]);
  if (live.state.connection === 'denied') {
    return (
      <main className="denied" id="main">
        <NoAccess onSignOut={signOut} />
      </main>
    );
  }
  if (route.name === 'board') {
    return <Wallboard />;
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
            {NAV.map((n) => (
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
          <p className="sidebar__note">Время на экранах: местное, {timeZoneLabel(new Date(live.now))}</p>
          <button type="button" className="btn btn--outline btn--block" onClick={signOut}>
            <Icon name="logout" size={18} />
            Выйти
          </button>
        </div>
      </aside>
      <div className="shell__main">
        <TopBar onSignOut={signOut} />
        <main id="main" tabIndex={-1} className="content">
          <RouteView route={route} />
        </main>
      </div>
      <nav className="bottom-nav" aria-label="Основная навигация (телефон)">
        {NAV.map((n) => (
          <a key={n.label} className="bottom-nav__link" href={formatRoute(n.route)} aria-current={n.match.includes(route.name) ? 'page' : undefined}>
            <Icon name={n.icon} size={22} />
            <span>{n.label}</span>
          </a>
        ))}
      </nav>
    </div>
  );
}

/** Экран маршрута route. */
function RouteView({ route }: { route: Route }): ReactNode {
  switch (route.name) {
    case 'overview':
      return <Overview />;
    case 'trips':
      return <Trips query={route.query} />;
    case 'trip':
      return <TripCardScreen key={route.tripId} tripId={route.tripId} />;
    case 'events':
      return <Events />;
    case 'board':
      return <Wallboard />;
    case 'not-found':
      return (
        <div className="state state--empty">
          <p className="state__title">Страница не найдена</p>
          <p className="state__text">
            Адрес {route.path} не относится к приложению. <a href="#/">Перейти к обзору</a>
          </p>
        </div>
      );
  }
}

/** Верхняя полоса: свежесть данных, логотип на телефоне и выход. */
function TopBar({ onSignOut }: { onSignOut: () => void }) {
  return (
    <header className="topbar">
      <div className="topbar__brand">
        <Logo />
      </div>
      <FreshnessBadge />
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
