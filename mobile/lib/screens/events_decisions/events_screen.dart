import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../../data/labels.dart';
import '../../theme/tokens.dart';
import '../../widgets/app_scaffold.dart';
import '../../widgets/components.dart';
import '../../widgets/state_views.dart';
import 'ed_widgets.dart';
import 'event_queue.dart';
import 'no_events_view.dart';

/// Сколько строк показывать сразу, чтобы список оставался лёгким.
const _maxRows = 60;

/// События (макет M04, /events): вкладки «Новые» и «В работе» со счётчиками,
/// фильтр и очередь нарушений, событий качества данных и справочных событий.
/// Очередь собирается из карточек начатых рейсов (eventQueueProvider),
/// «В работе» хранится локально (inWorkProvider).
class EventsScreen extends ConsumerStatefulWidget {
  const EventsScreen({super.key});

  @override
  ConsumerState<EventsScreen> createState() => _EventsScreenState();
}

class _EventsScreenState extends ConsumerState<EventsScreen> {
  bool _inWorkTab = false;

  Future<void> _refresh() async {
    try {
      ref.invalidate(eventQueueProvider);
      await ref.read(eventQueueProvider.future);
    } on Object {
      // Ошибка видна в AsyncBody: там же кнопка «Повторить».
    }
  }

  @override
  Widget build(BuildContext context) {
    final queue = ref.watch(eventQueueProvider);
    final filter = ref.watch(eventFilterProvider);
    final inWork = ref.watch(inWorkProvider);
    final all = queue.value?.items ?? const <QueueEvent>[];
    final filtered = all.where(filter.matches).toList();
    bool isTaken(QueueEvent e) => e.serverInWork || inWork.contains(e.id);
    final fresh = filtered.where((e) => !isTaken(e)).toList();
    final taken = filtered.where(isTaken).toList();
    final shown = _inWorkTab ? taken : fresh;
    final emptyFiltered = queue.hasValue && shown.isEmpty && filter.isActive;
    return AppPage(
      title: emptyFiltered ? 'Событий нет' : 'События',
      showBack: false,
      onRefresh: _refresh,
      children: [
        Row(children: [
          Flexible(child: PillTab(label: 'Новые · ${fresh.length}', selected: !_inWorkTab, onTap: () => setState(() => _inWorkTab = false))),
          const SizedBox(width: 8),
          Flexible(child: PillTab(label: 'В работе · ${taken.length}', selected: _inWorkTab, onTap: () => setState(() => _inWorkTab = true))),
          const SizedBox(width: 12),
          FilterRoundButton(active: filter.isActive, onTap: () => _openFilter(all)),
        ]),
        if (filter.isActive)
          Padding(
            padding: const EdgeInsets.only(top: 12),
            child: Wrap(spacing: 8, runSpacing: 8, children: [
              for (final l in filter.labels) StatusBadge(label: l, kind: BadgeKind.neutral),
            ]),
          ),
        const SizedBox(height: 16),
        AsyncBody(
          value: queue,
          onRetry: () => ref.invalidate(eventQueueProvider),
          loading: const LoadingSkeleton(blocks: [76, 76, 76, 76, 76]),
          data: (q) {
            if (shown.isEmpty) {
              return NoEventsView(filters: filter.labels, loadedAt: q.loadedAt, inWorkTab: _inWorkTab, onReset: () => ref.read(eventFilterProvider.notifier).reset());
            }
            return Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
              _EventList(items: shown.take(_maxRows).toList(), inWork: _inWorkTab, onLongPress: _openActions),
              Padding(
                padding: const EdgeInsets.only(top: 12, left: 4, right: 4),
                child: Text(
                  [
                    if (shown.length > _maxRows) 'Показаны первые $_maxRows из ${shown.length}, уточните фильтр',
                    'Данные на ${fmtTime(q.loadedAt)}',
                    'удерживайте строку, чтобы ${_inWorkTab ? 'вернуть событие в новые' : 'взять событие в работу'}',
                  ].join(' · '),
                  style: AppText.small,
                ),
              ),
            ]);
          },
        ),
      ],
    );
  }

  Future<void> _openActions(QueueEvent e) async {
    final taken = ref.read(inWorkProvider).contains(e.id);
    await showModalBottomSheet<void>(
      useRootNavigator: true,
      context: context,
      showDragHandle: true,
      isScrollControlled: true,
      backgroundColor: AppColors.surface,
      builder: (c) => SafeArea(
        child: SingleChildScrollView(
          padding: const EdgeInsets.fromLTRB(AppSpacing.gutter, 0, AppSpacing.gutter, 16),
          child: Column(crossAxisAlignment: CrossAxisAlignment.start, mainAxisSize: MainAxisSize.min, children: [
            Text(e.title, style: AppText.subtitle),
            const SizedBox(height: 4),
            Text(e.details, style: AppText.caption),
            const SizedBox(height: 8),
            AppTag(kind: e.category.tag),
            const SizedBox(height: 20),
            SizedBox(
              width: double.infinity,
              child: PrimaryButton(
                label: taken ? 'Вернуть в новые' : 'Взять в работу',
                onPressed: () {
                  final n = ref.read(inWorkProvider.notifier);
                  taken ? n.release(e.id) : n.take(e.id);
                  Navigator.of(c).pop();
                },
              ),
            ),
            if (e.link != null) ...[
              const SizedBox(height: 10),
              SizedBox(
                width: double.infinity,
                child: SecondaryButton(
                  label: 'Открыть рейс',
                  onPressed: () {
                    Navigator.of(c).pop();
                    context.push(e.link!);
                  },
                ),
              ),
            ],
            const SizedBox(height: 10),
            Text('Отметка «В работе» хранится на этом устройстве: сервер пока не хранит обработку событий.', style: AppText.small),
          ]),
        ),
      ),
    );
  }

  Future<void> _openFilter(List<QueueEvent> all) async {
    final routes = {for (final e in all) e.routeNumber}.where((r) => r.isNotEmpty).toList()..sort((a, b) => (int.tryParse(a) ?? 1 << 30).compareTo(int.tryParse(b) ?? 1 << 30));
    await showModalBottomSheet<void>(
      useRootNavigator: true,
      context: context,
      showDragHandle: true,
      isScrollControlled: true,
      backgroundColor: AppColors.surface,
      builder: (c) => SafeArea(
        child: Consumer(builder: (context, ref, _) {
          final f = ref.watch(eventFilterProvider);
          final n = ref.read(eventFilterProvider.notifier);
          return ConstrainedBox(
            constraints: BoxConstraints(maxHeight: MediaQuery.sizeOf(context).height * 0.8),
            child: SingleChildScrollView(
              padding: const EdgeInsets.fromLTRB(AppSpacing.gutter, 0, AppSpacing.gutter, 16),
              child: Column(crossAxisAlignment: CrossAxisAlignment.start, mainAxisSize: MainAxisSize.min, children: [
                Text('Фильтры событий', style: AppText.title),
                const SizedBox(height: 16),
                Text('Тип', style: AppText.caption),
                const SizedBox(height: 8),
                Wrap(spacing: 8, runSpacing: 8, children: [
                  PillTab(label: 'Все', selected: f.category == null, onTap: () => n.set(EventFilter(route: f.route))),
                  PillTab(label: 'Нарушения', selected: f.category == EventCategory.violation, onTap: () => n.set(EventFilter(category: EventCategory.violation, route: f.route))),
                  PillTab(label: 'Качество данных', selected: f.category == EventCategory.quality, onTap: () => n.set(EventFilter(category: EventCategory.quality, route: f.route))),
                  PillTab(label: 'Справочно', selected: f.category == EventCategory.reference, onTap: () => n.set(EventFilter(category: EventCategory.reference, route: f.route))),
                ]),
                const SizedBox(height: 20),
                Text('Маршрут', style: AppText.caption),
                const SizedBox(height: 8),
                Wrap(spacing: 8, runSpacing: 8, children: [
                  PillTab(label: 'Все', selected: f.route == null, onTap: () => n.set(EventFilter(category: f.category))),
                  for (final r in {...routes, ?f.route})
                    PillTab(label: '№ $r', selected: f.route == r, onTap: () => n.set(EventFilter(category: f.category, route: r))),
                ]),
                const SizedBox(height: 24),
                SizedBox(width: double.infinity, child: PrimaryButton(label: 'Готово', onPressed: () => Navigator.of(c).pop())),
                if (f.isActive) ...[
                  const SizedBox(height: 10),
                  SizedBox(width: double.infinity, child: SecondaryButton(label: 'Сбросить фильтры', onPressed: n.reset)),
                ],
              ]),
            ),
          );
        }),
      ),
    );
  }
}

/// Карточка со строками событий; между категориями - разделитель.
class _EventList extends StatelessWidget {
  const _EventList({required this.items, required this.inWork, required this.onLongPress});
  final List<QueueEvent> items;
  final bool inWork;
  final ValueChanged<QueueEvent> onLongPress;

  @override
  Widget build(BuildContext context) => AppCard(
        padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 6),
        child: Column(children: [
          for (var i = 0; i < items.length; i++) ...[
            if (i > 0 && items[i].category != items[i - 1].category) const Divider(height: 12, thickness: 1, color: AppColors.divider),
            _EventRow(event: items[i], inWork: inWork, onLongPress: () => onLongPress(items[i])),
          ],
        ]),
      );
}

/// Строка события: плитка с иконкой, заголовок, детали, тег; нажатие открывает рейс или доказательства.
class _EventRow extends StatelessWidget {
  const _EventRow({required this.event, required this.inWork, required this.onLongPress});
  final QueueEvent event;
  final bool inWork;
  final VoidCallback onLongPress;

  @override
  Widget build(BuildContext context) {
    final link = event.link;
    return Semantics(
      onLongPressHint: inWork ? 'вернуть в новые' : 'взять в работу',
      child: GestureDetector(
        onLongPress: onLongPress,
        child: ListRowTile(
          title: event.title,
          subtitle: event.details,
          icon: event.icon,
          iconBg: event.category.tileBg,
          iconColor: event.category.tileFg,
          tag: Wrap(spacing: 6, runSpacing: 6, children: [
            AppTag(kind: event.category.tag),
            if (inWork) const AppTag(kind: TagKind.reference, label: 'В работе'),
          ]),
          onTap: link == null ? onLongPress : () => context.push(link),
        ),
      ),
    );
  }
}
