import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../data/models.dart';
import '../../session/session.dart';
import '../../theme/tokens.dart';
import '../../widgets/app_scaffold.dart';
import '../../widgets/components.dart';

/// Версия приложения из pubspec.yaml (пакета package_info_plus в проекте нет).
const appVersion = '1.0.0';

/// Роли демо-пространства в порядке показа.
const demoRoles = ['dispatcher', 'manager', 'engineer'];

/// Полное название роли: «Диспетчер», «Руководитель», «Инженер данных».
String roleTitle(String role) => switch (role) {
      'dispatcher' => 'Диспетчер',
      'manager' || 'viewer' => 'Руководитель',
      'engineer' => 'Инженер данных',
      'ingest' => 'Источник данных',
      'system' => 'Система',
      '' => 'Роль не указана',
      _ => role,
    };

/// Что умеет роль: одна строка для выбора роли и профиля.
String roleDuty(String role) => switch (role) {
      'dispatcher' => 'Решения по рейсам, ручной зачёт, зоны помех',
      'manager' || 'viewer' => 'Сводка, отчёты и работа парка, только просмотр',
      'engineer' => 'Качество данных, пересчёт рейсов, журнал',
      _ => 'Права определяет сервер организации',
    };

/// Имя человека; если ключ назван просто ролью, показывается название роли.
String personName(Me me) {
  final name = me.name.trim();
  if (name.isEmpty || name == me.role || demoRoles.contains(name)) return roleTitle(me.role);
  return name;
}

/// Название организации: для арендатора default - «Демо-парк» в демо и «Основной парк» на сервере.
String orgTitle(Me me, {required bool demo}) {
  final t = me.tenantId.trim();
  if (t.isEmpty || t == 'default') return demo ? 'Демо-парк' : 'Основной парк';
  return t;
}

/// Инициалы для аватара: первые буквы двух первых слов.
String initials(String name) {
  final words = name.trim().split(RegExp(r'\s+')).where((w) => w.isNotEmpty).toList();
  if (words.isEmpty) return '?';
  if (words.length == 1) {
    final w = words.first;
    return (w.length >= 2 ? w.substring(0, 2) : w).toUpperCase();
  }
  return (words[0].substring(0, 1) + words[1].substring(0, 1)).toUpperCase();
}

/// Право ключа по-русски; служебные права скрываются (null).
String? permissionLabel(String p) => switch (p) {
      'read' => 'Просмотр рейсов и карты',
      'decide' => 'Ручной зачёт и незачёт',
      'summary' => 'Сводка, отчёты и работа парка',
      'audit' => 'Журнал действий',
      'zones' => 'Зоны помех ГЛОНАСС/GPS',
      'recompute' => 'Пересчёт рейсов',
      'review' => 'Разбор качества данных',
      'advance' => 'Управление временем демо',
      'ingest' => 'Приём телеметрии',
      _ => null,
    };

/// Подпись действия журнала (как в веб-клиенте); неизвестное действие показывается как есть.
String auditActionLabel(String action) => switch (action) {
      'decision.set' => 'Ручное решение',
      'decision.revoke' => 'Отмена ручного решения',
      'zone.add' => 'Создана зона помех',
      'zone.remove' => 'Удалена зона помех',
      'recompute.trip' => 'Пересчёт рейса',
      'recompute.range' => 'Пересчёт за период',
      'history.reload' => 'Загрузка поздней истории',
      'access.denied' => 'Отказ в доступе',
      _ => action,
    };

/// Хост сервера без схемы: «hack.lumnex.ru».
String serverHost(String baseUrl) {
  final uri = Uri.tryParse(baseUrl.trim());
  if (uri == null || uri.host.isEmpty) return baseUrl.trim();
  return uri.hasPort ? '${uri.host}:${uri.port}' : uri.host;
}

/// Квадратная плитка иконки с обводкой, как в списках макетов M30 и M32.
class OutlinedIconTile extends StatelessWidget {
  const OutlinedIconTile({super.key, this.icon, this.iconData, this.color = AppColors.text, this.background = AppColors.surface, this.bordered = true});
  final String? icon;
  final IconData? iconData;
  final Color color;
  final Color background;
  final bool bordered;
  @override
  Widget build(BuildContext context) => Container(
        width: 44,
        height: 44,
        alignment: Alignment.center,
        decoration: BoxDecoration(
          color: background,
          borderRadius: BorderRadius.circular(AppRadii.small),
          border: bordered ? Border.all(color: AppColors.line2) : null,
        ),
        child: icon != null ? AppIcon(icon!, size: 22, color: color) : Icon(iconData ?? Icons.circle_outlined, size: 22, color: color),
      );
}

/// Строка меню: плитка иконки, заголовок, подпись, шеврон; недоступная строка приглушена.
class MenuRow extends StatelessWidget {
  const MenuRow({super.key, required this.title, this.subtitle, this.icon, this.iconData, this.onTap, this.enabled = true, this.trailing});
  final String title;
  final String? subtitle;
  final String? icon;
  final IconData? iconData;
  final VoidCallback? onTap;
  final bool enabled;
  final Widget? trailing;
  @override
  Widget build(BuildContext context) {
    final fg = enabled ? AppColors.text : AppColors.text3;
    return Semantics(
      button: onTap != null,
      enabled: enabled,
      child: InkWell(
        onTap: onTap,
        borderRadius: BorderRadius.circular(AppRadii.base),
        child: ConstrainedBox(
          constraints: const BoxConstraints(minHeight: 64),
          child: Padding(
            padding: const EdgeInsets.symmetric(vertical: 12),
            child: Row(children: [
              OutlinedIconTile(icon: icon, iconData: iconData, color: fg),
              const SizedBox(width: 14),
              Expanded(
                child: Column(crossAxisAlignment: CrossAxisAlignment.start, mainAxisSize: MainAxisSize.min, children: [
                  Text(title, style: AppText.subtitle.copyWith(color: enabled ? AppColors.heading : AppColors.text3), maxLines: 2, overflow: TextOverflow.ellipsis),
                  if (subtitle != null)
                    Padding(
                      padding: const EdgeInsets.only(top: 3),
                      child: Text(subtitle!, style: AppText.caption.copyWith(color: enabled ? AppColors.text2 : AppColors.text3), maxLines: 3, overflow: TextOverflow.ellipsis),
                    ),
                ]),
              ),
              if (trailing != null) ...[const SizedBox(width: 8), trailing!],
              if (onTap != null)
                Padding(
                  padding: const EdgeInsets.only(left: 8),
                  child: enabled ? const AppIcon('icon-chevron-right', size: 18, color: AppColors.text) : const Icon(Icons.lock_outline, size: 18, color: AppColors.text3, semanticLabel: 'Недоступно'),
                ),
            ]),
          ),
        ),
      ),
    );
  }
}

/// Белая карточка-группа строк меню.
class MenuCard extends StatelessWidget {
  const MenuCard({super.key, required this.children});
  final List<Widget> children;
  @override
  Widget build(BuildContext context) => AppCard(
        padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 8),
        child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: children),
      );
}

/// Ручка и заголовок нижней панели.
class SheetHeader extends StatelessWidget {
  const SheetHeader({super.key, required this.title, this.subtitle});
  final String title;
  final String? subtitle;
  @override
  Widget build(BuildContext context) => Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Center(child: Container(width: 40, height: 4, margin: const EdgeInsets.only(bottom: 16), decoration: BoxDecoration(color: AppColors.line2, borderRadius: BorderRadius.circular(2)))),
        Text(title, style: AppText.title),
        if (subtitle != null) Padding(padding: const EdgeInsets.only(top: 6), child: Text(subtitle!, style: AppText.caption)),
        const SizedBox(height: 12),
      ]);
}

/// Нижняя панель с прокруткой, ограниченная по ширине и высоте экрана.
Future<T?> showAppSheet<T>(BuildContext context, {required WidgetBuilder builder}) => showModalBottomSheet<T>(
      context: context,
      useRootNavigator: true,
      isScrollControlled: true,
      showDragHandle: false,
      backgroundColor: AppColors.surface,
      constraints: BoxConstraints(maxWidth: AppSpacing.maxContentWidth, maxHeight: MediaQuery.sizeOf(context).height * 0.86),
      shape: const RoundedRectangleBorder(borderRadius: BorderRadius.vertical(top: Radius.circular(AppRadii.panel))),
      builder: (ctx) => SafeArea(
        top: false,
        child: SingleChildScrollView(padding: const EdgeInsets.fromLTRB(20, 12, 20, 20), child: builder(ctx)),
      ),
    );

/// Выбор роли демо-пространства; возвращает dispatcher, manager, engineer или null.
Future<String?> pickDemoRole(BuildContext context, {String? current}) => showAppSheet<String>(
      context,
      builder: (ctx) => Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
        const SheetHeader(title: 'Демо-пространство', subtitle: 'Данные демо-парка хранятся на устройстве. Выберите роль, чтобы увидеть её экраны и права.'),
        for (final r in demoRoles)
          MenuRow(
            title: roleTitle(r),
            subtitle: roleDuty(r),
            icon: switch (r) { 'dispatcher' => 'icon-bus', 'manager' => 'icon-file-text', _ => 'icon-satellite' },
            trailing: r == current ? const AppIcon('icon-check', size: 20, color: AppColors.pass) : null,
            onTap: () => Navigator.of(ctx).pop(r),
          ),
      ]),
    );

/// Пояснение про уведомления и ГЛОНАСС/GPS (макеты M31 и M32).
Future<void> showNotificationsInfo(BuildContext context) => showAppSheet<void>(
      context,
      builder: (ctx) => Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
        const SheetHeader(title: 'Уведомления и ГЛОНАСС/GPS'),
        const _InfoLine(icon: 'icon-bell-check', title: 'Уведомления в приложении', text: 'Список собирается из данных рейсов при открытии экрана: нарушения, окончательные решения, смена вердикта и потеря связи с ТС.'),
        const _InfoLine(icon: 'icon-satellite', title: 'ГЛОНАСС/GPS', text: 'Положения ТС приходят с сервера от бортовых терминалов. Местоположение вашего телефона приложение не запрашивает.'),
        const _InfoLine(icon: 'icon-shield-check', title: 'Ключ доступа', text: 'Ключ хранится в защищённом хранилище устройства и удаляется при выходе из аккаунта.'),
        const SizedBox(height: 8),
        SecondaryButton(label: 'Понятно', onPressed: () => Navigator.of(ctx).pop()),
      ]),
    );

class _InfoLine extends StatelessWidget {
  const _InfoLine({required this.icon, required this.title, required this.text});
  final String icon;
  final String title;
  final String text;
  @override
  Widget build(BuildContext context) => Padding(
        padding: const EdgeInsets.only(bottom: 14),
        child: Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
          OutlinedIconTile(icon: icon),
          const SizedBox(width: 12),
          Expanded(
            child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
              Text(title, style: AppText.bodyStrong),
              const SizedBox(height: 2),
              Text(text, style: AppText.caption),
            ]),
          ),
        ]),
      );
}

/// Сведения о приложении: версия, сервер и режим (строка «О приложении» в M30).
Future<void> showAboutSheet(BuildContext context, WidgetRef ref) {
  final s = ref.read(sessionProvider);
  return showAppSheet<void>(
    context,
    builder: (ctx) => Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
      const SheetHeader(title: 'О приложении'),
      const Align(alignment: Alignment.centerLeft, child: TransitLogo()),
      const SizedBox(height: 12),
      _KeyValue(label: 'Версия', value: appVersion),
      _KeyValue(label: 'Режим', value: s.isDemo ? 'Демо-пространство, данные на устройстве' : 'Рабочий сервер'),
      _KeyValue(label: 'Сервер', value: s.isDemo ? 'не используется' : serverHost(s.baseUrl)),
      if (s.me != null) _KeyValue(label: 'Роль', value: roleTitle(s.me!.role)),
      const SizedBox(height: 8),
      const Text('Контроль выполнения рейсов: зачёт рейса = (A или B) и C.', style: AppText.caption),
      const SizedBox(height: 16),
      SecondaryButton(label: 'Закрыть', onPressed: () => Navigator.of(ctx).pop()),
    ]),
  );
}

class _KeyValue extends StatelessWidget {
  const _KeyValue({required this.label, required this.value});
  final String label;
  final String value;
  @override
  Widget build(BuildContext context) => Padding(
        padding: const EdgeInsets.symmetric(vertical: 8),
        child: Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
          SizedBox(width: 96, child: Text(label, style: AppText.caption)),
          Expanded(child: SelectableText(value, style: AppText.bodyStrong)),
        ]),
      );
}
