import 'package:flutter/material.dart';

import '../../data/labels.dart';
import '../../theme/tokens.dart';
import '../../widgets/app_scaffold.dart';
import '../../widgets/components.dart';

/// Событий нет (макет M36): пустая очередь с перечнем активных фильтров
/// и кнопкой «Сбросить фильтры»; без фильтров - спокойное пустое состояние.
class NoEventsView extends StatelessWidget {
  const NoEventsView({super.key, required this.filters, required this.onReset, this.loadedAt, this.inWorkTab = false});

  /// Подписи активных фильтров («Маршрут 12», «Только нарушения»).
  final List<String> filters;
  final VoidCallback onReset;
  final DateTime? loadedAt;

  /// true, если пуста вкладка «В работе».
  final bool inWorkTab;

  @override
  Widget build(BuildContext context) {
    final at = 'Данные на ${fmtTime(loadedAt ?? DateTime.now())}';
    final hasFilters = filters.isNotEmpty;
    final String title;
    final String text;
    if (hasFilters) {
      title = 'Ничего не найдено';
      text = '$at · начатые рейсы за день. Активные фильтры: ${filters.map((f) => '«$f»').join(', ')}.';
    } else if (inWorkTab) {
      title = 'В работе ничего нет';
      text = 'Удерживайте событие во вкладке «Новые», чтобы взять его в работу.';
    } else {
      title = 'Новых событий нет';
      text = '$at. По начатым рейсам нет нарушений и сбоев данных.';
    }
    return AppCard(
      padding: const EdgeInsets.all(20),
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        hasFilters ? const Icon(Icons.filter_alt_outlined, size: 32, color: AppColors.text) : const AppIcon('icon-circle-check-24', size: 32, color: AppColors.text),
        const SizedBox(height: 16),
        Text(title, style: AppText.title),
        const SizedBox(height: 8),
        Text(text, style: AppText.body.copyWith(color: AppColors.text2)),
        if (hasFilters) ...[
          const SizedBox(height: 20),
          SizedBox(width: double.infinity, child: PrimaryButton(label: 'Сбросить фильтры', onPressed: onReset)),
        ],
      ]),
    );
  }
}
