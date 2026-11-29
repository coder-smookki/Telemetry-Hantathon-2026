/**
 * График сводки по дням: сверху - линия доли зачёта (своя шкала 0-100 %,
 * общая ось дней, без второй оси на столбцах), ниже на каждый день -
 * столбец из частей снизу вверх:
 * зачтено, не определено, не зачтено, не начались. Цвета - тона состояний
 * TL2 (зачёт, неизвестно, незачёт, не начат); порядок частей выбран так,
 * что соседние цвета различимы и при нарушениях цветового зрения, а между
 * частями остаётся зазор 2 px. Числа дня показывает подсказка при
 * наведении и при выборе дня стрелками с клавиатуры; те же числа - в
 * таблице по дням под графиком. SVG рисуется в пикселях ширины контейнера,
 * чтобы подписи осей не масштабировались вместе с графиком.
 */
import { useEffect, useRef, useState, type KeyboardEvent } from 'react';
import { formatShare, plural } from '../domain/format';
import { formatDay, formatDayShort } from '../domain/period';
import { breakdown, type Breakdown, type PeriodDay } from '../domain/summary';
import { Empty } from './ui';

/** Части столбца снизу вверх: поле разбивки, подпись и модификатор класса. */
export const DAY_SERIES = [
  { key: 'passed', label: 'Зачтено', tone: 'passed' },
  { key: 'undetermined', label: 'Не определено', tone: 'undetermined' },
  { key: 'failed', label: 'Не зачтено', tone: 'failed' },
  { key: 'notStarted', label: 'Не начались', tone: 'scheduled' },
] as const satisfies readonly { key: keyof Breakdown; label: string; tone: string }[];

/** Высота полосы доли зачёта над столбцами, px. */
const RATE_H = 64;
/** Верх полосы доли зачёта, px. */
const RATE_TOP = 14;
/** Высота графика с полосой доли зачёта и подписями оси дней, px. */
const HEIGHT = 330;
/** Поля области столбцов: сверху (под полосой доли), снизу (подписи дней), слева (деления), справа, px. */
const PAD = { top: RATE_TOP + RATE_H + 34, bottom: 28, left: 44, right: 8 };
/** Зазор между частями столбца, px. */
const GAP = 2;
/** Наибольшая ширина столбца, px. */
const BAR_MAX = 24;
/** Наименьшая ширина места под подпись дня, px. */
const LABEL_W = 46;
/** Ширина подсказки дня, px (как в стилях .day-chart__tip). */
const TIP_W = 176;

/** Шаг делений оси значений: 1, 2 или 5 на степень десяти, не больше ticks делений до max; не меньше 1. */
export function axisStep(max: number, ticks = 4): number {
  if (max <= ticks) {
    return 1;
  }
  const raw = max / ticks;
  const mag = 10 ** Math.floor(Math.log10(raw));
  const step = [1, 2, 5, 10].map((m) => m * mag).find((s) => s >= raw) ?? 10 * mag;
  return Math.max(1, Math.round(step));
}

/** Путь прямоугольника со скруглёнными верхними углами радиуса r (основание прямое). */
function topRounded(x: number, y: number, w: number, h: number, r: number): string {
  const rr = Math.min(r, w / 2, h);
  const f = (v: number) => v.toFixed(1);
  return `M${f(x)},${f(y + h)}V${f(y + rr)}Q${f(x)},${f(y)} ${f(x + rr)},${f(y)}H${f(x + w - rr)}Q${f(x + w)},${f(y)} ${f(x + w)},${f(y + rr)}V${f(y + h)}Z`;
}

/** Часть столбца на графике. */
interface Segment {
  tone: string;
  y: number;
  h: number;
}

/** Части столбца разбивки b при высоте px на рейс от основания base: снизу вверх, с зазором между частями. */
function segments(b: Breakdown, px: number, base: number): Segment[] {
  const out: Segment[] = [];
  let level = 0;
  for (const s of DAY_SERIES) {
    const v = b[s.key];
    if (v <= 0) {
      continue;
    }
    const bottom = base - level * px - (out.length > 0 ? GAP : 0);
    const top = base - (level + v) * px;
    level += v;
    if (bottom - top >= 0.5) {
      out.push({ tone: s.tone, y: top, h: bottom - top });
    }
  }
  return out;
}

/** День графика: разбивка (null - нет ответа сервера) и число рейсов. */
interface ChartRow {
  day: string;
  b: Breakdown | null;
  total: number;
}

/** Подсказка дня row: числа частей столбца в порядке легенды и всего рейсов. */
function Tip({ row }: { row: ChartRow }) {
  const b = row.b;
  return (
    <>
      <p className="day-chart__tip-title">{formatDay(row.day)}</p>
      {b ? (
        <>
          {DAY_SERIES.map((s) => (
            <p className="day-chart__tip-row" key={s.key}>
              <span className={`day-chart__line day-chart__key--${s.tone}`} aria-hidden="true" />
              <strong>{b[s.key]}</strong> {s.label.toLowerCase()}
            </p>
          ))}
          <p className="day-chart__tip-row day-chart__tip-total">
            <strong>{row.total.toLocaleString('ru-RU')}</strong> {plural(row.total, 'рейс', 'рейса', 'рейсов')} всего
          </p>
          <p className="day-chart__tip-row">
            <span className="day-chart__line day-chart__key--rate" aria-hidden="true" />
            <strong>{b.decided > 0 ? formatShare(b.passed / b.decided) : '-'}</strong> доля зачёта
          </p>
        </>
      ) : (
        <p>Нет ответа сервера</p>
      )}
    </>
  );
}

/** График рейсов по дням days. */
export function DayChart({ days }: { days: PeriodDay[] }) {
  const box = useRef<HTMLDivElement | null>(null);
  const [width, setWidth] = useState(720);
  const [active, setActive] = useState<number | null>(null);
  useEffect(() => {
    const el = box.current;
    if (!el || typeof ResizeObserver === 'undefined') {
      return;
    }
    const ro = new ResizeObserver((entries) => {
      const w = entries[0]?.contentRect.width ?? 0;
      if (w > 0) {
        setWidth(Math.max(240, Math.round(w)));
      }
    });
    ro.observe(el);
    return () => {
      ro.disconnect();
    };
  }, []);
  const rows: ChartRow[] = days.map((d) => ({ day: d.day, b: d.counts ? breakdown(d.counts) : null, total: d.counts?.trips_total ?? 0 }));
  const max = Math.max(0, ...rows.map((r) => r.total));
  if (max === 0 && rows.every((r) => r.b !== null)) {
    return (
      <div className="day-chart" ref={box}>
        <Empty title="Рейсов за период нет" text="Ни в один день периода в плане не было рейсов." icon="trips" />
      </div>
    );
  }
  const step = axisStep(max);
  const top = Math.max(step, Math.ceil(max / step) * step);
  const plotW = width - PAD.left - PAD.right;
  const plotH = HEIGHT - PAD.top - PAD.bottom;
  const base = PAD.top + plotH;
  const px = plotH / top;
  const band = plotW / Math.max(1, rows.length);
  const barW = Math.max(3, Math.min(BAR_MAX, band * 0.62));
  const every = Math.max(1, Math.ceil(rows.length / Math.max(1, Math.floor(plotW / LABEL_W))));
  const ticks = Array.from({ length: Math.round(top / step) + 1 }, (_, i) => i * step);
  const center = (i: number) => PAD.left + band * i + band / 2;
  const tipLeft = (i: number) => (center(i) > width / 2 ? Math.max(0, center(i) - band / 2 - 8 - TIP_W) : Math.min(width - TIP_W, center(i) + band / 2 + 8));
  const current = active === null ? undefined : rows[active];
  const rateY = (v: number) => RATE_TOP + (1 - v) * RATE_H;
  const ratePath = rows
    .map((r, i) => (r.b && r.b.decided > 0 ? { x: center(i), y: rateY(r.b.passed / r.b.decided) } : null))
    .reduce<{ d: string; open: boolean }>(
      (acc, p) => (p ? { d: `${acc.d}${acc.open ? 'L' : 'M'}${p.x.toFixed(1)},${p.y.toFixed(1)}`, open: true } : { d: acc.d, open: false }),
      { d: '', open: false },
    ).d;
  const move = (e: KeyboardEvent<SVGSVGElement>) => {
    const last = rows.length - 1;
    const next: Record<string, number> = { ArrowLeft: Math.max(0, (active ?? last) - 1), ArrowRight: Math.min(last, (active ?? -1) + 1), Home: 0, End: last };
    const to = next[e.key];
    if (to !== undefined) {
      e.preventDefault();
      setActive(to);
    }
  };
  return (
    <div className="day-chart" ref={box}>
      <ul className="legend day-chart__legend" aria-label="Обозначения графика">
        {DAY_SERIES.map((s) => (
          <li key={s.key}>
            <span className={`day-chart__key day-chart__key--${s.tone}`} aria-hidden="true" />
            {s.label}
          </li>
        ))}
        <li>
          <span className="day-chart__line day-chart__key--rate" aria-hidden="true" />
          Доля зачёта
        </li>
      </ul>
      <svg
        className="day-chart__svg"
        width="100%"
        height={HEIGHT}
        viewBox={`0 0 ${String(width)} ${String(HEIGHT)}`}
        role="group"
        aria-label="Рейсы по дням периода: сверху линия доли зачёта, снизу столбец дня, разбитый на зачтено, не определено, не зачтено и не начались. Стрелки влево и вправо выбирают день."
        tabIndex={0}
        onKeyDown={move}
        onFocus={() => {
          setActive((a) => a ?? rows.length - 1);
        }}
        onBlur={() => {
          setActive(null);
        }}
        onPointerLeave={() => {
          setActive(null);
        }}
      >
        <g aria-hidden="true">
          {ticks.map((v) => (
            <g key={v}>
              <line className="day-chart__grid" x1={PAD.left} x2={width - PAD.right} y1={base - v * px} y2={base - v * px} />
              <text className="day-chart__axis" x={PAD.left - 8} y={base - v * px} dy="0.32em" textAnchor="end">
                {v.toLocaleString('ru-RU')}
              </text>
            </g>
          ))}
          <text className="day-chart__axis day-chart__axis--title" x={PAD.left} y={RATE_TOP - 4}>
            Доля зачёта, %
          </text>
          {[0, 50, 100].map((v) => (
            <g key={`rate-${String(v)}`}>
              <line className={v === 0 ? 'day-chart__base' : 'day-chart__grid'} x1={PAD.left} x2={width - PAD.right} y1={rateY(v / 100)} y2={rateY(v / 100)} />
              <text className="day-chart__axis" x={PAD.left - 8} y={rateY(v / 100)} dy="0.32em" textAnchor="end">
                {v}
              </text>
            </g>
          ))}
          {ratePath ? <path className="day-chart__rate" d={ratePath} /> : null}
          {rows.map((r, i) =>
            r.b && r.b.decided > 0 ? <circle key={`dot-${r.day}`} className={`day-chart__dot ${active === i ? 'is-active' : ''}`} cx={center(i)} cy={rateY(r.b.passed / r.b.decided)} r={active === i ? 5 : 4} /> : null,
          )}
          <text className="day-chart__axis day-chart__axis--title" x={PAD.left} y={PAD.top - 10}>
            Рейсов в день
          </text>
          {rows.map((r, i) => {
            const x = center(i) - barW / 2;
            const segs = r.b ? segments(r.b, px, base) : [];
            return (
              <g key={r.day}>
                {active === i ? <rect className="day-chart__band" x={PAD.left + band * i} y={RATE_TOP} width={band} height={base - RATE_TOP} rx={4} /> : null}
                {r.b === null ? <rect className="day-chart__missing" x={x} y={base - 24} width={barW} height={24} rx={2} /> : null}
                {segs.map((s, k) =>
                  k === segs.length - 1 ? (
                    <path key={s.tone} className={`day-chart__seg day-chart__seg--${s.tone}`} d={topRounded(x, s.y, barW, s.h, 4)} />
                  ) : (
                    <rect key={s.tone} className={`day-chart__seg day-chart__seg--${s.tone}`} x={x} y={s.y} width={barW} height={s.h} />
                  ),
                )}
                {(rows.length - 1 - i) % every === 0 ? (
                  <text className="day-chart__axis" x={center(i)} y={HEIGHT - 8} textAnchor="middle">
                    {formatDayShort(r.day)}
                  </text>
                ) : null}
                <rect
                  className="day-chart__hit"
                  x={PAD.left + band * i}
                  y={RATE_TOP}
                  width={band}
                  height={HEIGHT - RATE_TOP}
                  onPointerEnter={() => {
                    setActive(i);
                  }}
                />
              </g>
            );
          })}
          <line className="day-chart__base" x1={PAD.left} x2={width - PAD.right} y1={base} y2={base} />
        </g>
      </svg>
      <div className="day-chart__tip" role="status" aria-live="polite" hidden={!current} style={current && active !== null ? { left: tipLeft(active) } : undefined}>
        {current ? <Tip row={current} /> : null}
      </div>
    </div>
  );
}
