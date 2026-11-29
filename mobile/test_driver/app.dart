import 'package:flutter/widgets.dart';
import 'package:flutter_driver/driver_extension.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:intl/date_symbol_data_local.dart';
import 'package:transit_lab/app/router.dart';
import 'package:transit_lab/data/providers.dart';
import 'package:transit_lab/main.dart';
import 'package:transit_lab/session/session.dart';

/// Сборка для съёмки экранов: драйвер командами переключает вход и маршруты.
///
/// Команды: demo - вход в демо-пространство диспетчером, signout - выход,
/// go:<путь> - переход, first-trip - карточка первого рейса из списка,
/// unfocus - скрыть клавиатуру, state - этап входа.
Future<void> main() async {
  final container = ProviderContainer(
    retry: retryPolicy,
    overrides: [sessionStoreProvider.overrideWithValue(MemorySessionStore())],
  );
  enableFlutterDriverExtension(handler: (command) async {
    final c = command ?? '';
    if (c == 'demo') return '${await container.read(sessionProvider.notifier).signInDemo(role: 'dispatcher')}';
    if (c == 'signout') {
      await container.read(sessionProvider.notifier).signOut();
      return 'ok';
    }
    if (c.startsWith('go:')) {
      container.read(routerProvider).go(c.substring(3));
      return 'ok';
    }
    if (c == 'first-trip') {
      final page = await container.read(tripsProvider('').future);
      if (page.items.isEmpty) return 'empty';
      final id = page.items.first.tripId;
      container.read(routerProvider).go('/trips/${Uri.encodeComponent(id)}');
      return 'trip ${page.items.length}';
    }
    if (c == 'unfocus') {
      FocusManager.instance.primaryFocus?.unfocus();
      return 'ok';
    }
    if (c == 'state') return container.read(sessionProvider).status.name;
    return 'unknown';
  });
  await initializeDateFormatting('ru');
  runApp(UncontrolledProviderScope(container: container, child: const TransitLabApp()));
}
