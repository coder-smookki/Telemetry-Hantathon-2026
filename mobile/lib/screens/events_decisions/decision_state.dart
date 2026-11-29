import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../data/labels.dart';
import '../../data/models.dart';
import '../../session/session.dart';

/// Наибольшая длина причины ручного решения (DecisionRequest.reason, openapi.yaml).
const reasonMax = 500;

/// Наименьшая длина причины, как в веб-клиенте.
const reasonMin = 3;

/// Вариант причины «Другое»: текст причины задаёт комментарий.
const reasonOther = 'Другое';

/// Готовые причины ручного зачёта и незачёта.
const reasonPresets = <Tri, List<String>>{
  Tri.pass: ['Объезд по указанию', 'Ремонт дороги', 'Сбой ГЛОНАСС/GPS', 'Посещения подтверждены маяками', reasonOther],
  Tri.fail: ['Сход подтверждён водителем', 'Рейс прерван: поломка ТС', 'Объезд не согласован', reasonOther],
};

/// Причина для сервера из пресета, комментария и ссылки на документ.
String composeReason(String? preset, String comment, String doc) => [
      if (preset != null && preset != reasonOther) preset,
      comment.trim(),
      if (doc.trim().isNotEmpty) 'Документ: ${doc.trim()}',
    ].where((s) => s.isNotEmpty).join('. ');

/// Строка рейса «Рейс 10:00 · маршрут 12 · A027».
String tripLine(TripListItem t) => 'Рейс ${fmtTime(t.plannedStart)} · маршрут ${t.routeNumber} · ${t.vehicleId}';

/// Короткая пометка к итогу ревизии: первый подтверждённый сход.
String verdictNote(Verdict v) {
  for (final e in v.violations) {
    if (e.type == 'OFF_ROUTE' && e.confirmed && e.maxDistanceM != null) return 'сход ${fmtDistance(e.maxDistanceM)}';
  }
  return v.manual != null ? 'ручное решение' : 'автоматически';
}

/// Сведения о сохранённом ручном решении для экрана M42.
class SavedDecision {
  const SavedDecision({required this.tripId, required this.line, required this.result, required this.reason, required this.beforeResult, required this.beforeRevision, required this.beforeNote, required this.afterRevision, required this.by, this.at});
  final String tripId;
  final String line;
  final Tri result;
  final String reason;
  final Tri beforeResult;
  final int beforeRevision;
  final String beforeNote;
  final int afterRevision;
  final String by;
  final DateTime? at;

  /// Сведения по карточке рейса до решения и ответу сервера после него.
  factory SavedDecision.fromSave({required TripDetail before, required TripDetail after, required Tri result, required String reason, required String by}) => SavedDecision(
        tripId: before.tripId,
        line: tripLine(before.summary),
        result: after.verdict.manual?.result ?? result,
        reason: after.verdict.manual?.reason.isNotEmpty == true ? after.verdict.manual!.reason : reason,
        beforeResult: before.verdict.result,
        beforeRevision: before.verdict.revision,
        beforeNote: verdictNote(before.verdict),
        afterRevision: after.verdict.revision > before.verdict.revision ? after.verdict.revision : before.verdict.revision + 1,
        by: by,
        at: after.verdict.manual?.decidedAt ?? DateTime.now(),
      );

  /// Сведения только по текущей карточке рейса (переход по ссылке).
  static SavedDecision? fromTrip(TripDetail d) {
    final m = d.verdict.manual;
    if (m == null) return null;
    final v = d.verdict;
    return SavedDecision(
      tripId: d.tripId,
      line: tripLine(d.summary),
      result: m.result,
      reason: m.reason,
      beforeResult: v.autoResult ?? Tri.unknown,
      beforeRevision: v.supersedes ?? (v.revision > 1 ? v.revision - 1 : v.revision),
      beforeNote: verdictNote(v).replaceFirst('ручное решение', 'автоматически'),
      afterRevision: v.revision,
      by: m.decidedBy,
      at: m.decidedAt,
    );
  }
}

/// Последнее сохранённое на этом устройстве ручное решение.
class LastDecisionNotifier extends Notifier<SavedDecision?> {
  @override
  SavedDecision? build() {
    ref.watch(sessionProvider.select((s) => s.repository));
    return null;
  }

  /// Запомнить решение для экрана подтверждения.
  void set(SavedDecision value) => state = value;
}

/// Последнее ручное решение (для экрана «Ручной зачёт сохранён»).
final lastDecisionProvider = NotifierProvider<LastDecisionNotifier, SavedDecision?>(LastDecisionNotifier.new);

/// Короткое имя «Анна К.» по полному имени; ключи вида dispatcher остаются как есть.
String shortName(String name) {
  final parts = name.trim().split(RegExp(r'\s+'));
  if (parts.length < 2 || parts[1].isEmpty) return name.trim();
  return '${parts[0]} ${parts[1].substring(0, 1)}.';
}
