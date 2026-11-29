import 'package:flutter/material.dart';

import '../data/labels.dart';
import '../data/models.dart';
import '../theme/tokens.dart';
import 'app_scaffold.dart';

/// Белая скруглённая карточка.
class AppCard extends StatelessWidget {
  const AppCard({super.key, required this.child, this.padding = const EdgeInsets.all(20), this.onTap, this.color = AppColors.surface});
  final Widget child;
  final EdgeInsetsGeometry padding;
  final VoidCallback? onTap;
  final Color color;
  @override
  Widget build(BuildContext context) => Material(
        color: color,
        shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(AppRadii.card), side: const BorderSide(color: AppColors.line3)),
        clipBehavior: Clip.antiAlias,
        child: InkWell(onTap: onTap, child: Padding(padding: padding, child: child)),
      );
}

/// Основная тёмная кнопка.
class PrimaryButton extends StatelessWidget {
  const PrimaryButton({super.key, required this.label, this.onPressed, this.busy = false, this.icon});
  final String label;
  final VoidCallback? onPressed;
  final bool busy;
  final String? icon;
  @override
  Widget build(BuildContext context) => FilledButton(
        onPressed: busy ? null : onPressed,
        child: busy
            ? const SizedBox(width: 22, height: 22, child: CircularProgressIndicator(strokeWidth: 2.4, color: Colors.white))
            : Row(mainAxisSize: MainAxisSize.min, children: [if (icon != null) ...[AppIcon(icon!, size: 20, color: Colors.white), const SizedBox(width: 8)], Flexible(child: Text(label, overflow: TextOverflow.ellipsis))]),
      );
}

/// Вторичная кнопка с обводкой.
class SecondaryButton extends StatelessWidget {
  const SecondaryButton({super.key, required this.label, this.onPressed, this.icon});
  final String label;
  final VoidCallback? onPressed;
  final String? icon;
  @override
  Widget build(BuildContext context) => OutlinedButton(
        onPressed: onPressed,
        child: Row(mainAxisSize: MainAxisSize.min, children: [if (icon != null) ...[AppIcon(icon!, size: 20, color: AppColors.text), const SizedBox(width: 8)], Flexible(child: Text(label, overflow: TextOverflow.ellipsis))]),
      );
}

/// Вид плашки статуса.
enum BadgeKind { pass, fail, provisional, unknown, scheduled, neutral }

/// Плашка статуса: «Зачёт» зелёная, «Незачёт» красная, «Предв. ...» пунктир, «Не определён» янтарная, «Запланирован» серая.
class StatusBadge extends StatelessWidget {
  const StatusBadge({super.key, required this.label, required this.kind});
  final String label;
  final BadgeKind kind;

  /// Плашка итога рейса по сводке.
  factory StatusBadge.forTrip(TripListItem t) {
    final (label, kind) = tripBadge(t.lifecycle, t.status, t.result);
    return StatusBadge(label: label, kind: kind);
  }

  @override
  Widget build(BuildContext context) {
    final (bg, fg) = switch (kind) {
      BadgeKind.pass => (AppColors.passBg, AppColors.pass),
      BadgeKind.fail => (AppColors.failBg, AppColors.fail),
      BadgeKind.provisional => (Colors.transparent, AppColors.text),
      BadgeKind.unknown => (AppColors.warnBg, AppColors.warn),
      BadgeKind.scheduled => (AppColors.subtle, AppColors.text2),
      BadgeKind.neutral => (AppColors.surface, AppColors.text),
    };
    final icon = switch (kind) { BadgeKind.pass => 'icon-circle-check-16', BadgeKind.fail => 'icon-circle-alert', _ => null };
    final content = Padding(
      padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 5),
      child: Row(mainAxisSize: MainAxisSize.min, children: [
        if (icon != null) ...[AppIcon(icon, size: 14, color: fg), const SizedBox(width: 4)],
        Text(label, style: AppText.small.copyWith(color: fg, fontWeight: FontWeight.w600)),
      ]),
    );
    if (kind == BadgeKind.provisional) return CustomPaint(painter: _DashedBorder(), child: content);
    return DecoratedBox(
      decoration: BoxDecoration(color: bg, borderRadius: BorderRadius.circular(AppRadii.pill), border: kind == BadgeKind.neutral ? Border.all(color: AppColors.line2) : null),
      child: content,
    );
  }
}

class _DashedBorder extends CustomPainter {
  @override
  void paint(Canvas canvas, Size size) {
    final path = Path()..addRRect(RRect.fromRectAndRadius(Offset.zero & size, Radius.circular(size.height / 2)));
    final p = Paint()
      ..color = AppColors.text2
      ..style = PaintingStyle.stroke;
    for (final m in path.computeMetrics()) {
      for (var d = 0.0; d < m.length; d += 6) {
        canvas.drawPath(m.extractPath(d, d + 3), p);
      }
    }
  }

  @override
  bool shouldRepaint(covariant CustomPainter oldDelegate) => false;
}

/// Вид тега события.
enum TagKind { violation, dataQuality, reference }

/// Тег: «Нарушение» красный, «Качество данных» янтарный, «Справочно» с обводкой.
class AppTag extends StatelessWidget {
  const AppTag({super.key, required this.kind, this.label});
  final TagKind kind;
  final String? label;
  @override
  Widget build(BuildContext context) {
    final (text, bg, fg, border) = switch (kind) {
      TagKind.violation => ('Нарушение', AppColors.failBg, AppColors.fail, null),
      TagKind.dataQuality => ('Качество данных', AppColors.warnBg, AppColors.warn, null),
      TagKind.reference => ('Справочно', Colors.transparent, AppColors.text2, AppColors.line2),
    };
    return DecoratedBox(
      decoration: BoxDecoration(color: bg, borderRadius: BorderRadius.circular(AppRadii.pill), border: border == null ? null : Border.all(color: border)),
      child: Padding(padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 3), child: Text(label ?? text, style: AppText.small.copyWith(color: fg, fontSize: 11.5, fontWeight: FontWeight.w600))),
    );
  }
}

/// Строка списка: плитка с иконкой, заголовок, подзаголовок, тег и шеврон.
class ListRowTile extends StatelessWidget {
  const ListRowTile({super.key, required this.title, this.subtitle, this.icon, this.iconColor = AppColors.text, this.iconBg = AppColors.subtle, this.tag, this.trailing, this.onTap, this.showChevron = true});
  final String title;
  final String? subtitle;
  final String? icon;
  final Color iconColor;
  final Color iconBg;
  final Widget? tag;
  final Widget? trailing;
  final VoidCallback? onTap;
  final bool showChevron;
  @override
  Widget build(BuildContext context) => InkWell(
        onTap: onTap,
        borderRadius: BorderRadius.circular(AppRadii.base),
        child: Padding(
          padding: const EdgeInsets.symmetric(vertical: 12),
          child: Row(children: [
            if (icon != null) ...[
              Container(width: 44, height: 44, decoration: BoxDecoration(color: iconBg, borderRadius: BorderRadius.circular(AppRadii.small)), alignment: Alignment.center, child: AppIcon(icon!, size: 22, color: iconColor)),
              const SizedBox(width: 12),
            ],
            Expanded(
              child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                Text(title, style: AppText.bodyStrong, maxLines: 2, overflow: TextOverflow.ellipsis),
                if (subtitle != null) Padding(padding: const EdgeInsets.only(top: 2), child: Text(subtitle!, style: AppText.caption, maxLines: 2, overflow: TextOverflow.ellipsis)),
                if (tag != null) Padding(padding: const EdgeInsets.only(top: 6), child: tag),
              ]),
            ),
            ?trailing,
            if (showChevron && onTap != null) const Padding(padding: EdgeInsets.only(left: 8), child: AppIcon('icon-chevron-right', size: 18, color: AppColors.text2)),
          ]),
        ),
      );
}

/// Плитка показателя: тёмная или светлая.
class KpiTile extends StatelessWidget {
  const KpiTile({super.key, required this.label, required this.value, this.caption, this.dark = false, this.onTap});
  final String label;
  final String value;
  final String? caption;
  final bool dark;
  final VoidCallback? onTap;
  @override
  Widget build(BuildContext context) {
    final fg = dark ? Colors.white : AppColors.heading;
    final sub = dark ? const Color(0xB3FFFFFF) : AppColors.text2;
    return Material(
      color: dark ? AppColors.dark : AppColors.surface,
      shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(AppRadii.card), side: dark ? BorderSide.none : const BorderSide(color: AppColors.line3)),
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        onTap: onTap,
        child: Padding(
          padding: const EdgeInsets.all(18),
          child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
            Text(label, style: AppText.body.copyWith(color: sub), maxLines: 2, overflow: TextOverflow.ellipsis),
            const SizedBox(height: 10),
            FittedBox(fit: BoxFit.scaleDown, alignment: Alignment.centerLeft, child: Text(value, style: AppText.kpi.copyWith(color: fg))),
            if (caption != null) Padding(padding: const EdgeInsets.only(top: 8), child: Text(caption!, style: AppText.small.copyWith(color: sub), maxLines: 2, overflow: TextOverflow.ellipsis)),
          ]),
        ),
      ),
    );
  }
}

/// Строка критерия A, B или C с иконкой состояния и пояснением.
class CriteriaRow extends StatelessWidget {
  const CriteriaRow({super.key, required this.title, required this.state, this.detail, this.enabled = true});
  final String title;
  final Tri state;
  final String? detail;
  final bool enabled;
  @override
  Widget build(BuildContext context) {
    final (icon, color, word) = !enabled
        ? ('icon-circle-help', AppColors.text3, 'отключён')
        : switch (state) {
            Tri.pass => ('icon-circle-check', AppColors.pass, 'выполнен'),
            Tri.fail => ('icon-circle-alert', AppColors.fail, 'не выполнен'),
            Tri.unknown => ('icon-circle-help', AppColors.warn, 'не определён'),
          };
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 10),
      child: Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
        AppIcon(icon, size: 22, color: color),
        const SizedBox(width: 12),
        Expanded(
          child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
            Text(title, style: AppText.bodyStrong),
            if (detail != null) Text(detail!, style: AppText.caption),
          ]),
        ),
        const SizedBox(width: 8),
        Text(word, style: AppText.small.copyWith(color: color, fontWeight: FontWeight.w600)),
      ]),
    );
  }
}

/// Строка остановки: номер, название, план и факт, статус.
class StopRow extends StatelessWidget {
  const StopRow({super.key, required this.stop, this.onTap});
  final StopVisit stop;
  final VoidCallback? onTap;
  @override
  Widget build(BuildContext context) {
    final color = stopStatusColor(stop.status);
    return InkWell(
      onTap: onTap,
      child: Padding(
        padding: const EdgeInsets.symmetric(vertical: 10),
        child: Row(children: [
          SizedBox(width: 28, child: Text(stop.seq.toString().padLeft(2, '0'), style: AppText.caption)),
          Expanded(
            child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
              Row(children: [
                Flexible(child: Text(stop.name, style: AppText.bodyStrong, maxLines: 1, overflow: TextOverflow.ellipsis)),
                if (stop.isCheckpoint) Padding(padding: const EdgeInsets.only(left: 6), child: Text('КП', style: AppText.small.copyWith(color: AppColors.text))),
              ]),
              Text('план ${fmtTime(stop.plannedTime)} -> факт ${fmtTime(stop.actualTime)}', style: AppText.caption),
            ]),
          ),
          const SizedBox(width: 8),
          Text(stopStatusLabel(stop.status, stop.deltaS), style: AppText.small.copyWith(color: color, fontWeight: FontWeight.w600)),
        ]),
      ),
    );
  }
}
