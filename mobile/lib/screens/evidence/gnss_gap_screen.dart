import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../../data/labels.dart';
import '../../data/models.dart';
import '../../data/providers.dart';
import '../../theme/tokens.dart';
import '../../widgets/app_scaffold.dart';
import '../../widgets/components.dart';
import '../../widgets/state_views.dart';
import 'evidence_common.dart';

/// Типы событий, означающих паузу в точках ГЛОНАСС/GPS.
const _gapTypes = {'OBSERVATION_GAP', 'LINK_OUTAGE'};

/// Разрыв наблюдений ГЛОНАСС/GPS (макет M35, /trips/:id/gnss-gap):
/// тег длительности, последняя точка, влияние на зачёт, пороги и карта.
/// Данные - verdict.gaps и события качества LINK_OUTAGE и OBSERVATION_GAP.
class GnssGapScreen extends ConsumerWidget {
  const GnssGapScreen({super.key, required this.tripId});
  final String tripId;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final trip = ref.watch(tripProvider(tripId));
    return AppPage(
      title: 'Разрыв наблюдений ГЛОНАСС/GPS',
      showBack: true,
      onRefresh: () async {
        ref.invalidate(tripProvider(tripId));
        await ref.read(tripProvider(tripId).future);
      },
      children: [
        AsyncBody<TripDetail>(
          value: trip,
          onRetry: () => ref.invalidate(tripProvider(tripId)),
          loading: const LoadingSkeleton(blocks: [380, 120]),
          data: (t) => _Body(trip: t),
        ),
      ],
    );
  }
}

/// Разрывы рейса без повторов, по времени начала.
List<ControlEvent> gapEvents(Verdict v) {
  final seen = <String>{};
  final out = <ControlEvent>[];
  for (final e in [...v.gaps, ...v.qualityEvents.where((q) => _gapTypes.contains(q.type))]) {
    final key = e.id.isNotEmpty ? e.id : '${e.type}/${eventStart(e)}';
    if (seen.add(key)) out.add(e);
  }
  out.sort((a, b) => (eventStart(a) ?? DateTime(0)).compareTo(eventStart(b) ?? DateTime(0)));
  return out;
}

class _Body extends ConsumerStatefulWidget {
  const _Body({required this.trip});
  final TripDetail trip;
  @override
  ConsumerState<_Body> createState() => _BodyState();
}

class _BodyState extends ConsumerState<_Body> {
  int? _selected;

  @override
  Widget build(BuildContext context) {
    final t = widget.trip;
    final gaps = gapEvents(t.verdict);
    final pol = ref.watch(policyProvider);
    final policy = PolicyNumbers.of(pol.hasValue ? pol.value : null);
    final id = Uri.encodeComponent(t.tripId);
    final thresholds = 'Пороги: разрыв > ${policy.gapS} с, нет связи > ${policy.linkAlertS} с.';
    if (gaps.isEmpty) {
      final count = t.coverage.gapCount;
      final pct = coveragePct(t.coverage);
      return Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
        EmptyView(
          title: count > 0 ? 'Разрывов: $count' : 'Разрывов нет',
          message: count > 0 ? 'Подробности разрывов сервер пока не передаёт.' : 'Точки ГЛОНАСС/GPS приходили без длинных пауз.',
          icon: 'icon-satellite',
        ),
        const SizedBox(height: AppSpacing.gap),
        AppCard(
          child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
            Text('${vehicleOf(t)} · маршрут ${routeNoOf(t)}', style: AppText.subtitle),
            const SizedBox(height: 6),
            Text(
              [
                'Последняя точка ${fmtTimeSec(t.coverage.lastEventTime)}',
                if (pct != null) 'покрытие $pct % (порог ${policy.coverageMinPct} %)',
                'точек ${t.coverage.usablePoints} из ${t.coverage.totalPoints}',
              ].join(' · '),
              style: AppText.body,
            ),
            const SizedBox(height: 6),
            Text(thresholds, style: AppText.caption),
          ]),
        ),
        const SizedBox(height: AppSpacing.gap),
        SecondaryButton(label: 'Повтор рейса', icon: 'icon-play', onPressed: () => context.push('/trips/$id/replay')),
      ]);
    }
    final idx = (_selected ?? gaps.length - 1).clamp(0, gaps.length - 1);
    final g = gaps[idx];
    final pattern = ref.watch(patternProvider(patternIdOf(t)));
    final p = pattern.hasValue ? pattern.value : null;
    final shape = p == null || p.shape.length < 2 ? null : ShapeLine(p.shape);
    return Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
      AppCard(
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          const AppIcon('icon-satellite', size: 28, color: AppColors.text),
          const SizedBox(height: 12),
          AppTag(kind: TagKind.dataQuality, label: _tag(g)),
          const SizedBox(height: 12),
          Text('${vehicleOf(t)} · маршрут ${routeNoOf(t)} · последняя точка ${fmtTimeSec(eventStart(g))}', style: AppText.title),
          const SizedBox(height: 10),
          Text('${_influence(t, g, policy)} $thresholds', style: AppText.body),
          if (g.note != null && g.note!.isNotEmpty) Padding(padding: const EdgeInsets.only(top: 6), child: Text(g.note!, style: AppText.caption)),
          const SizedBox(height: 14),
          _map(pattern, p, shape, t, g),
          const SizedBox(height: 10),
          MapLegend(items: [Legends.plan, if (shape != null && g.routeFromM != null) Legends.noData, Legends.stop]),
        ]),
      ),
      if (gaps.length > 1) ...[
        const SizedBox(height: AppSpacing.gap),
        AppCard(
          padding: const EdgeInsets.symmetric(horizontal: 20, vertical: 8),
          child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
            for (var i = 0; i < gaps.length; i++)
              ListRowTile(
                title: '${eventTypeLabel(gaps[i].type)} · ${fmtDuration(eventSeconds(gaps[i]))}',
                subtitle: '${fmtTimeSec(eventStart(gaps[i]))}-${fmtTimeSec(eventEnd(gaps[i]))}',
                icon: 'icon-wifi-off',
                iconColor: i == idx ? Colors.white : AppColors.warn,
                iconBg: i == idx ? AppColors.dark : AppColors.warnBg,
                onTap: () => setState(() => _selected = i),
              ),
          ]),
        ),
      ],
      const SizedBox(height: AppSpacing.gap),
      SecondaryButton(label: 'Повтор рейса', icon: 'icon-play', onPressed: () => context.push('/trips/$id/replay')),
      const SizedBox(height: 8),
      SecondaryButton(label: 'Остановки и зачёт', icon: 'icon-route', onPressed: () => context.push('/trips/$id/check')),
    ]);
  }

  /// Тег: «Нет связи 2 мин 10 с» или «Разрыв 1 мин 5 с».
  static String _tag(ControlEvent g) => '${g.type == 'LINK_OUTAGE' ? 'Нет связи' : 'Разрыв'} ${fmtDuration(eventSeconds(g))}';

  /// Влияние на зачёт: этап вердикта, состояние трассы (С), покрытие и что будет дальше.
  static String _influence(TripDetail t, ControlEvent g, PolicyNumbers policy) {
    final v = t.verdict;
    final (start, _) = tripWindow(t);
    final provisional = t.summary.status == VerdictStatus.provisional;
    final c = switch (v.criterionC.state) {
      Tri.unknown => 'неизвестно с ${fmtTimeSec(eventStart(g))}',
      Tri.pass => 'выполнена',
      Tri.fail => 'не выполнена',
    };
    final pct = coveragePct(t.coverage);
    final head = [
      'Влияние на рейс: рейс ${fmtTime(start)}',
      provisional ? 'предварительно' : 'окончательно',
      'трасса (С) $c',
      if (pct != null) 'покрытие $pct % (порог ${policy.coverageMinPct} %)',
    ].join(' · ');
    final tail = provisional
        ? 'Придут точки - пересчитаем; рейс закончится без данных - Незачёт: недостаточно данных.'
        : 'Вердикт окончательный: разрыв учтён в ревизии ${v.revision}. Сходом разрыв не считается.';
    return '$head. $tail';
  }

  Widget _map(AsyncValue<RoutePattern> pattern, RoutePattern? p, ShapeLine? shape, TripDetail t, ControlEvent g) {
    const h = 240.0;
    if (pattern.isLoading && p == null) return const MapPlaceholder(height: h);
    if (p == null || shape == null) return const MapPlaceholder(height: h, message: 'Трасса маршрута недоступна: карту построить нельзя.');
    final from = g.routeFromM;
    final to = g.routeToM ?? g.routeFromM;
    final last = from == null ? null : shape.at(from);
    final secs = eventSeconds(g).round();
    final short = secs < 60 ? '$secs с' : '${(secs / 60).round()} мин';
    return EvidenceMap(
      height: h,
      plan: shape.points,
      gaps: [if (from != null && to != null) shape.slice(from, to)],
      stops: [
        for (final s in p.stops)
          if (s.pos != null) EvidenceStop(s.pos!, '${seqNo(s.seq)} ${s.name}', checkpoint: s.isCheckpoint),
      ],
      markers: [if (last != null) EvidenceMarker(last, label: '${vehicleOf(t)} · $short', alert: true)],
      fitTo: from == null ? shape.points : shape.slice(from - 800, (to ?? from) + 800),
    );
  }
}
