import 'dart:async';
import 'dart:math' as math;

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../data/labels.dart';
import '../../data/models.dart';
import '../../data/providers.dart';
import '../../theme/tokens.dart';
import '../../widgets/app_scaffold.dart';

/// Плановое окно рейса «10:00-10:28».
String tripWindow(TripListItem t) => '${fmtTime(t.plannedStart)}-${fmtTime(t.plannedEnd)}';

/// Сводка рейса из карточки с плановым окном. Карточка рейса на сервере не
/// содержит planned_start и planned_end, поэтому окно берётся из списка рейсов,
/// а если список не загружался - из плана первой и последней остановки.
TripListItem summaryWithWindow(TripDetail d) {
  final s = d.summary;
  if (s.plannedStart != null && s.plannedEnd != null) return s;
  final seen = TripSummaryCache.lookup(s.tripId);
  final planned = d.verdict.stops.map((x) => x.plannedTime).whereType<DateTime>().toList()..sort();
  return TripListItem(
    tripId: s.tripId,
    patternId: s.patternId,
    vehicleId: s.vehicleId.isNotEmpty ? s.vehicleId : (seen?.vehicleId ?? ''),
    plannedStart: s.plannedStart ?? seen?.plannedStart ?? (planned.isEmpty ? null : planned.first),
    plannedEnd: s.plannedEnd ?? seen?.plannedEnd ?? (planned.isEmpty ? null : planned.last),
    lifecycle: s.lifecycle,
    status: s.status,
    result: s.result,
    revision: s.revision,
    reasonCodes: s.reasonCodes,
  );
}

/// Заголовок строки рейса «10:00-10:28 · маршрут 12».
String tripTitle(TripListItem t) => '${tripWindow(t)} · маршрут ${t.routeNumber}';

/// Короткое имя рейса «Рейс 10:00 · A027» для загрузки и ошибок.
String tripShortName(TripListItem? t) => t == null ? 'Рейс' : 'Рейс ${fmtTime(t.plannedStart)} · ${t.vehicleId.isEmpty ? 'ТС не назначено' : t.vehicleId}';

/// Склонение по числу: 1 сход, 2 схода, 5 сходов.
String plural(int n, String one, String few, String many) {
  final m10 = n % 10;
  final m100 = n % 100;
  if (m10 == 1 && m100 != 11) return one;
  if (m10 >= 2 && m10 <= 4 && (m100 < 12 || m100 > 14)) return few;
  return many;
}

/// Подтверждённые сходы с маршрута в порядке начала.
List<ControlEvent> confirmedDeviations(Verdict v) {
  final list = v.violations.where((e) => e.type == 'OFF_ROUTE' && e.confirmed).toList();
  list.sort((a, b) => (a.start.earliest ?? DateTime(0)).compareTo(b.start.earliest ?? DateTime(0)));
  return list;
}

/// Наибольшее удаление от трассы среди сходов, метры.
double maxDeviationM(List<ControlEvent> devs) => devs.fold<double>(0, (m, e) => math.max(m, e.maxDistanceM ?? 0));

/// Сводка сходов «1 · 186 м» или «нет».
String deviationSummary(List<ControlEvent> devs) => devs.isEmpty ? 'нет' : '${devs.length} · ${fmtDistance(maxDeviationM(devs))}';

/// Причины итога по-русски (как в веб-клиенте).
String reasonText(String code) => switch (code) {
      'OFF_ROUTE' => 'Сход с маршрута',
      'CHECKPOINT_MISSED' => 'Пропущен контрольный пункт',
      'CHECKPOINT_OUT_OF_WINDOW' => 'КП пройден вне окна допуска',
      'STOP_SHARE_BELOW_MIN' => 'Посещено меньше требуемой доли остановок',
      'STOP_OUT_OF_WINDOW' => 'Остановка пройдена вне окна допуска',
      'INSUFFICIENT_EVIDENCE' => 'Недостаточно данных',
      'OBSERVATION_GAP' => 'Длинный разрыв в данных ГЛОНАСС/GPS',
      'NO_CHECKPOINTS_CONFIGURED' => 'Контрольные пункты не настроены',
      'NO_SCHEDULE' => 'Нет планового расписания',
      'MANUAL_CREDIT' => 'Ручной зачёт диспетчера',
      'MANUAL_FAIL' => 'Ручной незачёт диспетчера',
      'GNSS_INTERFERENCE' => 'Помехи ГЛОНАСС/GPS',
      'ODOMETER_DETOUR' => 'Объезд по одометру',
      'ROUTE_NOT_COMPLETED' => 'Маршрут пройден не полностью',
      _ => eventTypeLabel(code),
    };

double _haversine(LatLon a, LatLon b) {
  const r = 6371000.0;
  final dLat = (b.lat - a.lat) * math.pi / 180;
  final dLon = (b.lon - a.lon) * math.pi / 180;
  final h = math.pow(math.sin(dLat / 2), 2) + math.cos(a.lat * math.pi / 180) * math.cos(b.lat * math.pi / 180) * math.pow(math.sin(dLon / 2), 2);
  return 2 * r * math.asin(math.min(1, math.sqrt(h.toDouble())));
}

LatLon _lerp(LatLon a, LatLon b, double t) => LatLon(a.lat + (b.lat - a.lat) * t, a.lon + (b.lon - a.lon) * t);

/// Участок плановой трассы между отметками fromM и toM (метры от начала).
List<LatLon> routeSlice(List<LatLon> shape, double fromM, double toM) {
  if (shape.length < 2 || toM <= fromM) return const [];
  final out = <LatLon>[];
  var acc = 0.0;
  for (var i = 1; i < shape.length; i++) {
    final a = shape[i - 1];
    final b = shape[i];
    final len = _haversine(a, b);
    final segStart = acc;
    final segEnd = acc + len;
    if (segEnd >= fromM && segStart <= toM && len > 0) {
      final t0 = ((fromM - segStart) / len).clamp(0.0, 1.0);
      final t1 = ((toM - segStart) / len).clamp(0.0, 1.0);
      if (out.isEmpty) out.add(_lerp(a, b, t0));
      out.add(_lerp(a, b, t1));
    }
    acc = segEnd;
    if (acc > toM) break;
  }
  return out.length >= 2 ? out : const [];
}

/// Последние увиденные сводки рейсов: заголовок загрузки карточки без лишнего запроса.
abstract final class TripSummaryCache {
  static final Map<String, TripListItem> _items = {};

  /// Запомнить сводки из загруженного списка.
  static void remember(Iterable<TripListItem> items) {
    for (final t in items) {
      _items[t.tripId] = t;
    }
  }

  /// Сводка рейса, если список её уже приносил.
  static TripListItem? lookup(String tripId) => _items[tripId];
}

/// Пилюля-фильтр с подписью и шевроном; активная - тёмная.
class FilterPill extends StatelessWidget {
  const FilterPill({super.key, required this.label, required this.onTap, this.active = false});
  final String label;
  final VoidCallback onTap;
  final bool active;
  @override
  Widget build(BuildContext context) {
    final fg = active ? Colors.white : AppColors.text;
    return Semantics(
      button: true,
      label: label,
      child: Material(
        color: active ? AppColors.dark : AppColors.surface,
        shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(AppRadii.pill), side: BorderSide(color: active ? AppColors.dark : AppColors.line2)),
        child: InkWell(
          customBorder: const StadiumBorder(),
          onTap: onTap,
          child: ConstrainedBox(
            constraints: const BoxConstraints(minHeight: 44),
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 8),
              child: Row(mainAxisSize: MainAxisSize.min, children: [
                Text(label, maxLines: 1, style: AppText.bodyStrong.copyWith(fontSize: 14, color: fg, fontWeight: FontWeight.w500)),
                const SizedBox(width: 6),
                AppIcon('icon-chevron-down-16', size: 14, color: fg),
              ]),
            ),
          ),
        ),
      ),
    );
  }
}

/// Нижний лист выбора значения (как в AppSelect), null - отмена.
Future<T?> pickOption<T>(BuildContext context, {required String title, required Map<T, String> items, required T current}) {
  return showModalBottomSheet<T>(
    useRootNavigator: true,
    context: context,
    showDragHandle: true,
    isScrollControlled: true,
    backgroundColor: AppColors.surface,
    builder: (c) => SafeArea(
      child: ConstrainedBox(
        constraints: BoxConstraints(maxHeight: MediaQuery.sizeOf(c).height * 0.7),
        child: ListView(shrinkWrap: true, children: [
          Padding(padding: const EdgeInsets.fromLTRB(20, 0, 20, 8), child: Text(title, style: AppText.subtitle)),
          for (final e in items.entries)
            ListTile(
              title: Text(e.value, style: AppText.body),
              trailing: e.key == current ? const AppIcon('icon-check', size: 20) : null,
              onTap: () => Navigator.of(c).pop(e.key),
            ),
        ]),
      ),
    ),
  );
}

/// Информационная пилюля: заливка или обводка, необязательная иконка.
class InfoPill extends StatelessWidget {
  const InfoPill({super.key, required this.label, this.icon, this.bg = Colors.transparent, this.fg = AppColors.text, this.outlined = true});
  final String label;
  final String? icon;
  final Color bg;
  final Color fg;
  final bool outlined;
  @override
  Widget build(BuildContext context) => DecoratedBox(
        decoration: BoxDecoration(color: bg, borderRadius: BorderRadius.circular(AppRadii.pill), border: outlined ? Border.all(color: AppColors.line2) : null),
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 5),
          child: Row(mainAxisSize: MainAxisSize.min, children: [
            if (icon != null) ...[AppIcon(icon!, size: 14, color: fg), const SizedBox(width: 4)],
            Flexible(child: Text(label, style: AppText.small.copyWith(color: fg, fontWeight: FontWeight.w600))),
          ]),
        ),
      );
}

/// Масштаб текста больше обычного: подписи переносятся под основной текст.
bool largeText(BuildContext context) => MediaQuery.textScalerOf(context).scale(10) > 11.5;

/// Живое обновление рейса: сообщение trip.revised из потока изменений перечитывает карточку
/// (не чаще раза в 3 с, как требует протокол: «re-read GET /api/v1/trips/{tripId}»).
mixin LiveTripReload<T extends ConsumerStatefulWidget> on ConsumerState<T> {
  Timer? _liveTimer;

  /// Подписаться в build на ревизии рейса tripId.
  void listenTripRevised(String tripId) {
    ref.listen(liveStreamProvider, (_, next) {
      final m = next.value;
      if (m == null || m['type'] != 'trip.revised' || m['trip_id']?.toString() != tripId) return;
      _liveTimer ??= Timer(const Duration(seconds: 3), () {
        _liveTimer = null;
        if (mounted) ref.invalidate(tripProvider(tripId));
      });
    });
  }

  @override
  void dispose() {
    _liveTimer?.cancel();
    super.dispose();
  }
}
