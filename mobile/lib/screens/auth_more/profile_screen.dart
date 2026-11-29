import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../data/models.dart';
import '../../session/session.dart';
import '../../theme/tokens.dart';
import '../../widgets/app_scaffold.dart';
import '../../widgets/components.dart';
import '../../widgets/state_views.dart';
import 'auth_more_common.dart';

/// Профиль (макет M32, /profile): аватар с инициалами, организация и роль, права роли, уведомления и выход.
class ProfileScreen extends ConsumerWidget {
  const ProfileScreen({super.key});

  Future<void> _confirmSignOut(BuildContext context, WidgetRef ref, {required bool demo}) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        backgroundColor: AppColors.surface,
        shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(AppRadii.card)),
        title: const Text('Выйти из аккаунта?', style: AppText.title),
        content: Text(demo ? 'Демо-пространство закроется. Войти снова можно без ключа.' : 'Ключ доступа будет удалён с этого устройства. Для входа понадобится ввести его снова.', style: AppText.body),
        actions: [
          TextButton(onPressed: () => Navigator.of(ctx).pop(false), child: const Text('Отмена')),
          TextButton(onPressed: () => Navigator.of(ctx).pop(true), child: Text('Выйти', style: AppText.button.copyWith(color: AppColors.fail))),
        ],
      ),
    );
    if (ok == true) await ref.read(sessionProvider.notifier).signOut();
  }

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final session = ref.watch(sessionProvider);
    final me = session.me;
    if (me == null) {
      return const AppPage(title: 'Профиль', children: [LoadingSkeleton(blocks: [320])]);
    }
    final name = personName(me);
    final role = roleTitle(me.role);
    return AppPage(
      title: 'Профиль',
      children: [
        AppCard(
          padding: const EdgeInsets.fromLTRB(16, 20, 16, 20),
          child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
            Row(children: [
              _Avatar(text: initials(name)),
              const SizedBox(width: 14),
              Expanded(
                child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                  Text(name, style: AppText.title, maxLines: 2, overflow: TextOverflow.ellipsis),
                  const SizedBox(height: 2),
                  Text('${orgTitle(me, demo: session.isDemo)} · ${role.toLowerCase()}', style: AppText.caption, maxLines: 2, overflow: TextOverflow.ellipsis),
                ]),
              ),
            ]),
            const Padding(padding: EdgeInsets.symmetric(vertical: 14), child: Divider(height: 1, thickness: 1, color: AppColors.line)),
            MenuRow(
              title: 'Роль',
              subtitle: session.isDemo ? '$role · демо, можно сменить' : '$role · назначает администратор',
              icon: 'icon-shield-check',
              onTap: () => _showRole(context, ref, me, demo: session.isDemo),
            ),
            MenuRow(
              title: 'Уведомления и ГЛОНАСС/GPS',
              subtitle: 'Что показывает приложение и какие данные использует',
              icon: 'icon-bell-check',
              onTap: () => showNotificationsInfo(context),
            ),
            const SizedBox(height: 12),
            SizedBox(
              width: double.infinity,
              child: SecondaryButton(label: 'Выйти из аккаунта', icon: 'icon-logout', onPressed: () => _confirmSignOut(context, ref, demo: session.isDemo)),
            ),
          ]),
        ),
        const SizedBox(height: AppSpacing.gap),
        Padding(
          padding: const EdgeInsets.symmetric(horizontal: 4),
          child: Text(session.isDemo ? 'Демо-пространство: данные хранятся на устройстве.' : 'Сервер: ${serverHost(session.baseUrl)}', style: AppText.small),
        ),
      ],
    );
  }

  /// Права роли; в демо - смена роли без выхода.
  Future<void> _showRole(BuildContext context, WidgetRef ref, Me me, {required bool demo}) async {
    final labels = me.permissions.map(permissionLabel).whereType<String>().toList()..sort();
    final change = await showAppSheet<bool>(
      context,
      builder: (ctx) => Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
        SheetHeader(title: roleTitle(me.role), subtitle: demo ? 'Роль демо-пространства. Её можно сменить, данные останутся теми же.' : 'Роль задаёт ключ доступа. Изменить её может администратор организации.'),
        Text(roleDuty(me.role), style: AppText.body),
        const SizedBox(height: 12),
        if (labels.isEmpty) const Text('Сервер не сообщил права этой роли.', style: AppText.caption),
        for (final l in labels)
          Padding(
            padding: const EdgeInsets.symmetric(vertical: 6),
            child: Row(children: [
              const AppIcon('icon-circle-check', size: 20, color: AppColors.pass),
              const SizedBox(width: 10),
              Expanded(child: Text(l, style: AppText.body)),
            ]),
          ),
        const SizedBox(height: 16),
        if (demo) ...[
          PrimaryButton(label: 'Сменить роль', onPressed: () => Navigator.of(ctx).pop(true)),
          const SizedBox(height: 10),
        ],
        SecondaryButton(label: 'Закрыть', onPressed: () => Navigator.of(ctx).pop(false)),
      ]),
    );
    if (change != true || !context.mounted) return;
    final role = await pickDemoRole(context, current: me.role);
    if (role == null || role == me.role) return;
    await ref.read(sessionProvider.notifier).signInDemo(role: role);
  }
}

/// Круглый аватар с инициалами на розовом фоне.
class _Avatar extends StatelessWidget {
  const _Avatar({required this.text});
  final String text;
  @override
  Widget build(BuildContext context) => Container(
        width: 64,
        height: 64,
        alignment: Alignment.center,
        decoration: const BoxDecoration(color: AppColors.noticeDanger, shape: BoxShape.circle),
        child: FittedBox(
          fit: BoxFit.scaleDown,
          child: Padding(padding: const EdgeInsets.all(8), child: Text(text, style: AppText.title.copyWith(fontSize: 24, fontWeight: FontWeight.w500))),
        ),
      );
}
