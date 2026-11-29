import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../data/models.dart';
import '../../data/providers.dart';

/// Вид отчёта, который собирается на устройстве.
enum ReportKind {
  trips('trips', 'Рейсы и решения'),
  fails('fails', 'Незачёты с причинами');

  const ReportKind(this.wire, this.title);

  /// Значение параметра kind в адресе /reports/progress.
  final String wire;

  /// Название отчёта.
  final String title;

  static ReportKind parse(String? v) => ReportKind.values.where((k) => k.wire == v).firstOrNull ?? ReportKind.trips;
}

/// Готовая выгрузка CSV, собранная на устройстве за текущий вход.
class ReportEntry {
  const ReportEntry({required this.id, required this.kind, required this.createdAt, required this.csv, required this.rows, required this.provisional});
  final String id;
  final ReportKind kind;
  final DateTime createdAt;
  final String csv;
  final int rows;

  /// Сколько строк с предварительным итогом.
  final int provisional;
}

/// Список выгрузок текущего входа (в памяти, без сервера).
class ReportsStore extends Notifier<List<ReportEntry>> {
  @override
  List<ReportEntry> build() => const [];

  /// Добавляет выгрузку в начало списка, повтор по id не добавляется.
  void add(ReportEntry e) {
    if (state.any((x) => x.id == e.id)) return;
    state = [e, ...state];
  }
}

/// Выгрузки текущего входа.
final reportsStoreProvider = NotifierProvider<ReportsStore, List<ReportEntry>>(ReportsStore.new);

String _cell(Object? v) {
  final s = v?.toString() ?? '';
  return s.contains(RegExp('[",;\n\r]')) ? '"${s.replaceAll('"', '""')}"' : s;
}

String _lifecycle(Lifecycle l) => switch (l) { Lifecycle.scheduled => 'SCHEDULED', Lifecycle.inProgress => 'IN_PROGRESS', Lifecycle.finished => 'FINISHED' };

/// CSV рейсов и решений (разделитель - запятая, UTF-8, время в UTC ISO 8601).
String buildTripsCsv(List<TripListItem> trips, Map<String, ManualDecision> manual) {
  final out = StringBuffer('trip_id,route,pattern_id,vehicle_id,planned_start,planned_end,lifecycle,status,result,revision,reason_codes,manual_result,manual_reason,decided_by,decided_at\r\n');
  for (final t in trips) {
    final m = manual[t.tripId];
    out.write([
      t.tripId,
      t.routeNumber,
      t.patternId,
      t.vehicleId,
      t.plannedStart?.toUtc().toIso8601String(),
      t.plannedEnd?.toUtc().toIso8601String(),
      _lifecycle(t.lifecycle),
      t.status == VerdictStatus.finalStatus ? 'FINAL' : 'PROVISIONAL',
      t.result.wire,
      t.revision,
      t.reasonCodes.join(' '),
      m?.result.wire,
      m?.reason,
      m?.decidedBy,
      m?.decidedAt?.toUtc().toIso8601String(),
    ].map(_cell).join(','));
    out.write('\r\n');
  }
  return out.toString();
}

/// Собирает выгрузку kind: список рейсов и ручные решения завершённых рейсов (до 60 карточек).
final reportBuildProvider = FutureProvider.autoDispose.family<ReportEntry, ReportKind>((ref, kind) async {
  final repo = ref.watch(repositoryProvider);
  final started = DateTime.now();
  final page = await repo.trips(filter: kind == ReportKind.fails ? const {'result': 'FAIL'} : const {});
  final items = kind == ReportKind.fails ? page.items.where((t) => t.lifecycle != Lifecycle.scheduled).toList() : page.items;
  final manual = <String, ManualDecision>{};
  for (final t in items.where((t) => t.lifecycle == Lifecycle.finished).take(60)) {
    try {
      final m = (await repo.trip(t.tripId)).verdict.manual;
      if (m != null) manual[t.tripId] = m;
    } on Object {
      continue;
    }
  }
  // Состояние «Отчёт формируется» держится не меньше 0,7 с, чтобы экран не мигал.
  final left = const Duration(milliseconds: 700) - DateTime.now().difference(started);
  if (left > Duration.zero) await Future<void>.delayed(left);
  final now = DateTime.now();
  return ReportEntry(
    id: '${kind.wire}-${now.millisecondsSinceEpoch}',
    kind: kind,
    createdAt: now,
    csv: buildTripsCsv(items, manual),
    rows: items.length,
    provisional: items.where((t) => t.status != VerdictStatus.finalStatus && t.lifecycle != Lifecycle.scheduled).length,
  );
});
