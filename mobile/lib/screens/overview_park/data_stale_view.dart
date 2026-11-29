import 'dart:async';

import 'package:flutter/material.dart';

import '../../data/labels.dart';
import '../../theme/tokens.dart';
import '../../widgets/app_scaffold.dart';
import '../../widgets/components.dart';
import 'overview_logic.dart';

/// Данные устарели (макет M38, состояние /overview): красный баннер, карта с серыми маркерами
/// и карточка «Последнее обновление» с кнопкой «Обновить данные».
/// Показывается, когда последнее успешное обновление старше 90 с или запросы не проходят.
class DataStaleView extends StatefulWidget {
  const DataStaleView({super.key, required this.lastUpdate, required this.failed, required this.onRefresh, this.map});

  /// Время последнего успешного ответа сервера; null - ответа ещё не было.
  final DateTime? lastUpdate;

  /// Последний запрос завершился ошибкой (нет связи с сервером).
  final bool failed;

  /// Повторный запрос данных.
  final Future<void> Function() onRefresh;

  /// Карта сети с устаревшими положениями ТС.
  final Widget? map;

  @override
  State<DataStaleView> createState() => _DataStaleViewState();
}

class _DataStaleViewState extends State<DataStaleView> {
  Timer? _timer;
  bool _busy = false;

  @override
  void initState() {
    super.initState();
    _timer = Timer.periodic(const Duration(seconds: 1), (_) {
      if (mounted) setState(() {});
    });
  }

  @override
  void dispose() {
    _timer?.cancel();
    super.dispose();
  }

  Future<void> _refresh() async {
    setState(() => _busy = true);
    try {
      await widget.onRefresh();
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final last = widget.lastUpdate;
    final at = last == null ? 'данных ещё нет' : 'данные на ${fmtTime(last)}';
    final head = widget.failed ? 'Нет связи с сервером' : 'Данные не обновлялись больше $screenStaleAfterS с';
    final ago = last == null ? '' : ' · ${agoLabel(DateTime.now().difference(last).inSeconds)} назад';
    return Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
      Container(
        padding: const EdgeInsets.all(16),
        decoration: BoxDecoration(color: AppColors.noticeDanger, borderRadius: BorderRadius.circular(AppRadii.base + 4)),
        child: Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
          const Padding(padding: EdgeInsets.only(top: 1), child: AppIcon('icon-circle-alert', size: 20, color: AppColors.danger)),
          const SizedBox(width: 10),
          Expanded(
            child: Text(
              '$head · $at · переподключаемся. Серые маркеры - без данных больше $vehicleStaleAfterS с, «нет связи» - больше $screenStaleAfterS с.',
              style: AppText.caption.copyWith(color: AppColors.text),
            ),
          ),
        ]),
      ),
      if (widget.map != null) ...[const SizedBox(height: AppSpacing.gap), widget.map!],
      const SizedBox(height: AppSpacing.gap),
      AppCard(
        child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
          Text('Последнее обновление', style: AppText.caption),
          const SizedBox(height: 4),
          Text(last == null ? 'Ещё не было' : '${fmtTimeSec(last)}$ago', style: AppText.subtitle),
          const SizedBox(height: 16),
          PrimaryButton(label: 'Обновить данные', busy: _busy, onPressed: _busy ? null : _refresh),
        ]),
      ),
    ]);
  }
}
