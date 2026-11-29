import 'package:flutter/material.dart';
import 'package:go_router/go_router.dart';

import '../widgets/bottom_tab_bar.dart';

/// Каркас вкладок: экран ветки и плавающая нижняя панель поверх него.
class AppShell extends StatelessWidget {
  const AppShell({super.key, required this.shell});
  final StatefulNavigationShell shell;
  @override
  Widget build(BuildContext context) => Scaffold(
        extendBody: true,
        body: Stack(children: [
          Positioned.fill(child: shell),
          Positioned(
            left: 0,
            right: 0,
            bottom: 0,
            child: BottomTabBar(currentIndex: shell.currentIndex, onTap: (i) => shell.goBranch(i, initialLocation: i == shell.currentIndex)),
          ),
        ]),
      );
}
