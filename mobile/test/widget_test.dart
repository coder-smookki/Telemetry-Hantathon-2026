import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:intl/date_symbol_data_local.dart';
import 'package:transit_lab/main.dart';
import 'package:transit_lab/session/session.dart';

void main() {
  testWidgets('вход в демо-пространство открывает обзор', (tester) async {
    await initializeDateFormatting('ru');
    tester.view.physicalSize = const Size(393 * 3, 852 * 3);
    tester.view.devicePixelRatio = 3;
    addTearDown(tester.view.reset);
    await tester.pumpWidget(ProviderScope(overrides: [sessionStoreProvider.overrideWithValue(MemorySessionStore())], child: const TransitLabApp()));
    await tester.pumpAndSettle();
    expect(find.text('Демо-пространство'), findsOneWidget);
    await tester.tap(find.text('Демо-пространство'));
    await tester.runAsync(() => Future<void>.delayed(const Duration(milliseconds: 300)));
    await tester.pumpAndSettle();
    expect(find.text('Город в движении'), findsOneWidget);
    expect(find.text('Рейсы'), findsWidgets);
  });
}
