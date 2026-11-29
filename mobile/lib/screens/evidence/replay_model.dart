/// Модель повтора рейса: положение ТС во времени по треку ГЛОНАСС/GPS или,
/// без трека, по времени прохождения остановок вдоль трассы варианта.
library;

import '../../data/models.dart';
import 'evidence_common.dart';

/// Источник движения в повторе.
enum ReplaySource {
  /// Точки трека ГЛОНАСС/GPS с сервера.
  track,

  /// Фактическое время прохождения остановок, интерполяция вдоль трассы.
  actual,

  /// Плановое время остановок, интерполяция вдоль трассы.
  planned,
}

/// Опорный кадр: момент и положение (точка трека или метры вдоль трассы).
class ReplayKey {
  const ReplayKey(this.t, {this.d, this.pos});
  final DateTime t;
  final double? d;
  final LatLon? pos;
}

/// Повтор: опорные кадры по возрастанию времени и функции положения.
class ReplayModel {
  ReplayModel._(this.keys, this.shape, this.source);

  /// Опорные кадры, не меньше двух.
  final List<ReplayKey> keys;

  /// Трасса варианта; null, если сервер её не отдал (только режим трека).
  final ShapeLine? shape;
  final ReplaySource source;

  DateTime get start => keys.first.t;
  DateTime get end => keys.last.t;

  /// Длительность повтора, мс.
  int get totalMs => end.difference(start).inMilliseconds;

  /// Строит повтор: трек, иначе факт остановок, иначе план; null без данных.
  static ReplayModel? build(TripDetail trip, RoutePattern? pattern, List<TrackPt> track) {
    final shape = pattern == null || pattern.shape.length < 2 ? null : ShapeLine(pattern.shape);
    final usable = track.where((p) => p.usable).toList();
    if (usable.length >= 2) {
      final keys = <ReplayKey>[];
      for (final p in usable) {
        if (keys.isNotEmpty && !p.time.isAfter(keys.last.t)) continue;
        keys.add(ReplayKey(p.time, pos: p.pos));
      }
      if (keys.length >= 2) return ReplayModel._(keys, shape, ReplaySource.track);
    }
    if (shape == null || pattern == null) return null;
    final bySeq = {for (final s in pattern.stops) s.seq: s};
    final visits = [...trip.verdict.stops]..sort((a, b) => a.seq.compareTo(b.seq));
    List<ReplayKey> collect(DateTime? Function(StopVisit) time) {
      final out = <ReplayKey>[];
      var lastD = -1.0;
      for (final v in visits) {
        final tm = time(v);
        final ps = bySeq[v.seq];
        if (tm == null || ps == null) continue;
        final d = stopDistance(ps, shape);
        if (d == null || d < lastD) continue;
        if (out.isNotEmpty && !tm.isAfter(out.last.t)) continue;
        out.add(ReplayKey(tm, d: d));
        lastD = d;
      }
      return out;
    }

    final actual = collect((v) => v.actualTime);
    if (actual.length >= 2) return ReplayModel._(actual, shape, ReplaySource.actual);
    final planned = collect((v) => v.plannedTime);
    if (planned.length >= 2) return ReplayModel._(planned, shape, ReplaySource.planned);
    return null;
  }

  /// Момент повтора через ms миллисекунд от начала.
  DateTime timeAt(int ms) => start.add(Duration(milliseconds: ms));

  /// Смещение момента t от начала повтора, мс, в пределах повтора.
  int offsetOf(DateTime t) => t.difference(start).inMilliseconds.clamp(0, totalMs);

  int _seg(DateTime t) {
    if (!t.isAfter(keys.first.t)) return 0;
    if (!t.isBefore(keys.last.t)) return keys.length - 2;
    var lo = 0;
    var hi = keys.length - 1;
    while (hi - lo > 1) {
      final mid = (lo + hi) >> 1;
      if (!keys[mid].t.isAfter(t)) {
        lo = mid;
      } else {
        hi = mid;
      }
    }
    return lo;
  }

  double _frac(int i, DateTime t) {
    final span = keys[i + 1].t.difference(keys[i].t).inMilliseconds;
    if (span <= 0) return 0;
    return (t.difference(keys[i].t).inMilliseconds / span).clamp(0.0, 1.0);
  }

  /// Метры вдоль трассы в момент t; null в режиме трека.
  double? distanceAt(DateTime t) {
    if (source == ReplaySource.track) return null;
    final i = _seg(t);
    final a = keys[i].d!;
    final b = keys[i + 1].d!;
    return a + (b - a) * _frac(i, t);
  }

  /// Положение ТС в момент t.
  LatLon? posAt(DateTime t) {
    if (source == ReplaySource.track) {
      final i = _seg(t);
      final f = _frac(i, t);
      final a = keys[i].pos!;
      final b = keys[i + 1].pos!;
      return LatLon(a.lat + (b.lat - a.lat) * f, a.lon + (b.lon - a.lon) * f);
    }
    return shape!.at(distanceAt(t)!);
  }

  /// Пройденный к моменту t путь.
  List<LatLon> passedAt(DateTime t) {
    if (source == ReplaySource.track) {
      final i = _seg(t);
      final cur = posAt(t);
      return [for (var k = 0; k <= i; k++) keys[k].pos!, ?cur];
    }
    return shape!.slice(keys.first.d!, distanceAt(t)!);
  }

  /// Все точки пути для подбора масштаба карты.
  List<LatLon> get extent => source == ReplaySource.track ? [for (final k in keys) k.pos!] : shape!.points;
}
