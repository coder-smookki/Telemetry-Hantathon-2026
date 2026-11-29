import 'dart:math' as math;

import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../data/models.dart';
import '../../data/providers.dart';

/// Через сколько секунд без новых точек положение ТС считается устаревшим.
const vehicleStaleAfterS = 45;

/// Через сколько секунд без успешного обновления данные экрана считаются устаревшими.
const screenStaleAfterS = 90;

/// Типы событий, которые считаются сходом с маршрута.
const deviationTypes = {'OFF_ROUTE', 'ODOMETER_DETOUR'};

/// Русское множественное число: 1 сход, 2 схода, 5 сходов.
String plural(int n, String one, String few, String many) {
  final m10 = n % 10;
  final m100 = n % 100;
  if (m10 == 1 && m100 != 11) return one;
  if (m10 >= 2 && m10 <= 4 && (m100 < 12 || m100 > 14)) return few;
  return many;
}

/// Сколько прошло: "8 с", "1 мин 55 с", "2 ч 5 мин".
String agoLabel(int seconds) {
  final s = math.max(0, seconds);
  if (s < 60) return '$s с';
  if (s < 3600) {
    final rest = s % 60;
    return rest == 0 ? '${s ~/ 60} мин' : '${s ~/ 60} мин $rest с';
  }
  final min = (s % 3600) ~/ 60;
  return min == 0 ? '${s ~/ 3600} ч' : '${s ~/ 3600} ч $min мин';
}

/// Возраст положения ТС в секундах относительно часов сервера; null - времени приёма нет.
int? vehicleAgeS(Vehicle v, DateTime serverNow) => v.receivedAt == null ? null : serverNow.difference(v.receivedAt!).inSeconds;

/// Положение ТС устарело: флаг сервера или больше 45 с без новых точек.
bool isVehicleStale(Vehicle v, DateTime serverNow) {
  if (v.stale) return true;
  final age = vehicleAgeS(v, serverNow);
  return age == null || age > vehicleStaleAfterS;
}

/// Возраст самого свежего положения в секундах на момент ответа сервера; null - данных нет.
int? freshestAgeS(VehicleList list, DateTime fetchedAt) {
  final now = list.serverTime ?? fetchedAt;
  int? best;
  for (final v in list.items) {
    final a = vehicleAgeS(v, now);
    if (a != null && (best == null || a < best)) best = a;
  }
  return best;
}

/// Счётчики плитки «Требуют внимания»: сходы, другие незачёты, нет связи, итог не определён.
class AttentionCounts {
  const AttentionCounts({this.offRoute = 0, this.otherFail = 0, this.noLink = 0, this.unknown = 0});
  final int offRoute;
  final int otherFail;
  final int noLink;
  final int unknown;
  int get total => offRoute + otherFail + noLink + unknown;

  /// Считает рейсы по списку trips и признакам устаревания ТС staleByDevice.
  factory AttentionCounts.of(List<TripListItem> trips, Map<String, bool> staleByDevice) {
    var off = 0, other = 0, lost = 0, unknown = 0;
    for (final t in trips) {
      if (t.lifecycle == Lifecycle.scheduled) continue;
      if (t.result == Tri.fail) {
        if (t.reasonCodes.any(deviationTypes.contains)) {
          off++;
        } else {
          other++;
        }
      } else if (t.lifecycle == Lifecycle.inProgress && staleByDevice[t.vehicleId] == true) {
        lost++;
      } else if (t.lifecycle == Lifecycle.inProgress && t.result == Tri.unknown) {
        unknown++;
      }
    }
    return AttentionCounts(offRoute: off, otherFail: other, noLink: lost, unknown: unknown);
  }

  /// Строка разбивки: "1 сход · 1 нет связи · 2 не определено".
  String get breakdown {
    final parts = [
      if (offRoute > 0) '$offRoute ${plural(offRoute, 'сход', 'схода', 'сходов')}',
      if (otherFail > 0) '$otherFail незачёт',
      if (noLink > 0) '$noLink нет связи',
      if (unknown > 0) '$unknown не определено',
    ];
    return parts.isEmpty ? 'Всё в порядке' : parts.join(' · ');
  }
}

/// Группа причины незачёта для разбивки на экране «Работа парка».
String reasonGroup(String code) => switch (code) {
      'OFF_ROUTE' || 'ODOMETER_DETOUR' => 'сход',
      'MISSED_STOP' || 'STOP_EARLY' || 'STOP_LATE' || 'CHECKPOINT_MISSED' || 'CHECKPOINT_EARLY' || 'CHECKPOINT_LATE' => 'КП и остановки',
      'ROUTE_NOT_COMPLETED' => 'рейс не завершён',
      'INSUFFICIENT_EVIDENCE' || 'OBSERVATION_GAP' || 'LINK_OUTAGE' || 'LOW_ACCURACY' || 'GNSS_INTERFERENCE' => 'недостаточно данных',
      _ => 'другое',
    };

/// Разбивка незачётов по группам причин: каждая поездка учитывается в группе своей первой причины.
Map<String, int> failReasonBreakdown(Iterable<TripListItem> fails) {
  final out = <String, int>{};
  for (final t in fails) {
    final group = t.reasonCodes.isEmpty ? 'другое' : reasonGroup(t.reasonCodes.first);
    out[group] = (out[group] ?? 0) + 1;
  }
  final sorted = out.entries.toList()..sort((a, b) => b.value.compareTo(a.value));
  return {for (final e in sorted) e.key: e.value};
}

/// Расстояние между точками WGS84 в метрах (гаверсинус).
double distanceM(LatLon a, LatLon b) {
  const r = 6371000.0;
  const k = math.pi / 180;
  final dLat = (b.lat - a.lat) * k;
  final dLon = (b.lon - a.lon) * k;
  final h = math.sin(dLat / 2) * math.sin(dLat / 2) + math.cos(a.lat * k) * math.cos(b.lat * k) * math.sin(dLon / 2) * math.sin(dLon / 2);
  return 2 * r * math.asin(math.min(1, math.sqrt(h)));
}

/// Участок трассы shape между отметками fromM и toM (метры от начала); не меньше двух точек.
List<LatLon> sliceShape(List<LatLon> shape, double fromM, double toM) {
  if (shape.length < 2) return const [];
  var first = -1, last = -1;
  var acc = 0.0;
  for (var i = 0; i < shape.length; i++) {
    if (i > 0) acc += distanceM(shape[i - 1], shape[i]);
    if (acc >= fromM && first < 0) first = i;
    if (acc <= toM) last = i;
  }
  if (first < 0) first = shape.length - 1;
  if (last < first) last = first;
  final start = math.max(0, first - 1);
  final end = math.min(shape.length - 1, math.max(last, start + 1));
  return shape.sublist(start, end + 1);
}

/// Последний подтверждённый сход: рейс, событие и номер доказательства (с единицы).
class LatestDeviation {
  const LatestDeviation({required this.trip, required this.event, required this.number});
  final TripDetail trip;
  final ControlEvent event;
  final int number;
  DateTime? get at => event.start.earliest ?? event.start.latest;
}

/// Ищет последний подтверждённый сход среди рейсов с незачётом.
final latestDeviationProvider = FutureProvider.autoDispose<LatestDeviation?>((ref) async {
  final repo = ref.watch(repositoryProvider);
  final page = await repo.trips(filter: const {'result': 'FAIL'});
  final fails = page.items.where((t) => t.lifecycle != Lifecycle.scheduled).toList()
    ..sort((a, b) => (b.plannedStart ?? DateTime(0)).compareTo(a.plannedStart ?? DateTime(0)));
  LatestDeviation? best;
  for (final t in fails.take(8)) {
    final TripDetail detail;
    try {
      detail = await repo.trip(t.tripId);
    } on Object {
      continue;
    }
    // Номер совпадает с экраном доказательств: OFF_ROUTE рейса по времени начала, с единицы.
    final events = detail.verdict.violations.where((e) => e.type == 'OFF_ROUTE').toList()
      ..sort((a, b) => (a.start.earliest ?? a.start.latest ?? DateTime(0)).compareTo(b.start.earliest ?? b.start.latest ?? DateTime(0)));
    for (var i = 0; i < events.length; i++) {
      final e = events[i];
      if (!e.confirmed) continue;
      final candidate = LatestDeviation(trip: detail, event: e, number: i + 1);
      final at = candidate.at;
      if (best == null || (at != null && at.isAfter(best.at ?? DateTime(0)))) best = candidate;
    }
  }
  return best;
});

/// Варианты маршрутов по ключу "id1,id2,..."; недоступные варианты пропускаются.
final patternsByKeyProvider = FutureProvider.autoDispose.family<List<RoutePattern>, String>((ref, key) async {
  final ids = key.split(',').where((s) => s.isNotEmpty);
  final out = <RoutePattern>[];
  for (final id in ids) {
    try {
      out.add(await ref.read(patternProvider(id).future));
    } on Object {
      continue;
    }
  }
  return out;
});

/// Ключ для patternsByKeyProvider: до limit вариантов в стабильном порядке.
String patternKey(Iterable<String> ids, {int limit = 14}) {
  final set = ids.where((s) => s.isNotEmpty).toSet().toList()..sort();
  return set.take(limit).join(',');
}

/// Участки сходов по варианту маршрута для карты «Где чаще сходы».
class PatternDeviations {
  const PatternDeviations({required this.patternId, required this.routeNumber, required this.ranges});
  final String patternId;
  final String routeNumber;

  /// Пары (от, до) в метрах вдоль трассы.
  final List<(double, double)> ranges;
}

/// Подтверждённые сходы из рейсов с незачётом, сгруппированные по варианту маршрута.
final deviationRangesProvider = FutureProvider.autoDispose<List<PatternDeviations>>((ref) async {
  final repo = ref.watch(repositoryProvider);
  final page = await repo.trips(filter: const {'result': 'FAIL'});
  final byPattern = <String, PatternDeviations>{};
  for (final t in page.items.where((t) => t.lifecycle != Lifecycle.scheduled).take(40)) {
    final TripDetail detail;
    try {
      detail = await repo.trip(t.tripId);
    } on Object {
      continue;
    }
    for (final e in detail.verdict.violations) {
      if (!deviationTypes.contains(e.type) || !e.confirmed) continue;
      final from = e.routeFromM;
      final to = e.routeToM ?? from;
      if (from == null || to == null) continue;
      final entry = byPattern.putIfAbsent(t.patternId, () => PatternDeviations(patternId: t.patternId, routeNumber: t.routeNumber, ranges: []));
      entry.ranges.add((math.min(from, to), math.max(from, to)));
    }
  }
  return byPattern.values.toList();
});

/// Сводка за произвольную дату (для фильтра «Сегодня/Вчера»).
final parkSummaryProvider = FutureProvider.autoDispose.family<DaySummary, String>((ref, date) => ref.watch(repositoryProvider).summary(date));
