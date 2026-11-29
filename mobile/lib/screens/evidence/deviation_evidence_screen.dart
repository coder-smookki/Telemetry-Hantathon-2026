import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../../data/labels.dart';
import '../../data/models.dart';
import '../../data/providers.dart';
import '../../theme/tokens.dart';
import '../../widgets/components.dart';
import '../../widgets/app_scaffold.dart';
import '../../widgets/state_views.dart';
import 'evidence_common.dart';

/// Доказательства схода №N (макет M05, /trips/:id/evidence/:n): карта с
/// плановой линией и участком схода, тёмная карточка с максимальным
/// расстоянием и длительностью, объяснение и точки эпизода.
/// Номер n считается с единицы (№01 - первый сход рейса); 0 открывает первый.
class DeviationEvidenceScreen extends ConsumerWidget {
  const DeviationEvidenceScreen({super.key, required this.tripId, required this.index});
  final String tripId;
  final int index;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final number = index < 1 ? 1 : index;
    final trip = ref.watch(tripProvider(tripId));
    return AppPage(
      title: 'Доказательства схода №${seqNo(number)}',
      showBack: true,
      onRefresh: () async {
        ref.invalidate(tripProvider(tripId));
        await ref.read(tripProvider(tripId).future);
      },
      children: [
        AsyncBody<TripDetail>(
          value: trip,
          onRetry: () => ref.invalidate(tripProvider(tripId)),
          loading: const LoadingSkeleton(blocks: [320, 220, 120]),
          data: (t) => _Body(trip: t, number: number),
        ),
      ],
    );
  }
}

class _Body extends ConsumerWidget {
  const _Body({required this.trip, required this.number});
  final TripDetail trip;
  final int number;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final offs = offRouteEvents(trip.verdict);
    final id = Uri.encodeComponent(trip.tripId);
    if (offs.isEmpty) {
      return EmptyView(
        title: 'Сходов нет',
        message: 'В рейсе нет схода с маршрута. Остальные причины - на экране «Остановки и зачёт».',
        action: SecondaryButton(label: 'Остановки и зачёт', onPressed: () => context.push('/trips/$id/check')),
      );
    }
    if (number > offs.length) {
      return EmptyView(
        title: 'Сход №${seqNo(number)} не найден',
        message: 'В рейсе сходов: ${offs.length}.',
        icon: 'icon-circle-help',
        action: SecondaryButton(label: 'Открыть сход №01', onPressed: () => context.pushReplacement('/trips/$id/evidence/1')),
      );
    }
    final e = offs[number - 1];
    final pattern = ref.watch(patternProvider(patternIdOf(trip)));
    final track = ref.watch(trackProvider(trip.tripId));
    final pol = ref.watch(policyProvider);
    final policy = PolicyNumbers.of(pol.hasValue ? pol.value : null);
    final p = pattern.hasValue ? pattern.value : null;
    final shape = p == null ? null : ShapeLine(p.shape);
    final points = track.hasValue ? parseTrack(track.value!) : const <TrackPt>[];
    final leg = legLabel(e, p, shape);
    return Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
      AppCard(
        padding: const EdgeInsets.all(12),
        child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
          _map(pattern, shape, p, e, points),
          const SizedBox(height: 12),
          Padding(
            padding: const EdgeInsets.symmetric(horizontal: 4),
            child: MapLegend(items: [Legends.plan, if (points.isNotEmpty) Legends.fact, Legends.deviation, Legends.stop]),
          ),
          if (points.isEmpty)
            Padding(
              padding: const EdgeInsets.fromLTRB(4, 8, 4, 0),
              child: Text('Трек рейса сервер пока не передаёт: участок схода показан по линейной привязке события к трассе.', style: AppText.caption),
            ),
        ]),
      ),
      const SizedBox(height: AppSpacing.gap),
      _DarkCard(trip: trip, event: e, leg: leg, policy: policy),
      const SizedBox(height: AppSpacing.gap),
      _EpisodeCard(event: e, total: offs.length, number: number),
      const SizedBox(height: AppSpacing.gap),
      SecondaryButton(label: 'Повтор рейса', icon: 'icon-play', onPressed: () => context.push('/trips/$id/replay')),
      const SizedBox(height: 8),
      SecondaryButton(label: 'Остановки и зачёт', icon: 'icon-route', onPressed: () => context.push('/trips/$id/check')),
      if (offs.length > 1) ...[
        const SizedBox(height: AppSpacing.gap),
        Wrap(spacing: 8, runSpacing: 8, children: [
          for (var i = 0; i < offs.length; i++)
            ChoiceChip(
              label: Text('Сход №${seqNo(i + 1)}'),
              selected: i + 1 == number,
              onSelected: (_) => context.pushReplacement('/trips/$id/evidence/${i + 1}'),
            ),
        ]),
      ],
    ]);
  }

  Widget _map(AsyncValue<RoutePattern> pattern, ShapeLine? shape, RoutePattern? p, ControlEvent e, List<TrackPt> points) {
    const h = 280.0;
    if (pattern.isLoading && p == null) return const MapPlaceholder(height: h);
    if (p == null || shape == null || shape.points.length < 2) {
      return const MapPlaceholder(height: h, message: 'Трасса маршрута недоступна: карту схода построить нельзя.');
    }
    final from = e.routeFromM;
    final to = e.routeToM ?? e.routeFromM;
    final seg = from == null || to == null ? const <LatLon>[] : shape.slice(from, to);
    final mid = from == null || to == null ? null : shape.at((from + to) / 2);
    final focus = from == null || to == null ? const <LatLon>[] : shape.slice(from - 600, to + 600);
    final s0 = eventStart(e);
    final s1 = eventEnd(e);
    final near = points.where((pt) => pt.usable && s0 != null && s1 != null && !pt.time.isBefore(s0.subtract(const Duration(minutes: 3))) && !pt.time.isAfter(s1.add(const Duration(minutes: 3)))).map((pt) => pt.pos).toList();
    return EvidenceMap(
      height: h,
      plan: shape.points,
      observed: near,
      deviations: [if (seg.length >= 2) seg],
      stops: [
        for (final s in p.stops)
          if (s.pos != null) EvidenceStop(s.pos!, '${seqNo(s.seq)} ${s.name}', checkpoint: s.isCheckpoint),
      ],
      markers: [if (mid != null) EvidenceMarker(mid)],
      fitTo: focus.length >= 2 ? focus : shape.points,
    );
  }
}

/// Тёмная карточка: рейс, максимальное расстояние, длительность и объяснение.
class _DarkCard extends StatelessWidget {
  const _DarkCard({required this.trip, required this.event, required this.leg, required this.policy});
  final TripDetail trip;
  final ControlEvent event;
  final String? leg;
  final PolicyNumbers policy;

  @override
  Widget build(BuildContext context) {
    final e = event;
    final (start, _) = tripWindow(trip);
    const sub = Color(0xB3FFFFFF);
    final secs = eventSeconds(e).round();
    final n = e.evidence.length;
    final threshold = fmtDistance(policy.traceThresholdM);
    final explain = StringBuffer('Трек был дальше $threshold от маршрута $secs с');
    if (n > 0) explain.write(' ($n ${_points(n)})');
    if (leg != null) explain.write(' на участке $leg');
    explain.write('. Нужно не меньше ${policy.traceHoldS} с');
    explain.write(e.confirmed ? ' - выполнено, сход подтверждён.' : ' - пока не выполнено, сход не подтверждён.');
    if (e.confirmed) explain.write(' Сход отменяет зачёт даже при пройденных остановках.');
    return Container(
      padding: const EdgeInsets.all(20),
      decoration: BoxDecoration(color: AppColors.dark, borderRadius: BorderRadius.circular(AppRadii.card)),
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Expanded(child: Text('Рейс ${fmtTime(start)} · маршрут ${routeNoOf(trip)} · ${vehicleOf(trip)}', style: AppText.subtitle.copyWith(color: Colors.white))),
          const SizedBox(width: 8),
          DecoratedBox(
            decoration: BoxDecoration(borderRadius: BorderRadius.circular(AppRadii.pill), border: Border.all(color: const Color(0x66FFFFFF))),
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 4),
              child: Text(e.confirmed ? 'Подтверждён' : 'Не подтверждён', style: AppText.small.copyWith(color: Colors.white)),
            ),
          ),
        ]),
        const SizedBox(height: 16),
        Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Expanded(child: _metric(fmtDistance(e.maxDistanceM), 'Макс. расстояние', sub)),
          const SizedBox(width: 12),
          Expanded(child: _metric(fmtDuration(secs), 'Длительность', sub)),
        ]),
        const SizedBox(height: 16),
        Text(explain.toString(), style: AppText.body.copyWith(color: Colors.white)),
        if (!policy.fromServer)
          Padding(
            padding: const EdgeInsets.only(top: 8),
            child: Text('Пороги - значения правил по умолчанию: сервер пока не отдаёт правила.', style: AppText.small.copyWith(color: sub)),
          ),
      ]),
    );
  }

  static String _points(int n) {
    final m10 = n % 10;
    final m100 = n % 100;
    if (m10 == 1 && m100 != 11) return 'точка';
    if (m10 >= 2 && m10 <= 4 && (m100 < 12 || m100 > 14)) return 'точки';
    return 'точек';
  }

  static Widget _metric(String value, String label, Color sub) => Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        FittedBox(fit: BoxFit.scaleDown, alignment: Alignment.centerLeft, child: Text(value, maxLines: 1, style: AppText.kpi.copyWith(color: Colors.white, fontSize: 40))),
        const SizedBox(height: 6),
        Text(label, style: AppText.small.copyWith(color: sub)),
      ]);
}

/// Границы эпизода и его точки (ссылки на точки трека из доказательств).
class _EpisodeCard extends StatelessWidget {
  const _EpisodeCard({required this.event, required this.total, required this.number});
  final ControlEvent event;
  final int total;
  final int number;

  @override
  Widget build(BuildContext context) {
    final e = event;
    return AppCard(
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Text('Эпизод №${seqNo(number)} из $total', style: AppText.subtitle),
        const SizedBox(height: 10),
        _line('Начало', 'между ${fmtTimeSec(e.start.earliest)} и ${fmtTimeSec(e.start.latest)}'),
        _line('Возврат', 'между ${fmtTimeSec(e.end.earliest)} и ${fmtTimeSec(e.end.latest)}'),
        if (e.routeFromM != null) _line('Участок трассы', '${fmtDistance(e.routeFromM)} - ${fmtDistance(e.routeToM)} от начала'),
        if (e.maxDurationS > 0) _line('Наибольшая возможная длительность', fmtDuration(e.maxDurationS)),
        if (e.note != null && e.note!.isNotEmpty) _line('Примечание', e.note!),
        const SizedBox(height: 10),
        Text('Точки эпизода · ${e.evidence.length}', style: AppText.bodyStrong),
        const SizedBox(height: 4),
        if (e.evidence.isEmpty)
          Text('Сервер не передал ссылки на точки эпизода.', style: AppText.caption)
        else
          for (final ref in e.evidence)
            Padding(
              padding: const EdgeInsets.symmetric(vertical: 3),
              child: Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
                const Padding(padding: EdgeInsets.only(top: 5), child: CircleAvatar(radius: 3, backgroundColor: AppColors.brand)),
                const SizedBox(width: 8),
                Expanded(child: SelectableText(ref, style: AppText.caption.copyWith(color: AppColors.text))),
              ]),
            ),
      ]),
    );
  }

  static Widget _line(String label, String value) => Padding(
        padding: const EdgeInsets.symmetric(vertical: 4),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Text(label, style: AppText.caption),
          Text(value, style: AppText.body),
        ]),
      );
}
