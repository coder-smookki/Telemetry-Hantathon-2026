Transit Lab mobile - карта маршрутов и файлов экранов

Маршрут -> файл (класс) [макет mobile/design/figma]
/sign-in -> lib/screens/auth_more/sign_in_screen.dart (SignInScreen) [M33]
/more -> lib/screens/auth_more/workspace_more_screen.dart (WorkspaceMoreScreen) [M30]
/profile -> lib/screens/auth_more/profile_screen.dart (ProfileScreen) [M32]
/notifications -> lib/screens/auth_more/notifications_screen.dart (NotificationsScreen) [M31]
/no-access -> lib/screens/auth_more/no_access_screen.dart (NoAccessScreen) [M40]
/audit -> lib/screens/auth_more/audit_screen.dart (AuditScreen) [-]
/overview -> lib/screens/overview_park/overview_screen.dart (OverviewScreen) [M01]
/park -> lib/screens/overview_park/park_performance_screen.dart (ParkPerformanceScreen) [M16]
/reports -> lib/screens/overview_park/reports_screen.dart (ReportsScreen) [M17]
/reports/progress -> lib/screens/overview_park/report_progress_screen.dart (ReportProgressScreen) [M41]
(состояние /overview) -> lib/screens/overview_park/data_stale_view.dart (DataStaleView) [M38]
/trips -> lib/screens/trips/trips_screen.dart (TripsScreen) [M02]
/trips/:id -> lib/screens/trips/trip_card_screen.dart (TripCardScreen) [M03]
/trips/:id/stops -> lib/screens/trips/all_stops_screen.dart (AllStopsScreen) [M34]
(состояние /trips/:id) -> lib/screens/trips/trip_loading_view.dart (TripLoadingView) [M39]
(состояние любого экрана) -> lib/screens/trips/load_failed_view.dart (LoadFailedView) [M37]
/trips/:id/check -> lib/screens/evidence/stops_credit_screen.dart (StopsCreditScreen) [M06]
/trips/:id/evidence/:n -> lib/screens/evidence/deviation_evidence_screen.dart (DeviationEvidenceScreen) [M05]
/trips/:id/replay -> lib/screens/evidence/replay_screen.dart (ReplayScreen) [M07]
/trips/:id/gnss-gap -> lib/screens/evidence/gnss_gap_screen.dart (GnssGapScreen) [M35]
/events -> lib/screens/events_decisions/events_screen.dart (EventsScreen) [M04]
(состояние /events) -> lib/screens/events_decisions/no_events_view.dart (NoEventsView) [M36]
/trips/:id/decision -> lib/screens/events_decisions/manual_credit_screen.dart (ManualCreditScreen) [M29]
/trips/:id/decision/saved -> lib/screens/events_decisions/manual_credit_saved_screen.dart (ManualCreditSavedScreen) [M42]
/rules -> lib/screens/events_decisions/rules_screen.dart (RulesScreen) [M11]

Группы: auth_more (M33, M30, M32, M31, M40 + /audit без макета), overview_park (M01, M16, M17, M41, M38), trips (M02, M03, M34, M39, M37), evidence (M06, M05, M07, M35), events_decisions (M04, M36, M29, M42, M11).
Вкладки (StatefulShellRoute, lib/app/router.dart): 0 Обзор - /overview, /park, /reports, /reports/progress; 1 Рейсы - /trips и /trips/:id/...; 2 События - /events; 3 Ещё - /more, /profile, /notifications, /rules, /audit.
Вне вкладок: /sign-in, /no-access, / (заставка восстановления входа).
Состояния (M38, M39, M37, M36) - виджеты без своего маршрута, их показывают экраны-хозяева.
