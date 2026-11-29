import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../../data/labels.dart';
import '../../theme/tokens.dart';
import '../../widgets/app_scaffold.dart';
import '../../widgets/components.dart';
import '../../widgets/state_views.dart';
import 'overview_logic.dart';
import 'reports_data.dart';

/// Отчёт формируется (макет M41, /reports/progress?kind=trips|fails или ?id=<выгрузка>).
/// Пока CSV собирается - карточка «Обычно до 1 мин», затем готовый файл с копированием в буфер обмена.
class ReportProgressScreen extends ConsumerWidget {
  const ReportProgressScreen({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final q = GoRouterState.of(context).uri.queryParameters;
    final id = q['id'];
    if (id != null) {
      final e = ref.watch(reportsStoreProvider).where((x) => x.id == id).firstOrNull;
      return AppPage(
        title: e == null ? 'Отчёт' : 'Отчёт готов',
        showBack: true,
        children: [
          if (e == null)
            const EmptyView(title: 'Выгрузка не найдена', message: 'Выгрузки хранятся до выхода из приложения. Создайте отчёт заново.', icon: 'icon-file-text')
          else
            _ReadyCard(entry: e),
        ],
      );
    }
    final kind = ReportKind.parse(q['kind']);
    ref.listen(reportBuildProvider(kind), (_, next) {
      final e = next.value;
      if (e != null && !next.isLoading && !next.hasError) ref.read(reportsStoreProvider.notifier).add(e);
    });
    final value = ref.watch(reportBuildProvider(kind));
    return value.when(
      loading: () => AppPage(title: 'Отчёт формируется', showBack: true, children: [_ProgressCard(kind: kind)]),
      error: (e, _) => AppPage(title: 'Отчёт не собран', showBack: true, children: [ErrorView(error: e, onRetry: () => ref.invalidate(reportBuildProvider(kind)))]),
      data: (e) => AppPage(title: 'Отчёт готов', showBack: true, children: [_ReadyCard(entry: e)]),
    );
  }
}

/// Цветная метка состояния отчёта.
class _StateTag extends StatelessWidget {
  const _StateTag({required this.label, required this.bg, required this.fg});
  final String label;
  final Color bg;
  final Color fg;
  @override
  Widget build(BuildContext context) => Align(
        alignment: Alignment.centerLeft,
        child: Container(
          padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 5),
          decoration: BoxDecoration(color: bg, borderRadius: BorderRadius.circular(AppRadii.pill)),
          child: Text(label, style: AppText.small.copyWith(color: fg, fontWeight: FontWeight.w600)),
        ),
      );
}

/// Карточка «Отчёт формируется».
class _ProgressCard extends StatelessWidget {
  const _ProgressCard({required this.kind});
  final ReportKind kind;
  @override
  Widget build(BuildContext context) {
    final now = DateTime.now();
    return AppCard(
      child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
        const Align(alignment: Alignment.centerLeft, child: AppIcon('icon-file-text', size: 32)),
        const SizedBox(height: 16),
        const _StateTag(label: 'Обычно до 1 мин', bg: AppColors.warnBg, fg: AppColors.warn),
        const SizedBox(height: 12),
        Text('${kind.title} · CSV · сегодня до ${fmtTime(now)}', style: AppText.title),
        const SizedBox(height: 12),
        Text('В отчёт войдут решения на ${fmtTime(now)}, предварительные помечены. Файл собирается на этом устройстве из рейсов и решений.', style: AppText.body.copyWith(color: AppColors.text2)),
        const SizedBox(height: 16),
        const ClipRRect(
          borderRadius: BorderRadius.all(Radius.circular(AppRadii.pill)),
          child: LinearProgressIndicator(minHeight: 6, color: AppColors.dark, backgroundColor: AppColors.subtle),
        ),
      ]),
    );
  }
}

/// Карточка готовой выгрузки: состав, первые строки и копирование CSV.
class _ReadyCard extends StatelessWidget {
  const _ReadyCard({required this.entry});
  final ReportEntry entry;

  Future<void> _copy(BuildContext context) async {
    await Clipboard.setData(ClipboardData(text: entry.csv));
    if (!context.mounted) return;
    ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text('CSV скопирован: ${entry.rows} ${plural(entry.rows, 'строка', 'строки', 'строк')}')));
  }

  @override
  Widget build(BuildContext context) {
    final preview = entry.csv.split('\r\n').where((l) => l.isNotEmpty).take(4).join('\n');
    return AppCard(
      child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
        const Align(alignment: Alignment.centerLeft, child: AppIcon('icon-file-text', size: 32)),
        const SizedBox(height: 16),
        const _StateTag(label: 'Готово', bg: AppColors.passBg, fg: AppColors.pass),
        const SizedBox(height: 12),
        Text('${entry.kind.title} · CSV · ${fmtTime(entry.createdAt)}', style: AppText.title),
        const SizedBox(height: 12),
        Text(
          '${entry.rows} ${plural(entry.rows, 'строка', 'строки', 'строк')}, из них предварительных ${entry.provisional}. '
          'На сервере нет метода отчётов, поэтому файл не отправляется: скопируйте CSV и вставьте в таблицу или письмо.',
          style: AppText.body.copyWith(color: AppColors.text2),
        ),
        const SizedBox(height: 12),
        Container(
          decoration: BoxDecoration(color: AppColors.subtle, borderRadius: BorderRadius.circular(AppRadii.small)),
          padding: const EdgeInsets.all(12),
          child: SingleChildScrollView(
            scrollDirection: Axis.horizontal,
            child: Text(preview, style: const TextStyle(fontFamily: 'monospace', fontSize: 11, height: 1.4, color: AppColors.text)),
          ),
        ),
        const SizedBox(height: 16),
        PrimaryButton(label: 'Скопировать CSV', icon: 'icon-download', onPressed: () => _copy(context)),
        const SizedBox(height: 10),
        SecondaryButton(label: 'К отчётам', onPressed: () => context.canPop() ? context.pop() : context.go('/reports')),
      ]),
    );
  }
}
