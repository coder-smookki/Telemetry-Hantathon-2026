import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:intl/intl.dart';

import '../../data/labels.dart';
import '../../theme/tokens.dart';
import '../../widgets/app_scaffold.dart';
import '../../widgets/components.dart';
import 'overview_logic.dart';
import 'reports_data.dart';

/// Отчёты (макет M17, /reports): кнопка «Создать отчёт» и готовые выгрузки.
/// В API нет метода отчётов, поэтому CSV рейсов и решений собирается на устройстве,
/// а PDF-форматы показаны как недоступные.
class ReportsScreen extends ConsumerWidget {
  const ReportsScreen({super.key});

  Future<void> _create(BuildContext context) async {
    final kind = await showModalBottomSheet<ReportKind>(
      useRootNavigator: true,
      context: context,
      showDragHandle: true,
      isScrollControlled: true,
      backgroundColor: AppColors.surface,
      builder: (ctx) => SafeArea(
        child: ListView(
          shrinkWrap: true,
          padding: const EdgeInsets.fromLTRB(20, 0, 20, 16),
          children: [
            Text('Новый отчёт', style: AppText.title),
            const SizedBox(height: 4),
            Text('CSV собирается на этом устройстве из рейсов и решений.', style: AppText.caption),
            const SizedBox(height: 8),
            for (final k in ReportKind.values)
              ListRowTile(title: '${k.title} · CSV', subtitle: k == ReportKind.trips ? 'Все рейсы дня с итогами и ручными решениями' : 'Рейсы с незачётом и коды причин', icon: 'icon-file-text', onTap: () => Navigator.of(ctx).pop(k)),
            const ListRowTile(title: 'Работа парка · PDF', subtitle: 'Недоступно: на сервере нет метода отчётов', icon: 'icon-file-text', iconColor: AppColors.text3, showChevron: false),
          ],
        ),
      ),
    );
    if (kind != null && context.mounted) context.push('/reports/progress?kind=${kind.wire}');
  }

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final entries = ref.watch(reportsStoreProvider);
    final now = DateTime.now();
    return AppPage(
      title: 'Отчёты',
      showBack: true,
      children: [
        PrimaryButton(label: 'Создать отчёт', onPressed: () => _create(context)),
        const SizedBox(height: AppSpacing.section),
        AppCard(
          child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
            Text('Готовые выгрузки', style: AppText.title),
            const SizedBox(height: 4),
            if (entries.isEmpty)
              Padding(
                padding: const EdgeInsets.symmetric(vertical: 12),
                child: Text('Выгрузок пока нет. Нажмите «Создать отчёт» - CSV рейсов и решений соберётся на устройстве.', style: AppText.caption),
              ),
            for (final e in entries) ...[
              ListRowTile(
                title: '${e.kind.title} · ${DateFormat('dd.MM').format(networkTime(e.createdAt))}',
                subtitle: 'CSV · готов · ${fmtTime(e.createdAt)} · ${e.rows} ${plural(e.rows, 'строка', 'строки', 'строк')}',
                icon: 'icon-file-text',
                onTap: () => context.push('/reports/progress?id=${Uri.encodeQueryComponent(e.id)}'),
              ),
              const Divider(color: AppColors.divider, height: 1),
            ],
            const ListRowTile(title: 'Работа парка · PDF', subtitle: 'Недоступно: на сервере нет метода отчётов', icon: 'icon-file-text', iconColor: AppColors.text3, showChevron: false),
            const Divider(color: AppColors.divider, height: 1),
            const ListRowTile(title: 'Аналитика парка · неделя', subtitle: 'PDF · недоступно: сводка за неделю не собирается на устройстве', icon: 'icon-history', iconColor: AppColors.text3, showChevron: false),
          ]),
        ),
        const SizedBox(height: AppSpacing.gap),
        Text(
          'В отчёт входят решения на ${fmtTime(now)}; предварительные помечены (PROVISIONAL). Варианты маршрутов и ревизии решений - в отчёте.',
          style: AppText.caption,
        ),
      ],
    );
  }
}
