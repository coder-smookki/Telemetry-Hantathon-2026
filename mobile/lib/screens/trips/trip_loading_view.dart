import 'package:flutter/material.dart';

import '../../data/labels.dart';
import '../../data/models.dart';
import '../../theme/tokens.dart';
import '../../widgets/components.dart';

/// Загрузка рейса (макет M39): карточка-скелет с мягкой пульсацией и подписью.
class TripLoadingView extends StatefulWidget {
  const TripLoadingView({super.key, this.message = 'Получаем актуальные данные...'});
  final String message;

  /// Заголовок экрана на время загрузки: «Загружаем рейс 10:00 · A027».
  static String titleFor(TripListItem? t) => t == null ? 'Загружаем рейс' : 'Загружаем рейс ${fmtTime(t.plannedStart)} · ${t.vehicleId}';

  @override
  State<TripLoadingView> createState() => _TripLoadingViewState();
}

class _TripLoadingViewState extends State<TripLoadingView> with SingleTickerProviderStateMixin {
  late final AnimationController _pulse = AnimationController(vsync: this, duration: const Duration(milliseconds: 900), lowerBound: 0.45, upperBound: 1);

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    if (MediaQuery.disableAnimationsOf(context)) {
      _pulse.value = 1;
      _pulse.stop();
    } else if (!_pulse.isAnimating) {
      _pulse.repeat(reverse: true);
    }
  }

  @override
  void dispose() {
    _pulse.dispose();
    super.dispose();
  }

  Widget _bar(double widthFactor, double height, {double radius = 8}) => FractionallySizedBox(
        alignment: Alignment.centerLeft,
        widthFactor: widthFactor,
        child: Container(height: height, decoration: BoxDecoration(color: AppColors.subtle, borderRadius: BorderRadius.circular(radius))),
      );

  @override
  Widget build(BuildContext context) => Semantics(
        label: 'Загрузка рейса',
        liveRegion: true,
        child: AppCard(
          padding: const EdgeInsets.all(16),
          child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
            FadeTransition(
              opacity: _pulse,
              child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                _bar(0.62, 18),
                const SizedBox(height: 14),
                _bar(1, 190, radius: AppRadii.base),
                const SizedBox(height: 16),
                _bar(0.82, 12),
              ]),
            ),
            const SizedBox(height: 14),
            Text(widget.message, style: AppText.caption),
          ]),
        ),
      );
}
