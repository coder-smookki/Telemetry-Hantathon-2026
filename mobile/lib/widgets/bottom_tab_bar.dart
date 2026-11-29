import 'package:flutter/material.dart';

import '../theme/tokens.dart';
import 'app_scaffold.dart';

/// Вкладка нижней панели.
class TabItem {
  const TabItem(this.label, this.icon);
  final String label;
  final String icon;
}

/// Вкладки: Обзор, Рейсы, События, Ещё.
const appTabs = [
  TabItem('Обзор', 'icon-monitor-ondark'),
  TabItem('Рейсы', 'icon-bus'),
  TabItem('События', 'icon-triangle-warning'),
  TabItem('Ещё', 'icon-ellipsis'),
];

/// Тёмная плавающая нижняя панель-пилюля.
class BottomTabBar extends StatelessWidget {
  const BottomTabBar({super.key, required this.currentIndex, required this.onTap, this.badges = const {}});
  final int currentIndex;
  final ValueChanged<int> onTap;

  /// Индексы вкладок с красной точкой.
  final Set<int> badges;
  @override
  Widget build(BuildContext context) {
    final bottom = MediaQuery.paddingOf(context).bottom;
    return Padding(
      padding: EdgeInsets.fromLTRB(AppSpacing.gutter, 0, AppSpacing.gutter, bottom > 0 ? bottom : AppSpacing.tabBarBottomGap),
      child: ContentWidth(
        maxWidth: 480,
        child: Container(
          height: AppSpacing.tabBarHeight,
          padding: const EdgeInsets.all(8),
          decoration: BoxDecoration(color: AppColors.dark, borderRadius: BorderRadius.circular(AppRadii.pill), boxShadow: AppShadows.tabBar),
          child: Row(children: [
            for (var i = 0; i < appTabs.length; i++)
              Expanded(
                child: Semantics(
                  selected: i == currentIndex,
                  button: true,
                  label: appTabs[i].label,
                  child: GestureDetector(
                    behavior: HitTestBehavior.opaque,
                    onTap: () => onTap(i),
                    child: AnimatedContainer(
                      duration: const Duration(milliseconds: 180),
                      decoration: BoxDecoration(color: i == currentIndex ? const Color(0x33FFFFFF) : Colors.transparent, borderRadius: BorderRadius.circular(AppRadii.pill)),
                      child: Column(mainAxisAlignment: MainAxisAlignment.center, children: [
                        Stack(clipBehavior: Clip.none, children: [
                          AppIcon(appTabs[i].icon, size: 20, color: i == currentIndex ? Colors.white : const Color(0xB3FFFFFF)),
                          if (badges.contains(i)) const Positioned(right: -3, top: -2, child: CircleAvatar(radius: 3.5, backgroundColor: AppColors.brand)),
                        ]),
                        const SizedBox(height: 3),
                        Text(appTabs[i].label, maxLines: 1, overflow: TextOverflow.fade, style: AppText.small.copyWith(color: i == currentIndex ? Colors.white : const Color(0xB3FFFFFF), fontSize: 11.5)),
                      ]),
                    ),
                  ),
                ),
              ),
          ]),
        ),
      ),
    );
  }
}
