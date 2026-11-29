import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../../data/labels.dart';
import '../../data/providers.dart';
import '../../session/session.dart';
import '../../theme/tokens.dart';
import '../../widgets/app_scaffold.dart';
import '../../widgets/components.dart';
import '../../widgets/state_views.dart';
import 'auth_more_common.dart';
import 'notifications_data.dart';

/// Наибольшее число уведомлений на экране.
const _maxNotices = 60;

/// Уведомления (макет M31, /notifications): сходы, окончательные решения, смена вердикта и потеря связи, сгруппированные по дням.
class NotificationsScreen extends ConsumerWidget {
  const NotificationsScreen({super.key});

  Future<void> _refresh(WidgetRef ref) async {
    ref.invalidate(tripsProvider(''));
    try {
      ref.invalidate(notificationsProvider);
      await ref.read(notificationsProvider.future);
    } on Object {
      // Ошибку показывает сам экран через состояние провайдера.
    }
  }

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final value = ref.watch(notificationsProvider);
    final demo = ref.watch(sessionProvider.select((s) => s.isDemo));
    final today = demo ? (DateTime.tryParse(ref.watch(summaryDateProvider)) ?? DateTime.now()) : DateTime.now();
    return AppPage(
      title: 'Уведомления',
      showBack: true,
      onRefresh: () => _refresh(ref),
      children: [
        AsyncBody(
          value: value,
          onRetry: () => ref.invalidate(notificationsProvider),
          loading: const LoadingSkeleton(blocks: [92, 92, 92, 92]),
          data: (notes) => notes.isEmpty
              ? const EmptyView(
                  title: 'Новых уведомлений нет',
                  message: 'Здесь появятся сходы с маршрута, окончательные решения, смена вердикта и потеря связи с ТС.',
                  icon: 'icon-bell-check',
                )
              : _NoticeGroups(notes: notes.take(_maxNotices).toList(), today: today),
        ),
        const SizedBox(height: AppSpacing.section),
        SizedBox(width: double.infinity, child: SecondaryButton(label: 'Настройки уведомлений', onPressed: () => showNotificationsInfo(context))),
      ],
    );
  }
}

/// Карточки уведомлений по дням: «Сегодня», «Вчера» или дата.
class _NoticeGroups extends StatelessWidget {
  const _NoticeGroups({required this.notes, required this.today});
  final List<AppNotice> notes;
  final DateTime today;

  String _dayTitle(DateTime? day) {
    if (day == null) return 'Без времени';
    final d0 = DateTime(today.year, today.month, today.day);
    final diff = d0.difference(day).inDays;
    if (diff == 0) return 'Сегодня';
    if (diff == 1) return 'Вчера';
    return fmtDate(day);
  }

  @override
  Widget build(BuildContext context) {
    final groups = <DateTime?, List<AppNotice>>{};
    for (final n in notes) {
      final at = n.at;
      groups.putIfAbsent(at == null ? null : DateTime(at.year, at.month, at.day), () => []).add(n);
    }
    return Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
      for (final e in groups.entries) ...[
        AppCard(
          padding: const EdgeInsets.fromLTRB(16, 18, 16, 6),
          child: Column(crossAxisAlignment: CrossAxisAlignment.stretch, children: [
            Padding(padding: const EdgeInsets.only(left: 4, bottom: 4), child: Text(_dayTitle(e.key), style: AppText.subtitle)),
            for (final n in e.value) _NoticeRow(notice: n),
          ]),
        ),
        const SizedBox(height: AppSpacing.gap),
      ],
    ]);
  }
}

/// Строка уведомления: плитка иконки, заголовок, время и подробность, тег, шеврон.
class _NoticeRow extends StatelessWidget {
  const _NoticeRow({required this.notice});
  final AppNotice notice;
  @override
  Widget build(BuildContext context) {
    final (icon, fg, bg) = switch (notice.kind) {
      NoticeKind.deviation => ('icon-triangle-warning', AppColors.fail, AppColors.failBg),
      NoticeKind.linkLoss => ('icon-wifi-off', AppColors.warn, AppColors.warnBg),
      NoticeKind.finalDecision || NoticeKind.verdictChanged => ('icon-clock', AppColors.text, AppColors.subtle),
    };
    final time = notice.kind == NoticeKind.linkLoss ? fmtTimeSec(notice.at) : fmtTime(notice.at);
    final detail = [if (notice.at != null) time, if (notice.detail.isNotEmpty) notice.detail].join(' · ');
    final tripId = notice.tripId;
    return Semantics(
      button: tripId != null,
      child: InkWell(
        borderRadius: BorderRadius.circular(AppRadii.base),
        onTap: tripId == null ? null : () => context.go('/trips/${Uri.encodeComponent(tripId)}'),
        child: Padding(
          padding: const EdgeInsets.symmetric(vertical: 12, horizontal: 4),
          child: Row(crossAxisAlignment: CrossAxisAlignment.center, children: [
            OutlinedIconTile(icon: icon, color: fg, background: bg, bordered: false),
            const SizedBox(width: 14),
            Expanded(
              child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
                Text(notice.title, style: AppText.bodyStrong.copyWith(fontSize: 16), maxLines: 3, overflow: TextOverflow.ellipsis),
                if (detail.isNotEmpty) Padding(padding: const EdgeInsets.only(top: 3), child: Text(detail, style: AppText.caption, maxLines: 3, overflow: TextOverflow.ellipsis)),
                Padding(padding: const EdgeInsets.only(top: 6), child: AppTag(kind: notice.tag)),
              ]),
            ),
            if (tripId != null) const Padding(padding: EdgeInsets.only(left: 8), child: AppIcon('icon-chevron-right', size: 18, color: AppColors.text)),
          ]),
        ),
      ),
    );
  }
}
