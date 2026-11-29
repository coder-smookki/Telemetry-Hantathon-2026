import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../../data/labels.dart';
import '../../data/models.dart';
import '../../data/providers.dart';
import '../../session/session.dart';
import '../../theme/tokens.dart';
import '../../widgets/app_scaffold.dart';
import '../../widgets/components.dart';
import '../../widgets/state_views.dart';
import 'auth_more_common.dart';
import 'no_access_screen.dart';

/// Группа действий журнала для фильтра.
enum _AuditFilter { all, decisions, recompute, zones, access }

String _filterLabel(_AuditFilter f) => switch (f) {
      _AuditFilter.all => 'Все',
      _AuditFilter.decisions => 'Решения',
      _AuditFilter.recompute => 'Пересчёты',
      _AuditFilter.zones => 'Зоны помех',
      _AuditFilter.access => 'Доступ',
    };

bool _matches(_AuditFilter f, String action) => switch (f) {
      _AuditFilter.all => true,
      _AuditFilter.decisions => action.startsWith('decision.'),
      _AuditFilter.recompute => action.startsWith('recompute.') || action == 'history.reload',
      _AuditFilter.zones => action.startsWith('zone.'),
      _AuditFilter.access => action.startsWith('access.'),
    };

/// Перевод служебной подробности отказа в доступе: «GET /api/v1/summary: role engineer lacks permission summary».
String auditDetailText(String detail) {
  final m = RegExp(r'^(GET|POST|PUT|PATCH|DELETE)\s+(\S+):\s+role\s+(\w+)\s+lacks permission\s+(\w+)$').firstMatch(detail.trim());
  if (m != null) {
    final perm = permissionLabel(m.group(4)!) ?? m.group(4)!;
    return 'У роли «${roleTitle(m.group(3)!).toLowerCase()}» нет права «${perm.toLowerCase()}» (${m.group(1)} ${m.group(2)})';
  }
  final d = RegExp(r'^(GET|POST|PUT|PATCH|DELETE)\s+(\S+):\s+device is not registered to source\s+(\S+)$').firstMatch(detail.trim());
  if (d != null) return 'Устройство не зарегистрировано в источнике «${d.group(3)}» (${d.group(1)} ${d.group(2)})';
  return detail;
}

/// Журнал действий (/audit, без отдельного макета): ручные решения, пересчёты, зоны помех и отказы в доступе по дням.
class AuditScreen extends ConsumerStatefulWidget {
  const AuditScreen({super.key});
  @override
  ConsumerState<AuditScreen> createState() => _AuditScreenState();
}

class _AuditScreenState extends ConsumerState<AuditScreen> {
  _AuditFilter _filter = _AuditFilter.all;

  Future<void> _refresh() async {
    try {
      ref.invalidate(auditProvider);
      await ref.read(auditProvider.future);
    } on Object {
      // Ошибку показывает сам экран через состояние провайдера.
    }
  }

  @override
  Widget build(BuildContext context) {
    final me = ref.watch(meProvider);
    if (me != null && !me.canAudit) {
      return AppPage(title: 'Журнал действий', showBack: true, children: [NoAccessCard(message: noAccessMessage('audit', me.role))]);
    }
    final value = ref.watch(auditProvider);
    return AppPage(
      title: 'Журнал действий',
      showBack: true,
      onRefresh: _refresh,
      children: [
        const Padding(
          padding: EdgeInsets.only(bottom: AppSpacing.gap),
          child: Text('Ручные решения, пересчёты, зоны помех и отказы в доступе. Записи только добавляются.', style: AppText.caption),
        ),
        SingleChildScrollView(
          scrollDirection: Axis.horizontal,
          child: Row(children: [
            for (final f in _AuditFilter.values)
              Padding(
                padding: const EdgeInsets.only(right: 8),
                child: ChoiceChip(
                  label: Text(_filterLabel(f)),
                  selected: _filter == f,
                  showCheckmark: false,
                  labelStyle: AppText.small.copyWith(color: _filter == f ? Colors.white : AppColors.text, fontWeight: FontWeight.w600),
                  selectedColor: AppColors.dark,
                  backgroundColor: AppColors.surface,
                  side: BorderSide(color: _filter == f ? AppColors.dark : AppColors.line2),
                  shape: const StadiumBorder(),
                  onSelected: (_) => setState(() => _filter = f),
                ),
              ),
          ]),
        ),
        const SizedBox(height: AppSpacing.gap),
        AsyncBody<AuditPage>(
          value: value,
          onRetry: () => ref.invalidate(auditProvider),
          loading: const LoadingSkeleton(blocks: [84, 84, 84, 84]),
          data: (page) {
            final items = page.items.where((e) => _matches(_filter, e.action)).toList()..sort((a, b) => (b.at ?? DateTime(0)).compareTo(a.at ?? DateTime(0)));
            if (items.isEmpty) {
              return EmptyView(
                title: 'Записей нет',
                message: page.items.isEmpty ? 'Ручных решений, пересчётов и изменений зон ещё не было.' : 'В этой группе записей нет. Выберите «Все».',
                icon: 'icon-history',
              );
            }
            final groups = <DateTime?, List<AuditEntry>>{};
            for (final e in items) {
              final at = e.at;
              groups.putIfAbsent(at == null ? null : DateTime(at.year, at.month, at.day), () => []).add(e);
            }
            return Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
              for (final g in groups.entries) ...[
                AppCard(
                  padding: const EdgeInsets.fromLTRB(16, 18, 16, 6),
                  child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
                    Padding(padding: const EdgeInsets.only(left: 4, bottom: 4), child: Text(g.key == null ? 'Без даты' : fmtDate(g.key), style: AppText.subtitle)),
                    for (var i = 0; i < g.value.length; i++) ...[
                      if (i > 0) const Divider(height: 1, thickness: 1, color: AppColors.line3),
                      _AuditRow(entry: g.value[i]),
                    ],
                  ]),
                ),
                const SizedBox(height: AppSpacing.gap),
              ],
              if (page.nextCursor != null) Text('Показаны последние ${page.items.length} записей.', style: AppText.small, textAlign: TextAlign.center),
            ]);
          },
        ),
      ],
    );
  }
}

/// Строка журнала: действие, время, кто, объект и итог, причина.
class _AuditRow extends StatelessWidget {
  const _AuditRow({required this.entry});
  final AuditEntry entry;
  @override
  Widget build(BuildContext context) {
    final e = entry;
    final (icon, fg, bg) = switch (e.action) {
      final a when a.startsWith('decision.') => ('icon-circle-check', AppColors.text, AppColors.subtle),
      final a when a.startsWith('recompute.') || a == 'history.reload' => ('icon-refresh', AppColors.text, AppColors.subtle),
      final a when a.startsWith('zone.') => ('icon-satellite', AppColors.warn, AppColors.warnBg),
      final a when a.startsWith('access.') => ('icon-shield-check', AppColors.fail, AppColors.failBg),
      _ => ('icon-file-text', AppColors.text, AppColors.subtle),
    };
    final who = [e.actor.isEmpty ? 'нет данных' : e.actor, if (e.role.isNotEmpty && e.role != e.actor) roleTitle(e.role).toLowerCase()].join(', ');
    final object = e.tripId.isNotEmpty ? 'Рейс ${e.tripId}' : (e.zoneId.isNotEmpty ? 'Зона ${e.zoneId}' : null);
    final result = switch (e.result.toUpperCase()) { 'PASS' => Tri.pass, 'FAIL' => Tri.fail, _ => null };
    final tripId = e.tripId;
    return InkWell(
      borderRadius: BorderRadius.circular(AppRadii.base),
      onTap: tripId.isEmpty ? null : () => context.go('/trips/${Uri.encodeComponent(tripId)}'),
      child: Padding(
        padding: const EdgeInsets.symmetric(vertical: 12, horizontal: 4),
        child: Row(crossAxisAlignment: CrossAxisAlignment.start, children: [
          OutlinedIconTile(icon: icon, color: fg, background: bg, bordered: false),
          const SizedBox(width: 14),
          Expanded(
            child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
              Text(auditActionLabel(e.action), style: AppText.bodyStrong.copyWith(fontSize: 16)),
              const SizedBox(height: 2),
              Text('${fmtTime(e.at)} · $who', style: AppText.caption, maxLines: 2, overflow: TextOverflow.ellipsis),
              if (object != null || result != null)
                Padding(
                  padding: const EdgeInsets.only(top: 6),
                  child: Wrap(spacing: 8, runSpacing: 6, crossAxisAlignment: WrapCrossAlignment.center, children: [
                    if (object != null) Text(object, style: AppText.bodyStrong.copyWith(fontSize: 14, color: tripId.isEmpty ? AppColors.text : AppColors.focus)),
                    if (result != null) StatusBadge(label: triLabel(result), kind: result == Tri.pass ? BadgeKind.pass : BadgeKind.fail),
                  ]),
                ),
              if (e.reason.isNotEmpty) Padding(padding: const EdgeInsets.only(top: 6), child: Text('Причина: ${e.reason}', style: AppText.caption.copyWith(color: AppColors.text))),
              if (e.detail.isNotEmpty) Padding(padding: const EdgeInsets.only(top: 6), child: Text(auditDetailText(e.detail), style: AppText.small)),
            ]),
          ),
          if (tripId.isNotEmpty) const Padding(padding: EdgeInsets.only(left: 8, top: 12), child: AppIcon('icon-chevron-right', size: 18, color: AppColors.text)),
        ]),
      ),
    );
  }
}
