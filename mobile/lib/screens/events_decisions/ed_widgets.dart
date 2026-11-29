import 'package:flutter/material.dart';

import '../../theme/tokens.dart';
import '../../widgets/app_scaffold.dart';

/// Пилюля-вкладка: выбранная тёмная, остальные с обводкой.
class PillTab extends StatelessWidget {
  const PillTab({super.key, required this.label, required this.selected, required this.onTap});
  final String label;
  final bool selected;
  final VoidCallback onTap;
  @override
  Widget build(BuildContext context) => Semantics(
        button: true,
        selected: selected,
        child: Material(
          color: selected ? AppColors.dark : AppColors.surface,
          shape: StadiumBorder(side: selected ? BorderSide.none : const BorderSide(color: AppColors.line2)),
          child: InkWell(
            customBorder: const StadiumBorder(),
            onTap: onTap,
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 9),
              child: Text(label, maxLines: 1, overflow: TextOverflow.ellipsis, style: AppText.small.copyWith(fontSize: 13, fontWeight: FontWeight.w600, color: selected ? Colors.white : AppColors.text)),
            ),
          ),
        ),
      );
}

/// Круглая кнопка фильтра с воронкой и точкой активного фильтра.
class FilterRoundButton extends StatelessWidget {
  const FilterRoundButton({super.key, required this.onTap, this.active = false});
  final VoidCallback onTap;
  final bool active;
  @override
  Widget build(BuildContext context) => Semantics(
        button: true,
        label: active ? 'Фильтры, есть активные' : 'Фильтры',
        child: Material(
          color: AppColors.surface,
          shape: const CircleBorder(side: BorderSide(color: AppColors.line)),
          child: InkWell(
            customBorder: const CircleBorder(),
            onTap: onTap,
            child: SizedBox(
              width: 48,
              height: 48,
              child: Stack(alignment: Alignment.center, children: [
                const Icon(Icons.filter_alt_outlined, size: 22, color: AppColors.text),
                if (active) const Positioned(top: 11, right: 11, child: CircleAvatar(radius: 4, backgroundColor: AppColors.brand)),
              ]),
            ),
          ),
        ),
      );
}

/// Тон плашки-пояснения.
enum NoticeTone { info, warn, danger }

/// Плашка-пояснение с иконкой.
class NoticeBox extends StatelessWidget {
  const NoticeBox({super.key, required this.text, this.title, this.tone = NoticeTone.info, this.footer});
  final String? title;
  final String text;
  final NoticeTone tone;
  final Widget? footer;
  @override
  Widget build(BuildContext context) {
    final (bg, fg, icon) = switch (tone) {
      NoticeTone.info => (AppColors.notice, AppColors.text, 'icon-circle-help'),
      NoticeTone.warn => (AppColors.warnBg, AppColors.warn, 'icon-circle-alert'),
      NoticeTone.danger => (AppColors.noticeDanger, AppColors.fail, 'icon-circle-alert'),
    };
    return Container(
      width: double.infinity,
      padding: const EdgeInsets.all(14),
      decoration: BoxDecoration(color: bg, borderRadius: BorderRadius.circular(AppRadii.base)),
      child: Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Padding(padding: const EdgeInsets.only(top: 1), child: AppIcon(icon, size: 20, color: fg)),
        const SizedBox(width: 10),
        Expanded(
          child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
            if (title != null) Padding(padding: const EdgeInsets.only(bottom: 2), child: Text(title!, style: AppText.bodyStrong.copyWith(color: tone == NoticeTone.info ? AppColors.text : fg))),
            Text(text, style: AppText.caption.copyWith(color: AppColors.text)),
            ?footer,
          ]),
        ),
      ]),
    );
  }
}

/// Строка «подпись - значение» в карточке.
class LabelValue extends StatelessWidget {
  const LabelValue({super.key, required this.label, required this.value, this.caption});
  final String label;
  final String value;
  final String? caption;
  @override
  Widget build(BuildContext context) => Padding(
        padding: const EdgeInsets.symmetric(vertical: 8),
        child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
          Text(label, style: AppText.caption),
          const SizedBox(height: 2),
          Text(value, style: AppText.subtitle),
          if (caption != null) Padding(padding: const EdgeInsets.only(top: 2), child: Text(caption!, style: AppText.small)),
        ]),
      );
}
