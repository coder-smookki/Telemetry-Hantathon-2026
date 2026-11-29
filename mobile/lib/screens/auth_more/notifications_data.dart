import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../data/labels.dart';
import '../../data/models.dart';
import '../../data/providers.dart';
import '../../widgets/components.dart' show TagKind;

/// Вид уведомления: определяет иконку и тег.
enum NoticeKind { finalDecision, verdictChanged, linkLoss, deviation }

/// Уведомление, собранное из данных рейсов и ТС (отдельного API событий пока нет).
class AppNotice {
  const AppNotice({required this.kind, required this.title, required this.detail, required this.at, this.tripId});
  final NoticeKind kind;
  final String title;
  final String detail;
  final DateTime? at;
  final String? tripId;

  /// Тег: нарушение, качество данных или справочно.
  TagKind get tag => switch (kind) {
        NoticeKind.deviation => TagKind.violation,
        NoticeKind.linkLoss => TagKind.dataQuality,
        NoticeKind.finalDecision || NoticeKind.verdictChanged => TagKind.reference,
      };
}

/// Сколько рейсов с ревизиями проверять на смену вердикта: на сервере каждый - отдельный запрос, в демо - чтение файла.
const _revisionProbeLimit = 8;
const _revisionProbeLimitDemo = 30;

/// Причина новой ревизии по-русски (change_reason сервера).
String _changeReason(String reason) {
  final r = reason.toLowerCase();
  if (r.startsWith('new data')) return 'досланы точки';
  if (r.contains('manual')) return 'ручное решение';
  if (r.contains('policy')) return 'новые правила';
  if (r.contains('recompute')) return 'пересчёт';
  return '';
}

/// Смена итога, о которой стоит сообщить: любой переход в незачёт и смена зачёта на незачёт или обратно.
bool _notable(Tri from, Tri to) => from != to && (to == Tri.fail || (from != Tri.unknown && to != Tri.unknown));

/// Связь считается потерянной, если последняя точка старше этого порога.
const _linkLossAfter = Duration(minutes: 2);

/// Подпись ТС: бортовой номер или «ТС без номера».
String _bort(String vehicleId) => vehicleId.isEmpty ? 'ТС без номера' : vehicleId;

/// Подробность про рейс: «маршрут 12 · рейс 10:00».
String _tripLine(TripListItem t) {
  final parts = <String>[];
  if (t.routeNumber.isNotEmpty) parts.add('маршрут ${t.routeNumber}');
  if (t.plannedStart != null) parts.add('рейс ${fmtTime(t.plannedStart)}');
  return parts.join(' · ');
}

/// Уведомления: окончательные незачёты, сходы с маршрута, смены вердикта по ревизиям и потеря связи с ТС.
final notificationsProvider = FutureProvider.autoDispose<List<AppNotice>>((ref) async {
  final repo = ref.watch(repositoryProvider);
  final page = await ref.watch(tripsProvider('').future);
  final trips = page.items;
  final notes = <AppNotice>[];

  for (final t in trips) {
    final at = t.plannedEnd ?? t.plannedStart;
    final violations = t.reasonCodes.where(isViolationType).toList();
    if (violations.isNotEmpty) {
      final code = violations.first;
      final confirmed = t.status == VerdictStatus.finalStatus;
      final name = code == 'OFF_ROUTE' ? (confirmed ? 'Подтверждён сход' : 'Сход с маршрута') : eventTypeLabel(code);
      notes.add(AppNotice(
        kind: NoticeKind.deviation,
        title: '$name · ${_bort(t.vehicleId)}',
        detail: [_tripLine(t), if (violations.length > 1) 'нарушений: ${violations.length}', if (t.revision > 0) 'ревизия ${t.revision}'].where((s) => s.isNotEmpty).join(' · '),
        at: at,
        tripId: t.tripId,
      ));
    }
    if (t.status == VerdictStatus.finalStatus && t.result == Tri.fail) {
      notes.add(AppNotice(
        kind: NoticeKind.finalDecision,
        title: 'Окончательное решение · ${_bort(t.vehicleId)} · Незачёт',
        detail: [_tripLine(t), if (t.revision > 0) 'ревизия ${t.revision}'].where((s) => s.isNotEmpty).join(' · '),
        at: at,
        tripId: t.tripId,
      ));
    }
  }

  // Смена вердикта: последние рейсы с несколькими ревизиями, сравнение итогов соседних ревизий.
  int weight(TripListItem t) => (t.result == Tri.fail ? 2 : 0) + (t.reasonCodes.isNotEmpty ? 1 : 0);
  final revised = trips.where((t) => t.revision > 1 && t.lifecycle != Lifecycle.scheduled).toList()
    ..sort((a, b) {
      final w = weight(b).compareTo(weight(a));
      return w != 0 ? w : (b.plannedStart ?? DateTime(0)).compareTo(a.plannedStart ?? DateTime(0));
    });
  final limit = repo.isDemo ? _revisionProbeLimitDemo : _revisionProbeLimit;
  final probes = await Future.wait(revised.take(limit).map((t) async {
    try {
      return (t, await repo.revisions(t.tripId));
    } on Object {
      return (t, null);
    }
  }));
  for (final (t, list) in probes) {
    if (list == null || list.items.length < 2) continue;
    final items = [...list.items]..sort((a, b) => a.revision.compareTo(b.revision));
    for (var i = items.length - 1; i > 0; i--) {
      final prev = items[i - 1];
      final cur = items[i];
      if (!_notable(prev.result, cur.result)) continue;
      notes.add(AppNotice(
        kind: NoticeKind.verdictChanged,
        title: 'Вердикт изменён · ${_bort(t.vehicleId)} · ${triLabel(prev.result)} -> ${triLabel(cur.result)}',
        detail: [_tripLine(t), 'ревизия ${cur.revision}', _changeReason(cur.changeReason)].where((s) => s.isNotEmpty).join(' · '),
        at: cur.evaluatedAt ?? t.plannedEnd ?? t.plannedStart,
        tripId: t.tripId,
      ));
      break;
    }
  }

  // Потеря связи: ТС без свежих точек; рейс ищется по бортовому номеру.
  try {
    final vehicles = await repo.vehicles();
    final serverTime = vehicles.serverTime;
    for (final v in vehicles.items) {
      final last = v.receivedAt ?? v.eventTime;
      final silent = last == null ? null : (serverTime ?? DateTime.now()).difference(last);
      final late = serverTime != null && silent != null && silent >= _linkLossAfter;
      if (!v.stale && !late) continue;
      final trip = trips.where((t) => t.vehicleId == v.deviceId && t.lifecycle == Lifecycle.inProgress).firstOrNull ??
          trips.where((t) => t.vehicleId == v.deviceId && t.lifecycle == Lifecycle.finished).lastOrNull;
      notes.add(AppNotice(
        kind: NoticeKind.linkLoss,
        title: 'Разрыв наблюдений ГЛОНАСС/GPS · ${_bort(v.deviceId)}',
        detail: [if (silent != null && !silent.isNegative) 'нет связи ${fmtDuration(silent.inSeconds)}' else 'нет связи', if (trip != null) _tripLine(trip)].join(' · '),
        at: last,
        tripId: trip?.tripId,
      ));
    }
  } on Object {
    // Положения ТС недоступны: остальные уведомления всё равно показываются.
  }

  notes.sort((a, b) => (b.at ?? DateTime(0)).compareTo(a.at ?? DateTime(0)));
  return notes;
});
