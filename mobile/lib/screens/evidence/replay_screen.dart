import 'dart:async';
import 'dart:math' as math;

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:intl/intl.dart';

import '../../data/labels.dart';
import '../../data/models.dart';
import '../../data/providers.dart';
import '../../theme/tokens.dart';
import '../../widgets/app_scaffold.dart';
import '../../widgets/components.dart';
import '../../widgets/inputs.dart';
import '../../widgets/state_views.dart';
import 'evidence_common.dart';
import 'replay_model.dart';

/// Повтор рейса (макет M07, /trips/:id/replay): ТС движется по карте,
/// проигрыватель с шагами, шкалой времени и скоростью ×1/×4/×16.
/// Без трека с сервера движение восстанавливается по остановкам.
class ReplayScreen extends ConsumerWidget {
  const ReplayScreen({super.key, required this.tripId});
  final String tripId;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final trip = ref.watch(tripProvider(tripId));
    final t = trip.hasValue ? trip.value : null;
    return AppPage(
      title: t == null ? 'Повтор' : 'Повтор · ${vehicleOf(t)}',
      showBack: true,
      children: [
        AsyncBody<TripDetail>(
          value: trip,
          onRetry: () => ref.invalidate(tripProvider(tripId)),
          loading: const LoadingSkeleton(blocks: [36, 320, 220]),
          data: (t) => _Loader(trip: t),
        ),
      ],
    );
  }
}

class _Loader extends ConsumerWidget {
  const _Loader({required this.trip});
  final TripDetail trip;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final pid = patternIdOf(trip);
    final pattern = ref.watch(patternProvider(pid));
    final track = ref.watch(trackProvider(trip.tripId));
    final waiting = (pattern.isLoading && !pattern.hasValue && !pattern.hasError) || (track.isLoading && !track.hasValue && !track.hasError);
    if (waiting) return const LoadingSkeleton(blocks: [36, 320, 220]);
    final p = pattern.hasValue ? pattern.value : null;
    final points = track.hasValue ? parseTrack(track.value!) : const <TrackPt>[];
    final model = ReplayModel.build(trip, p, points);
    if (model == null) {
      if (pattern.hasError && points.isEmpty) return ErrorView(error: pattern.error!, onRetry: () => ref.invalidate(patternProvider(pid)));
      return const EmptyView(
        title: 'Повтор пока недоступен',
        message: 'Нужен трек рейса или время прохождения хотя бы двух остановок. Рейс ещё не начался или данных пока нет.',
        icon: 'icon-clock-24',
      );
    }
    return _Player(key: ValueKey('${trip.tripId}/${trip.verdict.revision}/${model.source.name}'), trip: trip, pattern: p, model: model);
  }
}

class _Player extends StatefulWidget {
  const _Player({super.key, required this.trip, required this.pattern, required this.model});
  final TripDetail trip;
  final RoutePattern? pattern;
  final ReplayModel model;

  @override
  State<_Player> createState() => _PlayerState();
}

class _PlayerState extends State<_Player> {
  static const _tick = Duration(milliseconds: 100);
  Timer? _timer;
  int _ms = 0;
  int _speed = 4;

  late List<ControlEvent> _offs;
  late List<(int, int)> _episodes;
  late List<int> _marks;
  late List<StopVisit> _stops;

  bool get _playing => _timer != null;

  @override
  void initState() {
    super.initState();
    _prepare();
  }

  @override
  void didUpdateWidget(covariant _Player oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.model != widget.model) {
      _prepare();
      _ms = _ms.clamp(0, widget.model.totalMs);
    }
  }

  void _prepare() {
    final m = widget.model;
    _offs = offRouteEvents(widget.trip.verdict);
    _episodes = [
      for (final e in _offs)
        if (eventStart(e) != null) (m.offsetOf(eventStart(e)!), m.offsetOf(eventEnd(e) ?? eventStart(e)!)),
    ];
    _stops = [...widget.trip.verdict.stops]..sort((a, b) => a.seq.compareTo(b.seq));
    final times = _stops.map(_stopTime).whereType<DateTime>().map(m.offsetOf);
    _marks = {...times, for (final e in _episodes) e.$1}.where((v) => v > 0 && v < m.totalMs).toList()..sort();
  }

  DateTime? _stopTime(StopVisit s) => widget.model.source == ReplaySource.planned ? s.plannedTime : s.actualTime;

  @override
  void dispose() {
    _timer?.cancel();
    super.dispose();
  }

  void _toggle() => _playing ? _pause() : _play();

  void _play() {
    final total = widget.model.totalMs;
    if (_ms >= total) _ms = 0;
    _timer = Timer.periodic(_tick, (timer) {
      if (!mounted) {
        timer.cancel();
        return;
      }
      final next = _ms + _tick.inMilliseconds * _speed;
      setState(() {
        if (next >= total) {
          _ms = total;
          timer.cancel();
          _timer = null;
        } else {
          _ms = next;
        }
      });
    });
    setState(() {});
  }

  void _pause() {
    _timer?.cancel();
    setState(() => _timer = null);
  }

  void _seek(int ms) => setState(() => _ms = ms.clamp(0, widget.model.totalMs));

  void _step(int dir) {
    if (dir > 0) {
      _seek(_marks.firstWhere((v) => v > _ms + 500, orElse: () => widget.model.totalMs));
    } else {
      _seek(_marks.lastWhere((v) => v < _ms - 500, orElse: () => 0));
    }
  }

  static String _mmss(int ms) {
    final s = (ms / 1000).round();
    final h = s ~/ 3600;
    final m = (s % 3600) ~/ 60;
    final r = (s % 60).toString().padLeft(2, '0');
    return h > 0 ? '$h:${m.toString().padLeft(2, '0')}:$r' : '$m:$r';
  }

  @override
  Widget build(BuildContext context) {
    final m = widget.model;
    final t = widget.trip;
    final now = m.timeAt(_ms);
    final pos = m.posAt(now);
    final passed = m.passedAt(now);
    final active = _episodes.indexWhere((e) => _ms >= e.$1 && _ms <= e.$2);
    final shape = m.shape;
    final segs = <List<LatLon>>[];
    final mids = <LatLon>[];
    for (final e in _offs) {
      if (shape == null || e.routeFromM == null) continue;
      final to = e.routeToM ?? e.routeFromM!;
      final s = shape.slice(e.routeFromM!, to);
      if (s.length >= 2) segs.add(s);
      final mid = shape.at((e.routeFromM! + to) / 2);
      if (mid != null) mids.add(mid);
    }
    final visitBySeq = {for (final s in t.verdict.stops) s.seq: s};
    final id = Uri.encodeComponent(t.tripId);
    final estimated = m.source != ReplaySource.track;
    final recorded = t.summary.lifecycle == Lifecycle.finished;
    return Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
      Wrap(spacing: 8, runSpacing: 8, children: [
        InfoChip(recorded ? 'Запись · ${DateFormat('dd.MM').format(networkTime(m.start))}' : 'Идёт рейс · данные до ${fmtTime(t.lastReceivedAt ?? t.coverage.lastReceivedAt)}', highlight: true),
        InfoChip('Скорость ×$_speed'),
        InfoChip('${fmtTimeSec(now)} · ${_mmss(_ms)} из ${_mmss(m.totalMs)}'),
      ]),
      const SizedBox(height: AppSpacing.gap),
      AppCard(
        padding: const EdgeInsets.all(12),
        child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
          EvidenceMap(
            height: 300,
            plan: shape?.points ?? const [],
            observed: estimated ? const [] : passed,
            estimated: estimated ? passed : const [],
            deviations: segs,
            stops: [
              for (final s in widget.pattern?.stops ?? const <PatternStop>[])
                if (s.pos != null) EvidenceStop(s.pos!, '${seqNo(s.seq)} ${s.name}', checkpoint: s.isCheckpoint, color: _stopColor(visitBySeq[s.seq]?.status)),
            ],
            markers: [
              for (final mid in mids) EvidenceMarker(mid),
              if (pos != null) EvidenceMarker(pos, label: vehicleOf(t), alert: active >= 0),
            ],
            fitTo: m.extent,
          ),
          const SizedBox(height: 12),
          Padding(
            padding: const EdgeInsets.symmetric(horizontal: 4),
            child: MapLegend(items: [Legends.plan, estimated ? Legends.estimated : Legends.fact, if (segs.isNotEmpty) Legends.deviation, Legends.stop]),
          ),
          if (estimated)
            Padding(
              padding: const EdgeInsets.fromLTRB(4, 10, 4, 0),
              child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                AppTag(kind: TagKind.reference, label: m.source == ReplaySource.actual ? 'Восстановлено по остановкам' : 'Восстановлено по плану остановок'),
                const SizedBox(height: 6),
                Text(
                  m.source == ReplaySource.actual
                      ? 'Трек рейса сервер пока не передаёт. Положение ТС рассчитано вдоль трассы между фактическим временем прохождения остановок; сходы показаны по линейной привязке.'
                      : 'Трек и фактическое время остановок пока недоступны. Движение показано по плановому времени остановок, это не факт.',
                  style: AppText.caption,
                ),
              ]),
            ),
        ]),
      ),
      const SizedBox(height: AppSpacing.gap),
      AppCard(
        child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
          Row(mainAxisAlignment: MainAxisAlignment.spaceBetween, children: [
            RoundIconButton(icon: 'icon-skip-back', tooltip: 'Шаг назад', onTap: () => _step(-1)),
            RoundIconButton(icon: _playing ? 'icon-pause' : 'icon-play', tooltip: _playing ? 'Пауза' : 'Воспроизвести', onTap: _toggle),
            RoundIconButton(icon: 'icon-skip-forward', tooltip: 'Шаг вперёд', onTap: () => _step(1)),
          ]),
          const SizedBox(height: 12),
          _Timeline(ms: _ms, total: m.totalMs, episodes: _episodes, marks: _marks, onSeek: _seek),
          Row(children: [
            Text(fmtTime(m.start), style: AppText.small),
            const Spacer(),
            Text(fmtTime(m.end), style: AppText.small),
          ]),
          const SizedBox(height: 12),
          SegmentedControl<int>(items: const {1: '×1', 4: '×4', 16: '×16'}, value: _speed, onChanged: (v) => setState(() => _speed = v)),
          const SizedBox(height: 12),
          Text(_status(now, active), style: active >= 0 ? AppText.bodyStrong.copyWith(color: AppColors.fail) : AppText.body),
          for (var i = 0; i < _episodes.length; i++) ...[
            const SizedBox(height: 10),
            PrimaryButton(label: 'Сход №${seqNo(i + 1)} · ${fmtTimeSec(eventStart(_offs[i]))}', onPressed: () => _seek(_episodes[i].$1)),
          ],
          if (_episodes.isNotEmpty) ...[
            const SizedBox(height: 8),
            SecondaryButton(label: 'Доказательства схода №${seqNo(active >= 0 ? active + 1 : 1)}', onPressed: () => context.push('/trips/$id/evidence/${active >= 0 ? active + 1 : 1}')),
          ],
        ]),
      ),
    ]);
  }

  /// Подпись текущего момента: сход или участок между остановками.
  String _status(DateTime now, int active) {
    if (active >= 0) return 'Сход №${seqNo(active + 1)}: ТС дальше порога от трассы, до ${fmtDistance(_offs[active].maxDistanceM)}';
    StopVisit? last;
    StopVisit? next;
    for (final s in _stops) {
      final tm = _stopTime(s);
      if (tm == null) continue;
      if (!tm.isAfter(now)) {
        last = s;
      } else {
        next ??= s;
      }
    }
    if (last == null && next == null) return 'Время ${fmtTimeSec(now)}';
    if (last == null) return 'Перед остановкой ${seqNo(next!.seq)} · ${next.name}';
    if (next == null) return 'После остановки ${seqNo(last.seq)} · ${last.name}';
    return 'Между остановками ${seqNo(last.seq)} и ${seqNo(next.seq)} · следующая ${next.name}';
  }

  static Color _stopColor(StopStatus? s) => switch (s) {
        StopStatus.onTime || StopStatus.visitedNoSchedule => AppColors.fact,
        StopStatus.missed || StopStatus.early || StopStatus.late => AppColors.brand,
        StopStatus.unknown => AppColors.warn,
        _ => AppColors.inputBorder,
      };
}

/// Шкала времени: пройденная часть, эпизоды схода красным, остановки точками; касание и протяжка перематывают.
class _Timeline extends StatelessWidget {
  const _Timeline({required this.ms, required this.total, required this.episodes, required this.marks, required this.onSeek});
  final int ms;
  final int total;
  final List<(int, int)> episodes;
  final List<int> marks;
  final ValueChanged<int> onSeek;

  @override
  Widget build(BuildContext context) => LayoutBuilder(builder: (context, c) {
        final w = c.maxWidth;
        void seek(double dx) => onSeek(((dx / w).clamp(0.0, 1.0) * total).round());
        return Semantics(
          slider: true,
          label: 'Шкала времени рейса',
          value: total <= 0 ? '0 %' : '${(ms / total * 100).round()} %',
          child: GestureDetector(
            behavior: HitTestBehavior.opaque,
            onTapDown: (d) => seek(d.localPosition.dx),
            onHorizontalDragUpdate: (d) => seek(d.localPosition.dx),
            child: SizedBox(width: w, height: 36, child: CustomPaint(painter: _TimelinePainter(ms, total, episodes, marks))),
          ),
        );
      });
}

class _TimelinePainter extends CustomPainter {
  _TimelinePainter(this.ms, this.total, this.episodes, this.marks);
  final int ms;
  final int total;
  final List<(int, int)> episodes;
  final List<int> marks;

  @override
  void paint(Canvas canvas, Size size) {
    const pad = 10.0;
    final y = size.height / 2;
    double x(int v) => total <= 0 ? pad : pad + (size.width - 2 * pad) * (v / total).clamp(0.0, 1.0);
    final line = Paint()
      ..strokeWidth = 6
      ..strokeCap = StrokeCap.round;
    canvas.drawLine(Offset(pad, y), Offset(size.width - pad, y), line..color = AppColors.line2);
    canvas.drawLine(Offset(pad, y), Offset(x(ms), y), line..color = AppColors.dark);
    final ep = Paint()
      ..strokeWidth = 6
      ..color = AppColors.brand;
    for (final e in episodes) {
      canvas.drawLine(Offset(x(e.$1), y), Offset(math.max(x(e.$2), x(e.$1) + 4), y), ep);
    }
    final dot = Paint()..color = AppColors.text2;
    for (final v in marks) {
      canvas.drawCircle(Offset(x(v), y + 9), 1.6, dot);
    }
    canvas.drawCircle(Offset(x(ms), y), 9, Paint()..color = Colors.white);
    canvas.drawCircle(
      Offset(x(ms), y),
      9,
      Paint()
        ..color = AppColors.dark
        ..style = PaintingStyle.stroke
        ..strokeWidth = 3,
    );
  }

  @override
  bool shouldRepaint(covariant _TimelinePainter old) => old.ms != ms || old.total != total || old.episodes != episodes || old.marks != marks;
}
