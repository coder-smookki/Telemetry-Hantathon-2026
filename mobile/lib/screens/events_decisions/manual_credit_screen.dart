import 'package:flutter/material.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';

import '../../data/labels.dart';
import '../../data/models.dart';
import '../../data/providers.dart';
import '../../data/transit_repository.dart';
import '../../session/session.dart';
import '../../theme/tokens.dart';
import '../../widgets/app_scaffold.dart';
import '../../widgets/components.dart';
import '../../widgets/inputs.dart';
import '../../widgets/state_views.dart';
import '../trips/trip_common.dart';
import 'decision_state.dart';
import 'ed_widgets.dart';
import 'event_queue.dart';

/// Ручной зачёт (макет M29, /trips/:id/decision): текущий вердикт, выбор
/// «Зачёт / Незачёт», обязательная причина, комментарий до 500 символов,
/// ссылка на документ и сохранение через POST /api/v1/trips/{id}/decision.
/// Доступно только диспетчеру (Me.canDecide).
class ManualCreditScreen extends ConsumerStatefulWidget {
  const ManualCreditScreen({super.key, required this.tripId});
  final String tripId;

  @override
  ConsumerState<ManualCreditScreen> createState() => _ManualCreditScreenState();
}

class _ManualCreditScreenState extends ConsumerState<ManualCreditScreen> {
  final _comment = TextEditingController();
  final _doc = TextEditingController();
  Tri? _result;
  String? _preset;
  bool _showDoc = false;
  bool _busy = false;
  ApiFailure? _failure;
  String? _invalid;

  @override
  void dispose() {
    _comment.dispose();
    _doc.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final me = ref.watch(meProvider);
    if (me == null || !me.canDecide) {
      final role = me == null ? '' : ' Роль «${roleLabel(me.role)}» видит решение и историю, но не меняет итог рейса.';
      return AppPage(title: 'Ручной зачёт', showBack: true, children: [NoAccessView(message: 'Ручное решение принимает диспетчер.$role')]);
    }
    final trip = ref.watch(tripProvider(widget.tripId));
    final result = _result ?? (trip.value?.verdict.result == Tri.pass ? Tri.fail : Tri.pass);
    final title = result == Tri.fail ? 'Ручной незачёт' : 'Ручной зачёт';
    return AppPage(
      title: title,
      showBack: true,
      children: [
        AsyncBody(
          value: trip,
          onRetry: () => ref.invalidate(tripProvider(widget.tripId)),
          loading: const LoadingSkeleton(blocks: [140, 56, 64, 140, 56]),
          data: (d) => _form(d, result, me),
        ),
      ],
    );
  }

  Widget _form(TripDetail d, Tri result, Me me) {
    final v = d.verdict;
    final t = summaryWithWindow(d);
    final (_, kind) = tripBadge(t.lifecycle, v.status, v.result);
    final chip = '${triLabel(v.result)} · ${v.status == VerdictStatus.finalStatus ? 'оконч.' : 'предв.'} · рев. ${v.revision}';
    final presets = reasonPresets[result] ?? const <String>[];
    final scheduled = t.lifecycle == Lifecycle.scheduled;
    final word = result == Tri.fail ? 'незачёт' : 'зачёт';
    return AppCard(
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, children: [
        Text(tripLine(t), style: AppText.title),
        const SizedBox(height: 12),
        Wrap(spacing: 8, runSpacing: 8, children: [
          StatusBadge(label: chip, kind: kind),
          if (v.manual != null) const StatusBadge(label: 'Ручное решение', kind: BadgeKind.neutral),
        ]),
        if (v.manual != null) ...[
          const SizedBox(height: 12),
          NoticeBox(tone: NoticeTone.warn, title: 'По рейсу уже есть ручное решение', text: '${triLabel(v.manual!.result)}: ${v.manual!.reason}. Новое решение заменит его следующей ревизией, история сохранится.'),
        ],
        if (scheduled) ...[
          const SizedBox(height: 12),
          const NoticeBox(tone: NoticeTone.warn, title: 'Рейс ещё не начался', text: 'Ручное решение можно принять после старта рейса, когда появится автоматический вердикт.'),
        ],
        const SizedBox(height: 16),
        ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 280),
          child: SegmentedControl<Tri>(
            items: const {Tri.pass: 'Зачёт', Tri.fail: 'Незачёт'},
            value: result,
            onChanged: (r) => setState(() {
              _result = r;
              if (_preset != null && !(reasonPresets[r] ?? const []).contains(_preset)) _preset = null;
              _invalid = null;
            }),
          ),
        ),
        const SizedBox(height: 16),
        AppSelect<String>(
          label: 'Причина (обязательно)',
          hint: 'Выберите причину',
          items: {for (final p in presets) p: p},
          value: _preset,
          onChanged: (p) => setState(() {
            _preset = p;
            _invalid = null;
          }),
        ),
        const SizedBox(height: 16),
        CountedTextArea(controller: _comment, label: _preset == reasonOther ? 'Комментарий (обязательно)' : 'Комментарий', hint: 'Например: перекрытие ул. Мира по распоряжению № 214, объезд согласован.', minLines: 3),
        const SizedBox(height: 12),
        if (!_showDoc)
          Align(alignment: Alignment.centerLeft, child: SecondaryButton(label: 'Приложить документ', icon: 'icon-file-text', onPressed: () => setState(() => _showDoc = true)))
        else ...[
          Text('Документ', style: AppText.caption),
          const SizedBox(height: 6),
          TextField(
            controller: _doc,
            maxLength: 120,
            style: AppText.body,
            textInputAction: TextInputAction.done,
            decoration: InputDecoration(
              hintText: 'Номер распоряжения или ссылка',
              counterText: '',
              suffixIcon: IconButton(
                tooltip: 'Убрать документ',
                icon: const AppIcon('icon-x', size: 18, color: AppColors.text2),
                onPressed: () => setState(() {
                  _doc.clear();
                  _showDoc = false;
                }),
              ),
            ),
          ),
          const SizedBox(height: 4),
          Text('Номер или ссылка попадёт в причину решения и в журнал.', style: AppText.small),
        ],
        if (_invalid != null) ...[
          const SizedBox(height: 16),
          NoticeBox(tone: NoticeTone.warn, text: _invalid!),
        ],
        if (_failure != null) ...[
          const SizedBox(height: 16),
          NoticeBox(
            tone: NoticeTone.danger,
            title: _failure!.kind == FailureKind.conflict ? 'Решение не сохранено: рейс ещё не оценён' : 'Решение не сохранено: ${_failure!.title.toLowerCase()}',
            text: _failure!.kind == FailureKind.conflict ? 'Сервер ещё не вынес автоматический вердикт по рейсу (409). Обновите карточку и повторите позже.' : _failure!.hint,
            footer: _failure!.requestId == null ? null : Padding(padding: const EdgeInsets.only(top: 6), child: SelectableText('Код запроса: ${_failure!.requestId}', style: AppText.small)),
          ),
        ],
        const SizedBox(height: 20),
        SizedBox(
          width: double.infinity,
          child: PrimaryButton(label: 'Сохранить ручной $word', busy: _busy, onPressed: scheduled ? null : () => _save(d, result, me)),
        ),
        const SizedBox(height: 10),
        Text('Исходный трек и доказательства не меняются: сервер создаст новую ревизию, запись попадёт в журнал.', style: AppText.small),
      ]),
    );
  }

  /// Проверка формы; null, если причину можно отправлять.
  String? _validate(String reason) {
    if (_preset == null) return 'Выберите причину: она сохранится в истории решения.';
    if (_preset == reasonOther && _comment.text.trim().length < reasonMin) return 'Для причины «Другое» опишите её в комментарии: не меньше $reasonMin символов.';
    if (reason.trim().length < reasonMin) return 'Причина слишком короткая: нужно не меньше $reasonMin символов.';
    if (reason.runes.length > reasonMax) return 'Причина вместе с комментарием и документом длиннее $reasonMax символов (сейчас ${reason.runes.length}). Сократите текст.';
    return null;
  }

  Future<void> _save(TripDetail before, Tri result, Me me) async {
    FocusScope.of(context).unfocus();
    final reason = composeReason(_preset, _comment.text, _doc.text);
    final invalid = _validate(reason);
    if (invalid != null) {
      setState(() {
        _invalid = invalid;
        _failure = null;
      });
      return;
    }
    setState(() {
      _result = result;
      _busy = true;
      _invalid = null;
      _failure = null;
    });
    try {
      final after = await ref.read(repositoryProvider).decide(widget.tripId, result: result, reason: reason);
      if (!mounted) return;
      final by = '${shortName(me.name.isEmpty ? roleLabel(me.role) : me.name)}, ${roleLabel(me.role).toLowerCase()}';
      ref.read(lastDecisionProvider.notifier).set(SavedDecision.fromSave(before: before, after: after, result: result, reason: reason, by: by));
      ref.invalidate(tripProvider(widget.tripId));
      ref.invalidate(revisionsProvider(widget.tripId));
      ref.invalidate(tripsProvider);
      ref.invalidate(eventQueueProvider);
      context.pushReplacement('/trips/${Uri.encodeComponent(widget.tripId)}/decision/saved');
    } on ApiFailure catch (e) {
      if (mounted) {
        setState(() {
          _busy = false;
          _failure = e;
        });
      }
    } on Object {
      if (mounted) {
        setState(() {
          _busy = false;
          _failure = const ApiFailure(FailureKind.server);
        });
      }
    }
  }
}
