/**
 * Геометрия иллюстрации панели входа в координатах viewBox: плавная трасса
 * из кубических кривых Безье с гладкими стыками, остановки через равные
 * отрезки длины трассы, автобус на линии, пройденная часть трассы и дуга
 * схода, которая уходит с трассы и возвращается на неё. Каждая точка
 * вычисляется по тем же кривым, что задают путь SVG, поэтому остановки,
 * автобус и концы дуги лежат точно на линии при любом масштабе.
 */

/** Точка в координатах viewBox. */
export interface HeroPoint {
  x: number;
  y: number;
}

/** Кубическая кривая Безье: начало, две опорные точки и конец. */
export type HeroCubic = [HeroPoint, HeroPoint, HeroPoint, HeroPoint];

/** Ширина и высота viewBox иллюстрации. */
export const HERO_VIEW = { width: 400, height: 200 } as const;

/** Трасса - волна слева направо; опорные точки у стыков зеркальны, поэтому изгиб без изломов. */
export const HERO_ROUTE: HeroCubic[] = [
  [
    { x: 28, y: 134 },
    { x: 76, y: 134 },
    { x: 98, y: 52 },
    { x: 152, y: 52 },
  ],
  [
    { x: 152, y: 52 },
    { x: 206, y: 52 },
    { x: 222, y: 132 },
    { x: 278, y: 132 },
  ],
  [
    { x: 278, y: 132 },
    { x: 334, y: 132 },
    { x: 348, y: 70 },
    { x: 372, y: 56 },
  ],
];

/** Число остановок на трассе, включая обе конечные. */
const STOP_COUNT = 7;

/** Доля длины трассы, на которой стоит автобус: между последней промежуточной остановкой и конечной. */
const BUS_AT = 0.915;

/** Доли длины трассы, где сход уходит с линии и возвращается на неё. */
const DEVIATION = { from: 0.58, to: 0.76, offset: 26 } as const;

/** Число отрезков на кривую в таблице длины. */
const SAMPLES = 256;

/** Точка кривой c при параметре t. */
function cubicAt(c: HeroCubic, t: number): HeroPoint {
  const [a, b, d, e] = c;
  const u = 1 - t;
  const k0 = u * u * u;
  const k1 = 3 * u * u * t;
  const k2 = 3 * u * t * t;
  const k3 = t * t * t;
  return { x: k0 * a.x + k1 * b.x + k2 * d.x + k3 * e.x, y: k0 * a.y + k1 * b.y + k2 * d.y + k3 * e.y };
}

/** Единичная касательная кривой c при параметре t. */
function cubicTangent(c: HeroCubic, t: number): HeroPoint {
  const [a, b, d, e] = c;
  const u = 1 - t;
  const x = 3 * u * u * (b.x - a.x) + 6 * u * t * (d.x - b.x) + 3 * t * t * (e.x - d.x);
  const y = 3 * u * u * (b.y - a.y) + 6 * u * t * (d.y - b.y) + 3 * t * t * (e.y - d.y);
  const len = Math.hypot(x, y) || 1;
  return { x: x / len, y: y / len };
}

/** Левая часть кривой c до параметра t (деление де Кастельжо). */
function cubicHead(c: HeroCubic, t: number): HeroCubic {
  const lerp = (p: HeroPoint, q: HeroPoint): HeroPoint => ({ x: p.x + (q.x - p.x) * t, y: p.y + (q.y - p.y) * t });
  const [a, b, d, e] = c;
  const ab = lerp(a, b);
  const bd = lerp(b, d);
  const de = lerp(d, e);
  const abd = lerp(ab, bd);
  const bde = lerp(bd, de);
  return [a, ab, abd, lerp(abd, bde)];
}

/** Место на трассе: номер кривой и её параметр. */
interface Place {
  index: number;
  t: number;
}

/** Таблица накопленной длины трассы route по SAMPLES отрезкам на кривую. */
function lengthTable(route: HeroCubic[]): { lengths: number[]; total: number } {
  const lengths = [0];
  let total = 0;
  for (const c of route) {
    let prev = cubicAt(c, 0);
    for (let i = 1; i <= SAMPLES; i += 1) {
      const p = cubicAt(c, i / SAMPLES);
      total += Math.hypot(p.x - prev.x, p.y - prev.y);
      lengths.push(total);
      prev = p;
    }
  }
  return { lengths, total };
}

/** Место трассы на расстоянии s от начала по таблице длины. */
function placeAt(lengths: number[], s: number, curves: number): Place {
  const last = curves * SAMPLES;
  let i = 1;
  while (i < last && (lengths[i] ?? 0) < s) {
    i += 1;
  }
  const a = lengths[i - 1] ?? 0;
  const b = lengths[i] ?? a;
  const frac = b > a ? Math.min(1, Math.max(0, (s - a) / (b - a))) : 0;
  const step = i - 1 + frac;
  const index = Math.min(curves - 1, Math.floor(step / SAMPLES));
  return { index, t: Math.min(1, (step - index * SAMPLES) / SAMPLES) };
}

/** Путь SVG по кривым route. */
export function cubicPath(route: HeroCubic[]): string {
  const first = route[0]?.[0];
  if (!first) {
    return '';
  }
  const n = (v: number) => String(Math.round(v * 1000) / 1000);
  return `M${n(first.x)} ${n(first.y)}${route.map(([, b, d, e]) => `C${n(b.x)} ${n(b.y)} ${n(d.x)} ${n(d.y)} ${n(e.x)} ${n(e.y)}`).join('')}`;
}

/** Иллюстрация целиком: пути трассы, пройденной части и схода, остановки (passed - пройдена) и автобус. */
export interface HeroArt {
  route: string;
  travelled: string;
  deviation: string;
  deviationEnds: [HeroPoint, HeroPoint];
  stops: { point: HeroPoint; passed: boolean; terminal: boolean }[];
  bus: HeroPoint;
}

/** Строит иллюстрацию по трассе route. */
export function heroArt(route: HeroCubic[] = HERO_ROUTE): HeroArt {
  const { lengths, total } = lengthTable(route);
  const at = (share: number) => {
    const p = placeAt(lengths, share * total, route.length);
    const c = route[p.index] as HeroCubic;
    return { point: cubicAt(c, p.t), tangent: cubicTangent(c, p.t), place: p };
  };
  const bus = at(BUS_AT);
  const head = route.slice(0, bus.place.index);
  const travelled = cubicPath([...head, cubicHead(route[bus.place.index] as HeroCubic, bus.place.t)]);
  const a = at(DEVIATION.from);
  const b = at(DEVIATION.to);
  const reach = ((DEVIATION.to - DEVIATION.from) * total) / 3;
  const off = (p: HeroPoint, t: HeroPoint, along: number): HeroPoint => ({ x: p.x + t.x * along - t.y * DEVIATION.offset, y: p.y + t.y * along + t.x * DEVIATION.offset });
  const deviation = cubicPath([[a.point, off(a.point, a.tangent, reach), off(b.point, b.tangent, -reach), b.point]]);
  const stops = Array.from({ length: STOP_COUNT }, (_, i) => {
    const share = i / (STOP_COUNT - 1);
    return { point: at(share).point, passed: share <= BUS_AT, terminal: i === 0 || i === STOP_COUNT - 1 };
  });
  return { route: cubicPath(route), travelled, deviation, deviationEnds: [a.point, b.point], stops, bus: bus.point };
}
