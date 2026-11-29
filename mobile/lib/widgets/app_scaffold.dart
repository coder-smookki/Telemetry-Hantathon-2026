import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_svg/flutter_svg.dart';
import 'package:go_router/go_router.dart';

import '../theme/tokens.dart';

/// Иконка TL2 из assets/icons по имени файла без расширения, например 'icon-bus'.
class AppIcon extends StatelessWidget {
  const AppIcon(this.name, {super.key, this.size = 24, this.color});
  final String name;
  final double size;
  final Color? color;
  @override
  Widget build(BuildContext context) => SvgPicture.asset(
        'assets/icons/$name.svg',
        width: size,
        height: size,
        colorFilter: color == null ? null : ColorFilter.mode(color!, BlendMode.srcIn),
      );
}

/// Фон экрана с мягким красно-розовым свечением сверху.
class GlowBackground extends StatelessWidget {
  const GlowBackground({super.key, required this.child});
  final Widget child;
  @override
  Widget build(BuildContext context) => ColoredBox(
        // Цвет фона отдельным слоем: у BoxDecoration градиент заменяет цвет,
        // и на прозрачном Scaffold (экран входа) фон становился чёрным.
        color: AppColors.background,
        child: DecoratedBox(
          decoration: const BoxDecoration(
            gradient: RadialGradient(center: Alignment(0.9, -1.05), radius: 1.1, colors: [AppColors.glow, Color(0x00F7F7F7)], stops: [0, 1]),
          ),
          child: child,
        ),
      );
}

/// Ограничение ширины содержимого на планшетах (около 640).
class ContentWidth extends StatelessWidget {
  const ContentWidth({super.key, required this.child, this.maxWidth = AppSpacing.maxContentWidth});
  final Widget child;
  final double maxWidth;
  @override
  Widget build(BuildContext context) => Align(alignment: Alignment.topCenter, child: ConstrainedBox(constraints: BoxConstraints(maxWidth: maxWidth), child: child));
}

/// Круглая белая кнопка с иконкой (назад, колокольчик).
class RoundIconButton extends StatelessWidget {
  const RoundIconButton({super.key, required this.icon, required this.onTap, required this.tooltip, this.badge = false});
  final String icon;
  final VoidCallback? onTap;
  final String tooltip;
  final bool badge;
  @override
  Widget build(BuildContext context) => Semantics(
        button: true,
        label: tooltip,
        child: Material(
          color: AppColors.surface,
          shape: const CircleBorder(side: BorderSide(color: AppColors.line)),
          child: InkWell(
            customBorder: const CircleBorder(),
            onTap: onTap,
            child: SizedBox(
              width: 48,
              height: 48,
              child: Stack(alignment: Alignment.center, children: [
                AppIcon(icon, size: 22, color: AppColors.text),
                if (badge) const Positioned(top: 12, right: 13, child: CircleAvatar(radius: 4, backgroundColor: AppColors.brand)),
              ]),
            ),
          ),
        ),
      );
}

/// Логотип «Transit lab».
class TransitLogo extends StatelessWidget {
  const TransitLogo({super.key});
  @override
  Widget build(BuildContext context) => Row(mainAxisSize: MainAxisSize.min, children: [
        const AppIcon('icon-bus', size: 22, color: AppColors.brand),
        const SizedBox(width: 6),
        Text.rich(TextSpan(children: [
          TextSpan(text: 'Transit ', style: AppText.subtitle.copyWith(fontWeight: FontWeight.w700)),
          TextSpan(text: 'lab', style: AppText.subtitle.copyWith(fontWeight: FontWeight.w400)),
        ])),
      ]);
}

/// Верхняя панель: кнопка «назад» или логотип, колокольчик.
class TopBar extends ConsumerWidget {
  const TopBar({super.key, this.showBack = false, this.onBack, this.showBell = true, this.trailing});
  final bool showBack;
  final VoidCallback? onBack;
  final bool showBell;
  final Widget? trailing;
  @override
  Widget build(BuildContext context, WidgetRef ref) {
    return Padding(
      padding: const EdgeInsets.fromLTRB(AppSpacing.gutter, 8, AppSpacing.gutter, 8),
      child: Row(children: [
        if (showBack) ...[
          RoundIconButton(icon: 'icon-arrow-left', tooltip: 'Назад', onTap: onBack ?? () => context.canPop() ? context.pop() : context.go('/overview')),
          const Spacer(),
        ] else
          Expanded(
            child: Align(
              alignment: Alignment.centerLeft,
              child: FittedBox(
                fit: BoxFit.scaleDown,
                alignment: Alignment.centerLeft,
                child: Row(mainAxisSize: MainAxisSize.min, children: const [TransitLogo()]),
              ),
            ),
          ),
        const SizedBox(width: 10),
        ?trailing,
        if (showBell) RoundIconButton(icon: 'icon-bell-check', tooltip: 'Уведомления', onTap: () => context.push('/notifications')),
      ]),
    );
  }
}

/// Каркас экрана: свечение, верхняя панель, прокрутка, заголовок и отступ под нижнюю панель.
class AppPage extends StatelessWidget {
  const AppPage({super.key, this.title, this.showBack = false, this.showBell = true, required this.children, this.onRefresh, this.bottom, this.padTabBar = true});
  final String? title;
  final bool showBack;
  final bool showBell;
  final List<Widget> children;
  final Future<void> Function()? onRefresh;
  final Widget? bottom;
  final bool padTabBar;
  @override
  Widget build(BuildContext context) {
    final bottomInset = MediaQuery.paddingOf(context).bottom + (padTabBar ? AppSpacing.tabBarHeight + AppSpacing.tabBarBottomGap + 16 : 16);
    Widget list = ListView(
      physics: const AlwaysScrollableScrollPhysics(),
      padding: EdgeInsets.fromLTRB(AppSpacing.gutter, 4, AppSpacing.gutter, bottomInset),
      children: [
        if (title != null) Padding(padding: const EdgeInsets.only(bottom: AppSpacing.section), child: Text(title!, style: AppText.display)),
        ...children,
      ],
    );
    if (onRefresh != null) list = RefreshIndicator(onRefresh: onRefresh!, color: AppColors.dark, child: list);
    return Scaffold(
      backgroundColor: Colors.transparent,
      body: GlowBackground(
        child: SafeArea(
          bottom: false,
          child: ContentWidth(
            child: Column(children: [
              TopBar(showBack: showBack, showBell: showBell),
              Expanded(child: list),
              ?bottom,
            ]),
          ),
        ),
      ),
    );
  }
}
