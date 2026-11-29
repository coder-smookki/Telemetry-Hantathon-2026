import 'dart:async';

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
import 'load_failed_view.dart';
import 'trip_common.dart';

/// Период списка рейсов.
enum _Period { today, yesterday, all }

/// Рейсы (макет M02, /trips): поиск по автобусу, рейсу и маршруту, фильтры периода,
/// маршрута и решения, длинный список с ходом по остановкам и плашкой решения.
class TripsScreen extends ConsumerStatefulWidget {
  const TripsScreen({super.key});

  @override
  ConsumerState<TripsScreen> createState() => _TripsScreenState();
}

class _TripsScreenState extends ConsumerState<TripsScreen> {
  final _search = TextEditingController();
  String _query = '';
  _Period _period = _Period.today;
  String? _route;
  Tri? _result;
  final _revised = <String>{};
  Timer? _liveTimer;

  /// Решение фильтрует сервер (параметр result), остальное - на устройстве.
  String get _filter => _result == null ? '' : 'result=${_result!.wire}';

  static const _periods = {_Period.today: 'Сегодня', _Period.yesterday: 'Вчера', _Period.all: 'Все дни'};
  static const _results = <Tri?, String>{null: 'Все', Tri.pass: 'Зачёт', Tri.fail: 'Незачёт', Tri.unknown: 'Не определён'};

  @override
  void dispose() {
    _liveTimer?.cancel();
    _search.dispose();
    super.dispose();
  }

  /// trip.revised из потока изменений: копим рейсы и раз в 10 с перечитываем список и видимые строки.
  void _onLive(Map<String, dynamic>? m) {
    final id = m?['trip_id']?.toString();
    if (m == null || m['type'] != 'trip.revised' || id == null) return;
    _revised.add(id);
    _liveTimer ??= Timer(const Duration(seconds: 10), () {
      _liveTimer = null;
      if (!mounted) return;
      for (final r in _revised) {
        ref.invalidate(tripProvider(r));
      }
      _revised.clear();
      ref.invalidate(tripsProvider(_filter));
    });
  }

  bool _sameDay(DateTime? a, DateTime b) => a != null && a.year == b.year && a.month == b.month && a.day == b.day;

  bool _matches(TripListItem t, String q) {
    if (q.isEmpty) return true;
    final hay = [t.tripId, t.vehicleId, t.patternId, t.routeNumber, 'маршрут ${t.routeNumber}', '№${t.routeNumber}'].join('\n').toLowerCase();
    return hay.contains(q);
  }

  int _rank(TripListItem t) => t.lifecycle == Lifecycle.scheduled ? 2 : (t.result == Tri.fail ? 0 : 1);

  @override
  Widget build(BuildContext context) {
    ref.listen(liveStreamProvider, (_, next) => _onLive(next.value));
    final async = ref.watch(tripsProvider(_filter));
    final today = DateTime.tryParse(ref.watch(summaryDateProvider)) ?? DateTime.now();
    final page = async.value;
    if (page != null) TripSummaryCache.remember(page.items);

    final all = page?.items ?? const <TripListItem>[];
    final day = _period == _Period.yesterday ? today.subtract(const Duration(days: 1)) : today;
    final noneToday = _period == _Period.today && all.isNotEmpty && !all.any((t) => _sameDay(t.plannedStart, today));
    final inPeriod = _period == _Period.all || noneToday ? all : all.where((t) => _sameDay(t.plannedStart, day)).toList();
    int routeKey(String r) => int.tryParse(r) ?? 1 << 20;
    final routes = {for (final t in inPeriod) t.routeNumber}.where((r) => r.isNotEmpty).toList()
      ..sort((a, b) {
        final n = routeKey(a).compareTo(routeKey(b));
        return n != 0 ? n : a.compareTo(b);
      });
    final q = _query.trim().toLowerCase();
    final rows = inPeriod.where((t) => (_route == null || t.routeNumber == _route) && _matches(t, q)).toList()
      ..sort((a, b) {
        final r = _rank(a).compareTo(_rank(b));
        if (r != 0) return r;
        final s = (a.plannedStart ?? DateTime(0)).compareTo(b.plannedStart ?? DateTime(0));
        return s != 0 ? s : a.tripId.compareTo(b.tripId);
      });

    const g = AppSpacing.gutter;
    final bottomInset = MediaQuery.paddingOf(context).bottom + AppSpacing.tabBarHeight + AppSpacing.tabBarBottomGap + 16;

    final Widget body;
    if (page == null && async.hasError) {
      body = SliverToBoxAdapter(child: LoadFailedView(error: async.error, title: 'Список рейсов не загрузился', onRetry: () => ref.invalidate(tripsProvider(_filter))));
    } else if (page == null) {
      body = const SliverToBoxAdapter(child: LoadingSkeleton(blocks: [92, 92, 92, 92, 92]));
    } else if (rows.isEmpty) {
      body = SliverToBoxAdapter(
        child: EmptyView(
          title: all.isEmpty ? 'Рейсов нет' : 'Ничего не найдено',
          message: all.isEmpty ? 'В плане нет рейсов с таким решением.' : 'Измените строку поиска или фильтры.',
          icon: 'icon-search',
        ),
      );
    } else {
      body = DecoratedSliver(
        decoration: BoxDecoration(color: AppColors.surface, borderRadius: BorderRadius.circular(AppRadii.card), border: Border.all(color: AppColors.line3)),
        sliver: SliverPadding(
          padding: const EdgeInsets.fromLTRB(16, 6, 16, 6),
          sliver: SliverList.separated(
            itemCount: rows.length,
            itemBuilder: (_, i) => _TripRow(trip: rows[i]),
            separatorBuilder: (_, _) => const Divider(height: 1, thickness: 1, color: AppColors.divider),
          ),
        ),
      );
    }

    final notes = <String>[
      if (page != null && rows.isNotEmpty) 'Показано ${rows.length} из ${all.length} ${plural(all.length, 'рейса', 'рейсов', 'рейсов')} · незачёты сверху, затем по времени',
      if (noneToday) 'За сегодня рейсов нет - показаны все дни плана.',
      if (page?.nextCursor != null) 'Сервер отдал первую страницу списка.',
    ];

    return Scaffold(
      backgroundColor: Colors.transparent,
      body: GlowBackground(
        child: SafeArea(
          bottom: false,
          child: ContentWidth(
            child: Column(children: [
              const TopBar(),
              Expanded(
                child: RefreshIndicator(
                  color: AppColors.dark,
                  onRefresh: () {
                    ref.invalidate(tripProvider);
                    return ref.refresh(tripsProvider(_filter).future);
                  },
                  child: CustomScrollView(
                    physics: const AlwaysScrollableScrollPhysics(),
                    keyboardDismissBehavior: ScrollViewKeyboardDismissBehavior.onDrag,
                    slivers: [
                      SliverPadding(
                        padding: const EdgeInsets.fromLTRB(g, 4, g, 0),
                        sliver: SliverList.list(children: [
                          Text('Рейсы', style: AppText.display),
                          const SizedBox(height: AppSpacing.section),
                          _SearchField(controller: _search, onChanged: (v) => setState(() => _query = v)),
                          const SizedBox(height: 12),
                        ]),
                      ),
                      SliverToBoxAdapter(
                        child: SingleChildScrollView(
                          scrollDirection: Axis.horizontal,
                          padding: const EdgeInsets.fromLTRB(g, 0, g, 16),
                          child: Row(children: [
                            FilterPill(
                              label: _periods[_period]!,
                              active: _period != _Period.today,
                              onTap: () async {
                                final v = await pickOption(context, title: 'Период', items: _periods, current: _period);
                                if (v != null) setState(() => _period = v);
                              },
                            ),
                            const SizedBox(width: 8),
                            FilterPill(
                              label: _route == null ? 'Маршрут: все' : 'Маршрут: $_route',
                              active: _route != null,
                              onTap: () async {
                                final items = <String, String>{'': 'Все маршруты', for (final r in routes) r: 'Маршрут $r'};
                                final v = await pickOption(context, title: 'Маршрут', items: items, current: _route ?? '');
                                if (v != null) setState(() => _route = v.isEmpty ? null : v);
                              },
                            ),
                            const SizedBox(width: 8),
                            FilterPill(
                              label: 'Решение: ${_results[_result]!.toLowerCase()}',
                              active: _result != null,
                              onTap: () async {
                                final items = <String, String>{for (final e in _results.entries) e.key?.wire ?? '': e.value};
                                final v = await pickOption(context, title: 'Решение', items: items, current: _result?.wire ?? '');
                                if (v != null) setState(() => _result = v.isEmpty ? null : Tri.parse(v));
                              },
                            ),
                          ]),
                        ),
                      ),
                      SliverPadding(padding: const EdgeInsets.symmetric(horizontal: g), sliver: body),
                      SliverPadding(
                        padding: EdgeInsets.fromLTRB(g, 12, g, bottomInset),
                        sliver: SliverList.list(children: [for (final n in notes) Padding(padding: const EdgeInsets.only(bottom: 4), child: Text(n, style: AppText.small))]),
                      ),
                    ],
                  ),
                ),
              ),
            ]),
          ),
        ),
      ),
    );
  }
}

/// Поле поиска-пилюля «Автобус, рейс или маршрут».
class _SearchField extends StatelessWidget {
  const _SearchField({required this.controller, required this.onChanged});
  final TextEditingController controller;
  final ValueChanged<String> onChanged;
  @override
  Widget build(BuildContext context) {
    final border = OutlineInputBorder(borderRadius: BorderRadius.circular(AppRadii.pill), borderSide: const BorderSide(color: AppColors.line2));
    return ValueListenableBuilder<TextEditingValue>(
      valueListenable: controller,
      builder: (context, v, _) => TextField(
        controller: controller,
        onChanged: onChanged,
        textInputAction: TextInputAction.search,
        style: AppText.body,
        decoration: InputDecoration(
          hintText: 'Автобус, рейс или маршрут',
          hintStyle: AppText.body.copyWith(color: AppColors.text2),
          filled: true,
          fillColor: AppColors.surface,
          contentPadding: const EdgeInsets.symmetric(horizontal: 16, vertical: 16),
          prefixIcon: const Padding(padding: EdgeInsets.only(left: 16, right: 10), child: AppIcon('icon-search', size: 20, color: AppColors.text2)),
          prefixIconConstraints: const BoxConstraints(minWidth: 46, minHeight: 44),
          suffixIcon: v.text.isEmpty
              ? null
              : IconButton(
                  tooltip: 'Очистить поиск',
                  icon: const AppIcon('icon-x', size: 18, color: AppColors.text2),
                  onPressed: () {
                    controller.clear();
                    onChanged('');
                  },
                ),
          border: border,
          enabledBorder: border,
          focusedBorder: border.copyWith(borderSide: const BorderSide(color: AppColors.focus, width: 1.5)),
        ),
      ),
    );
  }
}

/// Строка рейса: плитка автобуса, время и маршрут, ТС, этап, ход по остановкам, сход и плашка решения.
class _TripRow extends ConsumerWidget {
  const _TripRow({required this.trip});
  final TripListItem trip;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final t = trip;
    // Ход по остановкам и сходы есть только в карточке; грузим её для видимых строк.
    final detail = t.revision > 0 ? ref.watch(tripProvider(t.tripId)).value : null;
    final parts = <String>[
      t.vehicleId.isEmpty ? 'ТС не назначено' : t.vehicleId,
      lifecycleLabel(t.lifecycle),
      if (detail != null && detail.verdict.stopCounts.total > 0) '${detail.verdict.stopCounts.visited} из ${detail.verdict.stopCounts.total}',
      if (detail != null && confirmedDeviations(detail.verdict).isNotEmpty) 'сход ${fmtDistance(maxDeviationM(confirmedDeviations(detail.verdict)))}',
    ];
    final badge = StatusBadge.forTrip(t);
    return Semantics(
      button: true,
      label: 'Рейс ${tripTitle(t)}',
      child: InkWell(
        onTap: () => context.go('/trips/${Uri.encodeComponent(t.tripId)}'),
        child: LayoutBuilder(builder: (context, c) {
          final stack = largeText(context) || c.maxWidth < 300;
          return Padding(
            padding: const EdgeInsets.symmetric(vertical: 14),
            child: Row(children: [
              Container(
                width: 44,
                height: 44,
                decoration: BoxDecoration(color: AppColors.surface, borderRadius: BorderRadius.circular(AppRadii.small), border: Border.all(color: AppColors.line2)),
                alignment: Alignment.center,
                child: const AppIcon('icon-bus', size: 22, color: AppColors.text),
              ),
              const SizedBox(width: 12),
              Expanded(
                child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                  Text(tripTitle(t), style: AppText.bodyStrong.copyWith(fontSize: 16)),
                  const SizedBox(height: 3),
                  Text(parts.join(' · '), style: AppText.caption),
                  if (stack) Padding(padding: const EdgeInsets.only(top: 8), child: badge),
                ]),
              ),
              if (!stack) ...[
                const SizedBox(width: 8),
                ConstrainedBox(constraints: BoxConstraints(maxWidth: c.maxWidth * 0.4), child: FittedBox(fit: BoxFit.scaleDown, child: badge)),
              ],
              const SizedBox(width: 6),
              const AppIcon('icon-chevron-right', size: 18, color: AppColors.text),
            ]),
          );
        }),
      ),
    );
  }
}
