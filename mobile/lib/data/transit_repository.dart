import 'models.dart';

/// Вид ошибки обращения к серверу.
enum FailureKind { unauthorized, forbidden, notAvailable, conflict, badRequest, network, server }

/// Типизированная ошибка API с кодом ответа и идентификатором запроса.
class ApiFailure implements Exception {
  const ApiFailure(this.kind, {this.statusCode, this.code, this.message, this.requestId});
  final FailureKind kind;
  final int? statusCode;
  final String? code;
  final String? message;
  final String? requestId;

  /// Рейс без ревизий вердикта: сервер отвечает 404 TRIP_NOT_FOUND, пока по нему нет данных.
  bool get tripNotEvaluated => code == 'TRIP_NOT_FOUND';

  /// Короткое объяснение для пользователя на русском.
  String get title => tripNotEvaluated ? 'Рейс ещё не оценён' : switch (kind) {
        FailureKind.unauthorized => 'Ключ доступа не принят',
        FailureKind.forbidden => 'Нет доступа',
        FailureKind.notAvailable => 'Раздел пока недоступен',
        FailureKind.conflict => 'Данные изменились',
        FailureKind.badRequest => 'Запрос отклонён',
        FailureKind.network => 'Нет связи с сервером',
        FailureKind.server => 'Сервер не ответил',
      };

  /// Подробность для экрана ошибки.
  String get hint => tripNotEvaluated ? 'Карточка появится, когда по рейсу придут первые данные ГЛОНАСС/GPS.' : switch (kind) {
        FailureKind.unauthorized => 'Проверьте ключ и войдите снова.',
        FailureKind.forbidden => 'Для вашей роли этот раздел закрыт.',
        FailureKind.notAvailable => 'Сервер ещё не поддерживает этот раздел.',
        FailureKind.conflict => 'Обновите экран и повторите действие.',
        FailureKind.badRequest => message ?? 'Проверьте введённые данные.',
        FailureKind.network => 'Проверьте интернет и повторите попытку.',
        FailureKind.server => 'Повторите попытку через минуту.',
      };

  @override
  String toString() => 'ApiFailure($kind, $statusCode, $code, requestId: $requestId)';
}

/// Источник данных приложения: сервер или демо-пространство.
abstract interface class TransitRepository {
  /// true для демо-пространства без ключа.
  bool get isDemo;

  /// Роль, арендатор и права ключа.
  Future<Me> me();

  /// Страница рейсов с фильтрами lifecycle, result, status, reason_code.
  Future<TripPage> trips({Map<String, String> filter = const {}, String? cursor, int limit = 200});

  /// Карточка рейса по последней ревизии.
  Future<TripDetail> trip(String tripId);

  /// Все ревизии вердикта рейса.
  Future<RevisionList> revisions(String tripId);

  /// Live-положения ТС.
  Future<VehicleList> vehicles();

  /// Сводка за дату в формате ГГГГ-ММ-ДД.
  Future<DaySummary> summary(String date);

  /// Зоны помех ГЛОНАСС/GPS.
  Future<ZoneList> zones();

  /// Журнал действий.
  Future<AuditPage> audit({String? cursor});

  /// Вариант маршрута с трассой и остановками.
  Future<RoutePattern> pattern(String patternId);

  /// Очередь событий диспетчера (сервер пока отвечает 404 - notAvailable).
  Future<List<Map<String, dynamic>>> events();

  /// Правила зачёта (сервер пока отвечает 404 - notAvailable).
  Future<Map<String, dynamic>> policy();

  /// Трек рейса (сервер пока отвечает 404 - notAvailable).
  Future<List<Map<String, dynamic>>> track(String tripId);

  /// Ручное решение диспетчера: зачёт или незачёт с причиной.
  Future<TripDetail> decide(String tripId, {required Tri result, required String reason});

  /// Пересчёт рейса инженером.
  Future<RecomputeResult> recompute(String tripId);

  /// Поток изменений WebSocket; в демо - пустой поток.
  Stream<Map<String, dynamic>> liveStream();
}
