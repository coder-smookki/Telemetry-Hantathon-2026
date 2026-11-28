import { describe, expect, it } from 'vitest';
import { makeEvent, makeTrip, makeVerdict } from '../testing/fixtures';
import {
  attentionRank,
  criterionView,
  eventDuration,
  eventKind,
  explainVerdict,
  isManual,
  lifecycleView,
  manualLine,
  manualView,
  needsAttention,
  parseChangeReason,
  reasonText,
  resultView,
  statusPhrase,
  statusView,
  stopStatusView,
  triView,
  verdictResultView,
} from './verdict';

describe('verdict presentation', () => {
  it('labels results with text and glyph, not only colour', () => {
    expect(resultView('PASS', 'FINISHED')).toEqual({ label: 'Зачёт', tone: 'pass', glyph: 'check' });
    expect(resultView('FAIL', 'FINISHED')).toEqual({ label: 'Незачёт', tone: 'fail', glyph: 'cross' });
    expect(resultView('UNKNOWN', 'IN_PROGRESS')).toEqual({ label: 'Не определён', tone: 'unknown', glyph: 'question' });
    expect(resultView('UNKNOWN', 'SCHEDULED').label).toBe('Не начат');
  });

  it('distinguishes provisional and final status', () => {
    expect(statusPhrase('PROVISIONAL')).toBe('Предварительное решение');
    expect(statusPhrase('FINAL')).toBe('Окончательное решение');
    expect(statusView('PROVISIONAL').label).toBe('Предварительный');
    expect(statusView('FINAL').label).toBe('Окончательный');
    expect(lifecycleView('IN_PROGRESS').label).toBe('В пути');
  });

  it('maps criteria to the three states and disabled', () => {
    expect(criterionView({ enabled: true, state: 'PASS' }).label).toBe('выполнен');
    expect(criterionView({ enabled: true, state: 'FAIL' }).label).toBe('не выполнен');
    expect(criterionView({ enabled: true, state: 'UNKNOWN' }).label).toBe('неизвестно');
    expect(criterionView({ enabled: false, state: 'UNKNOWN' }).label).toBe('отключён');
    expect(triView('UNKNOWN').glyph).toBe('question');
  });

  it('translates reason codes and keeps unknown codes', () => {
    expect(reasonText('OFF_ROUTE')).toBe('Сход с маршрута');
    expect(reasonText('INSUFFICIENT_EVIDENCE')).toBe('Недостаточно данных, чтобы доказать выполнение');
    expect(reasonText('SOMETHING_NEW')).toBe('SOMETHING_NEW');
  });

  it('labels stop statuses and event kinds', () => {
    expect(stopStatusView('LATE')).toEqual({ label: 'Позже допуска', tone: 'fail', glyph: 'alert' });
    expect(stopStatusView('PENDING').label).toBe('Ожидается');
    expect(stopStatusView('UNKNOWN').tone).toBe('unknown');
    expect(eventKind('OFF_ROUTE')).toEqual({ label: 'Сход с маршрута', category: 'violation', tone: 'fail' });
    expect(eventKind('POSITION_SPIKE').category).toBe('quality');
    expect(eventKind('NEW_TYPE').label).toBe('NEW_TYPE');
  });

  it('parses change reasons produced by the engine', () => {
    expect(parseChangeReason('late data: PASS->FAIL; C PASS->FAIL; reasons []->[OFF_ROUTE]')).toEqual({
      triggers: ['поздние данные'],
      changes: ['итог: Зачёт -> Незачёт', 'критерий C (трасса): выполнен -> не выполнен', 'причины: нет -> Сход с маршрута'],
    });
    expect(parseChangeReason('trip finished, new data: IN_PROGRESS->FINISHED; PROVISIONAL->FINAL; OFF_ROUTE added')).toEqual({
      triggers: ['рейс завершён', 'новые данные'],
      changes: ['рейс: в пути -> завершён', 'статус: предварительный -> окончательный', 'добавлено событие: сход с маршрута'],
    });
    expect(parseChangeReason('new data: initial evaluation').changes).toEqual(['первая оценка']);
    expect(parseChangeReason('recompute: evidence complete false->true; stop statuses changed').changes).toEqual([
      'доказательства стали полными',
      'изменились статусы остановок',
    ]);
    expect(parseChangeReason('something odd')).toEqual({ triggers: [], changes: ['something odd'] });
    expect(parseChangeReason(undefined)).toEqual({ triggers: [], changes: [] });
  });

  it('explains a final fail by deviation', () => {
    const lines = explainVerdict(makeVerdict());
    expect(lines[0]).toBe('Трасса: 1 подтверждённый сход с маршрута, наибольшее удаление 186 м.');
    expect(lines[1]).toBe('Остановки: посещено 4 из 4, в окне допуска 4, требуется 2.');
    expect(lines[2]).toBe('Контрольные пункты: в окне допуска 2 из 2.');
  });

  it('explains insufficient evidence and unknown trace', () => {
    const v = makeVerdict({
      criterion_c: { enabled: true, state: 'UNKNOWN' },
      violations: [],
      reason_codes: ['INSUFFICIENT_EVIDENCE'],
    });
    const lines = explainVerdict(v);
    expect(lines[0]).toBe('Трасса: данных недостаточно, чтобы доказать проезд без схода.');
    expect(lines.at(-1)).toContain('недостаточно данных');
  });

  it('ignores unconfirmed deviations when explaining', () => {
    const v = makeVerdict({ criterion_c: { enabled: true, state: 'PASS' }, violations: [makeEvent({ confirmed: false })] });
    expect(explainVerdict(v)[0]).toBe('Трасса: сходов с маршрута не обнаружено.');
  });

  it('shows the duration bound only when it differs', () => {
    expect(eventDuration(makeEvent({ observed_duration_s: 84, max_duration_s: 100 }))).toBe('1 мин 24 с (не более 1 мин 40 с)');
    expect(eventDuration(makeEvent({ observed_duration_s: 84, max_duration_s: 84 }))).toBe('1 мин 24 с');
  });

  it('ranks trips that need attention, decisions first', () => {
    expect(needsAttention(makeTrip({ result: 'FAIL' }))).toBe(true);
    expect(needsAttention(makeTrip({ result: 'UNKNOWN', reason_codes: ['OBSERVATION_GAP'] }))).toBe(true);
    expect(needsAttention(makeTrip({ result: 'PASS' }))).toBe(false);
    expect(needsAttention(makeTrip({ lifecycle: 'SCHEDULED', result: 'FAIL' }))).toBe(false);
    expect(needsAttention(makeTrip({ lifecycle: 'FINISHED', result: 'PASS', reason_codes: ['INSUFFICIENT_EVIDENCE', 'MANUAL_CREDIT'] }))).toBe(false);
    expect(attentionRank(makeTrip({ lifecycle: 'FINISHED', status: 'FINAL', result: 'FAIL', reason_codes: ['INSUFFICIENT_EVIDENCE'] }))).toBe(0);
    expect(attentionRank(makeTrip({ result: 'FAIL', lifecycle: 'IN_PROGRESS' }))).toBe(1);
    expect(attentionRank(makeTrip({ result: 'FAIL', lifecycle: 'FINISHED' }))).toBe(2);
  });

  it('shows the manual decision instead of the automatic result, keeping the automatic one', () => {
    const manual = { trip_id: 'SYN-V1-01F', tenant_id: 'default', result: 'PASS' as const, reason: 'Подтверждено маяками', decided_by: 'disp-1', decided_at: '2026-11-28T05:00:00Z' };
    const v = makeVerdict({ result: 'PASS', manual, auto_result: 'FAIL', reason_codes: ['MANUAL_CREDIT'] });
    expect(verdictResultView(v)).toEqual({ label: 'Ручной зачёт', tone: 'pass', glyph: 'check' });
    expect(verdictResultView(makeVerdict())).toEqual({ label: 'Незачёт', tone: 'fail', glyph: 'cross' });
    expect(manualView({ result: 'FAIL' }).label).toBe('Ручной незачёт');
    expect(manualLine(manual)).toBe('Ручной зачёт: disp-1, 28.11 05:00:00. Причина: «Подтверждено маяками»');
    expect(explainVerdict(v)[0]).toBe('Ручной зачёт диспетчера заменяет автоматический итог (Незачёт); новые данные его не меняют, пока решение не отменят.');
    expect(isManual(makeTrip({ reason_codes: ['MANUAL_FAIL'] }))).toBe(true);
  });

  it('names the new reasons and events with ГЛОНАСС/GPS wording', () => {
    expect(reasonText('MANUAL_CREDIT')).toBe('Ручной зачёт диспетчера');
    expect(reasonText('GNSS_INTERFERENCE')).toContain('ГЛОНАСС/GPS');
    expect(reasonText('GNSS_GROUP_SPOOF')).toBe('Групповая подмена ГЛОНАСС/GPS');
    expect(reasonText('ODOMETER_DETOUR')).toContain('одометру');
    expect(reasonText('ROUTE_NOT_COMPLETED')).toBe('Маршрут пройден не полностью');
    expect(reasonText('OBSERVATION_GAP')).toBe('Длинный разрыв в данных ГЛОНАСС/GPS');
    expect(eventKind('ODOMETER_DETOUR').category).toBe('violation');
    expect(eventKind('GNSS_INTERFERENCE').category).toBe('quality');
    expect(eventKind('OBSERVATION_GAP').label).toBe('Разрыв данных ГЛОНАСС/GPS');
  });

  it('translates every change reason the engine writes without Latin words', () => {
    const engineReasons = [
      'trip finished, late data: IN_PROGRESS->FINISHED; PROVISIONAL->FINAL; OFF_ROUTE added; OBSERVATION_GAP removed',
      'new data: initial evaluation',
      'data near the trip window: evidence bounds changed',
      'interference zone changed: OFF_ROUTE removed; FAIL->UNKNOWN; C FAIL->UNKNOWN; reasons [OFF_ROUTE]->[GNSS_INTERFERENCE]',
      'recompute: violation bounds changed; stop statuses changed; evidence complete false->true',
      'new data: auto FAIL->PASS; manual PASS kept',
      'late data: manual decision changed',
      'ручное решение отменено: PASS->FAIL; reasons [MANUAL_CREDIT,OFF_ROUTE]->[OFF_ROUTE]',
    ];
    for (const raw of engineReasons) {
      const v = parseChangeReason(raw);
      const text = [...v.triggers, ...v.changes].join(' ');
      expect(text.replace(/глонасс\/gps/gi, ''), raw).not.toMatch(/[A-Za-z]{3,}/);
    }
    expect(parseChangeReason('interference zone changed: OFF_ROUTE removed').triggers).toEqual(['изменились зоны помех ГЛОНАСС/GPS']);
    expect(parseChangeReason('new data: auto FAIL->PASS; manual PASS kept').changes).toEqual(['автоматический итог: Незачёт -> Зачёт', 'ручное решение «Зачёт» остаётся в силе']);
  });

  it('keeps the dispatcher reason of a manual revision whole', () => {
    expect(parseChangeReason('ручной зачёт: ДТП; объезд согласован')).toEqual({ triggers: ['ручной зачёт'], changes: ['причина: ДТП; объезд согласован'] });
    expect(parseChangeReason('ручной незачёт: жалоба подтверждена').triggers).toEqual(['ручной незачёт']);
    expect(parseChangeReason('ручное решение отменено: PASS->FAIL').triggers).toEqual(['ручное решение отменено']);
  });
});
