import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../../data/labels.dart';
import '../../data/models.dart';
import '../../data/providers.dart';
import '../../session/session.dart';
import '../../theme/tokens.dart';
import '../../widgets/app_scaffold.dart';
import '../../widgets/components.dart';
import '../../widgets/state_views.dart';
import '../../widgets/transit_map.dart' show MapVehicle;
import 'data_stale_view.dart';
import 'network_map.dart';
import 'overview_logic.dart';

/// Город в движении (макет M01, /overview): плитки «На линии» и «Требуют внимания»,
/// последний подтверждённый сход, карта сети со свежестью ГЛОНАСС/GPS.
/// Данные обновляются каждые 20 с и по событиям живого потока; при задержке больше 90 с
/// или ошибке запроса экран переходит в состояние «Данные устарели» (M38).
class OverviewScreen extends ConsumerStatefulWidget {
  const OverviewScreen({super.key});

  @override
  ConsumerState<OverviewScreen> createState() => _OverviewScreenState();
}

class _OverviewScreenState extends ConsumerState<OverviewScreen> {
  static const _pollEvery = Duration(seconds: 20);

  final _clock = ValueNotifier<DateTime>(DateTime.now());
  Timer? _ticker;
  DateTime? _lastOk;
  DateTime _lastPoll = DateTime.now();
  DateTime _lastLive = DateTime.fromMillisecondsSinceEpoch(0);
  bool _late = false;

  /// Вкладка видима: в скрытой ветке оболочки опрос не идёт.
  bool _visible = true;

  @override
  void initState() {
    super.initState();
    _ticker = Timer.periodic(const Duration(seconds: 1), (_) => _tick());
  }

  @override
  void dispose() {
    _ticker?.cancel();
    _clock.dispose();
    super.dispose();
  }

  void _tick() {
    if (!mounted) return;
    final now = DateTime.now();
    _clock.value = now;
    if (_visible && now.difference(_lastPoll) >= _pollEvery) _poll();
    // Сразу после запроса даём ответу 5 с, чтобы после возврата на вкладку экран не мигал баннером.
    final late = _lastOk != null && now.difference(_lastOk!).inSeconds > screenStaleAfterS && (_late || now.difference(_lastPoll).inSeconds > 5);
    if (late != _late) setState(() => _late = late);
  }

  void _poll() {
    _lastPoll = DateTime.now();
    ref.invalidate(vehiclesProvider);
    ref.invalidate(tripsProvider(''));
    ref.invalidate(latestDeviationProvider);
  }

  Future<void> _refresh() async {
    _poll();
    try {
      await ref.read(vehiclesProvider.future);
    } on Object {
      // Ошибку покажет состояние «Данные устарели».
    }
  }

  @override
  Widget build(BuildContext context) {
    _visible = TickerMode.valuesOf(context).enabled;
    ref.listen<AsyncValue<VehicleList>>(vehiclesProvider, (_, next) {
      if (next.hasValue && !next.hasError && !next.isLoading) {
        _lastOk = DateTime.now();
        if (_late) setState(() => _late = false);
      }
    });
    final demo = ref.watch(sessionProvider.select((s) => s.isDemo));
    if (!demo) {
      ref.listen(liveStreamProvider, (_, next) {
        if (!next.hasValue) return;
        final now = DateTime.now();
        if (now.difference(_lastLive).inSeconds < 5) return;
        _lastLive = now;
        ref.invalidate(vehiclesProvider);
      });
    }

    final vehicles = ref.watch(vehiclesProvider);
    final trips = ref.watch(tripsProvider(''));
    final list = vehicles.value;
    if (_lastOk == null && list != null && !vehicles.hasError) _lastOk = DateTime.now();
    if (list == null) {
      return AppPage(
        title: 'Город в движении',
        onRefresh: _refresh,
        children: [vehicles.hasError ? ErrorView(error: vehicles.error!, onRetry: _refresh) : const LoadingSkeleton(blocks: [150, 72, 360])],
      );
    }

    final failed = vehicles.hasError || trips.hasError;
    final stale = _late || failed;
    final fetchedAt = _lastOk ?? DateTime.now();
    final serverNow = list.serverTime ?? fetchedAt;
    final staleById = {for (final v in list.items) v.deviceId: isVehicleStale(v, serverNow)};
    final tripItems = trips.value?.items ?? const <TripListItem>[];
    final counts = AttentionCounts.of(tripItems, staleById);
    final fresh = staleById.values.where((s) => !s).length;
    final all = list.items.length;
    final deviation = ref.watch(latestDeviationProvider);
    final me = ref.watch(meProvider);
    final role = me?.role ?? '';
    final canSummary = me?.canSummary ?? true;

    final map = _NetworkCard(
      vehicles: list,
      trips: tripItems,
      serverNow: serverNow,
      fetchedAt: fetchedAt,
      clock: _clock,
      allStale: stale,
      deviation: deviation.value,
      onVehicleTap: (id) {
        final trip = tripItems.where((t) => t.vehicleId == id && t.lifecycle == Lifecycle.inProgress).firstOrNull;
        if (trip != null) context.push('/trips/${trip.tripId}');
      },
    );

    if (stale) {
      return AppPage(
        title: 'Данные устарели',
        onRefresh: _refresh,
        children: [DataStaleView(lastUpdate: _lastOk, failed: failed, onRefresh: _refresh, map: map)],
      );
    }

    return AppPage(
      title: 'Город в движении',
      onRefresh: _refresh,
      children: [
        IntrinsicHeight(
          child: Row(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
            Expanded(
              child: KpiTile(
                dark: true,
                label: 'На линии',
                value: '$fresh',
                caption: 'Из $all ${plural(all, 'автобуса', 'автобусов', 'автобусов')}',
              ),
            ),
            const SizedBox(width: AppSpacing.gap),
            Expanded(
              child: KpiTile(
                label: 'Требуют внимания',
                value: trips.hasValue ? '${counts.total}' : '-',
                caption: trips.hasValue ? counts.breakdown : 'Загружаем рейсы',
                onTap: () => context.go('/trips'),
              ),
            ),
          ]),
        ),
        const SizedBox(height: AppSpacing.gap),
        _DeviationAlert(value: deviation),
        map,
        if (canSummary) ...[
          const SizedBox(height: AppSpacing.section),
          if (role == 'manager')
            PrimaryButton(label: 'Работа парка', onPressed: () => context.push('/park'))
          else
            SecondaryButton(label: 'Работа парка', onPressed: () => context.push('/park')),
        ],
      ],
    );
  }
}

/// Карточка последнего подтверждённого схода; открывает доказательства.
class _DeviationAlert extends StatelessWidget {
  const _DeviationAlert({required this.value});
  final AsyncValue<LatestDeviation?> value;

  @override
  Widget build(BuildContext context) {
    final d = value.value;
    if (d == null) {
      if (value.isLoading || value.hasError) return const SizedBox.shrink();
      return Padding(
        padding: const EdgeInsets.only(bottom: AppSpacing.gap),
        child: AppCard(
          padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 14),
          child: Row(children: [
            const AppIcon('icon-circle-check', size: 20, color: AppColors.pass),
            const SizedBox(width: 10),
            Expanded(child: Text('Подтверждённых сходов нет', style: AppText.bodyStrong)),
          ]),
        ),
      );
    }
    final dist = d.event.maxDistanceM == null ? null : fmtDistance(d.event.maxDistanceM);
    final title = ['Сход', d.trip.summary.vehicleId, ?dist, fmtTime(d.at)].join(' · ');
    return Padding(
      padding: const EdgeInsets.only(bottom: AppSpacing.gap),
      child: AppCard(
        color: AppColors.noticeDanger,
        padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 14),
        onTap: () => context.push('/trips/${d.trip.tripId}/evidence/${d.number}'),
        child: Row(children: [
          const AppIcon('icon-triangle-warning', size: 22, color: AppColors.danger),
          const SizedBox(width: 12),
          Expanded(
            child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
              Text(title, style: AppText.bodyStrong, maxLines: 2, overflow: TextOverflow.ellipsis),
              const SizedBox(height: 2),
              Text('Открыть доказательства · маршрут ${d.trip.summary.routeNumber}', style: AppText.caption, maxLines: 2, overflow: TextOverflow.ellipsis),
            ]),
          ),
          const SizedBox(width: 8),
          const AppIcon('icon-chevron-right', size: 18, color: AppColors.text2),
        ]),
      ),
    );
  }
}

/// Карточка «Карта сети»: трассы активных маршрутов, сход, ТС и свежесть ГЛОНАСС/GPS.
class _NetworkCard extends ConsumerWidget {
  const _NetworkCard({
    required this.vehicles,
    required this.trips,
    required this.serverNow,
    required this.fetchedAt,
    required this.clock,
    required this.allStale,
    required this.deviation,
    required this.onVehicleTap,
  });
  final VehicleList vehicles;
  final List<TripListItem> trips;
  final DateTime serverNow;
  final DateTime fetchedAt;
  final ValueNotifier<DateTime> clock;
  final bool allStale;
  final LatestDeviation? deviation;
  final ValueChanged<String> onVehicleTap;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final active = trips.where((t) => t.lifecycle == Lifecycle.inProgress).toList();
    final focusId = deviation?.trip.summary.patternId;
    final key = patternKey([?focusId, ...active.map((t) => t.patternId)]);
    final patterns = ref.watch(patternsByKeyProvider(key)).value ?? const <RoutePattern>[];
    final failing = {for (final t in active) if (t.result == Tri.fail) t.vehicleId};

    final lines = <MapLine>[];
    RoutePattern? focus;
    for (final p in patterns) {
      if (p.patternId == focusId) {
        focus = p;
      } else {
        lines.add(MapLine(points: p.shape, color: AppColors.text3, width: 3, dashed: true));
      }
    }
    if (focus != null) {
      lines.add(MapLine(points: focus.shape, color: AppColors.planLine, width: 6));
      final e = deviation!.event;
      if (e.routeFromM != null) {
        lines.add(MapLine(points: sliceShape(focus.shape, e.routeFromM!, e.routeToM ?? e.routeFromM!), color: AppColors.brand, width: 6));
      }
    }

    final markers = <MapVehicle>[];
    for (final v in vehicles.items) {
      final pos = v.pos;
      if (pos == null) continue;
      final stale = allStale || isVehicleStale(v, serverNow);
      final age = vehicleAgeS(v, serverNow);
      final label = stale && age != null ? '${v.deviceId} · ${agoLabel(age).split(' ').take(2).join(' ')}' : (failing.contains(v.deviceId) ? '${v.deviceId} !' : v.deviceId);
      markers.add(MapVehicle(id: v.deviceId, label: label, pos: pos, stale: stale, alert: !stale && failing.contains(v.deviceId)));
    }

    final freshest = freshestAgeS(vehicles, fetchedAt);
    return AppCard(
      padding: const EdgeInsets.all(16),
      child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
        Wrap(
          alignment: WrapAlignment.spaceBetween,
          crossAxisAlignment: WrapCrossAlignment.center,
          spacing: 8,
          runSpacing: 8,
          children: [
            Text('Карта сети', style: AppText.title),
            ValueListenableBuilder<DateTime>(
              valueListenable: clock,
              builder: (_, now, _) {
                final age = freshest == null ? null : freshest + now.difference(fetchedAt).inSeconds;
                final ok = !allStale && age != null && age <= vehicleStaleAfterS;
                final text = age == null ? 'ГЛОНАСС/GPS · нет данных' : 'ГЛОНАСС/GPS · ${agoLabel(age)} назад';
                return Container(
                  padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 5),
                  decoration: BoxDecoration(color: ok ? AppColors.passBg : AppColors.staleBg, borderRadius: BorderRadius.circular(AppRadii.pill)),
                  child: Text(text, style: AppText.small.copyWith(color: ok ? AppColors.pass : AppColors.text2, fontWeight: FontWeight.w600)),
                );
              },
            ),
          ],
        ),
        const SizedBox(height: 12),
        if (markers.isEmpty && lines.isEmpty)
          const EmptyView(title: 'На карте пока пусто', message: 'Нет положений ТС с координатами.', icon: 'icon-route')
        else
          NetworkMap(lines: lines, vehicles: markers, height: 260, onVehicleTap: onVehicleTap),
        const SizedBox(height: 12),
        MapLegend(items: [
          if (focus != null) const LegendItem('legend-plan', 'План маршрута'),
          if (focus != null) const LegendItem('legend-deviation', 'Сход'),
          const LegendItem('legend-other', 'Другие маршруты'),
          const LegendItem('legend-nodata', 'Позиция устарела (>45 с)'),
        ]),
      ]),
    );
  }
}
