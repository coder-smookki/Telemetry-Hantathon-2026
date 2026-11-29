import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../data/transit_repository.dart';
import '../theme/tokens.dart';
import 'app_scaffold.dart';
import 'components.dart';

/// Скелет загрузки: серые скруглённые блоки.
class LoadingSkeleton extends StatelessWidget {
  const LoadingSkeleton({super.key, this.blocks = const [120, 64, 64, 200]});
  final List<double> blocks;
  @override
  Widget build(BuildContext context) => Semantics(
        label: 'Загрузка',
        child: Column(children: [
          for (final h in blocks) Container(height: h, margin: const EdgeInsets.only(bottom: 12), decoration: BoxDecoration(color: AppColors.subtle, borderRadius: BorderRadius.circular(AppRadii.card))),
        ]),
      );
}

/// Пустое состояние с иконкой, заголовком и пояснением.
class EmptyView extends StatelessWidget {
  const EmptyView({super.key, required this.title, this.message, this.icon = 'icon-circle-check-24', this.action});
  final String title;
  final String? message;
  final String icon;
  final Widget? action;
  @override
  Widget build(BuildContext context) => AppCard(
        padding: const EdgeInsets.all(24),
        child: Column(children: [
          AppIcon(icon, size: 36, color: AppColors.text2),
          const SizedBox(height: 12),
          Text(title, style: AppText.subtitle, textAlign: TextAlign.center),
          if (message != null) Padding(padding: const EdgeInsets.only(top: 6), child: Text(message!, style: AppText.caption, textAlign: TextAlign.center)),
          if (action != null) Padding(padding: const EdgeInsets.only(top: 16), child: action),
        ]),
      );
}

/// Ошибка с повтором и идентификатором запроса.
class ErrorView extends StatelessWidget {
  const ErrorView({super.key, required this.error, this.onRetry});
  final Object error;
  final VoidCallback? onRetry;
  @override
  Widget build(BuildContext context) {
    final f = error is ApiFailure ? error as ApiFailure : const ApiFailure(FailureKind.server);
    if (f.kind == FailureKind.forbidden) return const NoAccessView();
    if (f.kind == FailureKind.notAvailable) {
      return EmptyView(title: f.title, message: f.hint, icon: 'icon-clock-24');
    }
    return AppCard(
      padding: const EdgeInsets.all(24),
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        const AppIcon('icon-wifi-off', size: 32, color: AppColors.fail),
        const SizedBox(height: 12),
        Text(f.title, style: AppText.subtitle),
        Padding(padding: const EdgeInsets.only(top: 6), child: Text(f.hint, style: AppText.caption)),
        if (f.requestId != null) Padding(padding: const EdgeInsets.only(top: 8), child: SelectableText('Код запроса: ${f.requestId}', style: AppText.small)),
        if (onRetry != null) Padding(padding: const EdgeInsets.only(top: 16), child: PrimaryButton(label: 'Повторить', icon: 'icon-refresh', onPressed: onRetry)),
      ]),
    );
  }
}

/// Нет доступа для роли.
class NoAccessView extends StatelessWidget {
  const NoAccessView({super.key, this.message = 'Раздел закрыт для вашей роли. Обратитесь к руководителю.'});
  final String message;
  @override
  Widget build(BuildContext context) => EmptyView(title: 'Нет доступа', message: message, icon: 'icon-shield-check');
}

/// Баннер устаревших данных.
class StaleBanner extends StatelessWidget {
  const StaleBanner({super.key, required this.message, this.onRefresh});
  final String message;
  final VoidCallback? onRefresh;
  @override
  Widget build(BuildContext context) => Container(
        padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 12),
        decoration: BoxDecoration(color: AppColors.staleBg, borderRadius: BorderRadius.circular(AppRadii.base)),
        child: Row(children: [
          const AppIcon('icon-clock', size: 20, color: AppColors.text2),
          const SizedBox(width: 10),
          Expanded(child: Text(message, style: AppText.caption.copyWith(color: AppColors.text))),
          if (onRefresh != null) IconButton(onPressed: onRefresh, tooltip: 'Обновить', icon: const AppIcon('icon-refresh', size: 20)),
        ]),
      );
}

/// Отрисовка AsyncValue: скелет, ошибка с повтором или данные.
class AsyncBody<T> extends StatelessWidget {
  const AsyncBody({super.key, required this.value, required this.data, this.onRetry, this.loading});
  final AsyncValue<T> value;
  final Widget Function(T data) data;
  final VoidCallback? onRetry;
  final Widget? loading;
  @override
  Widget build(BuildContext context) => value.when(
        data: data,
        loading: () => loading ?? const LoadingSkeleton(),
        error: (e, _) => ErrorView(error: e, onRetry: onRetry),
      );
}
