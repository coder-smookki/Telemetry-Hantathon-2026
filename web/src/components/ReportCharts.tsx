/**
 * Графики сводки за период: горизонтальные столбцы (доля зачёта по
 * маршрутам, причины «Незачёта») и мини-столбцы дня в таблице маршрутов.
 * SVG рисуется по ширине контейнера; подпись строки стоит над столбцом,
 * поэтому график читается и на экране 360 px. Значение каждой строки
 * подписано у конца столбца, подсказка с подробностями появляется при
 * наведении и при выборе строки стрелками с клавиатуры. Цвет столбца
 * всегда продублирован текстом (пометка «ниже среднего»).
 */
import { useEffect, useRef, useState, type KeyboardEvent } from 'react';

/** Ширина контейнера ref, px; до первого измерения - fallback. */
export function useWidth(fallback: number) {
  const ref = useRef<HTMLDivElement | null>(null);
  const [width, setWidth] = useState(fallback);
  useEffect(() => {
    const el = ref.current;
    if (!el || typeof ResizeObserver === 'undefined') {
      return;
    }
    const ro = new ResizeObserver((entries) => {
      const w = entries[0]?.contentRect.width ?? 0;
      if (w > 0) {
        setWidth(Math.max(200, Math.round(w)));
      }
    });
    ro.observe(el);
    return () => {
      ro.disconnect();
    };
  }, []);
  return { ref, width };
}

/** Строка горизонтального графика: подпись, доля длины 0..1, текст значения, тон и строки подсказки. */
export interface HBarRow {
  key: string;
  label: string;
  value: number;
  valueText: string;
  tone: 'pass' | 'fail' | 'neutral' | 'muted';
  flag?: string;
  tip: string[];
}

/** Высота строки графика, px: подпись 16, зазор 4, столбец 14, воздух 10. */
const ROW_H = 44;
/** Толщина столбца, px. */
const BAR_H = 14;
/** Место справа под подпись значения, px. */
const VALUE_W = 64;

/** Путь столбца от левого основания со скруглённым правым концом радиуса r. */
function rightRounded(x: number, y: number, w: number, h: number, r: number): string {
  const rr = Math.min(r, h / 2, w);
  const f = (v: number) => v.toFixed(1);
  return `M${f(x)},${f(y)}H${f(x + w - rr)}Q${f(x + w)},${f(y)} ${f(x + w)},${f(y + rr)}V${f(y + h - rr)}Q${f(x + w)},${f(y + h)} ${f(x + w - rr)},${f(y + h)}H${f(x)}Z`;
}

/**
 * Горизонтальные столбцы rows; mark - доля 0..1 опорной линии (например,
 * доля зачёта по парку) с подписью markLabel.
 */
export function HBarChart({ rows, label, mark, markLabel }: { rows: HBarRow[]; label: string; mark?: number | null; markLabel?: string }) {
  const { ref, width } = useWidth(520);
  const [active, setActive] = useState<number | null>(null);
  const plotW = Math.max(60, width - VALUE_W);
  const height = rows.length * ROW_H + (mark !== undefined && mark !== null ? 18 : 0);
  const current = active === null ? undefined : rows[active];
  const move = (e: KeyboardEvent<SVGSVGElement>) => {
    const last = rows.length - 1;
    const next: Record<string, number> = { ArrowUp: Math.max(0, (active ?? 0) - 1), ArrowDown: Math.min(last, (active ?? -1) + 1), Home: 0, End: last };
    const to = next[e.key];
    if (to !== undefined) {
      e.preventDefault();
      setActive(to);
    }
  };
  const markX = mark !== undefined && mark !== null ? mark * plotW : null;
  return (
    <div className="hbar" ref={ref}>
      <svg
        className="hbar__svg"
        width="100%"
        height={height}
        viewBox={`0 0 ${String(width)} ${String(height)}`}
        role="group"
        aria-label={`${label}. Стрелки вверх и вниз выбирают строку.`}
        tabIndex={0}
        onKeyDown={move}
        onFocus={() => {
          setActive((a) => a ?? 0);
        }}
        onBlur={() => {
          setActive(null);
        }}
        onPointerLeave={() => {
          setActive(null);
        }}
      >
        <g aria-hidden="true">
          {rows.map((r, i) => {
            const y = i * ROW_H;
            const w = Math.max(r.value > 0 ? 3 : 0, r.value * plotW);
            return (
              <g key={r.key} className={active === i ? 'is-active' : undefined}>
                {active === i ? <rect className="hbar__band" x={0} y={y} width={width} height={ROW_H - 4} rx={6} /> : null}
                <text className="hbar__label" x={0} y={y + 13}>
                  {r.label}
                  {r.flag ? <tspan className="hbar__flag">{` · ${r.flag}`}</tspan> : null}
                </text>
                <rect className="hbar__track" x={0} y={y + 20} width={plotW} height={BAR_H} rx={BAR_H / 2} />
                {w > 0 ? <path className={`hbar__bar hbar__bar--${r.tone}`} d={rightRounded(0, y + 20, w, BAR_H, 4)} /> : null}
                <text className="hbar__value" x={plotW + 8} y={y + 31}>
                  {r.valueText}
                </text>
                <rect
                  className="hbar__hit"
                  x={0}
                  y={y}
                  width={width}
                  height={ROW_H}
                  onPointerEnter={() => {
                    setActive(i);
                  }}
                />
              </g>
            );
          })}
          {markX !== null ? (
            <g>
              <line className="hbar__mark" x1={markX} x2={markX} y1={0} y2={rows.length * ROW_H} />
              <text className="hbar__mark-label" x={Math.min(markX, plotW - 4)} y={height - 4} textAnchor={markX > plotW * 0.7 ? 'end' : 'start'}>
                {markLabel}
              </text>
            </g>
          ) : null}
        </g>
      </svg>
      <div className="hbar__tip" role="status" aria-live="polite" hidden={!current} style={current && active !== null ? { top: active * ROW_H + ROW_H } : undefined}>
        {current ? (
          <>
            <p className="hbar__tip-title">{current.label}</p>
            {current.tip.map((t) => (
              <p key={t}>{t}</p>
            ))}
          </>
        ) : null}
      </div>
    </div>
  );
}

/**
 * Мини-столбцы дня: высота - доля зачёта дня (0..1), null - в этот день
 * решений по маршруту не было (тонкая черта у основания); день ниже доли
 * low (доля по парку) выделен.
 */
export function MiniBars({ values, label, low }: { values: (number | null)[]; label: string; low: number | null }) {
  const w = 96;
  const h = 24;
  const n = Math.max(1, values.length);
  const step = w / n;
  const bw = Math.max(1.5, Math.min(8, step - 2));
  return (
    <svg className="minibars" width={w} height={h} viewBox={`0 0 ${String(w)} ${String(h)}`} role="img" aria-label={label}>
      {values.map((v, i) => {
        const x = i * step + (step - bw) / 2;
        const bh = v === null ? 1 : Math.max(2, v * (h - 2));
        return <rect key={String(i)} className={v === null ? 'minibars__none' : low !== null && v < low ? 'minibars__bar minibars__bar--low' : 'minibars__bar'} x={x} y={h - bh} width={bw} height={bh} rx={1} />;
      })}
    </svg>
  );
}
