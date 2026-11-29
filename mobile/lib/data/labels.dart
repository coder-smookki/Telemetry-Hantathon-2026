import 'dart:ui';

import 'package:intl/intl.dart';

import '../theme/tokens.dart';
import '../widgets/components.dart' show BadgeKind;
import 'models.dart';

/// Смещение часов сети (Ханты-Мансийск, UTC+5, пояс плана на сервере и в демо-пространстве).
const networkOffset = Duration(hours: 5);

/// Момент времени на часах сети, независимо от часового пояса устройства.
DateTime networkTime(DateTime t) => t.toUtc().add(networkOffset);

/// Время в формате ЧЧ:ММ или «-».
String fmtTime(DateTime? t) => t == null ? '-' : DateFormat('HH:mm').format(networkTime(t));

/// Время с секундами ЧЧ:ММ:СС или «-».
String fmtTimeSec(DateTime? t) => t == null ? '-' : DateFormat('HH:mm:ss').format(networkTime(t));

/// Дата «29 ноября».
String fmtDate(DateTime? t) => t == null ? '-' : DateFormat('d MMMM', 'ru').format(networkTime(t));

/// Длительность «1 мин 24 с».
String fmtDuration(num seconds) {
  final s = seconds.round();
  if (s < 60) return '$s с';
  final m = s ~/ 60;
  final r = s % 60;
  if (m < 60) return r == 0 ? '$m мин' : '$m мин $r с';
  return '${m ~/ 60} ч ${m % 60} мин';
}

/// Расстояние «186 м» или «1,2 км».
String fmtDistance(num? meters) {
  if (meters == null) return '-';
  if (meters < 1000) return '${meters.round()} м';
  return '${(meters / 1000).toStringAsFixed(1).replaceAll('.', ',')} км';
}

/// Плашка итога рейса: подпись и вид.
(String, BadgeKind) tripBadge(Lifecycle lifecycle, VerdictStatus status, Tri result) {
  if (lifecycle == Lifecycle.scheduled) return ('Запланирован', BadgeKind.scheduled);
  if (status == VerdictStatus.provisional) {
    return switch (result) {
      Tri.pass => ('Предв. зачёт', BadgeKind.provisional),
      Tri.fail => ('Предв. незачёт', BadgeKind.provisional),
      Tri.unknown => ('Не определён', BadgeKind.unknown),
    };
  }
  return switch (result) {
    Tri.pass => ('Зачёт', BadgeKind.pass),
    Tri.fail => ('Незачёт', BadgeKind.fail),
    Tri.unknown => ('Не определён', BadgeKind.unknown),
  };
}

/// Этап рейса по-русски.
String lifecycleLabel(Lifecycle l) => switch (l) { Lifecycle.scheduled => 'Запланирован', Lifecycle.inProgress => 'В пути', Lifecycle.finished => 'Завершён' };

/// Статус остановки по-русски с отклонением в минутах.
String stopStatusLabel(StopStatus s, int? deltaS) {
  String mins() => deltaS == null ? '' : ' ${(deltaS.abs() / 60).round()} мин';
  return switch (s) {
    StopStatus.onTime => 'в окне',
    StopStatus.early => 'раньше${mins()}',
    StopStatus.late => 'позже${mins()}',
    StopStatus.visitedNoSchedule => 'без расписания',
    StopStatus.missed => 'пропущена',
    StopStatus.pending => 'ожидается',
    StopStatus.unknown => 'нет данных',
  };
}

/// Цвет статуса остановки.
Color stopStatusColor(StopStatus s) => switch (s) {
      StopStatus.onTime || StopStatus.visitedNoSchedule => AppColors.pass,
      StopStatus.early || StopStatus.late => AppColors.warn,
      StopStatus.missed => AppColors.fail,
      StopStatus.pending || StopStatus.unknown => AppColors.text2,
    };

/// Название типа события контроля.
String eventTypeLabel(String type) => switch (type) {
      'OFF_ROUTE' => 'Сход с маршрута',
      'MISSED_STOP' => 'Пропуск остановки',
      'STOP_EARLY' => 'Ранний проход остановки',
      'STOP_LATE' => 'Опоздание на остановку',
      'CHECKPOINT_MISSED' => 'Пропуск КП',
      'CHECKPOINT_EARLY' => 'Ранний проход КП',
      'CHECKPOINT_LATE' => 'Опоздание на КП',
      'OBSERVATION_GAP' => 'Разрыв наблюдений',
      'LINK_OUTAGE' => 'Нет связи',
      'POSITION_SPIKE' => 'Скачок координат',
      'SPEED_INVALID' => 'Невозможная скорость',
      'SPEED_SUSPECT' => 'Сомнительная скорость',
      'GROSS_POSITION_ERROR' => 'Грубая ошибка координат',
      'COORD_INVALID' => 'Неверные координаты',
      'LONG_DWELL' => 'Длительная стоянка',
      'GNSS_INTERFERENCE' => 'Помехи ГЛОНАСС/GPS',
      'LOW_ACCURACY' => 'Низкая точность',
      'ODOMETER_DETOUR' => 'Объезд по одометру',
      'ROUTE_NOT_COMPLETED' => 'Маршрут не пройден',
      'MANUAL_CREDIT' => 'Ручной зачёт',
      'MANUAL_FAIL' => 'Ручной незачёт',
      _ => type,
    };

/// Нарушение влияет на зачёт; качество данных - нет.
bool isViolationType(String type) => const {'OFF_ROUTE', 'MISSED_STOP', 'STOP_EARLY', 'STOP_LATE', 'CHECKPOINT_MISSED', 'CHECKPOINT_EARLY', 'CHECKPOINT_LATE', 'ODOMETER_DETOUR', 'ROUTE_NOT_COMPLETED'}.contains(type);

/// Итог по-русски.
String triLabel(Tri t) => switch (t) { Tri.pass => 'Зачёт', Tri.fail => 'Незачёт', Tri.unknown => 'Не определён' };
