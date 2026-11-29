import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../../data/labels.dart';
import '../../data/transit_repository.dart';
import '../../theme/tokens.dart';
import '../../widgets/app_scaffold.dart';
import '../../widgets/components.dart';
import '../../widgets/state_views.dart';

/// Не удалось загрузить (макет M37): причина, код ответа, код запроса с копированием и «Повторить».
/// Нет доступа и неподдерживаемый раздел показываются как в ErrorView.
class LoadFailedView extends StatelessWidget {
  const LoadFailedView({super.key, this.error, this.title, this.onRetry, this.savedAt});

  /// Заголовок экрана-хозяина для этого состояния.
  static const pageTitle = 'Не удалось загрузить';

  /// Ошибка загрузки; ApiFailure даёт код ответа и код запроса.
  final Object? error;

  /// Что не загрузилось, например «Рейс 10:00 · A027 не загрузился».
  final String? title;
  final VoidCallback? onRetry;

  /// Время сохранённых данных, если экран показывает их вместо свежих.
  final DateTime? savedAt;

  @override
  Widget build(BuildContext context) {
    final f = error is ApiFailure ? error as ApiFailure : const ApiFailure(FailureKind.server);
    if (f.kind == FailureKind.forbidden || f.kind == FailureKind.notAvailable) return ErrorView(error: f, onRetry: onRetry);
    final code = f.statusCode == null ? '' : ' (${f.statusCode})';
    final saved = savedAt == null ? '' : ' Показаны сохранённые данные на ${fmtTime(savedAt)}.';
    return AppCard(
      padding: const EdgeInsets.all(20),
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        const AppIcon('icon-circle-alert-24', size: 28, color: AppColors.text),
        const SizedBox(height: 14),
        Text(title ?? 'Данные не загрузились', style: AppText.title),
        const SizedBox(height: 8),
        Text('${f.title}$code. ${f.hint}$saved', style: AppText.caption),
        if (f.requestId != null)
          Padding(
            padding: const EdgeInsets.only(top: 6),
            child: Wrap(crossAxisAlignment: WrapCrossAlignment.center, spacing: 4, children: [
              SelectableText('Код запроса ${f.requestId}', style: AppText.caption),
              TextButton(
                style: TextButton.styleFrom(padding: const EdgeInsets.symmetric(horizontal: 6), minimumSize: const Size(44, 36), foregroundColor: AppColors.text),
                onPressed: () async {
                  await Clipboard.setData(ClipboardData(text: f.requestId!));
                  if (!context.mounted) return;
                  ScaffoldMessenger.of(context).showSnackBar(const SnackBar(content: Text('Код запроса скопирован')));
                },
                child: Text('Скопировать', style: AppText.caption.copyWith(color: AppColors.text, decoration: TextDecoration.underline)),
              ),
            ]),
          ),
        if (onRetry != null) ...[
          const SizedBox(height: 18),
          PrimaryButton(label: 'Повторить', icon: 'icon-refresh', onPressed: onRetry),
        ],
      ]),
    );
  }
}
