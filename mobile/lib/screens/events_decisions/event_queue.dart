import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../data/labels.dart';
import '../../data/models.dart';
import '../../data/providers.dart';
import '../../data/transit_repository.dart';
import '../../session/session.dart';
import '../../theme/tokens.dart';
import '../../widgets/components.dart';

/// Категория события очереди: нарушение, качество данных или справочное.
enum EventCategory {
  violation,
  quality,
  reference;

  /// Тег строки события.
  TagKind get tag => switch (this) { EventCategory.violation => TagKind.violation, EventCategory.quality => TagKind.dataQuality, EventCategory.reference => TagKind.reference };

  /// Фон плитки с иконкой.
  Color get tileBg => switch (this) { EventCategory.violation => AppColors.failBg, EventCategory.quality => AppColors.warnBg, EventCategory.reference => AppColors.subtle };

  /// Цвет иконки.
  Color get tileFg => switch (this) { EventCategory.violation => AppColors.fail, EventCategory.quality => AppColors.warn, EventCategory.reference => AppColors.text2 };

  /// Подпись фильтра «Только ...».
  String get filterLabel => switch (this) { EventCategory.violation => 'Только нарушения', EventCategory.quality => 'Только качество данных', EventCategory.reference => 'Только справочные' };
}

/// Событие очереди диспетчера, собранное из карточки рейса или live-положения ТС.
class QueueEvent {
  const QueueEvent({required this.id, required this.category, required this.title, required this.details, required this.icon, required this.vehicleId, required this.routeNumber, this.tripId, this.at, this.link, this.serverInWork = false});
  final String id;
  final EventCategory category;
  final String title;
  final String details;
  final String icon;
  final String vehicleId;
  final String routeNumber;
  final String? tripId;
  final DateTime? at;

  /// Экран по нажатию: доказательства, разрыв, проверка остановок или карточка рейса.
  final String? link;

  /// Сервер отметил событие как «в работе» (когда GET /api/v1/events появится).
  final bool serverInWork;
}

/// Очередь событий и время сборки.
class EventQueue {
  const EventQueue(this.items, this.loadedAt);
  final List<QueueEvent> items;
  final DateTime loadedAt;
}

/// Сколько начатых рейсов просматривать при сборке очереди.
const _maxTrips = 40;

/// Типы событий качества, при которых точка исключается из расчёта.
const _droppedPointTypes = {'POSITION_SPIKE', 'SPEED_INVALID', 'GROSS_POSITION_ERROR', 'COORD_INVALID'};

/// Очередь событий. Сервер пока не отдаёт GET /api/v1/events (notAvailable),
/// поэтому очередь собирается из карточек начатых рейсов: нарушения, разрывы,
/// события качества, стоянки и ТС без данных на рейсе.
final eventQueueProvider = FutureProvider.autoDispose<EventQueue>((ref) async {
  final repo = ref.watch(repositoryProvider);
  try {
    final server = await repo.events();
    final items = eventsFromServer(server)..sort(_byImportance);
    if (items.isNotEmpty) return EventQueue(items, DateTime.now());
  } on Object {
    // Очереди на сервере пока нет (404): собираем её из карточек рейсов.
  }
  final page = await repo.trips();
  int rank(TripListItem t) => t.result == Tri.pass && t.reasonCodes.isEmpty ? 1 : 0;
  final started = page.items.where((t) => t.lifecycle != Lifecycle.scheduled).toList()
    ..sort((a, b) {
      final r = rank(a) - rank(b);
      if (r != 0) return r;
      return (b.plannedStart ?? DateTime(2000)).compareTo(a.plannedStart ?? DateTime(2000));
    });
  final pick = started.take(_maxTrips).toList();
  Object? firstError;
  Future<TripDetail?> load(String id) async {
    try {
      return await repo.trip(id);
    } on Object catch (e) {
      firstError ??= e;
      return null;
    }
  }

  final details = <TripDetail>[];
  for (var i = 0; i < pick.length; i += 8) {
    final got = await Future.wait(pick.skip(i).take(8).map((t) => load(t.tripId)));
    details.addAll(got.whereType<TripDetail>());
  }
  final err = firstError;
  if (details.isEmpty && err != null && !(err is ApiFailure && err.kind == FailureKind.notAvailable)) throw err;
  final items = <QueueEvent>[for (final d in details) ...eventsOfTrip(d)];
  try {
    final vehicles = await repo.vehicles();
    final active = {for (final t in started.where((t) => t.lifecycle == Lifecycle.inProgress)) t.vehicleId: t};
    for (final v in vehicles.items.where((v) => v.stale || v.pos == null)) {
      final trip = active[v.deviceId];
      if (trip == null) continue;
      items.add(QueueEvent(
        id: 'nodata:${v.deviceId}',
        category: EventCategory.quality,
        title: 'Нет данных · ${v.deviceId}',
        details: [
          'маршрут ${trip.routeNumber}',
          if (v.receivedAt != null) 'последний пакет ${fmtTime(v.receivedAt)}' else 'пакетов нет',
          'рейс ${fmtTime(trip.plannedStart)}',
        ].join(' · '),
        icon: 'icon-wifi-off',
        vehicleId: v.deviceId,
        routeNumber: trip.routeNumber,
        tripId: trip.tripId,
        at: v.receivedAt,
        link: '/trips/${Uri.encodeComponent(trip.tripId)}',
      ));
    }
  } on Object {
    // Live-положения необязательны: без них очередь строится только по рейсам.
  }
  items.sort(_byImportance);
  return EventQueue(items, DateTime.now());
});

/// Порядок очереди: нарушения, качество данных, справочные; внутри - новые сверху.
int _byImportance(QueueEvent a, QueueEvent b) {
  final c = a.category.index - b.category.index;
  if (c != 0) return c;
  return (b.at ?? DateTime(2000)).compareTo(a.at ?? DateTime(2000));
}

/// Категория события по типу: нарушение, стоянка (справочно) или качество данных.
EventCategory categoryOf(String type) {
  if (isViolationType(type)) return EventCategory.violation;
  if (type == 'LONG_DWELL') return EventCategory.reference;
  return EventCategory.quality;
}

/// Строка очереди по событию контроля: заголовок, детали, иконка и переход.
/// stop - остановка события, deviation - позиция схода (с 0) среди сходов рейса для экрана доказательств.
QueueEvent describeEvent(ControlEvent e, {required String id, required String tripId, required String vehicle, required String route, EventCategory? category, StopVisit? stop, int? deviation, bool serverInWork = false}) {
  final cat = category ?? categoryOf(e.type);
  final base = '/trips/${Uri.encodeComponent(tripId)}';
  final start = e.start.earliest ?? e.start.latest;
  final num duration = e.observedDurationS > 0 ? e.observedDurationS : e.maxDurationS;
  final late = e.type.endsWith('_LATE');
  final early = e.type.endsWith('_EARLY');
  final mins = stop?.deltaS == null ? null : (stop!.deltaS!.abs() / 60).round();
  final gap = e.type == 'OBSERVATION_GAP' || e.type == 'LINK_OUTAGE' || e.type == 'GNSS_INTERFERENCE';
  String label = eventTypeLabel(e.type);
  String details;
  String icon;
  String link = base;
  if (cat == EventCategory.violation) {
    icon = late || early ? 'icon-clock' : 'icon-triangle-warning';
    if ((late || early) && mins != null) label = '${late ? 'Позже' : 'Раньше'} окна ${late ? '+' : '-'}$mins мин';
    if (e.type == 'OFF_ROUTE') {
      details = [fmtTime(start), if (e.maxDistanceM != null) fmtDistance(e.maxDistanceM), e.confirmed ? 'подтверждён' : 'не подтверждён'].join(' · ');
      if (deviation != null && deviation >= 0) link = '$base/evidence/${deviation + 1}';
    } else if (stop != null || e.stopSeq != null) {
      final stopName = stop != null ? 'ост. ${stop.name}' : 'ост. № ${e.stopSeq}';
      details = ['маршрут $route', stopName, fmtTime(stop?.actualTime ?? stop?.plannedTime ?? start)].join(' · ');
      link = '$base/check';
    } else {
      details = ['маршрут $route', fmtTime(start), if (e.maxDistanceM != null) fmtDistance(e.maxDistanceM)].join(' · ');
    }
  } else if (cat == EventCategory.reference) {
    icon = 'icon-clock';
    details = [fmtTime(start), fmtDuration(duration), if (stop != null) 'ост. ${stop.name}' else 'маршрут $route'].join(' · ');
  } else if (e.type == 'OBSERVATION_GAP' || e.type == 'LINK_OUTAGE') {
    icon = 'icon-wifi-off';
    details = 'с ${fmtTimeSec(start)} · ${fmtDuration(duration)} без пакетов';
    link = '$base/gnss-gap';
  } else {
    icon = gap ? 'icon-wifi-off' : 'icon-satellite';
    details = [
      fmtTime(start),
      if (_droppedPointTypes.contains(e.type)) 'точка исключена' else if (e.note != null && e.note!.isNotEmpty) e.note!,
      'на зачёт не влияет',
    ].join(' · ');
    if (gap) link = '$base/gnss-gap';
  }
  return QueueEvent(id: id, category: cat, title: '$label · $vehicle', details: details, icon: icon, vehicleId: vehicle, routeNumber: route, tripId: tripId, at: start, link: link, serverInWork: serverInWork);
}

/// События одного рейса: нарушения, разрывы, события качества и стоянки.
List<QueueEvent> eventsOfTrip(TripDetail d) {
  final v = d.verdict;
  final t = d.summary;
  final vehicle = t.vehicleId.isNotEmpty ? t.vehicleId : v.vehicleId;
  // Нумерация сходов совпадает с экраном доказательств (/trips/:id/evidence/:n, n с 1):
  // все OFF_ROUTE рейса в порядке самого раннего начала.
  final deviations = v.violations.where((e) => e.type == 'OFF_ROUTE').toList()
    ..sort((a, b) => (a.start.earliest ?? a.start.latest ?? DateTime(0)).compareTo(b.start.earliest ?? b.start.latest ?? DateTime(0)));
  StopVisit? stopOf(ControlEvent e) {
    for (final s in v.stops) {
      if (s.seq == e.stopSeq) return s;
    }
    return null;
  }

  var n = 0;
  QueueEvent one(ControlEvent e, [EventCategory? category]) => describeEvent(
        e,
        id: '${t.tripId}:${e.id.isNotEmpty ? e.id : '${e.type}-${n++}'}',
        tripId: t.tripId,
        vehicle: vehicle,
        route: t.routeNumber,
        category: category,
        stop: stopOf(e),
        deviation: e.type == 'OFF_ROUTE' ? deviations.indexOf(e) : null,
      );
  return [
    for (final e in v.violations) one(e, EventCategory.violation),
    for (final e in v.gaps) one(e, EventCategory.quality),
    for (final e in v.qualityEvents) one(e),
    for (final e in v.dwells) one(e, EventCategory.reference),
  ];
}

/// Очередь из ответа GET /api/v1/events, когда сервер его поддержит
/// (поля как в веб-клиенте: id, trip_id, vehicle_id, pattern_id, event, state).
List<QueueEvent> eventsFromServer(List<Map<String, dynamic>> items) => [
      for (final m in items)
        if (m['event'] is Map && m['state'] != 'closed')
          describeEvent(
            ControlEvent.fromJson((m['event'] as Map).cast<String, dynamic>()),
            id: '${m['id'] ?? ''}',
            tripId: '${m['trip_id'] ?? ''}',
            vehicle: '${m['vehicle_id'] ?? ''}',
            route: '${m['pattern_id'] ?? ''}'.split('-').first,
            serverInWork: m['state'] == 'in_progress',
          ),
    ];

/// Фильтр очереди: категория и маршрут.
class EventFilter {
  const EventFilter({this.category, this.route});
  final EventCategory? category;
  final String? route;

  bool get isActive => category != null || route != null;

  /// Подходит ли событие под фильтр.
  bool matches(QueueEvent e) => (category == null || e.category == category) && (route == null || e.routeNumber == route);

  /// Подписи активных фильтров для пустого состояния.
  List<String> get labels => [if (route != null) 'Маршрут $route', if (category != null) category!.filterLabel];
}

/// Хранит фильтр очереди событий на время входа.
class EventFilterNotifier extends Notifier<EventFilter> {
  @override
  EventFilter build() {
    ref.watch(sessionProvider.select((s) => s.repository));
    return const EventFilter();
  }

  /// Задать фильтр.
  void set(EventFilter value) => state = value;

  /// Сбросить все фильтры.
  void reset() => state = const EventFilter();
}

/// Фильтр очереди событий.
final eventFilterProvider = NotifierProvider<EventFilterNotifier, EventFilter>(EventFilterNotifier.new);

/// Хранит события, взятые в работу. Сервер пока не хранит обработку,
/// поэтому список живёт в памяти до выхода.
class InWorkNotifier extends Notifier<Set<String>> {
  @override
  Set<String> build() {
    ref.watch(sessionProvider.select((s) => s.repository));
    return const {};
  }

  /// Взять событие в работу.
  void take(String id) => state = {...state, id};

  /// Вернуть событие в новые.
  void release(String id) => state = {...state}..remove(id);
}

/// События «В работе» (локально).
final inWorkProvider = NotifierProvider<InWorkNotifier, Set<String>>(InWorkNotifier.new);
