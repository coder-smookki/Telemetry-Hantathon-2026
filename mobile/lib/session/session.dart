import 'dart:async';
import 'dart:convert';

import 'package:flutter/foundation.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_secure_storage/flutter_secure_storage.dart';
import 'package:shared_preferences/shared_preferences.dart';

import '../data/demo_repository.dart';
import '../data/models.dart';
import '../data/remote_repository.dart';
import '../data/transit_repository.dart';

/// Адрес сервера по умолчанию.
const defaultServerUrl = 'https://hack.lumnex.ru';

const _envKey = String.fromEnvironment('TL_API_KEY');
const _envBase = String.fromEnvironment('TL_API_BASE');

/// Сохранённый вход: адрес сервера и ключ либо демо-пространство с ролью.
class StoredSession {
  const StoredSession({this.baseUrl = defaultServerUrl, this.apiKey, this.demoRole});
  final String baseUrl;
  final String? apiKey;
  final String? demoRole;
  bool get isDemo => demoRole != null;
}

/// Хранилище входа: ключ - в защищённом хранилище, остальное - в настройках.
abstract interface class SessionStore {
  Future<StoredSession?> read();
  Future<void> write(StoredSession session);
  Future<void> clear();
}

/// Хранилище на flutter_secure_storage и shared_preferences.
class DeviceSessionStore implements SessionStore {
  static const _keyName = 'tl_api_key';
  static const _baseName = 'tl_base_url';
  static const _demoName = 'tl_demo_role';
  final _secure = const FlutterSecureStorage();

  @override
  Future<StoredSession?> read() async {
    final prefs = await SharedPreferences.getInstance();
    final base = prefs.getString(_baseName) ?? defaultServerUrl;
    final demo = prefs.getString(_demoName);
    if (demo != null) return StoredSession(baseUrl: base, demoRole: demo);
    final key = await _secure.read(key: _keyName);
    if (key == null || key.isEmpty) return null;
    return StoredSession(baseUrl: base, apiKey: key);
  }

  @override
  Future<void> write(StoredSession session) async {
    final prefs = await SharedPreferences.getInstance();
    await prefs.setString(_baseName, session.baseUrl);
    if (session.isDemo) {
      await prefs.setString(_demoName, session.demoRole!);
      await _secure.delete(key: _keyName);
    } else {
      await prefs.remove(_demoName);
      await _secure.write(key: _keyName, value: session.apiKey);
    }
  }

  @override
  Future<void> clear() async {
    final prefs = await SharedPreferences.getInstance();
    await prefs.remove(_demoName);
    await _secure.delete(key: _keyName);
  }
}

/// Хранилище в памяти для тестов.
class MemorySessionStore implements SessionStore {
  StoredSession? value;
  @override
  Future<StoredSession?> read() async => value;
  @override
  Future<void> write(StoredSession session) async => value = session;
  @override
  Future<void> clear() async => value = null;
}

/// Этап входа.
enum SessionStatus { restoring, signedOut, signingIn, signedIn }

/// Состояние входа: репозиторий, роль и права из /me.
class SessionState {
  const SessionState({required this.status, this.repository, this.me, this.baseUrl = defaultServerUrl, this.failure});
  final SessionStatus status;
  final TransitRepository? repository;
  final Me? me;
  final String baseUrl;
  final ApiFailure? failure;
  bool get isSignedIn => status == SessionStatus.signedIn && repository != null;
  bool get isDemo => repository?.isDemo ?? false;
  String get role => me?.role ?? '';
}

/// Хранилище входа; в тестах подменяется на MemorySessionStore.
final sessionStoreProvider = Provider<SessionStore>((ref) => DeviceSessionStore());

/// Управление входом и выходом.
class SessionController extends Notifier<SessionState> {
  @override
  SessionState build() {
    Future.microtask(_restore);
    return const SessionState(status: SessionStatus.restoring);
  }

  SessionStore get _store => ref.read(sessionStoreProvider);

  Future<void> _restore() async {
    if (kDebugMode && _envKey.isNotEmpty && _envBase.isNotEmpty) {
      await _open(RemoteRepository(baseUrl: _envBase, apiKey: _envKey), _envBase, persist: null);
      return;
    }
    StoredSession? saved;
    try {
      saved = await _store.read();
    } on Exception {
      saved = null;
    }
    if (saved == null) {
      state = const SessionState(status: SessionStatus.signedOut);
    } else if (saved.isDemo) {
      await _open(DemoRepository(role: saved.demoRole!), saved.baseUrl, persist: null);
    } else {
      await _open(RemoteRepository(baseUrl: saved.baseUrl, apiKey: saved.apiKey!), saved.baseUrl, persist: null);
    }
  }

  Future<bool> _open(TransitRepository repo, String baseUrl, {required StoredSession? persist}) async {
    state = SessionState(status: SessionStatus.signingIn, baseUrl: baseUrl);
    try {
      final me = await repo.me();
      if (persist != null) await _store.write(persist);
      state = SessionState(status: SessionStatus.signedIn, repository: repo, me: me, baseUrl: baseUrl);
      return true;
    } on ApiFailure catch (f) {
      state = SessionState(status: SessionStatus.signedOut, baseUrl: baseUrl, failure: f);
      return false;
    }
  }

  /// Вход по ключу доступа на сервере baseUrl.
  Future<bool> signInWithKey({required String baseUrl, required String apiKey}) {
    final base = baseUrl.trim().isEmpty ? defaultServerUrl : baseUrl.trim();
    final key = apiKey.trim();
    return _open(RemoteRepository(baseUrl: base, apiKey: key), base, persist: StoredSession(baseUrl: base, apiKey: key));
  }

  /// Вход в демо-пространство с ролью dispatcher, manager или engineer.
  Future<bool> signInDemo({String role = 'dispatcher'}) =>
      _open(DemoRepository(role: role), state.baseUrl, persist: StoredSession(baseUrl: state.baseUrl, demoRole: role));

  /// Выход: ключ удаляется с устройства.
  Future<void> signOut() async {
    try {
      await _store.clear();
    } on Exception {
      // Хранилище недоступно: состояние входа всё равно сбрасывается.
    }
    state = SessionState(status: SessionStatus.signedOut, baseUrl: state.baseUrl);
  }
}

/// Текущий вход.
final sessionProvider = NotifierProvider<SessionController, SessionState>(SessionController.new);

/// Роль и права текущего ключа.
final meProvider = Provider<Me?>((ref) => ref.watch(sessionProvider.select((s) => s.me)));

/// Человекочитаемое имя роли.
String roleLabel(String role) => switch (role) {
      'dispatcher' => 'Диспетчер',
      'manager' || 'viewer' => 'Руководитель',
      'engineer' => 'Инженер',
      'ingest' => 'Источник данных',
      _ => role,
    };

/// Сериализация Me для отладки без ключа.
String describeMe(Me me) => jsonEncode({'role': me.role, 'tenant': me.tenantId, 'permissions': me.permissions.toList()});
