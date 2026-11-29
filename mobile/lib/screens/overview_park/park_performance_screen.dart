import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:intl/intl.dart';

import '../../data/labels.dart';
import '../../data/models.dart';
import '../../data/providers.dart';
import '../../session/session.dart';
import '../../theme/tokens.dart';
import '../../widgets/app_scaffold.dart';
import '../../widgets/components.dart';
import '../../widgets/state_views.dart';
import 'network_map.dart';
import 'overview_logic.dart';

/// Работа парка (макет M16, /park): зачтённые рейсы за день с разбивкой причин незачёта,
/// карта «Где чаще сходы» и фильтры «Сегодня/Вчера» и «Маршрут». Экран руководителя:
/// без права summary показывается «Нет доступа».
class ParkPerformanceScreen extends ConsumerStatefulWidget {
  const ParkPerformanceScreen({super.key});

  @override
  ConsumerState<ParkPerformanceScreen> createState() => _ParkPerformanceScreenState();
}

class _ParkPerformanceScreenState extends ConsumerState<ParkPerformanceScreen> {
  bool _yesterday = false;
  String _route = '';

  String _date(String base) {
    if (!_yesterday) return base;
    final d = DateTime.tryParse(base) ?? DateTime.now();
    return DateFormat('yyyy-MM-dd').format(d.subtract(const Duration(days: 1)));
  }

  Future<void> _refresh(String date) async {
    ref.invalidate(parkSummaryProvider(date));
    ref.invalidate(tripsProvider('result=FAIL'));
    ref.invalidate(tripsProvider(''));
    ref.invalidate(deviationRangesProvider);
    try {
      await ref.read(parkSummaryProvider(date).future);
    } on Object {
      // Ошибку покажет AsyncBody.
    }
  }

  Future<T?> _pick<T>(String title, Map<T, String> items, T current) => showModalBottomSheet<T>(
        useRootNavigator: true,
        context: context,
        showDragHandle: true,
        isScrollControlled: true,
        backgroundColor: AppColors.surface,
        builder: (ctx) => SafeArea(
          child: ConstrainedBox(
            constraints: BoxConstraints(maxHeight: MediaQuery.sizeOf(ctx).height * 0.7),
            child: ListView(
              shrinkWrap: true,
              padding: const EdgeInsets.fromLTRB(20, 0, 20, 16),
              children: [
                Text(title, style: AppText.title),
                const SizedBox(height: 8),
                for (final e in items.entries)
                  ListTile(
                    contentPadding: EdgeInsets.zero,
                    title: Text(e.value, style: AppText.body),
                    trailing: e.key == current ? const AppIcon('icon-check', size: 20) : null,
                    onTap: () => Navigator.of(ctx).pop(e.key),
                  ),
              ],
            ),
          ),
        ),
      );

  @override
  Widget build(BuildContext context) {
    final me = ref.watch(meProvider);
    if (me != null && !me.canSummary) {
      return const AppPage(
        title: 'Работа парка',
        showBack: true,
        children: [NoAccessView(message: 'Сводка работы парка открыта руководителю. Обратитесь к руководителю за доступом.')],
      );
    }
    final base = ref.watch(summaryDateProvider);
    final date = _date(base);
    final summary = ref.watch(parkSummaryProvider(date));
    final routes = summary.value?.routes.map((r) => r.routeNumber).where((r) => r.isNotEmpty).toList() ?? const <String>[];

    return AppPage(
      title: 'Работа парка',
      showBack: true,
      onRefresh: () => _refresh(date),
      children: [
        Wrap(spacing: 8, runSpacing: 8, children: [
          _FilterChip(
            label: _yesterday ? 'Вчера' : 'Сегодня',
            onTap: () async {
              final v = await _pick<bool>('Период', const {false: 'Сегодня', true: 'Вчера'}, _yesterday);
              if (v != null && mounted) setState(() => _yesterday = v);
            },
          ),
          _FilterChip(
            label: _route.isEmpty ? 'Маршрут: все' : 'Маршрут: $_route',
            onTap: () async {
              final v = await _pick<String>('Маршрут', {'': 'Все маршруты', for (final r in routes) r: 'Маршрут $r'}, _route);
              if (v != null && mounted) setState(() => _route = v);
            },
          ),
          if (_yesterday || _route.isNotEmpty)
            _FilterChip(label: 'Сбросить', chevron: false, onTap: () => setState(() {
                  _yesterday = false;
                  _route = '';
                })),
        ]),
        const SizedBox(height: AppSpacing.section),
        AsyncBody<DaySummary>(
          value: summary,
          onRetry: () => _refresh(date),
          loading: const LoadingSkeleton(blocks: [150, 320]),
          data: (s) => _ParkBody(summary: s, route: _route, yesterday: _yesterday, onRoute: (r) => setState(() => _route = r)),
        ),
        const SizedBox(height: AppSpacing.section),
        SecondaryButton(label: 'Отчёты', onPressed: () => context.push('/reports')),
      ],
    );
  }
}

/// Таблетка фильтра с шевроном.
class _FilterChip extends StatelessWidget {
  const _FilterChip({required this.label, required this.onTap, this.chevron = true});
  final String label;
  final VoidCallback onTap;
  final bool chevron;
  @override
  Widget build(BuildContext context) => Material(
        color: AppColors.surface,
        shape: const StadiumBorder(side: BorderSide(color: AppColors.line2)),
        clipBehavior: Clip.antiAlias,
        child: InkWell(
          onTap: onTap,
          child: Padding(
            padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 9),
            child: Row(mainAxisSize: MainAxisSize.min, children: [
              Flexible(child: Text(label, style: AppText.body, maxLines: 1, overflow: TextOverflow.ellipsis)),
              if (chevron) ...[const SizedBox(width: 6), const AppIcon('icon-chevron-down', size: 16, color: AppColors.text2)],
            ]),
          ),
        ),
      );
}

/// Тело экрана: тёмная карточка зачёта и карта сходов.
class _ParkBody extends ConsumerWidget {
  const _ParkBody({required this.summary, required this.route, required this.yesterday, required this.onRoute});
  final DaySummary summary;
  final String route;
  final bool yesterday;
  final ValueChanged<String> onRoute;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final r = route.isEmpty ? null : summary.routes.where((x) => x.routeNumber == route).firstOrNull;
    final passed = r?.passed ?? summary.passed;
    final failed = r?.failed ?? summary.failed;
    final unknown = r?.unknown ?? summary.unknown;
    final scheduled = r?.scheduled ?? summary.scheduled;
    final manual = r?.manualDecisions ?? summary.manualDecisions;
    final total = r?.trips ?? summary.trips;
    final decided = passed + failed;
    final day = DateTime.tryParse(summary.date);
    final dayLabel = '${yesterday ? 'вчера' : 'сегодня'}${day == null ? '' : ', ${fmtDate(day)}'}';

    final fails = ref.watch(tripsProvider('result=FAIL')).value?.items.where((t) => t.lifecycle != Lifecycle.scheduled && (route.isEmpty || t.routeNumber == route));
    final reasons = yesterday || fails == null ? const <String, int>{} : failReasonBreakdown(fails);
    final reasonText = reasons.isEmpty ? '' : ': ${reasons.entries.map((e) => '${e.key} ${e.value}').join(', ')}';
    final pct = decided == 0 ? null : (passed * 100 / decided).round();

    final onDark = const Color(0xB3FFFFFF);
    return Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
      Container(
        padding: const EdgeInsets.all(20),
        decoration: BoxDecoration(color: AppColors.dark, borderRadius: BorderRadius.circular(AppRadii.card)),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Text('Зачтено рейсов · $dayLabel${route.isEmpty ? '' : ' · маршрут $route'}', style: AppText.body.copyWith(color: onDark)),
          const SizedBox(height: 10),
          FittedBox(
            fit: BoxFit.scaleDown,
            alignment: Alignment.centerLeft,
            child: Text(decided == 0 ? '0' : '$passed из $decided', style: AppText.kpi.copyWith(color: Colors.white)),
          ),
          const SizedBox(height: 10),
          Text(
            pct == null ? 'Завершённых проверок пока нет' : '$pct % · незачёт $failed$reasonText',
            style: AppText.caption.copyWith(color: onDark),
          ),
          const SizedBox(height: 4),
          Text(
            'Всего $total · не определено $unknown · по расписанию $scheduled${manual > 0 ? ' · ручных решений $manual' : ''}',
            style: AppText.small.copyWith(color: onDark),
          ),
        ]),
      ),
      const SizedBox(height: AppSpacing.gap),
      _DeviationMapCard(summary: summary, route: route, onRoute: onRoute),
    ]);
  }
}

/// Карточка «Где чаще сходы»: трассы маршрутов, участки подтверждённых сходов и рейтинг маршрутов.
class _DeviationMapCard extends ConsumerWidget {
  const _DeviationMapCard({required this.summary, required this.route, required this.onRoute});
  final DaySummary summary;
  final String route;
  final ValueChanged<String> onRoute;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final ranges = ref.watch(deviationRangesProvider);
    final trips = ref.watch(tripsProvider('')).value?.items ?? const <TripListItem>[];
    bool inRoute(String routeNumber) => route.isEmpty || routeNumber == route;
    final devs = (ranges.value ?? const <PatternDeviations>[]).where((d) => inRoute(d.routeNumber)).toList();
    final ids = [...devs.map((d) => d.patternId), ...trips.where((t) => t.lifecycle != Lifecycle.scheduled && inRoute(t.routeNumber)).map((t) => t.patternId)];
    final patterns = ref.watch(patternsByKeyProvider(patternKey(ids))).value ?? const <RoutePattern>[];

    final lines = <MapLine>[for (final p in patterns) MapLine(points: p.shape, color: AppColors.planLine, width: 4)];
    for (final d in devs) {
      final p = patterns.where((x) => x.patternId == d.patternId).firstOrNull;
      if (p == null) continue;
      for (final (from, to) in d.ranges) {
        lines.add(MapLine(points: sliceShape(p.shape, from, to), color: AppColors.brand.withValues(alpha: 0.45), width: 14));
      }
    }

    final r = route.isEmpty ? null : summary.routes.where((x) => x.routeNumber == route).firstOrNull;
    final dev = r?.deviations ?? summary.deviations;
    final total = r?.trips ?? summary.trips;
    final rate = total == 0 ? '0' : NumberFormat('0.#', 'ru').format(dev * 100 / total);
    final top = route.isEmpty ? (summary.routes.where((x) => x.deviations > 0).toList()..sort((a, b) => b.deviations.compareTo(a.deviations))) : const <RouteSummary>[];

    return AppCard(
      padding: const EdgeInsets.all(16),
      child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
        Text('Где чаще сходы', style: AppText.title),
        const SizedBox(height: 12),
        if (ranges.isLoading && !ranges.hasValue)
          const LoadingSkeleton(blocks: [240])
        else if (lines.isEmpty)
          const EmptyView(title: 'Трассы не загружены', message: 'Нет активных рейсов или вариантов маршрутов для карты.', icon: 'icon-route')
        else
          NetworkMap(lines: lines, height: 240),
        const SizedBox(height: 10),
        Text(
          '$dev ${plural(dev, 'сход', 'схода', 'сходов')} на $total ${plural(total, 'рейс', 'рейса', 'рейсов')} · $rate на 100 рейсов · ${route.isEmpty ? 'все маршруты' : 'маршрут $route'}',
          style: AppText.caption,
        ),
        if (ranges.hasError) ...[
          const SizedBox(height: 6),
          Text('Участки сходов не загрузились, показаны только трассы.', style: AppText.caption.copyWith(color: AppColors.fail)),
        ],
        const SizedBox(height: 8),
        const MapLegend(items: [LegendItem('legend-plan', 'Трасса маршрута'), LegendItem('legend-deviation', 'Участок со сходом')]),
        if (top.isNotEmpty) ...[
          const SizedBox(height: 8),
          const Divider(color: AppColors.divider, height: 16),
          for (final x in top.take(5))
            ListRowTile(
              title: 'Маршрут ${x.routeNumber}',
              subtitle: '${x.deviations} ${plural(x.deviations, 'сход', 'схода', 'сходов')} · ${x.trips} ${plural(x.trips, 'рейс', 'рейса', 'рейсов')} · незачёт ${x.failed}',
              icon: 'icon-route',
              onTap: () => onRoute(x.routeNumber),
            ),
        ] else if (route.isEmpty && dev == 0) ...[
          const SizedBox(height: 8),
          Text('Подтверждённых сходов за день нет.', style: AppText.body),
        ],
      ]),
    );
  }
}
