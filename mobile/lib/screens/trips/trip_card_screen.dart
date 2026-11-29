import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_svg/flutter_svg.dart';
import 'package:go_router/go_router.dart';

import '../../data/labels.dart';
import '../../data/models.dart';
import '../../data/providers.dart';
import '../../data/transit_repository.dart';
import '../../session/session.dart';
import '../../theme/tokens.dart';
import '../../widgets/app_scaffold.dart';
import '../../widgets/components.dart';
import '../../widgets/state_views.dart';
import '../../widgets/transit_map.dart';
import 'load_failed_view.dart';
import 'trip_common.dart';
import 'trip_loading_view.dart';

/// Рейс (макет M03, /trips/:id): плашки, карта плана со сходами и остановками,
/// счётчики, решение с критериями A/B/C и формулой, переходы и действия по роли.
class TripCardScreen extends ConsumerStatefulWidget {
  const TripCardScreen({super.key, required this.tripId});
  final String tripId;

  @override
  ConsumerState<TripCardScreen> createState() => _TripCardScreenState();
}

class _TripCardScreenState extends ConsumerState<TripCardScreen> with LiveTripReload {
  bool _recomputing = false;

  String get _id => widget.tripId;

  Future<void> _refresh() {
    ref.invalidate(trackProvider(_id));
    return ref.refresh(tripProvider(_id).future);
  }

  Future<void> _recompute() async {
    setState(() => _recomputing = true);
    final messenger = ScaffoldMessenger.of(context);
    try {
      final r = await ref.read(repositoryProvider).recompute(_id);
      ref.invalidate(tripProvider(_id));
      ref.invalidate(revisionsProvider(_id));
      ref.invalidate(tripsProvider);
      final rev = r.trip?.verdict.revision;
      messenger.showSnackBar(SnackBar(content: Text(r.revised ? 'Пересчитано: новая ревизия${rev == null ? '' : ' $rev'}' : 'Пересчитано: итог не изменился')));
    } catch (e) {
      messenger.showSnackBar(SnackBar(content: Text(e is ApiFailure ? '${e.title}. ${e.hint}' : 'Не удалось пересчитать рейс')));
    } finally {
      if (mounted) setState(() => _recomputing = false);
    }
  }

  void _open(String sub) => context.go('/trips/${Uri.encodeComponent(_id)}/$sub');

  @override
  Widget build(BuildContext context) {
    listenTripRevised(_id);
    final async = ref.watch(tripProvider(_id));
    final detail = async.value;
    if (detail == null) {
      final seen = TripSummaryCache.lookup(_id);
      if (async.hasError) {
        return AppPage(
          title: LoadFailedView.pageTitle,
          showBack: true,
          children: [LoadFailedView(error: async.error, title: '${tripShortName(seen)} не загрузился', onRetry: () => ref.invalidate(tripProvider(_id)))],
        );
      }
      return AppPage(title: TripLoadingView.titleFor(seen), showBack: true, children: const [TripLoadingView()]);
    }
    final s = summaryWithWindow(detail);
    TripSummaryCache.remember([s]);
    final v = detail.verdict;
    final me = ref.watch(meProvider);
    final devs = confirmedDeviations(v);
    return AppPage(
      title: 'Рейс ${tripWindow(s)}',
      showBack: true,
      onRefresh: _refresh,
      children: [
        if (async.hasError)
          Padding(
            padding: const EdgeInsets.only(bottom: AppSpacing.gap),
            child: StaleBanner(message: 'Не удалось обновить рейс. Показаны данные ревизии ${v.revision}.', onRefresh: () => ref.invalidate(tripProvider(_id))),
          ),
        Wrap(spacing: 8, runSpacing: 8, crossAxisAlignment: WrapCrossAlignment.center, children: [
          InfoPill(label: '№${s.routeNumber} · ${s.vehicleId.isEmpty ? 'ТС не назначено' : s.vehicleId}', bg: AppColors.surface),
          InfoPill(label: lifecycleLabel(s.lifecycle), bg: AppColors.surface),
          StatusBadge.forTrip(s),
          if (v.manual != null) StatusBadge(label: v.manual!.result == Tri.pass ? 'Ручной зачёт' : 'Ручной незачёт', kind: BadgeKind.neutral),
        ]),
        const SizedBox(height: AppSpacing.section),
        _MapCard(detail: detail, deviations: devs),
        const SizedBox(height: AppSpacing.gap),
        _DecisionCard(detail: detail, deviations: devs),
        const SizedBox(height: AppSpacing.gap),
        AppCard(
          padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 4),
          child: Column(children: [
            ListRowTile(title: 'Все остановки', subtitle: 'План и факт по ${v.stops.length} ${plural(v.stops.length, 'остановке', 'остановкам', 'остановкам')}', icon: 'icon-route', onTap: () => _open('stops')),
            const Divider(height: 1, color: AppColors.divider),
            ListRowTile(title: 'Остановки и зачёт', subtitle: 'Критерии A и B: окна допуска и КП', icon: 'icon-circle-check', onTap: () => _open('check')),
            if (devs.isNotEmpty) ...[
              const Divider(height: 1, color: AppColors.divider),
              ListRowTile(
                title: 'Доказательства схода',
                subtitle: 'Сход ${fmtDistance(devs.first.maxDistanceM)} · ${fmtTime(devs.first.start.latest ?? devs.first.start.earliest)}-${fmtTime(devs.first.end.earliest ?? devs.first.end.latest)}',
                icon: 'icon-triangle-warning',
                iconColor: AppColors.fail,
                iconBg: AppColors.failBg,
                onTap: () => _open('evidence/1'),
              ),
            ],
            if (v.gaps.isNotEmpty) ...[
              const Divider(height: 1, color: AppColors.divider),
              ListRowTile(title: 'Разрыв данных ГЛОНАСС/GPS', subtitle: '${v.gaps.length} ${plural(v.gaps.length, 'разрыв', 'разрыва', 'разрывов')} · ${fmtDuration(v.coverage.unknownS)} без точек', icon: 'icon-satellite', onTap: () => _open('gnss-gap')),
            ],
            const Divider(height: 1, color: AppColors.divider),
            ListRowTile(title: 'Повтор', subtitle: 'Движение рейса по времени', icon: 'icon-play', onTap: () => _open('replay')),
          ]),
        ),
        if (me != null && me.canDecide && s.lifecycle != Lifecycle.scheduled) ...[
          const SizedBox(height: AppSpacing.section),
          PrimaryButton(label: v.manual == null ? 'Ручной зачёт' : 'Изменить ручное решение', icon: 'icon-check', onPressed: () => _open('decision')),
        ],
        if (me != null && me.canRecompute) ...[
          const SizedBox(height: AppSpacing.gap),
          SecondaryButton(label: _recomputing ? 'Пересчитываем...' : 'Пересчитать', icon: 'icon-refresh', onPressed: _recomputing ? null : _recompute),
        ],
      ],
    );
  }
}

/// Карта плановой трассы с участками сходов и остановками, легенда и счётчики.
class _MapCard extends ConsumerWidget {
  const _MapCard({required this.detail, required this.deviations});
  final TripDetail detail;
  final List<ControlEvent> deviations;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final v = detail.verdict;
    final pattern = ref.watch(patternProvider(detail.summary.patternId));
    final track = ref.watch(trackProvider(detail.tripId)).value;
    final fact = <LatLon>[
      for (final p in track ?? const <Map<String, dynamic>>[]) ?LatLon.fromJson(p['pos'] ?? p),
    ];
    final p = pattern.value;
    // Участок схода по отметкам route_from_m/route_to_m на плановой трассе; карта рисует один, берём наибольший.
    final worst = deviations.where((e) => e.routeFromM != null && e.routeToM != null).fold<ControlEvent?>(null, (m, e) => m == null || (e.maxDistanceM ?? 0) > (m.maxDistanceM ?? 0) ? e : m);
    final devLine = p == null || worst == null ? const <LatLon>[] : routeSlice(p.shape, worst.routeFromM!, worst.routeToM!);
    final height = MediaQuery.sizeOf(context).width < 360 ? 200.0 : 230.0;
    final sc = v.stopCounts;
    final total = sc.total > 0 ? sc.total : v.stops.length;
    final stopsOk = v.criterionB.state != Tri.fail;

    Widget map;
    if (p != null) {
      map = TransitMap(
        route: p.shape,
        fact: fact,
        deviation: devLine,
        stops: [for (final st in p.stops) if (st.pos != null) MapStop(pos: st.pos!, name: st.name, checkpoint: st.isCheckpoint)],
        height: height,
        interactive: false,
      );
    } else {
      map = Container(
        height: height,
        decoration: BoxDecoration(color: AppColors.mapBg, borderRadius: BorderRadius.circular(AppRadii.base + 4)),
        alignment: Alignment.center,
        padding: const EdgeInsets.all(16),
        child: pattern.hasError
            ? Text('Трасса маршрута не загрузилась', style: AppText.caption, textAlign: TextAlign.center)
            : const SizedBox(width: 24, height: 24, child: CircularProgressIndicator(strokeWidth: 2.4, color: AppColors.text2)),
      );
    }

    return AppCard(
      padding: const EdgeInsets.all(12),
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Semantics(label: 'Карта рейса: плановая трасса, остановки и участки сходов', child: map),
        const SizedBox(height: 12),
        Padding(
          padding: const EdgeInsets.symmetric(horizontal: 4),
          child: Wrap(spacing: 14, runSpacing: 8, children: const [
            _Legend(icon: 'legend-plan', label: 'План'),
            _Legend(icon: 'legend-fact', label: 'Факт (ГЛОНАСС/GPS)'),
            _Legend(icon: 'legend-deviation', label: 'Сход'),
            _Legend(icon: 'legend-nodata', label: 'Нет данных'),
            _Legend(icon: 'legend-stop', label: 'Остановка'),
            _Legend(label: 'КП', checkpoint: true),
          ]),
        ),
        if (fact.length < 2)
          Padding(
            padding: const EdgeInsets.fromLTRB(4, 10, 4, 0),
            child: Text('Фактический трек ГЛОНАСС/GPS сервер пока не отдаёт: на карте плановая трасса и участок схода.', style: AppText.small),
          ),
        const SizedBox(height: 14),
        Padding(
          padding: const EdgeInsets.fromLTRB(4, 0, 4, 6),
          child: Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
            Expanded(child: _Counter(label: 'Остановки', value: total > 0 ? '${sc.onTime} из $total в окне' : 'нет данных', color: total == 0 ? AppColors.text2 : (stopsOk ? AppColors.pass : AppColors.fail))),
            const SizedBox(width: 12),
            Expanded(child: _Counter(label: 'Сходы', value: deviationSummary(deviations), color: deviations.isEmpty ? AppColors.pass : AppColors.fail)),
          ]),
        ),
      ]),
    );
  }
}

/// Элемент легенды карты.
class _Legend extends StatelessWidget {
  const _Legend({this.icon, required this.label, this.checkpoint = false});
  final String? icon;
  final String label;
  final bool checkpoint;
  @override
  Widget build(BuildContext context) => Row(mainAxisSize: MainAxisSize.min, children: [
        if (icon != null)
          SvgPicture.asset('assets/icons/$icon.svg', width: 24, height: 14)
        else if (checkpoint)
          Container(width: 13, height: 13, decoration: BoxDecoration(color: Colors.white, shape: BoxShape.circle, border: Border.all(color: AppColors.dark, width: 3))),
        const SizedBox(width: 6),
        Text(label, style: AppText.small.copyWith(color: AppColors.text)),
      ]);
}

/// Счётчик под картой: подпись и цветное значение.
class _Counter extends StatelessWidget {
  const _Counter({required this.label, required this.value, required this.color});
  final String label;
  final String value;
  final Color color;
  @override
  Widget build(BuildContext context) => Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Text(label, style: AppText.caption),
        const SizedBox(height: 4),
        Text(value, style: AppText.subtitle.copyWith(color: color, fontWeight: FontWeight.w500)),
      ]);
}

/// Решение по рейсу: ревизия и время, ручное решение, критерии A/B/C, формула и причины.
class _DecisionCard extends StatelessWidget {
  const _DecisionCard({required this.detail, required this.deviations});
  final TripDetail detail;
  final List<ControlEvent> deviations;

  String _hintA(Verdict v) {
    final cps = v.stops.where((s) => s.isCheckpoint).toList();
    if (cps.isEmpty) return 'Контрольные пункты не заданы в плане маршрута';
    final ok = cps.where((s) => s.status == StopStatus.onTime).length;
    final inWindow = '$ok из ${cps.length} в окне';
    if (ok == cps.length) return '$inWindow: ${cps.map((s) => s.seq.toString().padLeft(2, '0')).join(' и ')}';
    final bad = cps.where((s) => s.status != StopStatus.onTime).map((s) => '${s.seq.toString().padLeft(2, '0')} ${s.name} - ${stopStatusLabel(s.status, s.deltaS)}');
    return '$inWindow · ${bad.join(' · ')}';
  }

  String _hintB(Verdict v) {
    final sc = v.stopCounts;
    final unknown = v.stops.where((s) => s.status == StopStatus.unknown).length;
    return '${sc.onTime} из ${sc.total} в окне${unknown > 0 ? ', $unknown без данных' : ''}, нужно ${sc.required}';
  }

  String _hintC(Verdict v) {
    if (deviations.length == 1) {
      final e = deviations.first;
      return 'сход ${fmtDistance(e.maxDistanceM)} · ${fmtTime(e.start.latest ?? e.start.earliest)}-${fmtTime(e.end.earliest ?? e.end.latest)} · ${fmtDuration(e.observedDurationS)}';
    }
    if (deviations.length > 1) {
      return '${deviations.length} ${plural(deviations.length, 'подтверждённый сход', 'подтверждённых схода', 'подтверждённых сходов')}, наибольший ${fmtDistance(maxDeviationM(deviations))}';
    }
    if (v.criterionC.state == Tri.unknown) {
      final gap = v.gaps.fold<double>(0, (m, g) => g.observedDurationS > m ? g.observedDurationS : m);
      return gap > 0 ? 'пробел в данных ${fmtDuration(gap)}' : 'данных недостаточно, чтобы доказать проезд без схода';
    }
    return 'сходов с маршрута не обнаружено';
  }

  @override
  Widget build(BuildContext context) {
    final v = detail.verdict;
    final s = detail.summary;
    final (label, _) = tripBadge(s.lifecycle, s.status, s.result);
    final shown = v.manual == null ? label : (v.manual!.result == Tri.pass ? 'Ручной зачёт' : 'Ручной незачёт');
    final String formula;
    if (s.lifecycle == Lifecycle.inProgress) {
      formula = 'Итог пока: (A ИЛИ B) И C -> $shown · окончательно - после завершения рейса';
    } else if (v.reasonCodes.contains('INSUFFICIENT_EVIDENCE')) {
      formula = 'Итог: выполнение не доказано -> $shown: недостаточно данных · правила v${v.policyVersion}';
    } else {
      formula = 'Итог: (A ИЛИ B) И C -> $shown · ${v.status == VerdictStatus.finalStatus ? 'окончательный' : 'предварительный'} · правила зачёта v${v.policyVersion}';
    }
    final total = detail.coverage.observedS + detail.coverage.unknownS;
    final meta = [
      v.status == VerdictStatus.finalStatus ? 'Окончательное решение' : 'Предварительное решение',
      if (v.planVersion.isNotEmpty) 'план ${v.planVersion}',
      if (total > 0) 'покрытие ${(detail.coverage.observedS / total * 100).round()} %',
      if (detail.coverage.lastEventTime != null) 'последняя точка ${fmtTime(detail.coverage.lastEventTime)}',
    ].join(' · ');
    final reasons = v.reasonCodes.where((c) => c != 'MANUAL_CREDIT' && c != 'MANUAL_FAIL').map(reasonText).toList();
    return AppCard(
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Text('Решение · ревизия ${v.revision}${v.evaluatedAt == null ? '' : ' · ${fmtTime(v.evaluatedAt)}'}', style: AppText.title),
        const SizedBox(height: 6),
        Text(meta, style: AppText.caption),
        if (v.manual != null)
          Container(
            margin: const EdgeInsets.only(top: 12),
            padding: const EdgeInsets.all(12),
            decoration: BoxDecoration(color: AppColors.subtle, borderRadius: BorderRadius.circular(AppRadii.small)),
            child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
              Text('${v.manual!.result == Tri.pass ? 'Ручной зачёт' : 'Ручной незачёт'}: ${v.manual!.decidedBy.isEmpty ? 'диспетчер' : v.manual!.decidedBy}, ${fmtTime(v.manual!.decidedAt)}', style: AppText.bodyStrong),
              const SizedBox(height: 4),
              Text('Причина: «${v.manual!.reason}»', style: AppText.caption),
              Text('Автоматическое решение: ${v.autoResult == null ? 'не передано сервером' : triLabel(v.autoResult!)}', style: AppText.caption),
            ]),
          ),
        const SizedBox(height: 8),
        CriteriaRow(title: 'A · КП', state: v.criterionA.state, enabled: v.criterionA.enabled, detail: _hintA(v)),
        CriteriaRow(title: 'B · Остановки', state: v.criterionB.state, enabled: v.criterionB.enabled, detail: _hintB(v)),
        CriteriaRow(title: 'C · Трасса', state: v.criterionC.state, enabled: v.criterionC.enabled, detail: _hintC(v)),
        const SizedBox(height: 8),
        Container(
          width: double.infinity,
          padding: const EdgeInsets.all(12),
          decoration: BoxDecoration(color: s.result == Tri.fail ? AppColors.failBg : (s.result == Tri.pass ? AppColors.passBg : AppColors.warnBg), borderRadius: BorderRadius.circular(AppRadii.small)),
          child: Text(formula, style: AppText.bodyStrong.copyWith(fontSize: 14, color: s.result == Tri.fail ? AppColors.fail : (s.result == Tri.pass ? AppColors.pass : AppColors.warn))),
        ),
        if (reasons.isNotEmpty) Padding(padding: const EdgeInsets.only(top: 10), child: Text('Причины: ${reasons.join(', ')}', style: AppText.caption)),
      ]),
    );
  }
}
