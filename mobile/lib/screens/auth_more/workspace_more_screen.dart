import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../../session/session.dart';
import '../../theme/tokens.dart';
import '../../widgets/app_scaffold.dart';
import '../../widgets/state_views.dart';
import 'auth_more_common.dart';
import 'notifications_data.dart';

/// Ещё (макет M30, /more): разделы рабочего пространства, профиль, о приложении и уведомления; недоступные роли разделы приглушены.
class WorkspaceMoreScreen extends ConsumerWidget {
  const WorkspaceMoreScreen({super.key});

  /// Переход в раздел или на экран «Нет доступа» с указанием раздела.
  void _open(BuildContext context, {required String path, required bool allowed, required String section, bool push = false}) {
    if (!allowed) {
      context.push('/no-access?section=$section');
    } else if (push) {
      context.push(path);
    } else {
      context.go(path);
    }
  }

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final session = ref.watch(sessionProvider);
    final me = session.me;
    if (me == null) {
      return const AppPage(title: 'Ещё', children: [LoadingSkeleton(blocks: [280, 200])]);
    }
    final notes = ref.watch(notificationsProvider);
    final noteCount = switch (notes) { AsyncData(:final value) => value.length, _ => null };
    final mode = session.isDemo ? 'демо' : serverHost(session.baseUrl);
    final role = roleTitle(me.role);
    String locked(String text) => '$text · недоступно роли «$role»';
    return AppPage(
      title: 'Ещё',
      children: [
        MenuCard(children: [
          MenuRow(
            title: 'Правила и КП',
            subtitle: 'критерии зачёта A, B, C и контрольные пункты',
            icon: 'icon-sliders',
            onTap: () => _open(context, path: '/rules', allowed: true, section: 'rules', push: true),
          ),
          MenuRow(
            title: 'Отчёты',
            subtitle: me.canSummary ? 'PDF и CSV · готовые выгрузки' : locked('PDF и CSV'),
            icon: 'icon-file-text',
            enabled: me.canSummary,
            onTap: () => _open(context, path: '/reports', allowed: me.canSummary, section: 'reports'),
          ),
          MenuRow(
            title: 'Журнал',
            subtitle: me.canAudit ? 'решения, ручные зачёты, пересчёты' : locked('решения и пересчёты'),
            icon: 'icon-flask',
            enabled: me.canAudit,
            onTap: () => _open(context, path: '/audit', allowed: me.canAudit, section: 'audit', push: true),
          ),
          MenuRow(
            title: 'Работа парка',
            subtitle: me.canSummary ? 'сводка по маршрутам · только просмотр' : locked('сводка по маршрутам'),
            icon: 'icon-shield-check',
            enabled: me.canSummary,
            onTap: () => _open(context, path: '/park', allowed: me.canSummary, section: 'park'),
          ),
        ]),
        const SizedBox(height: AppSpacing.section),
        MenuCard(children: [
          MenuRow(
            title: 'Профиль',
            subtitle: personName(me) == role ? '${orgTitle(me, demo: session.isDemo)} · ${role.toLowerCase()}' : '${personName(me)} · ${role.toLowerCase()}',
            iconData: Icons.account_circle_outlined,
            onTap: () => context.push('/profile'),
          ),
          MenuRow(
            title: 'О приложении',
            subtitle: 'Transit lab · версия $appVersion · $mode',
            iconData: Icons.info_outline,
            onTap: () => showAboutSheet(context, ref),
          ),
          MenuRow(
            title: 'Уведомления',
            subtitle: noteCount == null ? 'нарушения, решения, связь с ТС' : (noteCount == 0 ? 'новых нет · настройки уведомлений' : '${_count(noteCount)} · настройки уведомлений'),
            icon: 'icon-bell-check',
            onTap: () => context.push('/notifications'),
          ),
        ]),
      ],
    );
  }
}

/// «3 новых», «1 новое», «5 новых».
String _count(int n) {
  final mod10 = n % 10;
  final mod100 = n % 100;
  if (mod10 == 1 && mod100 != 11) return '$n новое';
  return '$n новых';
}
