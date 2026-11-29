/**
 * Чистые помощники карты без зависимости от MapLibre: растровый ромб
 * контрольного пункта для слоя символов GL и выбор подписей ТС, которые
 * не помещаются рядом с соседними и показываются точкой. Проверяются
 * модульными тестами.
 */

/** Растровое изображение для map.addImage: ширина, высота и пиксели RGBA. */
export interface MarkImage {
  width: number;
  height: number;
  data: Uint8Array;
}

/** Цвет "#RRGGBB" в компоненты RGB. */
function rgb(hex: string): [number, number, number] {
  const n = Number.parseInt(hex.replace('#', '').slice(0, 6), 16);
  return [(n >> 16) & 255, (n >> 8) & 255, n & 255];
}

/** Ограничение значения отрезком [0, 1]. */
function unit(x: number): number {
  return Math.min(1, Math.max(0, x));
}

/**
 * Ромб с центром в середине изображения: половина диагонали radius и
 * обводка strokeWidth в пикселях CSS, pixelRatio - плотность пикселей
 * экрана. Края сглажены по расстоянию до стороны ромба, изображение
 * симметрично, поэтому центр значка совпадает с точкой на карте.
 */
export function diamondImage(radius: number, fill: string, stroke: string, strokeWidth: number, pixelRatio = 1): MarkImage {
  const half = Math.ceil((radius + 1) * pixelRatio);
  const size = half * 2;
  const data = new Uint8Array(size * size * 4);
  const outer = radius * pixelRatio;
  const band = strokeWidth * pixelRatio;
  const [fr, fg, fb] = rgb(fill);
  const [sr, sg, sb] = rgb(stroke);
  for (let y = 0; y < size; y++) {
    for (let x = 0; x < size; x++) {
      const dx = Math.abs(x + 0.5 - half);
      const dy = Math.abs(y + 0.5 - half);
      const edge = (dx + dy - outer) / Math.SQRT2;
      const alpha = unit(0.5 - edge);
      const inner = unit(0.5 - (edge + band));
      const i = (y * size + x) * 4;
      data[i] = Math.round(sr + (fr - sr) * inner);
      data[i + 1] = Math.round(sg + (fg - sg) * inner);
      data[i + 2] = Math.round(sb + (fb - sb) * inner);
      data[i + 3] = Math.round(alpha * 255);
    }
  }
  return { width: size, height: size, data };
}

/** Подпись на экране: центр x, y, размер w на h в пикселях и важность priority (больше - важнее). */
export interface LabelBox {
  id: string;
  x: number;
  y: number;
  w: number;
  h: number;
  priority: number;
}

/**
 * Идентификаторы подписей, которые пересеклись бы с более важными
 * подписями или закрыли бы точку другого ТС: такие ТС показываются
 * точкой размера dot на том же месте. Подписи размещаются по убыванию
 * важности, при равной - в исходном порядке; gap - минимальный зазор.
 * Ни одна показанная подпись не перекрывает другую подпись или точку;
 * с размером карты view подпись, обрезанная краем карты, тоже становится
 * точкой.
 */
export function collidingLabels(boxes: LabelBox[], dot = 14, gap = 2, view?: { w: number; h: number }): Set<string> {
  const rect = (b: LabelBox, w: number, h: number, pad: number) => ({ x1: b.x - w / 2 - pad, y1: b.y - h / 2 - pad, x2: b.x + w / 2 + pad, y2: b.y + h / 2 + pad });
  const meets = (a: ReturnType<typeof rect>, b: ReturnType<typeof rect>) => a.x1 < b.x2 && a.x2 > b.x1 && a.y1 < b.y2 && a.y2 > b.y1;
  const dots = boxes.map((b) => ({ id: b.id, r: rect(b, dot, dot, 0) }));
  const order = boxes.map((b, i) => ({ b, i })).sort((p, q) => q.b.priority - p.b.priority || p.i - q.i);
  const placed: ReturnType<typeof rect>[] = [];
  const hidden = new Set<string>();
  for (const { b } of order) {
    const full = rect(b, b.w, b.h, gap);
    const clipped = view !== undefined && (full.x1 < 0 || full.y1 < 0 || full.x2 > view.w || full.y2 > view.h);
    if (clipped || placed.some((p) => meets(full, p)) || dots.some((d) => d.id !== b.id && meets(full, d.r))) {
      hidden.add(b.id);
      continue;
    }
    placed.push(full);
  }
  return hidden;
}
