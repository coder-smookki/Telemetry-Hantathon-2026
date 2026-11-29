/// Общие части экранов доказательств (M05, M06, M07, M35): заголовок рейса,
/// линейная привязка событий к трассе, карта доказательств и легенда.
library;

import 'dart:math' as math;

import 'package:flutter/material.dart';
import 'package:flutter_map/flutter_map.dart';
import 'package:flutter_svg/flutter_svg.dart';
import 'package:latlong2/latlong.dart' as ll;

import '../../data/labels.dart';
import '../../data/models.dart';
import '../../theme/tokens.dart';

/// Номер остановки или схода с ведущим нулём: 5 -> «05».
String seqNo(int n) => n.toString().padLeft(2, '0');

/// Вариант маршрута рейса: из сводки, иначе из вердикта.
String patternIdOf(TripDetail t) => t.summary.patternId.isNotEmpty ? t.summary.patternId : t.verdict.patternId;

/// Номер маршрута: «12-F» -> «12», «HMS-A-F» -> «ХМ-А».
String routeNoOf(TripDetail t) => routeOfPattern(patternIdOf(t));

/// Номер ТС рейса.
String vehicleOf(TripDetail t) => t.summary.vehicleId.isNotEmpty ? t.summary.vehicleId : t.verdict.vehicleId;

/// Плановое окно рейса: из сводки, иначе по плану первой и последней остановки.
(DateTime?, DateTime?) tripWindow(TripDetail t) {
  final planned = t.verdict.stops.map((s) => s.plannedTime).whereType<DateTime>().toList()..sort();
  final start = t.summary.plannedStart ?? (planned.isEmpty ? null : planned.first);
  final end = t.summary.plannedEnd ?? (planned.isEmpty ? null : planned.last);
  return (start, end);
}

/// Заголовок рейса: «Рейс 10:00-10:28 · маршрут 12 · A027 · правила v3 · 10:43».
String tripHeadline(TripDetail t) {
  final (start, end) = tripWindow(t);
  final v = t.verdict;
  return [
    'Рейс ${fmtTime(start)}-${fmtTime(end)}',
    'маршрут ${routeNoOf(t)}',
    vehicleOf(t),
    if (v.policyVersion > 0) 'правила v${v.policyVersion}',
    if (v.evaluatedAt != null) fmtTime(v.evaluatedAt),
  ].where((p) => p.isNotEmpty).join(' · ');
}

/// Доля времени рейса с наблюдениями в процентах; null без данных.
int? coveragePct(Coverage c) {
  final total = c.observedS + c.unknownS;
  return total > 0 ? (c.observedS / total * 100).round() : null;
}

/// Сходы с маршрута рейса (OFF_ROUTE) в порядке начала.
List<ControlEvent> offRouteEvents(Verdict v) {
  final list = v.violations.where((e) => e.type == 'OFF_ROUTE').toList();
  list.sort((a, b) => _cmp(eventStart(a), eventStart(b)));
  return list;
}

int _cmp(DateTime? a, DateTime? b) => (a ?? DateTime(0)).compareTo(b ?? DateTime(0));

/// Самый ранний момент начала события.
DateTime? eventStart(ControlEvent e) => e.start.earliest ?? e.start.latest;

/// Самый поздний момент окончания события.
DateTime? eventEnd(ControlEvent e) => e.end.latest ?? e.end.earliest;

/// Длительность события в секундах: наблюдаемая, иначе по границам.
double eventSeconds(ControlEvent e) {
  if (e.observedDurationS > 0) return e.observedDurationS;
  final s = eventStart(e);
  final f = eventEnd(e);
  return s == null || f == null ? 0 : f.difference(s).inMilliseconds / 1000;
}

double _haversine(LatLon a, LatLon b) {
  const r = 6371000.0;
  final p1 = a.lat * math.pi / 180;
  final p2 = b.lat * math.pi / 180;
  final dp = p2 - p1;
  final dl = (b.lon - a.lon) * math.pi / 180;
  final h = math.sin(dp / 2) * math.sin(dp / 2) + math.cos(p1) * math.cos(p2) * math.sin(dl / 2) * math.sin(dl / 2);
  return 2 * r * math.asin(math.min(1.0, math.sqrt(h)));
}

/// Трасса с накопленным расстоянием: точка и участок по метрам от начала
/// (линейная привязка route_from_m и route_to_m событий).
class ShapeLine {
  ShapeLine(this.points) : cum = _cumulative(points);

  /// Точки трассы.
  final List<LatLon> points;

  /// Расстояние от начала трассы до каждой точки, м.
  final List<double> cum;

  /// Длина трассы, м.
  double get length => cum.isEmpty ? 0 : cum.last;

  static List<double> _cumulative(List<LatLon> pts) {
    final out = <double>[];
    var acc = 0.0;
    for (var i = 0; i < pts.length; i++) {
      if (i > 0) acc += _haversine(pts[i - 1], pts[i]);
      out.add(acc);
    }
    return out;
  }

  /// Точка трассы на расстоянии d метров от начала.
  LatLon? at(double d) {
    if (points.isEmpty) return null;
    if (points.length == 1 || d <= 0) return points.first;
    if (d >= length) return points.last;
    var lo = 0;
    var hi = cum.length - 1;
    while (hi - lo > 1) {
      final mid = (lo + hi) >> 1;
      if (cum[mid] <= d) {
        lo = mid;
      } else {
        hi = mid;
      }
    }
    final seg = cum[hi] - cum[lo];
    final f = seg <= 0 ? 0.0 : (d - cum[lo]) / seg;
    final a = points[lo];
    final b = points[hi];
    return LatLon(a.lat + (b.lat - a.lat) * f, a.lon + (b.lon - a.lon) * f);
  }

  /// Участок трассы между from и to метров; пустой, если участок вырожден.
  List<LatLon> slice(double from, double to) {
    if (points.length < 2) return const [];
    final a = math.max(0.0, math.min(from, to));
    final b = math.min(length, math.max(from, to));
    if (b <= a) return const [];
    final out = <LatLon>[at(a)!];
    for (var i = 0; i < points.length; i++) {
      if (cum[i] > a && cum[i] < b) out.add(points[i]);
    }
    out.add(at(b)!);
    return out;
  }

  /// Расстояние вдоль трассы до ближайшей к p точки трассы, м.
  double nearest(LatLon p) {
    var best = double.infinity;
    var dist = 0.0;
    for (var i = 0; i < points.length; i++) {
      final d = _haversine(points[i], p);
      if (d < best) {
        best = d;
        dist = cum[i];
      }
    }
    return dist;
  }
}

/// Расстояние остановки варианта от начала трассы: из сервера, иначе по ближайшей точке.
double? stopDistance(PatternStop s, ShapeLine shape) {
  if (s.distAlongM != null) return s.distAlongM;
  if (s.pos == null || shape.points.isEmpty) return null;
  return shape.nearest(s.pos!);
}

/// Участок между остановками вокруг события: «05-06» или null.
String? legLabel(ControlEvent e, RoutePattern? p, ShapeLine? shape) {
  if (p == null || shape == null || e.routeFromM == null) return null;
  final from = e.routeFromM!;
  final to = e.routeToM ?? from;
  PatternStop? before;
  PatternStop? after;
  for (final s in p.stops) {
    final d = stopDistance(s, shape);
    if (d == null) continue;
    if (d <= from) before = s;
    if (d >= to && after == null) after = s;
  }
  if (before == null && after == null) return null;
  if (before == null) return 'до ${seqNo(after!.seq)}';
  if (after == null) return 'после ${seqNo(before.seq)}';
  return '${seqNo(before.seq)}-${seqNo(after.seq)}';
}

/// Точка трека ГЛОНАСС/GPS из ответа /trips/{id}/track.
class TrackPt {
  const TrackPt(this.pos, this.time, this.usable);
  final LatLon pos;
  final DateTime time;
  final bool usable;
}

/// Разбор точек трека: без координат или времени точка отбрасывается.
List<TrackPt> parseTrack(List<Map<String, dynamic>> items) {
  final out = <TrackPt>[];
  for (final j in items) {
    final pos = LatLon.fromJson(j['pos']) ?? LatLon.fromJson(j);
    final raw = j['event_time'] ?? j['time'] ?? j['t'];
    final time = raw == null ? null : DateTime.tryParse(raw.toString())?.toLocal();
    if (pos == null || time == null) continue;
    out.add(TrackPt(pos, time, j['usable'] != false));
  }
  out.sort((a, b) => a.time.compareTo(b.time));
  return out;
}

/// Остановка на карте доказательств.
class EvidenceStop {
  const EvidenceStop(this.pos, this.name, {this.color = AppColors.plan, this.checkpoint = false});
  final LatLon pos;
  final String name;
  final Color color;
  final bool checkpoint;
}

/// Подпись на карте: ТС или знак схода.
class EvidenceMarker {
  const EvidenceMarker(this.pos, {this.label, this.alert = false});
  final LatLon pos;

  /// Текст плашки; без текста рисуется круглый знак «!».
  final String? label;
  final bool alert;
}

ll.LatLng _ll(LatLon p) => ll.LatLng(p.lat, p.lon);

/// Карта доказательств на flutter_map: план, факт, оценка (пунктир),
/// участки схода, разрывы, остановки и подписи.
class EvidenceMap extends StatelessWidget {
  const EvidenceMap({super.key, this.plan = const [], this.observed = const [], this.estimated = const [], this.deviations = const [], this.gaps = const [], this.stops = const [], this.markers = const [], this.fitTo = const [], this.height = 280});
  final List<LatLon> plan;
  final List<LatLon> observed;
  final List<LatLon> estimated;
  final List<List<LatLon>> deviations;
  final List<List<LatLon>> gaps;
  final List<EvidenceStop> stops;
  final List<EvidenceMarker> markers;

  /// Точки, по которым подбирается начальный масштаб; пусто - по плану.
  final List<LatLon> fitTo;
  final double height;

  static const _kazan = ll.LatLng(55.7963, 49.1088);

  @override
  Widget build(BuildContext context) {
    final fitPts = (fitTo.length >= 2 ? fitTo : [...plan, ...observed]).map(_ll).toList();
    final fit = fitPts.length >= 2 ? CameraFit.coordinates(coordinates: fitPts, padding: const EdgeInsets.all(32)) : null;
    return ClipRRect(
      borderRadius: BorderRadius.circular(AppRadii.base + 4),
      child: SizedBox(
        height: height,
        child: FlutterMap(
          options: MapOptions(
            initialCenter: fitPts.isEmpty ? _kazan : fitPts.first,
            initialZoom: 14,
            initialCameraFit: fit,
            backgroundColor: AppColors.mapBg,
            interactionOptions: const InteractionOptions(flags: InteractiveFlag.all & ~InteractiveFlag.rotate),
          ),
          children: [
            TileLayer(urlTemplate: 'https://tile.openstreetmap.org/{z}/{x}/{y}.png', userAgentPackageName: 'ru.transitlab.transit_lab', maxZoom: 19),
            PolylineLayer(polylines: [
              if (plan.length >= 2) Polyline(points: plan.map(_ll).toList(), color: AppColors.planLine, strokeWidth: 6),
              for (final g in gaps)
                if (g.length >= 2) Polyline(points: g.map(_ll).toList(), color: AppColors.warn, strokeWidth: 5, pattern: StrokePattern.dashed(segments: const [6, 6])),
              if (estimated.length >= 2) Polyline(points: estimated.map(_ll).toList(), color: AppColors.fact, strokeWidth: 4, pattern: StrokePattern.dashed(segments: const [10, 7])),
              if (observed.length >= 2) Polyline(points: observed.map(_ll).toList(), color: AppColors.fact, strokeWidth: 3.5),
              for (final d in deviations)
                if (d.length >= 2) Polyline(points: d.map(_ll).toList(), color: AppColors.brand, strokeWidth: 5, borderColor: const Color(0x55ED1C24), borderStrokeWidth: 6),
            ]),
            MarkerLayer(markers: [
              for (final s in stops)
                Marker(
                  point: _ll(s.pos),
                  width: 14,
                  height: 14,
                  child: Tooltip(message: s.name, child: DecoratedBox(decoration: BoxDecoration(color: Colors.white, shape: BoxShape.circle, border: Border.all(color: s.checkpoint ? AppColors.dark : s.color, width: 3)))),
                ),
              for (final m in markers)
                m.label == null
                    ? Marker(
                        point: _ll(m.pos),
                        width: 26,
                        height: 26,
                        child: Container(
                          decoration: BoxDecoration(color: AppColors.brand, shape: BoxShape.circle, border: Border.all(color: Colors.white, width: 2)),
                          alignment: Alignment.center,
                          child: const Text('!', style: TextStyle(color: Colors.white, fontWeight: FontWeight.w800, fontSize: 14, height: 1)),
                        ),
                      )
                    : Marker(
                        point: _ll(m.pos),
                        width: 120,
                        height: 28,
                        child: Center(
                          child: Container(
                            padding: const EdgeInsets.symmetric(horizontal: 7, vertical: 4),
                            decoration: BoxDecoration(color: m.alert ? AppColors.accent : AppColors.dark, borderRadius: BorderRadius.circular(8), border: Border.all(color: Colors.white, width: 1.5)),
                            child: Text(m.label!, maxLines: 1, overflow: TextOverflow.ellipsis, textScaler: TextScaler.noScaling, style: AppText.small.copyWith(color: Colors.white, fontSize: 11, fontWeight: FontWeight.w700)),
                          ),
                        ),
                      ),
            ]),
            const SimpleAttributionWidget(source: Text('OpenStreetMap')),
          ],
        ),
      ),
    );
  }
}

/// Пункт легенды карты: файл знака из assets/icons и подпись.
class LegendItem {
  const LegendItem(this.icon, this.label);
  final String icon;
  final String label;
}

/// Подписи слоёв карты.
abstract final class Legends {
  static const plan = LegendItem('legend-plan', 'План');
  static const fact = LegendItem('legend-fact', 'Факт (ГЛОНАСС/GPS)');
  static const estimated = LegendItem('legend-estimated', 'Восстановлено (оценка)');
  static const deviation = LegendItem('legend-deviation', 'Сход');
  static const noData = LegendItem('legend-nodata', 'Нет данных');
  static const stop = LegendItem('legend-stop', 'Остановка');
}

/// Легенда карты: знаки слоёв с подписями, переносится по строкам.
class MapLegend extends StatelessWidget {
  const MapLegend({super.key, required this.items});
  final List<LegendItem> items;
  @override
  Widget build(BuildContext context) => Wrap(
        spacing: 14,
        runSpacing: 6,
        children: [
          for (final i in items)
            Row(mainAxisSize: MainAxisSize.min, children: [
              SvgPicture.asset('assets/icons/${i.icon}.svg', width: 24, height: 14),
              const SizedBox(width: 6),
              Flexible(child: Text(i.label, style: AppText.small.copyWith(color: AppColors.text))),
            ]),
        ],
      );
}

/// Скруглённая плашка с текстом (дата записи, скорость, время).
class InfoChip extends StatelessWidget {
  const InfoChip(this.label, {super.key, this.highlight = false});
  final String label;
  final bool highlight;
  @override
  Widget build(BuildContext context) => DecoratedBox(
        decoration: BoxDecoration(
          color: highlight ? AppColors.infoBg : AppColors.surface,
          borderRadius: BorderRadius.circular(AppRadii.pill),
          border: highlight ? null : Border.all(color: AppColors.line2),
        ),
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 6),
          child: Text(label, style: AppText.small.copyWith(color: AppColors.text, fontWeight: FontWeight.w600)),
        ),
      );
}

/// Заглушка карты при загрузке трассы или без неё.
class MapPlaceholder extends StatelessWidget {
  const MapPlaceholder({super.key, required this.height, this.message});
  final double height;
  final String? message;
  @override
  Widget build(BuildContext context) => Container(
        height: height,
        alignment: Alignment.center,
        padding: const EdgeInsets.all(16),
        decoration: BoxDecoration(color: AppColors.subtle, borderRadius: BorderRadius.circular(AppRadii.base + 4)),
        child: message == null ? const SizedBox(width: 24, height: 24, child: CircularProgressIndicator(strokeWidth: 2.4, color: AppColors.text2)) : Text(message!, style: AppText.caption, textAlign: TextAlign.center),
      );
}

/// Пороги правил зачёта: из GET /policy, иначе значения сервера по умолчанию
/// (internal/domain/policy.go: окно -600/+900 с, сход > 100 м не меньше 15 с,
/// разрыв > 60 с, нет связи > 90 с, покрытие 80 %).
class PolicyNumbers {
  const PolicyNumbers({this.earlyS = 600, this.lateS = 900, this.traceThresholdM = 100, this.traceHoldS = 15, this.gapS = 60, this.linkAlertS = 90, this.coverageMinPct = 80, this.fromServer = false});
  final int earlyS;
  final int lateS;
  final double traceThresholdM;
  final int traceHoldS;
  final int gapS;
  final int linkAlertS;
  final int coverageMinPct;

  /// Значения получены с сервера, а не взяты по умолчанию.
  final bool fromServer;

  /// Разбор ответа правил; неизвестные поля не мешают, отсутствующие берутся по умолчанию.
  factory PolicyNumbers.of(Map<String, dynamic>? j) {
    if (j == null) return const PolicyNumbers();
    int i(String k, int d) => j[k] is num ? (j[k] as num).round() : d;
    return PolicyNumbers(
      earlyS: i('early_tolerance_s', 600),
      lateS: i('late_tolerance_s', 900),
      traceThresholdM: j['trace_threshold_m'] is num ? (j['trace_threshold_m'] as num).toDouble() : 100,
      traceHoldS: i('trace_hold_s', 15),
      gapS: i('observation_gap_s', 60),
      linkAlertS: i('link_alert_s', 90),
      coverageMinPct: i('coverage_min_pct', 80),
      fromServer: true,
    );
  }

  /// Окно допуска остановки: «-10/+15 мин».
  String get windowLabel => '-${(earlyS / 60).round()}/+${(lateS / 60).round()} мин';
}

/// Текст кода причины решения (как в веб-клиенте); неизвестный код - через eventTypeLabel.
String reasonText(String code) => switch (code) {
      'OFF_ROUTE' => 'Сход с маршрута',
      'CHECKPOINT_MISSED' => 'Пропущен контрольный пункт',
      'CHECKPOINT_OUT_OF_WINDOW' => 'Контрольный пункт пройден вне окна допуска',
      'STOP_SHARE_BELOW_MIN' => 'Посещено меньше требуемой доли остановок',
      'STOP_OUT_OF_WINDOW' => 'Остановка пройдена вне окна допуска',
      'INSUFFICIENT_EVIDENCE' => 'Недостаточно данных, чтобы доказать выполнение',
      'OBSERVATION_GAP' => 'Длинный разрыв в данных ГЛОНАСС/GPS',
      'NO_CHECKPOINTS_CONFIGURED' => 'Контрольные пункты не настроены',
      'NO_SCHEDULE' => 'Нет планового расписания',
      'GNSS_INTERFERENCE' => 'Помехи ГЛОНАСС/GPS: точки в зоне помех не учтены',
      'GNSS_GROUP_SPOOF' => 'Групповая подмена ГЛОНАСС/GPS',
      'ODOMETER_DETOUR' => 'Объезд по одометру',
      'ROUTE_NOT_COMPLETED' => 'Маршрут пройден не полностью',
      _ => eventTypeLabel(code),
    };
