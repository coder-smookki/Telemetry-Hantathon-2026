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
import 'decision_state.dart';

/// Ручной зачёт сохранён (макет M42, /trips/:id/decision/saved): итог,
/// строка рейса со временем и автором, «Было: ... -> стало: ...» и причина.
/// Источник - только что сохранённое решение (lastDecisionProvider), при
/// переходе по ссылке - ручное решение из карточки рейса (tripProvider).
class ManualCreditSavedScreen extends ConsumerWidget {
  const ManualCreditSavedScreen({super.key, required this.tripId});
  final String tripId;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final last = ref.watch(lastDecisionProvider);
    final fresh = last != null && last.tripId == tripId ? last : null;
    final trip = fresh == null ? ref.watch(tripProvider(tripId)) : null;
    final result = fresh?.result ?? trip?.value?.verdict.manual?.result;
    final title = result == Tri.fail ? 'Ручной незачёт сохранён' : 'Ручной зачёт сохранён';
    return AppPage(
      title: title,
      showBack: true,
      children: [
        if (fresh != null)
          _SavedCard(saved: fresh)
        else
          AsyncBody(
            value: trip!,
            onRetry: () => ref.invalidate(tripProvider(tripId)),
            loading: const LoadingSkeleton(blocks: [260]),
            data: (d) {
              final s = SavedDecision.fromTrip(d);
              if (s == null) {
                return EmptyView(title: 'Ручного решения нет', message: 'По рейсу действует автоматический вердикт: ${triLabel(d.verdict.result).toLowerCase()}, ревизия ${d.verdict.revision}.', icon: 'icon-circle-help');
              }
              return _SavedCard(saved: s);
            },
          ),
        const SizedBox(height: 16),
        SizedBox(width: double.infinity, child: PrimaryButton(label: 'Открыть рейс', icon: 'icon-bus', onPressed: () => context.go('/trips/${Uri.encodeComponent(tripId)}'))),
        const SizedBox(height: 10),
        SizedBox(width: double.infinity, child: SecondaryButton(label: 'К событиям', onPressed: () => context.go('/events'))),
      ],
    );
  }
}

class _SavedCard extends StatelessWidget {
  const _SavedCard({required this.saved});
  final SavedDecision saved;

  @override
  Widget build(BuildContext context) {
    final s = saved;
    final kind = switch (s.result) { Tri.pass => BadgeKind.pass, Tri.fail => BadgeKind.fail, Tri.unknown => BadgeKind.unknown };
    final word = s.result == Tri.fail ? 'ручной незачёт' : 'ручной зачёт';
    final reason = s.reason.trim().replaceFirst(RegExp(r'[.\s]+$'), '');
    final reasonText = reason.isEmpty ? '' : ' Причина: ${reason.substring(0, 1).toLowerCase()}${reason.substring(1)}.';
    final head = [s.line, if (s.at != null) fmtTime(s.at), if (s.by.isNotEmpty) s.by].join(' · ');
    return AppCard(
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        const AppIcon('icon-circle-check-24', size: 36, color: AppColors.text),
        const SizedBox(height: 16),
        StatusBadge(label: triLabel(s.result), kind: kind),
        const SizedBox(height: 14),
        Text(head, style: AppText.title),
        const SizedBox(height: 14),
        Text(
          'Было: ${triLabel(s.beforeResult)} (ревизия ${s.beforeRevision}, ${s.beforeNote}) -> стало: ${triLabel(s.result)} (ревизия ${s.afterRevision}, $word).$reasonText Запись добавлена в журнал.',
          style: AppText.body.copyWith(color: AppColors.text2),
        ),
      ]),
    );
  }
}
