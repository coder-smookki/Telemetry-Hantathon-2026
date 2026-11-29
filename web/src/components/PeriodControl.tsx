/**
 * Выбор периода, общий для списка рейсов и сводки: фильтр-чип с
 * предустановками (сегодня, вчера, последние 7 и 30 дней, свой период и,
 * для рейсов, все дни плана) и поля дат своего периода. Выбор «Свой
 * период» подставляет даты действующего периода. Свой период применяется
 * сразу, как только обе даты верны; иначе под полями видна причина, а
 * действует прежний период. Период хранит адрес страницы: компонент только
 * сообщает новый период через onChange.
 */
import { useId, useState } from 'react';
import { ALL_DAYS_LABEL, isDay, PERIOD_PRESETS, rangeError, type DayRange, type Period, type PeriodQuery } from '../domain/period';
import { Icon } from './Icon';
import { FilterSelect } from './ui';

/**
 * Выбор периода: period - действующий период, today - сегодняшний день,
 * allowAll - есть вариант «все дни плана», maxDays - наибольшая длина
 * своего периода, max - последний допустимый день.
 */
export function PeriodControl({ period, today, onChange, allowAll = false, maxDays, max }: { period: Period; today: string; onChange: (q: PeriodQuery) => void; allowAll?: boolean; maxDays?: number; max?: string }) {
  const options = [...PERIOD_PRESETS.map((p) => ({ value: p.id === 'today' ? '' : p.id, label: p.label })), ...(allowAll ? [{ value: 'all', label: ALL_DAYS_LABEL }] : [])];
  const select = (value: string) => {
    if (value === 'custom') {
      const r = period.range ?? { from: today, to: today };
      onChange({ period: 'custom', from: r.from, to: r.to });
      return;
    }
    onChange({ period: value, from: '', to: '' });
  };
  return (
    <span className="period">
      <FilterSelect label="Период" value={period.preset === 'today' ? '' : period.preset} options={options} onChange={select} />
      {period.preset === 'custom' && period.range ? (
        <CustomRange
          range={period.range}
          maxDays={maxDays}
          max={max}
          onApply={(r) => {
            onChange({ period: 'custom', from: r.from, to: r.to });
          }}
        />
      ) : null}
    </span>
  );
}

/**
 * Поля дат своего периода: правка хранится до тех пор, пока период не
 * станет верным, и тогда применяется; новый период извне (адрес,
 * предустановка) заменяет правку.
 */
function CustomRange({ range, onApply, maxDays, max }: { range: DayRange; onApply: (r: DayRange) => void; maxDays?: number | undefined; max?: string | undefined }) {
  const [draft, setDraft] = useState(range);
  const [applied, setApplied] = useState(range);
  const errorId = useId();
  if (applied.from !== range.from || applied.to !== range.to) {
    setApplied(range);
    setDraft(range);
  }
  const error = rangeError(draft, { maxDays, max });
  const edit = (next: DayRange) => {
    setDraft(next);
    if (rangeError(next, { maxDays, max }) === null) {
      onApply(next);
    }
  };
  return (
    <span className="period__dates">
      <label className="period__field">
        <span aria-hidden="true">с</span>
        <input
          className="period__input"
          type="date"
          aria-label="Начало периода"
          value={draft.from}
          max={max}
          aria-invalid={error ? true : undefined}
          aria-describedby={error ? errorId : undefined}
          onChange={(e) => {
            edit({ ...draft, from: e.target.value });
          }}
        />
      </label>
      <label className="period__field">
        <span aria-hidden="true">по</span>
        <input
          className="period__input"
          type="date"
          aria-label="Конец периода"
          value={draft.to}
          min={isDay(draft.from) ? draft.from : undefined}
          max={max}
          aria-invalid={error ? true : undefined}
          aria-describedby={error ? errorId : undefined}
          onChange={(e) => {
            edit({ ...draft, to: e.target.value });
          }}
        />
      </label>
      <span className="period__error" id={errorId} role="status" aria-live="polite">
        {error ? (
          <>
            <Icon name="alert" size={16} />
            {error}
          </>
        ) : null}
      </span>
    </span>
  );
}
