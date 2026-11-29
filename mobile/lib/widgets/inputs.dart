import 'package:flutter/material.dart';

import '../theme/tokens.dart';
import 'app_scaffold.dart';

/// Сегментный переключатель-пилюля.
class SegmentedControl<T> extends StatelessWidget {
  const SegmentedControl({super.key, required this.items, required this.value, required this.onChanged});
  final Map<T, String> items;
  final T value;
  final ValueChanged<T> onChanged;
  @override
  Widget build(BuildContext context) => Container(
        padding: const EdgeInsets.all(4),
        decoration: BoxDecoration(color: AppColors.subtle, borderRadius: BorderRadius.circular(AppRadii.pill)),
        child: Row(children: [
          for (final e in items.entries)
            Expanded(
              child: Semantics(
                selected: e.key == value,
                button: true,
                child: GestureDetector(
                  onTap: () => onChanged(e.key),
                  child: AnimatedContainer(
                    duration: const Duration(milliseconds: 160),
                    padding: const EdgeInsets.symmetric(vertical: 10),
                    decoration: BoxDecoration(color: e.key == value ? AppColors.surface : Colors.transparent, borderRadius: BorderRadius.circular(AppRadii.pill), boxShadow: e.key == value ? AppShadows.button : null),
                    alignment: Alignment.center,
                    child: Text(e.value, maxLines: 1, overflow: TextOverflow.ellipsis, style: AppText.bodyStrong.copyWith(fontSize: 14, color: e.key == value ? AppColors.text : AppColors.text2)),
                  ),
                ),
              ),
            ),
        ]),
      );
}

/// Выбор значения из списка в нижнем листе.
class AppSelect<T> extends StatelessWidget {
  const AppSelect({super.key, required this.label, required this.items, required this.value, required this.onChanged, this.hint = 'Выберите'});
  final String label;
  final Map<T, String> items;
  final T? value;
  final ValueChanged<T> onChanged;
  final String hint;
  @override
  Widget build(BuildContext context) => Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Text(label, style: AppText.caption),
        const SizedBox(height: 6),
        Material(
          color: AppColors.surface,
          shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(AppRadii.base), side: const BorderSide(color: AppColors.line2)),
          child: InkWell(
            borderRadius: BorderRadius.circular(AppRadii.base),
            onTap: () async {
              final picked = await showModalBottomSheet<T>(
                useRootNavigator: true,
                context: context,
                showDragHandle: true,
                backgroundColor: AppColors.surface,
                builder: (c) => SafeArea(
                  child: ListView(shrinkWrap: true, children: [
                    for (final e in items.entries)
                      ListTile(title: Text(e.value, style: AppText.body), trailing: e.key == value ? const AppIcon('icon-check', size: 20) : null, onTap: () => Navigator.of(c).pop(e.key)),
                  ]),
                ),
              );
              if (picked != null) onChanged(picked);
            },
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 16),
              child: Row(children: [
                Expanded(child: Text(value == null ? hint : (items[value] ?? hint), style: AppText.body.copyWith(color: value == null ? AppColors.text3 : AppColors.text))),
                const AppIcon('icon-chevron-down', size: 18, color: AppColors.text2),
              ]),
            ),
          ),
        ),
      ]);
}

/// Многострочное поле со счётчиком символов.
class CountedTextArea extends StatelessWidget {
  const CountedTextArea({super.key, required this.controller, this.label, this.hint, this.maxLength = 500, this.minLines = 4});
  final TextEditingController controller;
  final String? label;
  final String? hint;
  final int maxLength;
  final int minLines;
  @override
  Widget build(BuildContext context) => Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        if (label != null) Padding(padding: const EdgeInsets.only(bottom: 6), child: Text(label!, style: AppText.caption)),
        TextField(controller: controller, minLines: minLines, maxLines: minLines + 4, maxLength: maxLength, style: AppText.body, decoration: InputDecoration(hintText: hint, counterText: '')),
        ValueListenableBuilder<TextEditingValue>(
          valueListenable: controller,
          builder: (_, v, _) => Align(alignment: Alignment.centerRight, child: Padding(padding: const EdgeInsets.only(top: 4), child: Text('${v.text.length} / $maxLength', style: AppText.small))),
        ),
      ]);
}
