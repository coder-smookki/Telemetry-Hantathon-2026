import { describe, expect, it } from 'vitest';
import { makeEvent, makeTrip, makeVerdict } from '../testing/fixtures';
import {
  attentionRank,
  criterionView,
  eventDuration,
  eventKind,
  explainVerdict,
  lifecycleView,
  needsAttention,
  parseChangeReason,
  reasonText,
  resultView,
  statusPhrase,
  statusView,
  stopStatusView,
  triView,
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

  it('ranks trips that need attention', () => {
    expect(needsAttention(makeTrip({ result: 'FAIL' }))).toBe(true);
    expect(needsAttention(makeTrip({ result: 'UNKNOWN', reason_codes: ['OBSERVATION_GAP'] }))).toBe(true);
    expect(needsAttention(makeTrip({ result: 'PASS' }))).toBe(false);
    expect(needsAttention(makeTrip({ lifecycle: 'SCHEDULED', result: 'FAIL' }))).toBe(false);
    expect(attentionRank(makeTrip({ result: 'FAIL', lifecycle: 'IN_PROGRESS' }))).toBe(0);
    expect(attentionRank(makeTrip({ result: 'FAIL', lifecycle: 'FINISHED' }))).toBe(1);
  });
});
