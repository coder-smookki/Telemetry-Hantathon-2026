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

/// Остановки и зачёт (макет M06, /trips/:id/check): плашка статуса,
/// критерии А, В, С, формула (А ИЛИ В) И С и список остановок с окном допуска.
class StopsCreditScreen extends ConsumerWidget {
  const StopsCreditScreen({super.key, required this.tripId});
  final String tripId;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final trip = ref.watch(tripProvider(tripId));
    final pol = ref.watch(policyProvider);
    final policy = PolicyNumbers.of(pol.hasValue ? pol.value : null);
    return AppPage(
      title: 'Остановки и зачёт',
      showBack: true,
      onRefresh: () async {
        ref.invalidate(tripProvider(tripId));
        await ref.read(tripProvider(tripId).future);
      },
      children: [
        AsyncBody<TripDetail>(
          value: trip,
          onRetry: () => ref.invalidate(tripProvider(tripId)),
          loading: const LoadingSkeleton(blocks: [340, 72, 72, 72]),
          data: (t) => _Body(trip: t, policy: policy),
        ),
      ],
    );
  }
}

class _Body extends StatelessWidget {
  const _Body({required this.trip, required this.policy});
  final TripDetail trip;
  final PolicyNumbers policy;

  @override
  Widget build(BuildContext context) {
    final v = trip.verdict;
    final stops = [...v.stops]..sort((a, b) => a.seq.compareTo(b.seq));
    return Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
      _VerdictCard(trip: trip),
      const SizedBox(height: AppSpacing.gap),
      AppCard(
        child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
          Text('Остановки · окно ${policy.windowLabel}', style: AppText.title),
          const SizedBox(height: 4),
          Text('Посещено ${v.stopCounts.visited} · в окне ${v.stopCounts.onTime} · нужно ${v.stopCounts.required}', style: AppText.caption),
          const SizedBox(height: 8),
          if (stops.isEmpty)
            Padding(padding: const EdgeInsets.symmetric(vertical: 12), child: Text('Сервер пока не передал остановки рейса.', style: AppText.body))
          else
            for (var i = 0; i < stops.length; i++) ...[
              if (i > 0) const Divider(height: 1, color: AppColors.line3),
              _StopLine(stop: stops[i]),
            ],
        ]),
      ),
    ]);
  }
}

/// Карточка вердикта: статус, заголовок рейса, критерии и формула.
class _VerdictCard extends StatelessWidget {
  const _VerdictCard({required this.trip});
  final TripDetail trip;

  @override
  Widget build(BuildContext context) {
    final v = trip.verdict;
    final id = Uri.encodeComponent(trip.tripId.isNotEmpty ? trip.tripId : v.tripId);
    final offs = offRouteEvents(v);
    final auto = v.autoResult ?? v.result;
    final (target, hint) = offs.isNotEmpty
        ? ('/trips/$id/evidence/1', null)
        : v.gaps.isNotEmpty
            ? ('/trips/$id/gnss-gap', 'Сходов нет; открываются разрывы наблюдений ГЛОНАСС/GPS.')
            : ('/trips/$id/replay', 'Сходов и разрывов нет; открывается повтор рейса.');
    return AppCard(
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Wrap(spacing: 8, runSpacing: 8, children: [
          _verdictBadge(trip),
          if (trip.summary.lifecycle != Lifecycle.scheduled) StatusBadge(label: lifecycleLabel(trip.summary.lifecycle), kind: BadgeKind.neutral),
        ]),
        const SizedBox(height: 14),
        Text(tripHeadline(trip), style: AppText.title),
        const SizedBox(height: 8),
        CriteriaRow(title: 'А · КП', state: v.criterionA.state, enabled: v.criterionA.enabled, detail: _detailA(v)),
        CriteriaRow(title: 'В · Остановки', state: v.criterionB.state, enabled: v.criterionB.enabled, detail: _detailB(v)),
        CriteriaRow(title: 'С · Трасса', state: v.criterionC.state, enabled: v.criterionC.enabled, detail: _detailC(v, offs)),
        const SizedBox(height: 6),
        Text('(А ИЛИ В) И С = ${triLabel(auto)}', style: AppText.bodyStrong),
        if (v.manual != null)
          Padding(
            padding: const EdgeInsets.only(top: 6),
            child: Text('Ручное решение: ${triLabel(v.manual!.result)}${v.manual!.reason.isEmpty ? '' : ' · ${v.manual!.reason}'}', style: AppText.caption),
          ),
        if (trip.summary.status == VerdictStatus.provisional && trip.summary.lifecycle != Lifecycle.scheduled)
          Padding(padding: const EdgeInsets.only(top: 6), child: Text('Предварительно: пересчитывается по мере поступления точек.', style: AppText.caption)),
        const SizedBox(height: 16),
        SizedBox(width: double.infinity, child: PrimaryButton(label: 'Открыть доказательства', onPressed: () => context.push(target))),
        if (hint != null) Padding(padding: const EdgeInsets.only(top: 8), child: Text(hint, style: AppText.caption)),
      ]),
    );
  }

  /// Плашка «Незачёт · оконч. · рев. 2».
  static Widget _verdictBadge(TripDetail t) {
    final s = t.summary;
    final rev = t.verdict.revision > 0 ? t.verdict.revision : s.revision;
    final (label, kind) = tripBadge(s.lifecycle, s.status, s.result);
    if (s.lifecycle == Lifecycle.scheduled) return StatusBadge(label: label, kind: kind);
    final stage = s.status == VerdictStatus.finalStatus ? 'оконч.' : 'предв.';
    return StatusBadge(label: '${triLabel(s.result)} · $stage · рев. $rev', kind: kind);
  }

  static String _detailA(Verdict v) {
    final cps = v.stops.where((s) => s.isCheckpoint).toList();
    if (cps.isEmpty) return 'контрольных пунктов нет';
    final ok = cps.where((s) => s.status == StopStatus.onTime).length;
    return '$ok из ${cps.length} в окне';
  }

  static String _detailB(Verdict v) {
    final sc = v.stopCounts;
    return '${sc.onTime} из ${sc.total}, нужно ${sc.required}';
  }

  static String _detailC(Verdict v, List<ControlEvent> offs) {
    if (offs.isNotEmpty) {
      final first = offs.first;
      final more = offs.length > 1 ? ' · всего ${offs.length}' : '';
      return 'сход №01 · ${fmtDistance(first.maxDistanceM)}$more';
    }
    final joined = v.criterionC.reasons.map(reasonText).join(', ');
    final reasons = joined.isEmpty ? joined : joined[0].toLowerCase() + joined.substring(1);
    return switch (v.criterionC.state) {
      Tri.pass => 'без схода',
      Tri.unknown => reasons.isEmpty ? 'недостаточно данных' : reasons,
      Tri.fail => reasons.isEmpty ? 'трасса не пройдена' : reasons,
    };
  }
}

/// Строка остановки по макету: номер в круге, название, «КП», план и факт, статус.
class _StopLine extends StatelessWidget {
  const _StopLine({required this.stop});
  final StopVisit stop;

  @override
  Widget build(BuildContext context) {
    final s = stop;
    final color = stopStatusColor(s.status);
    final bg = switch (s.status) {
      StopStatus.onTime || StopStatus.visitedNoSchedule => AppColors.passBg,
      StopStatus.missed => AppColors.failBg,
      StopStatus.early || StopStatus.late => AppColors.warnBg,
      _ => AppColors.subtle,
    };
    final (icon, word) = switch (s.status) {
      StopStatus.onTime => ('icon-circle-check-16', 'Вовремя'),
      StopStatus.visitedNoSchedule => ('icon-circle-check-16', 'Посещена'),
      StopStatus.early => ('icon-clock-14', 'Раньше'),
      StopStatus.late => ('icon-clock-14', 'Позже'),
      StopStatus.missed => ('icon-circle-alert', 'Пропущена'),
      StopStatus.pending => ('icon-clock-14', 'Ожидается'),
      StopStatus.unknown => ('icon-circle-help', 'Нет данных'),
    };
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 12),
      child: Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Container(
          width: 36,
          height: 36,
          alignment: Alignment.center,
          decoration: BoxDecoration(color: bg, shape: BoxShape.circle),
          child: Text(seqNo(s.seq), textScaler: TextScaler.noScaling, style: AppText.small.copyWith(color: color, fontWeight: FontWeight.w700)),
        ),
        const SizedBox(width: 12),
        Expanded(
          child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
            Row(children: [
              Flexible(child: Text(s.name.isEmpty ? s.stopId : s.name, style: AppText.bodyStrong, maxLines: 2, overflow: TextOverflow.ellipsis)),
              if (s.isCheckpoint)
                Container(
                  margin: const EdgeInsets.only(left: 6),
                  padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 1),
                  decoration: BoxDecoration(color: AppColors.dark, borderRadius: BorderRadius.circular(AppRadii.pill)),
                  child: Text('КП', style: AppText.small.copyWith(color: Colors.white, fontSize: 11, fontWeight: FontWeight.w700)),
                ),
            ]),
            const SizedBox(height: 2),
            Text(_planFact(s), style: AppText.caption),
          ]),
        ),
        const SizedBox(width: 8),
        Padding(
          padding: const EdgeInsets.only(top: 2),
          child: Row(mainAxisSize: MainAxisSize.min, children: [
            AppIcon(icon, size: 14, color: color),
            const SizedBox(width: 4),
            Text(word, style: AppText.small.copyWith(color: color, fontWeight: FontWeight.w600)),
          ]),
        ),
      ]),
    );
  }

  /// «План 10:00 · факт 10:00:40 · +0:40».
  static String _planFact(StopVisit s) {
    final parts = ['План ${fmtTime(s.plannedTime)}', 'факт ${fmtTimeSec(s.actualTime)}'];
    final d = s.deltaS ?? (s.plannedTime != null && s.actualTime != null ? s.actualTime!.difference(s.plannedTime!).inSeconds : null);
    if (d != null && s.actualTime != null) {
      final a = d.abs();
      parts.add('${d < 0 ? '-' : '+'}${a ~/ 60}:${(a % 60).toString().padLeft(2, '0')}');
    }
    return parts.join(' · ');
  }
}
