/**
 * Графики табло в SVG без библиотек: колонки с накоплением (рейсы по
 * часам), горизонтальные полосы с накоплением (решения и сходы по
 * маршрутам) и сегментная полоса (связь с ТС). График рисуется в пикселях
 * измеренной области, а размер шрифта берётся из CSS области, поэтому
 * подписи остаются чёткими на экранах от 1280x720 до 3840x2160. Цвет
 * задаётся классом метки и всегда дублируется легендой с числами; у
 * каждой колонки и полосы есть всплывающая подпись, а для экранного
 * диктора - скрытая таблица с теми же значениями.
 */
import { useEffect, useState, type ReactNode } from 'react';
import { axisTicks } from './charts';

/** Размер области графика и шрифта в пикселях. */
export interface Box {
  width: number;
  height: number;
  font: number;
}

/** Наблюдает размер элемента: ref-колбэк и последний размер (null до первого измерения). */
export function useBox(): [(el: HTMLElement | null) => void, Box | null] {
  const [el, setEl] = useState<HTMLElement | null>(null);
  const [box, setBox] = useState<Box | null>(null);
  useEffect(() => {
    if (!el || typeof ResizeObserver === 'undefined') {
      return;
    }
    const ro = new ResizeObserver(() => {
      const r = el.getBoundingClientRect();
      const next = { width: Math.round(r.width), height: Math.round(r.height), font: Number.parseFloat(getComputedStyle(el).fontSize) || 16 };
      setBox((prev) => (prev && prev.width === next.width && prev.height === next.height && prev.font === next.font ? prev : next));
    });
    ro.observe(el);
    return () => {
      ro.disconnect();
    };
  }, [el]);
  return [setEl, box];
}

/** Область графика: измеряет себя и рисует содержимое children по размеру, когда он известен. */
export function Measured({ className = '', children }: { className?: string; children: (box: Box) => ReactNode }) {
  const [ref, box] = useBox();
  return (
    <div ref={ref} className={`wb-plot ${className}`}>
      {box && box.width > 0 && box.height > 0 ? children(box) : null}
    </div>
  );
}

/** Серия графика: ключ класса цвета и подпись. */
export interface Series {
  key: string;
  label: string;
}

/** Ширина надписи из chars знаков при шрифте font (оценка по средней ширине знака). */
function textWidth(chars: number, font: number): number {
  return chars * font * 0.62;
}

/** Надпись text, укороченная до chars знаков с многоточием из трёх точек. */
function clip(text: string, chars: number): string {
  return text.length <= chars ? text : `${text.slice(0, Math.max(1, chars - 3))}...`;
}

/** Путь прямоугольника со скруглёнными углами только с одной стороны: top - сверху, иначе справа. */
function roundedEnd(x: number, y: number, w: number, h: number, r: number, side: 'top' | 'right'): string {
  const k = Math.max(0, Math.min(r, w / 2, h / 2));
  if (side === 'top') {
    return `M${String(x)} ${String(y + h)}V${String(y + k)}Q${String(x)} ${String(y)} ${String(x + k)} ${String(y)}H${String(x + w - k)}Q${String(x + w)} ${String(y)} ${String(x + w)} ${String(y + k)}V${String(y + h)}Z`;
  }
  return `M${String(x)} ${String(y)}H${String(x + w - k)}Q${String(x + w)} ${String(y)} ${String(x + w)} ${String(y + k)}V${String(y + h - k)}Q${String(x + w)} ${String(y + h)} ${String(x + w - k)} ${String(y + h)}H${String(x)}Z`;
}

/** Зазор цвета поверхности между соседними метками, пиксели. */
const GAP = 2;

/** Легенда графика: образец цвета, подпись и значение каждой серии. */
export function ChartLegend({ items }: { items: { key: string; label: string; value: ReactNode }[] }) {
  return (
    <ul className="wb-legend">
      {items.map((i) => (
        <li key={i.key}>
          <span className={`wb-swatch wb-swatch--${i.key}`} aria-hidden="true" />
          <span>{i.label}</span>
          <strong>{i.value}</strong>
        </li>
      ))}
    </ul>
  );
}

/**
 * Скрытая таблица значений графика для экранного диктора. Скрывается
 * обёртка, а не сама таблица: высота таблицы не может быть меньше её
 * строк, и скрытая таблица на 24 часа иначе удлиняла бы страницу табло.
 */
export function DataTable({ caption, head, rows }: { caption: string; head: string[]; rows: (string | number)[][] }) {
  return (
    <div className="sr-only">
      <table>
        <caption>{caption}</caption>
        <thead>
          <tr>
            {head.map((h) => (
              <th key={h} scope="col">
                {h}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((r) => (
            <tr key={String(r[0])}>
              {r.map((c, i) => (i === 0 ? <th key={i} scope="row">{c}</th> : <td key={i}>{c}</td>))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

/** Отрезок метки с накоплением: серия, начало и длина в пикселях. */
interface Segment {
  key: string;
  start: number;
  size: number;
  last: boolean;
}

/**
 * Отрезки метки с накоплением: значения values по сериям series в
 * пикселях (scale пикселей на единицу), нулевые серии пропускаются, между
 * соседними отрезками - зазор GAP.
 */
function segments(series: Series[], values: number[], scale: number): Segment[] {
  const present = series.map((s, i) => ({ key: s.key, v: values[i] ?? 0 })).filter((s) => s.v > 0);
  let start = 0;
  return present.map((s, i) => {
    const full = s.v * scale;
    const last = i === present.length - 1;
    const seg = { key: s.key, start, size: Math.max(1, last ? full : full - GAP), last };
    start += full;
    return seg;
  });
}

/**
 * Колонки с накоплением по категориям categories (снизу вверх - серии
 * series), со шкалой слева и подписями категорий снизу. highlight -
 * индекс текущей категории (час «сейчас»): колонка подсвечивается, её
 * подпись выводится всегда. describe - всплывающая подпись колонки.
 */
export function StackedColumns({ box, label, categories, series, values, highlight, describe }: { box: Box; label: string; categories: string[]; series: Series[]; values: number[][]; highlight: number | null; describe: (i: number) => string }) {
  const fs = box.font;
  const totals = values.map((v) => v.reduce((a, b) => a + b, 0));
  const bottom = fs * 1.6;
  const topPad = fs * 0.5;
  const plotH = Math.max(1, box.height - topPad - bottom);
  const ticks = axisTicks(Math.max(0, ...totals), plotH > fs * 9 ? 4 : 2);
  const top = ticks.at(-1) ?? 1;
  const left = textWidth(String(top).length, fs) + fs * 0.6;
  const right = fs * 0.3;
  const plotW = Math.max(1, box.width - left - right);
  const n = Math.max(1, categories.length);
  const band = plotW / n;
  const colW = Math.max(2, Math.min(band * 0.7, fs * 1.3));
  const y = (v: number) => topPad + plotH - (v / top) * plotH;
  const step = Math.max(1, Math.ceil((textWidth(Math.max(2, ...categories.map((c) => c.length)), fs) + fs * 0.8) / band));
  const labelled = (i: number) => i === highlight || (i % step === 0 && (highlight === null || Math.abs(i - highlight) >= step));
  return (
    <svg className="wb-svg" width={box.width} height={box.height} viewBox={`0 0 ${String(box.width)} ${String(box.height)}`} role="img" aria-label={label}>
      {highlight !== null ? <rect className="wb-now" x={left + band * highlight} y={topPad} width={band} height={plotH} rx={fs * 0.3} /> : null}
      {ticks.map((t) => (
        <g key={t}>
          <line className={t === 0 ? 'wb-axis' : 'wb-gridline'} x1={left} x2={box.width - right} y1={y(t)} y2={y(t)} />
          <text className="wb-tick" x={left - fs * 0.35} y={y(t)} textAnchor="end" dominantBaseline="central">
            {t}
          </text>
        </g>
      ))}
      {values.map((v, i) => {
        const cx = left + band * (i + 0.5);
        const scale = plotH / top;
        return (
          <g key={categories[i] ?? i}>
            <title>{describe(i)}</title>
            <rect className="wb-hit" x={left + band * i} y={topPad} width={band} height={plotH} />
            {segments(series, v, scale).map((s) => {
              const y0 = topPad + plotH - s.start - s.size;
              return s.last ? <path key={s.key} className={`wb-mark wb-mark--${s.key}`} d={roundedEnd(cx - colW / 2, y0, colW, s.size, fs * 0.22, 'top')} /> : <rect key={s.key} className={`wb-mark wb-mark--${s.key}`} x={cx - colW / 2} y={y0} width={colW} height={s.size} />;
            })}
          </g>
        );
      })}
      {categories.map((c, i) =>
        labelled(i) ? (
          <text key={c} className={i === highlight ? 'wb-tick wb-tick--now' : 'wb-tick'} x={left + band * (i + 0.5)} y={box.height - fs * 0.3} textAnchor="middle">
            {c}
          </text>
        ) : null,
      )}
    </svg>
  );
}

/**
 * Горизонтальные полосы с накоплением: строка rows[i] с отрезками серий
 * series слева направо и суммой у конца полосы; шкала общая для всех
 * строк. Строк должно быть не больше, чем помещается (см. barRowsFit).
 */
export function StackedBars({ box, label, rows, series, values, describe }: { box: Box; label: string; rows: string[]; series: Series[]; values: number[][]; describe: (i: number) => string }) {
  const fs = box.font;
  const totals = values.map((v) => v.reduce((a, b) => a + b, 0));
  const max = Math.max(1, ...totals);
  const labelChars = Math.max(1, ...rows.map((r) => r.length));
  const labelW = Math.min(box.width * 0.34, textWidth(labelChars, fs) + fs * 0.7);
  const valueW = textWidth(String(max).length, fs) + fs * 0.7;
  const barW = Math.max(1, box.width - labelW - valueW);
  const rowH = Math.min(box.height / Math.max(1, rows.length), fs * 2.4);
  const barH = Math.max(2, Math.min(rowH * 0.62, fs * 1.2));
  const fitChars = Math.max(2, Math.floor((labelW - fs * 0.6) / (fs * 0.62)));
  return (
    <svg className="wb-svg" width={box.width} height={box.height} viewBox={`0 0 ${String(box.width)} ${String(box.height)}`} role="img" aria-label={label}>
      {values.map((v, i) => {
        const yRow = i * rowH;
        const yBar = yRow + (rowH - barH) / 2;
        const segs = segments(series, v, barW / max);
        const end = labelW + (totals[i] ?? 0) * (barW / max);
        return (
          <g key={rows[i] ?? i}>
            <title>{describe(i)}</title>
            <rect className="wb-hit" x={0} y={yRow} width={box.width} height={rowH} />
            <text className="wb-row-label" x={labelW - fs * 0.5} y={yBar + barH / 2} textAnchor="end" dominantBaseline="central">
              {clip(rows[i] ?? '', fitChars)}
            </text>
            {segs.length === 0 ? <line className="wb-axis" x1={labelW} x2={labelW} y1={yBar} y2={yBar + barH} /> : null}
            {segs.map((s) => (s.last ? <path key={s.key} className={`wb-mark wb-mark--${s.key}`} d={roundedEnd(labelW + s.start, yBar, s.size, barH, fs * 0.22, 'right')} /> : <rect key={s.key} className={`wb-mark wb-mark--${s.key}`} x={labelW + s.start} y={yBar} width={s.size} height={barH} />))}
            <text className="wb-value" x={end + fs * 0.4} y={yBar + barH / 2} dominantBaseline="central">
              {totals[i] ?? 0}
            </text>
          </g>
        );
      })}
    </svg>
  );
}

/** Сколько строк полос помещается в область box: строка не ниже 1,5 высоты шрифта. */
export function barRowsFit(box: Box): number {
  return Math.max(1, Math.floor(box.height / (box.font * 1.5)));
}

/** Часть сегментной полосы: серия, подпись, значение, начало и ширина в пикселях. */
interface Block {
  key: string;
  label: string;
  value: number;
  x: number;
  w: number;
}

/** Части полосы шириной width: доли пропорциональны значениям, нулевые пропускаются, между частями - зазор GAP. */
function blocks(parts: { key: string; label: string; value: number }[], width: number): Block[] {
  const present = parts.filter((p) => p.value > 0);
  const total = present.reduce((n, p) => n + p.value, 0);
  const usable = Math.max(1, width - GAP * Math.max(0, present.length - 1));
  let x = 0;
  return present.map((p) => {
    const w = Math.max(1, (p.value / total) * usable);
    const b = { ...p, x, w };
    x += w + GAP;
    return b;
  });
}

/** Сегментная полоса: одно целое из частей parts с зазорами; доли пропорциональны значениям. */
export function SegmentBar({ box, label, parts }: { box: Box; label: string; parts: { key: string; label: string; value: number }[] }) {
  const fs = box.font;
  const h = Math.max(4, Math.min(box.height, fs * 1.45));
  const y = (box.height - h) / 2;
  const total = parts.reduce((n, p) => n + p.value, 0);
  return (
    <svg className="wb-svg" width={box.width} height={box.height} viewBox={`0 0 ${String(box.width)} ${String(box.height)}`} role="img" aria-label={label}>
      {total === 0 ? <rect className="wb-track" x={0} y={y} width={box.width} height={h} rx={fs * 0.2} /> : null}
      {blocks(parts, box.width).map((b) => (
        <g key={b.key}>
          <title>{`${b.label}: ${String(b.value)} из ${String(total)}`}</title>
          <rect className={`wb-mark wb-mark--${b.key}`} x={b.x} y={y} width={b.w} height={h} rx={Math.min(fs * 0.2, b.w / 2)} />
        </g>
      ))}
    </svg>
  );
}
