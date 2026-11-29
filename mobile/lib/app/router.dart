import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../screens/auth_more/audit_screen.dart';
import '../screens/auth_more/no_access_screen.dart';
import '../screens/auth_more/notifications_screen.dart';
import '../screens/auth_more/profile_screen.dart';
import '../screens/auth_more/sign_in_screen.dart';
import '../screens/auth_more/workspace_more_screen.dart';
import '../screens/events_decisions/events_screen.dart';
import '../screens/events_decisions/manual_credit_saved_screen.dart';
import '../screens/events_decisions/manual_credit_screen.dart';
import '../screens/events_decisions/rules_screen.dart';
import '../screens/evidence/deviation_evidence_screen.dart';
import '../screens/evidence/gnss_gap_screen.dart';
import '../screens/evidence/replay_screen.dart';
import '../screens/evidence/stops_credit_screen.dart';
import '../screens/overview_park/overview_screen.dart';
import '../screens/overview_park/park_performance_screen.dart';
import '../screens/overview_park/report_progress_screen.dart';
import '../screens/overview_park/reports_screen.dart';
import '../screens/trips/all_stops_screen.dart';
import '../screens/trips/trip_card_screen.dart';
import '../screens/trips/trips_screen.dart';
import '../session/session.dart';
import '../widgets/app_scaffold.dart';
import 'shell.dart';

/// Сигнал пересчёта переходов при смене входа.
class _RouterRefresh extends ChangeNotifier {
  void ping() => notifyListeners();
}

final _rootKey = GlobalKey<NavigatorState>();

String _id(GoRouterState s) => s.pathParameters['id'] ?? '';

/// Маршрутизатор: вход, вкладки Обзор, Рейсы, События, Ещё и экраны макетов.
final routerProvider = Provider<GoRouter>((ref) {
  final refresh = _RouterRefresh();
  ref.listen(sessionProvider.select((s) => (s.status, s.isSignedIn)), (_, _) => refresh.ping());
  ref.onDispose(refresh.dispose);
  final router = GoRouter(
    navigatorKey: _rootKey,
    initialLocation: '/',
    refreshListenable: refresh,
    redirect: (context, state) {
      final s = ref.read(sessionProvider);
      final loc = state.matchedLocation;
      if (s.status == SessionStatus.restoring) return loc == '/' ? null : '/';
      if (!s.isSignedIn) return loc == '/sign-in' ? null : '/sign-in';
      if (loc == '/' || loc == '/sign-in') return '/overview';
      return null;
    },
    routes: [
      GoRoute(path: '/', builder: (_, _) => const _Splash()),
      GoRoute(path: '/sign-in', builder: (_, _) => const SignInScreen()),
      GoRoute(path: '/no-access', parentNavigatorKey: _rootKey, builder: (_, _) => const NoAccessScreen()),
      StatefulShellRoute.indexedStack(
        builder: (context, state, shell) => AppShell(shell: shell),
        branches: [
          StatefulShellBranch(routes: [
            GoRoute(path: '/overview', builder: (_, _) => const OverviewScreen()),
            GoRoute(path: '/park', builder: (_, _) => const ParkPerformanceScreen()),
            GoRoute(path: '/reports', builder: (_, _) => const ReportsScreen(), routes: [
              GoRoute(path: 'progress', builder: (_, _) => const ReportProgressScreen()),
            ]),
          ]),
          StatefulShellBranch(routes: [
            GoRoute(path: '/trips', builder: (_, _) => const TripsScreen(), routes: [
              GoRoute(path: ':id', builder: (_, s) => TripCardScreen(tripId: _id(s)), routes: [
                GoRoute(path: 'stops', builder: (_, s) => AllStopsScreen(tripId: _id(s))),
                GoRoute(path: 'check', builder: (_, s) => StopsCreditScreen(tripId: _id(s))),
                GoRoute(path: 'evidence/:n', builder: (_, s) => DeviationEvidenceScreen(tripId: _id(s), index: int.tryParse(s.pathParameters['n'] ?? '') ?? 0)),
                GoRoute(path: 'replay', builder: (_, s) => ReplayScreen(tripId: _id(s))),
                GoRoute(path: 'gnss-gap', builder: (_, s) => GnssGapScreen(tripId: _id(s))),
                GoRoute(path: 'decision', builder: (_, s) => ManualCreditScreen(tripId: _id(s)), routes: [
                  GoRoute(path: 'saved', builder: (_, s) => ManualCreditSavedScreen(tripId: _id(s))),
                ]),
              ]),
            ]),
          ]),
          StatefulShellBranch(routes: [
            GoRoute(path: '/events', builder: (_, _) => const EventsScreen()),
          ]),
          StatefulShellBranch(routes: [
            GoRoute(path: '/more', builder: (_, _) => const WorkspaceMoreScreen()),
            GoRoute(path: '/profile', builder: (_, _) => const ProfileScreen()),
            GoRoute(path: '/notifications', builder: (_, _) => const NotificationsScreen()),
            GoRoute(path: '/rules', builder: (_, _) => const RulesScreen()),
            GoRoute(path: '/audit', builder: (_, _) => const AuditScreen()),
          ]),
        ],
      ),
    ],
  );
  ref.onDispose(router.dispose);
  return router;
});

class _Splash extends StatelessWidget {
  const _Splash();
  @override
  Widget build(BuildContext context) => const Scaffold(body: GlowBackground(child: Center(child: TransitLogo())));
}
