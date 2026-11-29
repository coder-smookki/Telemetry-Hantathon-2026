import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../data/labels.dart';
import '../../data/models.dart';
import '../../data/providers.dart';
import '../../theme/tokens.dart';
import '../../widgets/app_scaffold.dart';
import '../../widgets/components.dart';
import '../../widgets/state_views.dart';
import 'load_failed_view.dart';
import 'trip_common.dart';
import 'trip_loading_view.dart';

/// Группа статуса остановки для фильтра и подписи.
enum _Group {
  onTime('Вовремя', 'icon-circle-check-16', AppColors.pass, AppColors.passBg),
  early('Рано', 'icon-clock-14', AppColors.warn, AppColors.warnBg),
  late('Поздно', 'icon-clock-14', AppColors.warn, AppColors.warnBg),
  missed('Пропущена', 'icon-circle-alert', AppColors.fail, AppColors.failBg),
  pending('Ожидается', 'icon-clock-14', AppColors.text2, AppColors.subtle),
  unknown('Нет данных', 'icon-circle-help', AppColors.text2, AppColors.subtle);

  const _Group(this.label, this.icon, this.color, this.bg);
  final String label;
  final String icon;
  final Color color;
  final Color bg;

  static _Group of(StopStatus s) => switch (s) {
        StopStatus.onTime || StopStatus.visitedNoSchedule => _Group.onTime,
        StopStatus.early => _Group.early,
        StopStatus.late => _Group.late,
        StopStatus.missed => _Group.missed,
        StopStatus.pending => _Group.pending,
        StopStatus.unknown => _Group.unknown,
      };

  /// Подпись фильтра во множественном числе.
  String get chip => this == _Group.missed ? 'Пропущены' : label;
}

/// Все остановки рейса (макет M34, /trips/:id/stops): план и факт, отклонение, статус,
/// отметка КП, счётчики по статусам с фильтром и окно допуска.
class AllStopsScreen extends ConsumerStatefulWidget {
  const AllStopsScreen({super.key, required this.tripId});
  final String tripId;

  @override
  ConsumerState<AllStopsScreen> createState() => _AllStopsScreenState();
}

class _AllStopsScreenState extends ConsumerState<AllStopsScreen> with LiveTripReload {
  _Group? _filter;

  @override
  Widget build(BuildContext context) {
    final id = widget.tripId;
    listenTripRevised(id);
    final async = ref.watch(tripProvider(id));
    final detail = async.value;
    if (detail == null) {
      final seen = TripSummaryCache.lookup(id);
      if (async.hasError) {
        return AppPage(
          title: LoadFailedView.pageTitle,
          showBack: true,
          children: [LoadFailedView(error: async.error, title: 'Остановки рейса не загрузились', onRetry: () => ref.invalidate(tripProvider(id)))],
        );
      }
      return AppPage(title: TripLoadingView.titleFor(seen), showBack: true, children: const [TripLoadingView(message: 'Получаем остановки рейса...')]);
    }
    final s = summaryWithWindow(detail);
    final v = detail.verdict;
    final sc = v.stopCounts;
    final counts = <_Group, int>{};
    for (final st in v.stops) {
      counts.update(_Group.of(st.status), (n) => n + 1, ifAbsent: () => 1);
    }
    final shown = _filter == null ? v.stops : v.stops.where((st) => _Group.of(st.status) == _filter).toList();
    final bOk = v.criterionB.state != Tri.fail;
    return AppPage(
      title: 'Все остановки · рейс ${fmtTime(s.plannedStart)}, маршрут ${s.routeNumber}',
      showBack: true,
      onRefresh: () => ref.refresh(tripProvider(id).future),
      children: [
        Wrap(spacing: 8, runSpacing: 8, children: [
          InfoPill(
            label: '${sc.onTime} из ${sc.total > 0 ? sc.total : v.stops.length} в окне · нужно ${sc.required}',
            icon: bOk ? 'icon-check' : 'icon-circle-alert',
            bg: bOk ? AppColors.passBg : AppColors.failBg,
            fg: bOk ? AppColors.pass : AppColors.fail,
            outlined: false,
          ),
          const InfoPill(label: 'Окно -10/+15 мин · 200 м', bg: AppColors.surface),
        ]),
        const SizedBox(height: 12),
        if (counts.length > 1)
          SingleChildScrollView(
            scrollDirection: Axis.horizontal,
            child: Row(children: [
              _CountChip(label: 'Все ${v.stops.length}', selected: _filter == null, onTap: () => setState(() => _filter = null)),
              for (final g in _Group.values)
                if ((counts[g] ?? 0) > 0) ...[
                  const SizedBox(width: 8),
                  _CountChip(label: '${g.chip} ${counts[g]}', selected: _filter == g, onTap: () => setState(() => _filter = _filter == g ? null : g)),
                ],
            ]),
          ),
        const SizedBox(height: 12),
        if (v.stops.isEmpty)
          const EmptyView(title: 'Остановок нет', message: 'В плане рейса нет остановок или сервер их ещё не рассчитал.', icon: 'icon-route')
        else
          AppCard(
            padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 4),
            child: Column(children: [
              for (var i = 0; i < shown.length; i++) ...[
                if (i > 0) const Divider(height: 1, color: AppColors.divider),
                _StopLine(stop: shown[i]),
              ],
            ]),
          ),
        const SizedBox(height: 10),
        Text('Окно допуска по умолчанию: правила зачёта сервер пока не отдаёт. Время местное.', style: AppText.small),
      ],
    );
  }
}

/// Чип-счётчик статуса с выбором.
class _CountChip extends StatelessWidget {
  const _CountChip({required this.label, required this.selected, required this.onTap});
  final String label;
  final bool selected;
  final VoidCallback onTap;
  @override
  Widget build(BuildContext context) => Semantics(
        selected: selected,
        button: true,
        child: Material(
          color: selected ? AppColors.dark : AppColors.surface,
          shape: StadiumBorder(side: BorderSide(color: selected ? AppColors.dark : AppColors.line2)),
          child: InkWell(
            customBorder: const StadiumBorder(),
            onTap: onTap,
            child: ConstrainedBox(
              constraints: const BoxConstraints(minHeight: 40),
              child: Padding(
                padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 8),
                child: Text(label, style: AppText.small.copyWith(fontSize: 13, color: selected ? Colors.white : AppColors.text, fontWeight: FontWeight.w600)),
              ),
            ),
          ),
        ),
      );
}

/// Строка остановки по макету M34: номер в круге, название и КП, план и факт, статус.
class _StopLine extends StatelessWidget {
  const _StopLine({required this.stop});
  final StopVisit stop;

  String _delta(int? d) {
    if (d == null) return '';
    final a = d.abs();
    return ' · ${d < 0 ? '-' : '+'}${a ~/ 60}:${(a % 60).toString().padLeft(2, '0')}';
  }

  @override
  Widget build(BuildContext context) {
    final g = _Group.of(stop.status);
    final status = Row(mainAxisSize: MainAxisSize.min, children: [
      AppIcon(g.icon, size: 16, color: g.color),
      const SizedBox(width: 4),
      Text(g.label, style: AppText.small.copyWith(color: g.color, fontWeight: FontWeight.w600)),
    ]);
    final times = 'План / факт ${fmtTime(stop.plannedTime)} · ${fmtTimeSec(stop.actualTime)}${_delta(stop.deltaS)}';
    return Semantics(
      label: 'Остановка ${stop.seq}, ${stop.name}${stop.isCheckpoint ? ', контрольный пункт' : ''}, ${g.label}',
      excludeSemantics: true,
      child: LayoutBuilder(builder: (context, c) {
        final stack = largeText(context) || c.maxWidth < 300;
        return Padding(
          padding: const EdgeInsets.symmetric(vertical: 14),
          child: Row(children: [
            Container(
              width: 36,
              height: 36,
              decoration: BoxDecoration(color: g.bg, shape: BoxShape.circle),
              alignment: Alignment.center,
              child: Text(stop.seq.toString().padLeft(2, '0'), style: AppText.small.copyWith(color: g.color, fontWeight: FontWeight.w700)),
            ),
            const SizedBox(width: 12),
            Expanded(
              child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                Row(children: [
                  Flexible(child: Text(stop.name.isEmpty ? 'Остановка ${stop.seq}' : stop.name, style: AppText.bodyStrong)),
                  if (stop.isCheckpoint)
                    Container(
                      margin: const EdgeInsets.only(left: 6),
                      padding: const EdgeInsets.symmetric(horizontal: 7, vertical: 2),
                      decoration: BoxDecoration(color: AppColors.dark, borderRadius: BorderRadius.circular(AppRadii.pill)),
                      child: Text('КП', style: AppText.small.copyWith(color: Colors.white, fontSize: 11, fontWeight: FontWeight.w700)),
                    ),
                ]),
                const SizedBox(height: 3),
                Text(times, style: AppText.caption),
                if (stack) Padding(padding: const EdgeInsets.only(top: 6), child: status),
              ]),
            ),
            if (!stack) ...[const SizedBox(width: 8), status],
          ]),
        );
      }),
    );
  }
}
