import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../data/models.dart';
import '../../data/providers.dart';
import '../../data/transit_repository.dart';
import '../../theme/tokens.dart';
import '../../widgets/app_scaffold.dart';
import '../../widgets/components.dart';
import '../../widgets/state_views.dart';
import 'decision_state.dart';
import 'ed_widgets.dart';

/// Действующие правила зачёта по карточке рейса: версия политики,
/// алгоритма и плана, включённые критерии и счётчики остановок.
class ActivePolicy {
  const ActivePolicy({required this.version, required this.algorithm, required this.plan, required this.verdict, required this.source});
  final int version;
  final String algorithm;
  final String plan;
  final Verdict verdict;

  /// Рейс, из карточки которого взяты сведения.
  final String source;
}

/// Действующая версия правил из карточки последнего начатого рейса
/// (GET /api/v1/policies пока отвечает 404). null, если рейсов нет.
final activePolicyProvider = FutureProvider.autoDispose<ActivePolicy?>((ref) async {
  final repo = ref.watch(repositoryProvider);
  final page = await repo.trips();
  final started = page.items.where((t) => t.lifecycle != Lifecycle.scheduled).toList()
    ..sort((a, b) => (b.plannedStart ?? DateTime(2000)).compareTo(a.plannedStart ?? DateTime(2000)));
  Object? firstError;
  for (final t in started.take(20)) {
    try {
      final d = await repo.trip(t.tripId);
      final v = d.verdict;
      return ActivePolicy(version: v.policyVersion, algorithm: v.algorithmVersion, plan: v.planVersion, verdict: v, source: '${tripLine(d.summary)}, ревизия ${v.revision}');
    } on Object catch (e) {
      firstError ??= e;
    }
  }
  final err = firstError;
  if (err != null && !(err is ApiFailure && err.kind == FailureKind.notAvailable)) throw err;
  return null;
});

/// Правила зачёта (макет M11, /rules): действующая версия из карточки рейса,
/// формула (A ИЛИ B) И C, пороги и согласование новой версии. Согласование
/// выключено, пока policyProvider отвечает notAvailable.
class RulesScreen extends ConsumerWidget {
  const RulesScreen({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final active = ref.watch(activePolicyProvider);
    final policy = ref.watch(policyProvider);
    final version = active.value?.version;
    return AppPage(
      title: version == null || version == 0 ? 'Правила зачёта' : 'Правила зачёта · v$version',
      showBack: true,
      onRefresh: () async {
        ref.invalidate(activePolicyProvider);
        ref.invalidate(policyProvider);
        try {
          await ref.read(activePolicyProvider.future);
        } on Object {
          // Ошибка видна в AsyncBody: там же кнопка «Повторить».
        }
      },
      children: [
        AsyncBody(
          value: active,
          onRetry: () => ref.invalidate(activePolicyProvider),
          loading: const LoadingSkeleton(blocks: [36, 220, 260, 180]),
          data: (p) => Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
            Wrap(spacing: 8, runSpacing: 8, children: [
              StatusBadge(label: p == null || p.version == 0 ? 'Версия неизвестна' : 'Действует v${p.version}', kind: BadgeKind.neutral),
              if (p != null && p.algorithm.isNotEmpty) StatusBadge(label: 'Алгоритм ${p.algorithm}', kind: BadgeKind.scheduled),
            ]),
            const SizedBox(height: 16),
            _FormulaCard(verdict: p?.verdict),
            const SizedBox(height: 12),
            const _ThresholdsCard(),
            const SizedBox(height: 12),
            _ApprovalCard(policy: policy),
            if (p != null)
              Padding(
                padding: const EdgeInsets.only(top: 12, left: 4, right: 4),
                child: Text('Версия взята из карточки рейса: ${p.source}${p.plan.isNotEmpty ? ' · план ${p.plan}' : ''}.', style: AppText.small),
              ),
          ]),
        ),
      ],
    );
  }
}

/// Формула зачёта и критерии A, B, C.
class _FormulaCard extends StatelessWidget {
  const _FormulaCard({required this.verdict});
  final Verdict? verdict;

  @override
  Widget build(BuildContext context) {
    final v = verdict;
    final counts = v?.stopCounts;
    final b = counts != null && counts.required > 0 && counts.total > 0 ? 'посещено не меньше ${counts.required} из ${counts.total} остановок в радиусе 200 м' : 'посещена нужная доля остановок в радиусе 200 м';
    return AppCard(
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Text('Формула', style: AppText.caption),
        const SizedBox(height: 4),
        Text('Рейс зачтён, если (A ИЛИ B) И C', style: AppText.title),
        const SizedBox(height: 8),
        _CriterionLine(letter: 'A', title: 'Контрольные пункты', text: 'КП пройдены в окне расписания -10 / +15 мин', enabled: v?.criterionA.enabled ?? true),
        _CriterionLine(letter: 'B', title: 'Остановки', text: b, enabled: v?.criterionB.enabled ?? true),
        _CriterionLine(letter: 'C', title: 'Трасса', text: 'нет схода дальше 100 м, который держится дольше 15 с', enabled: v?.criterionC.enabled ?? true),
        const SizedBox(height: 4),
        Text('Если данных не хватает, критерий получает «не определён», и рейс ждёт решения диспетчера.', style: AppText.small),
      ]),
    );
  }
}

class _CriterionLine extends StatelessWidget {
  const _CriterionLine({required this.letter, required this.title, required this.text, required this.enabled});
  final String letter;
  final String title;
  final String text;
  final bool enabled;

  @override
  Widget build(BuildContext context) => Padding(
        padding: const EdgeInsets.symmetric(vertical: 8),
        child: Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Container(
            width: 32,
            height: 32,
            alignment: Alignment.center,
            decoration: BoxDecoration(color: enabled ? AppColors.dark : AppColors.subtle, shape: BoxShape.circle),
            child: Text(letter, style: AppText.bodyStrong.copyWith(color: enabled ? Colors.white : AppColors.text2)),
          ),
          const SizedBox(width: 12),
          Expanded(
            child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
              Text(enabled ? title : '$title · выключен', style: AppText.bodyStrong),
              Text(text, style: AppText.caption),
            ]),
          ),
        ]),
      );
}

/// Пороги действующей версии.
class _ThresholdsCard extends StatelessWidget {
  const _ThresholdsCard();

  @override
  Widget build(BuildContext context) => AppCard(
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Text('Пороги', style: AppText.subtitle),
          const SizedBox(height: 4),
          const LabelValue(label: 'Радиус посещения остановки', value: '200 м'),
          const Divider(height: 8, color: AppColors.divider),
          const LabelValue(label: 'Окно расписания', value: '-10 / +15 мин', caption: 'раньше плана на 10 минут или позже на 15 минут'),
          const Divider(height: 8, color: AppColors.divider),
          const LabelValue(label: 'Порог / удержание схода', value: '100 м / 15 с', caption: 'сход засчитывается, если ТС дальше 100 м от трассы дольше 15 с'),
          const SizedBox(height: 4),
          Text('Значения действующей версии из настроек заказчика: сервер пока не отдаёт пороги через API.', style: AppText.small),
        ]),
      );
}

/// Согласование новой версии: кнопки выключены, пока сервер не отдаёт правила.
class _ApprovalCard extends StatelessWidget {
  const _ApprovalCard({required this.policy});
  final AsyncValue<Map<String, dynamic>> policy;

  @override
  Widget build(BuildContext context) {
    final error = policy.error;
    final missing = error is ApiFailure && error.kind == FailureKind.notAvailable;
    final String title;
    final String text;
    if (policy.isLoading) {
      title = 'Проверяем черновики правил';
      text = 'Запрашиваем у сервера версии на согласовании.';
    } else if (missing) {
      title = 'Сервер пока не передаёт правила зачёта';
      text = 'Номер и версия действующих правил видны в карточке каждого рейса. Согласование изменений появится, когда API начнёт отдавать правила.';
    } else if (error != null) {
      final f = error is ApiFailure ? error : const ApiFailure(FailureKind.server);
      title = f.title;
      text = f.hint;
    } else {
      title = 'Черновиков на согласовании нет';
      text = 'Сервер отдал правила, но версий на согласовании в ответе нет.';
    }
    return AppCard(
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Text('Согласование новой версии', style: AppText.subtitle),
        const SizedBox(height: 12),
        NoticeBox(tone: missing || error != null ? NoticeTone.warn : NoticeTone.info, title: title, text: text),
        const SizedBox(height: 16),
        const SizedBox(width: double.infinity, child: PrimaryButton(label: 'Утвердить версию', onPressed: null)),
        const SizedBox(height: 10),
        const SizedBox(width: double.infinity, child: SecondaryButton(label: 'Вернуть с комментарием', onPressed: null)),
        const SizedBox(height: 12),
        Text('Новую версию утверждает другой диспетчер, не автор версии. Решения по рейсам пересчитываются только после утверждения.', style: AppText.small),
      ]),
    );
  }
}
