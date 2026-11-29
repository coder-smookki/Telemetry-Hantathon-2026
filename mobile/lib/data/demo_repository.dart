import 'dart:convert';

import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';

import 'models.dart';
import 'transit_repository.dart';

/// Демо-пространство: ответы в формате сервера из assets/demo без ключа (парк Ханты-Мансийска, маршруты ХМ1, ХМ-А и ХМ-Б по данным OpenStreetMap).
/// Ручные решения хранятся в памяти до выхода.
class DemoRepository implements TransitRepository {
  DemoRepository({this.role = 'dispatcher', AssetBundle? bundle}) : _bundle = bundle ?? rootBundle;

  /// Роль демо-ключа: dispatcher, manager или engineer.
  final String role;
  final AssetBundle _bundle;
  final Map<String, TripDetail> _decided = {};

  /// Дата сводки демо-данных.
  static const summaryDate = '2026-11-29';

  @override
  bool get isDemo => true;

  Future<Map<String, dynamic>> _load(String path) async {
    try {
      final text = await _bundle.loadString('assets/demo/$path');
      final v = jsonDecode(text);
      return v is Map ? v.cast<String, dynamic>() : const {};
    } on FlutterError {
      throw const ApiFailure(FailureKind.notAvailable, statusCode: 404, code: 'DEMO_NOT_FOUND');
    }
  }

  @override
  Future<Me> me() async => Me.fromJson(await _load('me-$role.json'));

  @override
  Future<TripPage> trips({Map<String, String> filter = const {}, String? cursor, int limit = 200}) async {
    final page = TripPage.fromJson(await _load('trips.json'));
    final items = page.items.map((t) => _decided[t.tripId]?.summary ?? t).where((t) {
      bool ok(String key, String value) => !filter.containsKey(key) || filter[key]!.split(',').contains(value);
      final life = switch (t.lifecycle) { Lifecycle.scheduled => 'SCHEDULED', Lifecycle.inProgress => 'IN_PROGRESS', Lifecycle.finished => 'FINISHED' };
      final status = t.status == VerdictStatus.finalStatus ? 'FINAL' : 'PROVISIONAL';
      return ok('lifecycle', life) && ok('result', t.result.wire) && ok('status', status);
    }).toList();
    return TripPage(items, null);
  }

  @override
  Future<TripDetail> trip(String tripId) async {
    final decided = _decided[tripId];
    if (decided != null) return decided;
    try {
      return TripDetail.fromJson(await _load('trips/$tripId.json'));
    } on ApiFailure {
      throw const ApiFailure(FailureKind.notAvailable, statusCode: 404, code: 'TRIP_NOT_FOUND');
    }
  }

  @override
  Future<RevisionList> revisions(String tripId) async => RevisionList.fromJson(await _load('trips/$tripId.revisions.json'));

  @override
  Future<VehicleList> vehicles() async => VehicleList.fromJson(await _load('vehicles.json'));

  @override
  Future<DaySummary> summary(String date) async => DaySummary.fromJson(await _load('summary-$summaryDate.json'));

  @override
  Future<ZoneList> zones() async => ZoneList.fromJson(await _load('zones.json'));

  @override
  Future<AuditPage> audit({String? cursor}) async => AuditPage.fromJson(await _load('audit.json'));

  @override
  Future<RoutePattern> pattern(String patternId) async => RoutePattern.fromJson(await _load('patterns/$patternId.json'));

  @override
  Future<List<Map<String, dynamic>>> events() async => _items(await _load('events.json'));

  @override
  Future<Map<String, dynamic>> policy() => _load('policy.json');

  @override
  Future<List<Map<String, dynamic>>> track(String tripId) async => _items(await _load('trips/$tripId.track.json'));

  /// Элементы списка items ответа.
  static List<Map<String, dynamic>> _items(Map<String, dynamic> j) => [
        for (final e in j['items'] is List ? j['items'] as List : const [])
          if (e is Map) e.cast<String, dynamic>(),
      ];

  @override
  Future<TripDetail> decide(String tripId, {required Tri result, required String reason}) async {
    if (role != 'dispatcher') throw const ApiFailure(FailureKind.forbidden, statusCode: 403, code: 'FORBIDDEN');
    final raw = await _load('trips/$tripId.json');
    final verdict = Map<String, dynamic>.from(raw['verdict'] as Map? ?? const {});
    final rev = (verdict['revision'] as num? ?? 0).toInt() + 1;
    final label = result == Tri.pass ? 'ручной зачёт' : 'ручной незачёт';
    verdict
      ..['auto_result'] = verdict['result']
      ..['result'] = result.wire
      ..['revision'] = rev
      ..['supersedes'] = rev - 1
      ..['change_reason'] = '$label: $reason'
      ..['manual'] = {'trip_id': tripId, 'tenant_id': 'default', 'result': result.wire, 'reason': reason, 'decided_by': 'dispatcher', 'decided_at': DateTime.now().toUtc().toIso8601String()};
    final updated = {...raw, 'result': result.wire, 'revision': rev, 'verdict': verdict};
    return _decided[tripId] = TripDetail.fromJson(updated);
  }

  @override
  Future<RecomputeResult> recompute(String tripId) async {
    if (role != 'engineer') throw const ApiFailure(FailureKind.forbidden, statusCode: 403, code: 'FORBIDDEN');
    return RecomputeResult(false, await trip(tripId));
  }

  @override
  Stream<Map<String, dynamic>> liveStream() => const Stream.empty();
}
