import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../data/transit_repository.dart';
import '../../session/session.dart';
import '../../theme/tokens.dart';
import '../../widgets/app_scaffold.dart';
import '../../widgets/components.dart';
import 'auth_more_common.dart';

/// Вход (макет M33, /sign-in): ключ доступа, адрес сервера в «Дополнительно» и демо-пространство с выбором роли.
class SignInScreen extends ConsumerStatefulWidget {
  const SignInScreen({super.key});
  @override
  ConsumerState<SignInScreen> createState() => _SignInScreenState();
}

/// Что сейчас запущено: вход по ключу или демо.
enum _Pending { none, key, demo }

class _SignInScreenState extends ConsumerState<SignInScreen> {
  final _key = TextEditingController();
  final _url = TextEditingController(text: defaultServerUrl);
  final _keyFocus = FocusNode();
  bool _obscure = true;
  bool _advanced = false;
  String? _localError;
  _Pending _pending = _Pending.none;

  @override
  void initState() {
    super.initState();
    final base = ref.read(sessionProvider).baseUrl;
    if (base.isNotEmpty) _url.text = base;
    _advanced = base.isNotEmpty && base != defaultServerUrl;
  }

  @override
  void dispose() {
    _key.dispose();
    _url.dispose();
    _keyFocus.dispose();
    super.dispose();
  }

  Future<void> _signIn() async {
    FocusScope.of(context).unfocus();
    if (_key.text.trim().isEmpty) {
      setState(() => _localError = 'Введите ключ доступа. Его выдаёт администратор вашей организации.');
      _keyFocus.requestFocus();
      return;
    }
    final url = _url.text.trim();
    if (url.isNotEmpty && !(url.startsWith('https://') || url.startsWith('http://'))) {
      setState(() {
        _advanced = true;
        _localError = 'Адрес сервера должен начинаться с https://';
      });
      return;
    }
    setState(() {
      _localError = null;
      _pending = _Pending.key;
    });
    final ok = await ref.read(sessionProvider.notifier).signInWithKey(baseUrl: url, apiKey: _key.text);
    if (!mounted) return;
    setState(() {
      _pending = _Pending.none;
      final kind = ref.read(sessionProvider).failure?.kind;
      if (!ok && (kind == FailureKind.network || kind == FailureKind.notAvailable)) _advanced = true;
    });
  }

  Future<void> _openDemo() async {
    FocusScope.of(context).unfocus();
    final role = await pickDemoRole(context);
    if (role == null || !mounted) return;
    setState(() {
      _localError = null;
      _pending = _Pending.demo;
    });
    await ref.read(sessionProvider.notifier).signInDemo(role: role);
    if (mounted) setState(() => _pending = _Pending.none);
  }

  /// Понятный текст ошибки входа.
  String _failureText(ApiFailure f) => switch (f.kind) {
        FailureKind.unauthorized => 'Ключ не подошёл. Проверьте, что он скопирован полностью, и попробуйте снова.',
        FailureKind.forbidden => 'Ключ принят, но не даёт доступа к приложению. Обратитесь к администратору.',
        FailureKind.network => 'Нет связи с сервером. Проверьте интернет и адрес сервера в разделе «Дополнительно».',
        FailureKind.notAvailable => 'По этому адресу нет сервера Transit lab. Проверьте адрес в разделе «Дополнительно».',
        FailureKind.server => 'Сервер не ответил. Повторите попытку через минуту.',
        _ => '${f.title}. ${f.hint}',
      };

  @override
  Widget build(BuildContext context) {
    final session = ref.watch(sessionProvider);
    final busy = session.status == SessionStatus.signingIn || _pending != _Pending.none;
    final failure = session.failure;
    final error = _localError ?? (failure == null ? null : _failureText(failure));
    return Scaffold(
      backgroundColor: Colors.transparent,
      body: GlowBackground(
        child: SafeArea(
          child: ContentWidth(
            child: ListView(
              keyboardDismissBehavior: ScrollViewKeyboardDismissBehavior.onDrag,
              padding: const EdgeInsets.fromLTRB(AppSpacing.gutter, 8, AppSpacing.gutter, 32),
              children: [
                const Padding(padding: EdgeInsets.symmetric(vertical: 12), child: Align(alignment: Alignment.centerLeft, child: TransitLogo())),
                const SizedBox(height: 20),
                const Text('Вход в Transit lab', style: AppText.display),
                const SizedBox(height: AppSpacing.section),
                AppCard(
                  padding: const EdgeInsets.fromLTRB(20, 22, 20, 20),
                  child: AutofillGroup(
                    child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
                      const Text('Движение под контролем', style: AppText.title),
                      const SizedBox(height: 10),
                      const Text('Войдите по ключу доступа вашей организации. Ключ выдаёт администратор.', style: AppText.body),
                      const SizedBox(height: 18),
                      Text('Ключ доступа', style: AppText.bodyStrong.copyWith(fontSize: 14)),
                      const SizedBox(height: 8),
                      TextField(
                        controller: _key,
                        focusNode: _keyFocus,
                        obscureText: _obscure,
                        autocorrect: false,
                        enableSuggestions: false,
                        enabled: !busy,
                        keyboardType: TextInputType.visiblePassword,
                        textInputAction: TextInputAction.go,
                        autofillHints: const [AutofillHints.password],
                        onChanged: (_) {
                          if (_localError != null) setState(() => _localError = null);
                        },
                        onSubmitted: (_) => _signIn(),
                        decoration: InputDecoration(
                          hintText: 'Вставьте ключ',
                          suffixIcon: IconButton(
                            tooltip: _obscure ? 'Показать ключ' : 'Скрыть ключ',
                            onPressed: () => setState(() => _obscure = !_obscure),
                            icon: Icon(_obscure ? Icons.visibility_outlined : Icons.visibility_off_outlined, color: AppColors.text2),
                          ),
                        ),
                      ),
                      if (error != null) ...[const SizedBox(height: 12), _ErrorBox(text: error)],
                      const SizedBox(height: 16),
                      PrimaryButton(label: 'Войти', busy: _pending == _Pending.key || (busy && _pending == _Pending.none), onPressed: busy ? null : _signIn),
                      const SizedBox(height: 6),
                      _AdvancedToggle(open: _advanced, onTap: () => setState(() => _advanced = !_advanced)),
                      AnimatedSize(
                        duration: const Duration(milliseconds: 200),
                        alignment: Alignment.topCenter,
                        child: !_advanced
                            ? const SizedBox(width: double.infinity)
                            : Padding(
                                padding: const EdgeInsets.only(top: 4, bottom: 4),
                                child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
                                  Text('Адрес сервера', style: AppText.bodyStrong.copyWith(fontSize: 14)),
                                  const SizedBox(height: 8),
                                  TextField(
                                    controller: _url,
                                    enabled: !busy,
                                    keyboardType: TextInputType.url,
                                    autocorrect: false,
                                    enableSuggestions: false,
                                    textInputAction: TextInputAction.done,
                                    decoration: InputDecoration(
                                      hintText: defaultServerUrl,
                                      suffixIcon: _url.text == defaultServerUrl
                                          ? null
                                          : IconButton(
                                              tooltip: 'Вернуть адрес по умолчанию',
                                              onPressed: () => setState(() => _url.text = defaultServerUrl),
                                              icon: const AppIcon('icon-refresh', size: 18, color: AppColors.text2),
                                            ),
                                    ),
                                    onChanged: (_) => setState(() {}),
                                  ),
                                  const SizedBox(height: 6),
                                  const Text('По умолчанию $defaultServerUrl', style: AppText.small),
                                ]),
                              ),
                      ),
                      const SizedBox(height: 10),
                      const Text('Роль и доступ определяет сервер организации.', style: AppText.caption),
                    ]),
                  ),
                ),
                const SizedBox(height: AppSpacing.section),
                SizedBox(
                  width: double.infinity,
                  child: _pending == _Pending.demo
                      ? const OutlinedButton(onPressed: null, child: SizedBox(width: 22, height: 22, child: CircularProgressIndicator(strokeWidth: 2.4, color: AppColors.text)))
                      : SecondaryButton(label: 'Открыть демо-пространство', onPressed: busy ? null : _openDemo),
                ),
                const SizedBox(height: 10),
                const Text('Демо работает без ключа и сети: диспетчер, руководитель или инженер данных.', style: AppText.small, textAlign: TextAlign.center),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

/// Раскрытие раздела «Дополнительно».
class _AdvancedToggle extends StatelessWidget {
  const _AdvancedToggle({required this.open, required this.onTap});
  final bool open;
  final VoidCallback onTap;
  @override
  Widget build(BuildContext context) => Semantics(
        button: true,
        expanded: open,
        child: InkWell(
          onTap: onTap,
          borderRadius: BorderRadius.circular(AppRadii.small),
          child: Padding(
            padding: const EdgeInsets.symmetric(vertical: 12),
            child: Row(children: [
              const Expanded(child: Text('Дополнительно', style: AppText.bodyStrong)),
              AnimatedRotation(turns: open ? 0.5 : 0, duration: const Duration(milliseconds: 200), child: const AppIcon('icon-chevron-down', size: 20, color: AppColors.text)),
            ]),
          ),
        ),
      );
}

/// Плашка ошибки входа.
class _ErrorBox extends StatelessWidget {
  const _ErrorBox({required this.text});
  final String text;
  @override
  Widget build(BuildContext context) => Semantics(
        liveRegion: true,
        child: Container(
          padding: const EdgeInsets.all(12),
          decoration: BoxDecoration(color: AppColors.noticeDanger, borderRadius: BorderRadius.circular(AppRadii.small)),
          child: Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
            const AppIcon('icon-circle-alert', size: 20, color: AppColors.fail),
            const SizedBox(width: 8),
            Expanded(child: Text(text, style: AppText.caption.copyWith(color: AppColors.text))),
          ]),
        ),
      );
}
