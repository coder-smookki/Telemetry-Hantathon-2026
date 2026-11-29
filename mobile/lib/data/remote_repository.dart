import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:http/http.dart' as http;
import 'package:web_socket_channel/web_socket_channel.dart';

import 'models.dart';
import 'transit_repository.dart';

/// Репозиторий сервера Transit Lab: заголовок X-API-Key, тайм-ауты,
/// типизированные ошибки с идентификатором запроса.
class RemoteRepository implements TransitRepository {
  RemoteRepository({required String baseUrl, required String apiKey, http.Client? client, this.timeout = const Duration(seconds: 15)})
      : _base = baseUrl.endsWith('/') ? baseUrl.substring(0, baseUrl.length - 1) : baseUrl,
        _key = apiKey,
        _client = client ?? http.Client();

  final String _base;
  final String _key;
  final http.Client _client;

  /// Предельное время одного запроса.
  final Duration timeout;

  @override
  bool get isDemo => false;

  Map<String, String> get _headers => {'X-API-Key': _key, 'Accept': 'application/json'};

  Future<Object?> _send(String method, String path, {Object? body}) async {
    final uri = Uri.parse('$_base$path');
    http.Response res;
    try {
      final headers = {..._headers, if (body != null) 'Content-Type': 'application/json'};
      final f = method == 'POST' ? _client.post(uri, headers: headers, body: body == null ? null : jsonEncode(body)) : _client.get(uri, headers: headers);
      res = await f.timeout(timeout);
    } on TimeoutException {
      throw const ApiFailure(FailureKind.network, code: 'TIMEOUT');
    } on SocketException {
      throw const ApiFailure(FailureKind.network, code: 'NETWORK');
    } on http.ClientException {
      throw const ApiFailure(FailureKind.network, code: 'NETWORK');
    } on HandshakeException {
      throw const ApiFailure(FailureKind.network, code: 'TLS');
    }
    final requestId = res.headers['x-request-id'];
    final text = utf8.decode(res.bodyBytes);
    if (res.statusCode >= 200 && res.statusCode < 300) {
      if (text.trim().isEmpty) return null;
      try {
        return jsonDecode(text);
      } on FormatException {
        throw ApiFailure(FailureKind.server, statusCode: res.statusCode, code: 'BAD_JSON', requestId: requestId);
      }
    }
    String? code;
    String? message;
    String? bodyRequestId;
    try {
      final b = jsonDecode(text);
      if (b is Map) {
        code = b['code']?.toString();
        message = b['message']?.toString();
        bodyRequestId = b['request_id']?.toString();
      }
    } on FormatException {
      code = null;
    }
    final kind = switch (res.statusCode) {
      401 => FailureKind.unauthorized,
      403 => FailureKind.forbidden,
      404 || 405 || 501 => FailureKind.notAvailable,
      409 || 412 => FailureKind.conflict,
      400 || 422 => FailureKind.badRequest,
      _ => FailureKind.server,
    };
    throw ApiFailure(kind, statusCode: res.statusCode, code: code ?? 'HTTP_${res.statusCode}', message: message, requestId: requestId ?? bodyRequestId);
  }

  Future<Map<String, dynamic>> _getMap(String path) async {
    final v = await _send('GET', path);
    if (v is Map) return v.cast<String, dynamic>();
    throw const ApiFailure(FailureKind.server, code: 'BAD_SHAPE');
  }

  String _e(String s) => Uri.encodeComponent(s);

  @override
  Future<Me> me() async => Me.fromJson(await _getMap('/api/v1/me'));

  /// Сколько страниц рейсов догружать по next_cursor, когда курсор не задан.
  static const _maxTripPages = 10;

  /// Без курсора - все рейсы по фильтру: страницы по limit догружаются по next_cursor (не больше _maxTripPages).
  @override
  Future<TripPage> trips({Map<String, String> filter = const {}, String? cursor, int limit = 1000}) async {
    Future<TripPage> page(String? c) {
      final q = {...filter, 'limit': '$limit', 'cursor': ?c};
      return _getMap('/api/v1/trips?${Uri(queryParameters: q).query}').then(TripPage.fromJson);
    }

    if (cursor != null) return page(cursor);
    final items = <TripListItem>[];
    String? next;
    for (var i = 0; i < _maxTripPages; i++) {
      final p = await page(next);
      items.addAll(p.items);
      next = p.nextCursor;
      if (next == null || p.items.isEmpty) break;
    }
    return TripPage(items, next);
  }

  @override
  Future<TripDetail> trip(String tripId) async => TripDetail.fromJson(await _getMap('/api/v1/trips/${_e(tripId)}'));

  @override
  Future<RevisionList> revisions(String tripId) async => RevisionList.fromJson(await _getMap('/api/v1/trips/${_e(tripId)}/revisions'));

  @override
  Future<VehicleList> vehicles() async => VehicleList.fromJson(await _getMap('/api/v1/vehicles'));

  @override
  Future<DaySummary> summary(String date) async => DaySummary.fromJson(await _getMap('/api/v1/summary?date=${_e(date)}'));

  @override
  Future<ZoneList> zones() async => ZoneList.fromJson(await _getMap('/api/v1/zones'));

  @override
  Future<AuditPage> audit({String? cursor}) async => AuditPage.fromJson(await _getMap('/api/v1/audit${cursor == null ? '' : '?cursor=${_e(cursor)}'}'));

  @override
  Future<RoutePattern> pattern(String patternId) async => RoutePattern.fromJson(await _getMap('/api/v1/patterns/${_e(patternId)}'));

  @override
  Future<List<Map<String, dynamic>>> events() async => _items(await _getMap('/api/v1/events'));

  @override
  Future<Map<String, dynamic>> policy() => _getMap('/api/v1/policy');

  @override
  Future<List<Map<String, dynamic>>> track(String tripId) async => _items(await _getMap('/api/v1/trips/${_e(tripId)}/track'));

  List<Map<String, dynamic>> _items(Map<String, dynamic> m) => m['items'] is List ? (m['items'] as List).whereType<Map>().map((e) => e.cast<String, dynamic>()).toList() : const [];

  @override
  Future<TripDetail> decide(String tripId, {required Tri result, required String reason}) async {
    final v = await _send('POST', '/api/v1/trips/${_e(tripId)}/decision', body: {'result': result.wire, 'reason': reason});
    if (v is Map) return TripDetail.fromJson(v.cast<String, dynamic>());
    return trip(tripId);
  }

  @override
  Future<RecomputeResult> recompute(String tripId) async {
    final v = await _send('POST', '/api/v1/trips/${_e(tripId)}/recompute');
    return RecomputeResult.fromJson(v is Map ? v.cast<String, dynamic>() : const {});
  }

  @override
  Stream<Map<String, dynamic>> liveStream() {
    final wsBase = _base.replaceFirst(RegExp('^http'), 'ws');
    final uri = Uri.parse('$wsBase/api/v1/ws').replace(queryParameters: {'api_key': _key});
    final channel = WebSocketChannel.connect(uri);
    return channel.stream
        .map((e) {
          try {
            final v = jsonDecode(e is String ? e : utf8.decode(e as List<int>));
            return v is Map ? v.cast<String, dynamic>() : null;
          } on FormatException {
            return null;
          }
        })
        .where((e) => e != null)
        .cast<Map<String, dynamic>>();
  }
}
