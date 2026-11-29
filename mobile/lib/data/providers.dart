import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:intl/intl.dart';

import '../session/session.dart';
import 'demo_repository.dart';
import 'labels.dart' show networkTime;
import 'models.dart';
import 'transit_repository.dart';

/// Репозиторий текущего входа; без входа - ошибка unauthorized.
final repositoryProvider = Provider<TransitRepository>((ref) {
  final repo = ref.watch(sessionProvider.select((s) => s.repository));
  if (repo == null) throw const ApiFailure(FailureKind.unauthorized);
  return repo;
});

/// Дата сводки: в демо - дата демо-данных, иначе сегодня.
final summaryDateProvider = Provider<String>((ref) {
  final demo = ref.watch(sessionProvider.select((s) => s.isDemo));
  return demo ? DemoRepository.summaryDate : DateFormat('yyyy-MM-dd').format(networkTime(DateTime.now()));
});

/// Список рейсов с фильтром в виде строки запроса ("" - все рейсы).
final tripsProvider = FutureProvider.autoDispose.family<TripPage, String>((ref, filter) {
  final f = filter.isEmpty ? <String, String>{} : Uri.splitQueryString(filter);
  return ref.watch(repositoryProvider).trips(filter: f);
});

/// Карточка рейса.
final tripProvider = FutureProvider.autoDispose.family<TripDetail, String>((ref, id) => ref.watch(repositoryProvider).trip(id));

/// Ревизии рейса.
final revisionsProvider = FutureProvider.autoDispose.family<RevisionList, String>((ref, id) => ref.watch(repositoryProvider).revisions(id));

/// Live-положения ТС.
final vehiclesProvider = FutureProvider.autoDispose<VehicleList>((ref) => ref.watch(repositoryProvider).vehicles());

/// Сводка за дату summaryDateProvider.
final summaryProvider = FutureProvider.autoDispose<DaySummary>((ref) => ref.watch(repositoryProvider).summary(ref.watch(summaryDateProvider)));

/// Зоны помех ГЛОНАСС/GPS.
final zonesProvider = FutureProvider.autoDispose<ZoneList>((ref) => ref.watch(repositoryProvider).zones());

/// Журнал действий.
final auditProvider = FutureProvider.autoDispose<AuditPage>((ref) => ref.watch(repositoryProvider).audit());

/// Вариант маршрута; кэшируется по id на всё время входа.
final patternProvider = FutureProvider.family<RoutePattern, String>((ref, id) => ref.watch(repositoryProvider).pattern(id));

/// Очередь событий (пока 404 - FailureKind.notAvailable).
final eventsProvider = FutureProvider.autoDispose<List<Map<String, dynamic>>>((ref) => ref.watch(repositoryProvider).events());

/// Правила зачёта (пока 404 - FailureKind.notAvailable).
final policyProvider = FutureProvider.autoDispose<Map<String, dynamic>>((ref) => ref.watch(repositoryProvider).policy());

/// Трек рейса (пока 404 - FailureKind.notAvailable).
final trackProvider = FutureProvider.autoDispose.family<List<Map<String, dynamic>>, String>((ref, id) => ref.watch(repositoryProvider).track(id));

/// Поток изменений WebSocket (в демо пустой).
final liveStreamProvider = StreamProvider.autoDispose<Map<String, dynamic>>((ref) => ref.watch(repositoryProvider).liveStream());

/// Повторять запрос только при сетевых и серверных ошибках.
Duration? retryPolicy(int retryCount, Object error) {
  if (retryCount >= 3) return null;
  if (error is ApiFailure && (error.kind == FailureKind.network || error.kind == FailureKind.server)) {
    return Duration(milliseconds: 400 * (1 << retryCount));
  }
  return null;
}
