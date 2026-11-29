import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../../session/session.dart';
import '../../theme/tokens.dart';
import '../../widgets/app_scaffold.dart';
import '../../widgets/components.dart';
import 'auth_more_common.dart';

/// Пояснение, кому открыт раздел; section берётся из /no-access?section=...
String noAccessMessage(String section, String role) {
  final now = 'Сейчас роль: ${roleTitle(role).toLowerCase()}';
  return switch (section) {
    'decide' || 'decision' || 'rules' => 'Ручной зачёт и правила меняет диспетчер. $now - доступен только просмотр.',
    'reports' || 'park' || 'summary' => 'Сводку, отчёты и работу парка видят диспетчер и руководитель. $now.',
    'audit' => 'Журнал действий видят диспетчер и инженер данных. $now.',
    'recompute' => 'Пересчёт рейсов запускает инженер данных. $now.',
    'zones' => 'Зоны помех ГЛОНАСС/GPS ведёт диспетчер. $now.',
    _ => 'Раздел закрыт для вашей роли. $now. Доступ выдаёт администратор организации.',
  };
}

/// Карточка «Нет доступа для вашей роли» (макет M40); её можно встроить в любой экран.
class NoAccessCard extends StatelessWidget {
  const NoAccessCard({super.key, required this.message});
  final String message;
  @override
  Widget build(BuildContext context) => AppCard(
        padding: const EdgeInsets.fromLTRB(20, 22, 20, 22),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          const Icon(Icons.lock_outline, size: 30, color: AppColors.text),
          const SizedBox(height: 14),
          const Text('Нет доступа для вашей роли', style: AppText.title),
          const SizedBox(height: 10),
          Text(message, style: AppText.body.copyWith(color: AppColors.text2)),
        ]),
      );
}

/// Нет доступа (макет M40, /no-access): какая роль нужна для раздела и какая роль сейчас.
class NoAccessScreen extends ConsumerWidget {
  const NoAccessScreen({super.key, this.section});

  /// Раздел; если не задан, читается из параметра section адреса.
  final String? section;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final role = ref.watch(sessionProvider.select((s) => s.role));
    var sec = section ?? '';
    if (section == null) {
      try {
        sec = GoRouterState.of(context).uri.queryParameters['section'] ?? '';
      } on Object {
        sec = '';
      }
    }
    return AppPage(
      title: 'Нет доступа',
      showBack: true,
      padTabBar: false,
      children: [
        NoAccessCard(message: noAccessMessage(sec, role)),
        const SizedBox(height: AppSpacing.section),
        SizedBox(
          width: double.infinity,
          child: SecondaryButton(label: 'Вернуться', onPressed: () => context.canPop() ? context.pop() : context.go('/overview')),
        ),
      ],
    );
  }
}
