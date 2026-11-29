import 'dart:io';

import 'package:flutter_driver/flutter_driver.dart';

/// Съёмка экранов на симуляторе или эмуляторе.
///
/// Переменные окружения: TL_SHOT_DEVICE - udid симулятора или серийный номер
/// эмулятора, TL_SHOT_KIND - ios или android, TL_SHOT_DIR - папка для PNG,
/// TL_SHOT_MODE - demo (все экраны демо-пространства) или live (обзор,
/// рейсы и карточка рейса на сервере, без решений и пересчётов).
Future<void> main() async {
  final env = Platform.environment;
  final device = env['TL_SHOT_DEVICE']!;
  final kind = env['TL_SHOT_KIND'] ?? 'ios';
  final mode = env['TL_SHOT_MODE'] ?? 'demo';
  final dir = Directory(env['TL_SHOT_DIR']!)..createSync(recursive: true);
  final driver = await FlutterDriver.connect();
  await driver.runUnsynchronized(() => _run(driver, device: device, kind: kind, mode: mode, dir: dir));
  await driver.close();
}

Future<void> _run(FlutterDriver driver, {required String device, required String kind, required String mode, required Directory dir}) async {

  Future<void> pause(int ms) => Future<void>.delayed(Duration(milliseconds: ms));

  Future<void> shot(String name) async {
    final path = '${dir.path}/$name.png';
    if (kind == 'ios') {
      // simctl не может писать на внешний диск, поэтому снимок идёт через временный файл.
      final tmp = '${Directory.systemTemp.path}/tl_shot_$name.png';
      final r = await Process.run('xcrun', ['simctl', 'io', device, 'screenshot', tmp]);
      if (r.exitCode != 0) stdout.writeln('screenshot failed: ${r.stderr}');
      await File(tmp).copy(path);
      await File(tmp).delete();
    } else {
      final r = await Process.run('adb', ['-s', device, 'exec-out', 'screencap', '-p'], stdoutEncoding: null);
      await File(path).writeAsBytes(r.stdout as List<int>);
    }
    stdout.writeln('shot $name');
  }

  Future<void> go(String route, String name, {int ms = 2500}) async {
    await driver.requestData('go:$route');
    await pause(ms);
    await shot(name);
  }

  Future<void> waitState(String want) async {
    for (var i = 0; i < 60; i++) {
      if (await driver.requestData('state') == want) return;
      await pause(500);
    }
    stdout.writeln('state $want not reached');
  }

  if (mode == 'live') {
    await waitState('signedIn');
    await go('/overview', 'live-overview', ms: 8000);
    await go('/trips', 'live-trips', ms: 6000);
    stdout.writeln('first-trip ${await driver.requestData('first-trip')}');
    await pause(7000);
    await shot('live-trip');
    return;
  }

  await pause(1500);
  if (await driver.requestData('state') == 'signedIn') await driver.requestData('signout');
  await waitState('signedOut');
  await pause(2000);
  await shot('sign-in');
  try {
    await driver.tap(find.descendant(of: find.byType('SignInScreen'), matching: find.byType('TextField'), firstMatchOnly: true), timeout: const Duration(seconds: 5));
    await pause(2000);
    await shot('sign-in-keyboard');
  } on Object catch (e) {
    stdout.writeln('keyboard step failed: $e');
  }
  await driver.requestData('unfocus');
  await pause(800);
  stdout.writeln('demo ${await driver.requestData('demo')}');
  await waitState('signedIn');
  await pause(4000);
  await shot('overview');
  const trip = '/trips/5402-01R';
  await go('/park', 'park');
  await go('/reports', 'reports');
  await go('/reports/progress', 'report-progress');
  await go('/trips', 'trips');
  await go(trip, 'trip', ms: 3500);
  await go('$trip/stops', 'stops');
  await go('$trip/check', 'check', ms: 3000);
  await go('$trip/evidence/0', 'evidence-1', ms: 3000);
  await go('$trip/replay', 'replay', ms: 3000);
  await go('$trip/gnss-gap', 'gnss-gap', ms: 3000);
  await go('$trip/decision', 'decision');
  await go('$trip/decision/saved', 'decision-saved');
  await go('/events', 'events');
  await go('/more', 'more');
  await go('/profile', 'profile');
  await go('/notifications', 'notifications');
  await go('/rules', 'rules');
  await go('/audit', 'audit');
  await go('/no-access', 'no-access');
}
