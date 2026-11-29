/**
 * Сборка демо-сети: действующие автобусные маршруты Казани из
 * OpenStreetMap. Отношения type=route route=bus с выбранными номерами в
 * прямоугольнике вокруг города (оба направления) загружаются одним
 * запросом к Overpass API; зеркала опрашиваются по очереди, неудачный
 * круг повторяется с нарастающей паузой.
 *
 * Трасса варианта - пути отношения в их порядке, каждый путь развёрнут
 * так, чтобы продолжать предыдущий. Остановки - узлы stop_position
 * отношения с названием в порядке отношения (если таких узлов нет -
 * узлы-платформы); каждая ставится на ближайшую точку первого прохода
 * трассы после предыдущей остановки. Повтор той же остановки ближе 80 м
 * вдоль трассы, остановка без названия и остановка, которая лежит на
 * трассе только до предыдущей (ошибка порядка в отношении),
 * отбрасываются; число отброшенных выводится в журнал. Трасса обрезается
 * от первой до последней остановки, контрольные пункты - первая, средняя
 * и последняя остановки. Прямое направление - отношение с меньшим
 * номером. Маршрут попадает в сеть, если у обоих направлений разрыв между
 * соседними путями не больше 30 м и каждая остановка не дальше 50 м от
 * трассы; остальные пропускаются с причиной в журнале. Расстояния вдоль
 * трассы в результате пересчитаны в проекцию демо-генератора
 * (src/demo/geo.ts).
 *
 * Результат - src/demo/network.json. Данные: © OpenStreetMap
 * contributors, ODbL.
 *
 * Запуск: node scripts/build-demo-network.mjs [номера через запятую]
 * Адреса Overpass API заменяет переменная OVERPASS_URL (через запятую).
 */
import { writeFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

/** Номера маршрутов по умолчанию: шесть маршрутов живого стенда и два кандидата. */
const DEFAULT_REFS = ['2', '6', '22', '29', '54', '74', '5', '31'];

/** Зеркала Overpass API в порядке обращения. */
const MIRRORS = (process.env.OVERPASS_URL ?? 'https://maps.mail.ru/osm/tools/overpass/api/interpreter,https://overpass-api.de/api/interpreter')
  .split(',')
  .map((s) => s.trim())
  .filter((s) => s !== '');

/** Заголовок User-Agent запросов к Overpass API. */
const USER_AGENT = 'transit-demo-builder/1.0';

/** Прямоугольник выборки вокруг Казани: юг, запад, север, восток. */
const BBOX = [55.6, 48.8, 55.95, 49.4];

/** Город сети. */
const CITY = 'Казань';

/** Атрибуция данных OpenStreetMap. */
const ATTRIBUTION = '© OpenStreetMap contributors, ODbL';

/** Число кругов обращения ко всем зеркалам. */
const ROUNDS = 6;

/** Пауза после первого неудачного круга, мс; дальше она удваивается. */
const FIRST_PAUSE_MS = 10_000;

/** Наибольшая пауза между кругами, мс. */
const MAX_PAUSE_MS = 120_000;

/** Предельное время одного запроса, мс. */
const REQUEST_TIMEOUT_MS = 240_000;

/** Средний радиус Земли, м. */
const EARTH_M = 6371008.8;

/** Радианы в градусе. */
const RAD = Math.PI / 180;

/** Остановка ближе этого расстояния к трассе ставится на первый проход, м. */
const NEAR_M = 50;

/** Наибольшее расстояние от остановки до трассы при привязке к ближайшему месту, м. */
const FAR_M = 150;

/** Повтор остановки с тем же названием ближе этого расстояния вдоль трассы отбрасывается, м. */
const SAME_STOP_M = 80;

/** Наибольший допустимый разрыв между соседними путями отношения, м. */
const MAX_GAP_M = 30;

/** Наибольшее допустимое расстояние от остановки до трассы, м. */
const MAX_STOP_OFF_M = 50;

/** Расстояние между точками [широта, долгота] на малых расстояниях, м. */
function dist(a, b) {
  const lat = ((a[0] + b[0]) / 2) * RAD;
  return Math.hypot((b[1] - a[1]) * RAD * Math.cos(lat) * EARTH_M, (b[0] - a[0]) * RAD * EARTH_M);
}

/** Склеивает пути отношения в одну трассу: трасса и наибольший разрыв между путями, м. */
function joinWays(ways) {
  const shape = [...ways[0]];
  if (ways.length > 1) {
    const [a0, a1] = [ways[0][0], ways[0].at(-1)];
    const [b0, b1] = [ways[1][0], ways[1].at(-1)];
    if (Math.min(dist(a0, b0), dist(a0, b1)) < Math.min(dist(a1, b0), dist(a1, b1))) {
      shape.reverse();
    }
  }
  let maxGap = 0;
  for (const way of ways.slice(1)) {
    const end = shape.at(-1);
    const seg = dist(end, way[0]) <= dist(end, way.at(-1)) ? way : [...way].reverse();
    const gap = dist(end, seg[0]);
    maxGap = Math.max(maxGap, gap);
    shape.push(...(gap < 1 ? seg.slice(1) : seg));
  }
  const clean = [shape[0]];
  for (const p of shape.slice(1)) {
    if (dist(clean.at(-1), p) >= 0.5) {
      clean.push(p);
    }
  }
  return { shape: clean, maxGap };
}

/** Расстояние от начала трассы до каждой её вершины, м. */
function cumulative(shape) {
  const cum = [0];
  for (let i = 1; i < shape.length; i += 1) {
    cum.push(cum[i - 1] + dist(shape[i - 1], shape[i]));
  }
  return cum;
}

/**
 * Ближайшие к точке p места отрезков трассы, конец которых не ближе
 * after - 30 м от начала: пары [расстояние до трассы, расстояние от
 * начала] в порядке трассы.
 */
function candidates(shape, cum, p, after) {
  const kx = Math.cos(p[0] * RAD) * EARTH_M * RAD;
  const ky = EARTH_M * RAD;
  const out = [];
  for (let i = 0; i < shape.length - 1; i += 1) {
    if (cum[i + 1] < after - 30) {
      continue;
    }
    const ax = (shape[i][1] - p[1]) * kx;
    const ay = (shape[i][0] - p[0]) * ky;
    const dx = (shape[i + 1][1] - p[1]) * kx - ax;
    const dy = (shape[i + 1][0] - p[0]) * ky - ay;
    const l2 = dx * dx + dy * dy;
    const t = l2 === 0 ? 0 : Math.max(0, Math.min(1, -(ax * dx + ay * dy) / l2));
    out.push([Math.hypot(ax + t * dx, ay + t * dy), cum[i] + t * (cum[i + 1] - cum[i])]);
  }
  return out;
}

/** Место из списка list, ближайшее к точке (первое из равных). */
function closest(list) {
  return list.reduce((best, c) => (c[0] < best[0] ? c : best));
}

/**
 * Привязка точки p к трассе на первом проходе не раньше after: пара
 * [расстояние до трассы, расстояние от начала] или null, если после after
 * трасса дальше FAR_M.
 */
function project(shape, cum, p, after) {
  const cands = candidates(shape, cum, p, after);
  if (cands.length === 0) {
    return null;
  }
  const near = cands.filter((c) => c[0] <= NEAR_M);
  if (near.length > 0) {
    const first = near[0][1];
    return closest(near.filter((c) => c[1] <= first + 300));
  }
  const best = closest(cands);
  return best[0] <= FAR_M ? best : null;
}

/** Точка трассы на расстоянии along от начала. */
function pointAt(shape, cum, along) {
  for (let i = 0; i < shape.length - 1; i += 1) {
    if (cum[i + 1] >= along) {
      const seg = cum[i + 1] - cum[i];
      const t = seg === 0 ? 0 : (along - cum[i]) / seg;
      return [shape[i][0] + t * (shape[i + 1][0] - shape[i][0]), shape[i][1] + t * (shape[i + 1][1] - shape[i][1])];
    }
  }
  return shape.at(-1);
}

/** Участок трассы от расстояния a до b: вершины и их расстояния от точки a, м. */
function cut(shape, cum, a, b) {
  const points = [pointAt(shape, cum, a)];
  const along = [0];
  for (let i = 0; i < shape.length; i += 1) {
    if (cum[i] > a && cum[i] < b) {
      points.push(shape[i]);
      along.push(cum[i] - a);
    }
  }
  points.push(pointAt(shape, cum, b));
  along.push(b - a);
  return { points, along };
}

/** Округление координаты до 6 знаков (около 0,1 м). */
function round6(v) {
  return Math.round(v * 1e6) / 1e6;
}

/**
 * Пересчёт расстояний вдоль ломаной points (along - расстояния её вершин
 * от начала) в проекцию демо-генератора, равнопромежуточную вокруг
 * средней широты вершин: функция пересчёта расстояния и новая длина.
 */
function remeasure(points, along) {
  const lat0 = points.reduce((s, p) => s + p[0], 0) / points.length;
  const kx = EARTH_M * RAD * Math.cos(lat0 * RAD);
  const ky = EARTH_M * RAD;
  const cum = [0];
  for (let i = 1; i < points.length; i += 1) {
    cum.push(cum[i - 1] + Math.hypot((points[i][1] - points[i - 1][1]) * kx, (points[i][0] - points[i - 1][0]) * ky));
  }
  const map = (d) => {
    for (let i = 1; i < along.length; i += 1) {
      if (along[i] >= d) {
        const seg = along[i] - along[i - 1];
        return cum[i - 1] + (seg === 0 ? 0 : ((d - along[i - 1]) / seg) * (cum[i] - cum[i - 1]));
      }
    }
    return cum.at(-1);
  };
  return { map, length: cum.at(-1) };
}

/** Название без лишних пробелов, с обычным дефисом вместо тире и "->" вместо стрелок. */
function cleanName(s) {
  return String(s)
    .replace(/[\u2010-\u2015\u2212]/g, '-')
    .replace(/[\u2190-\u21ff\u27f0-\u27ff\u2b00-\u2bff]/g, '->')
    .replace(/\s+/g, ' ')
    .trim();
}

/**
 * Вариант маршрута из отношения rel направления direction: трасса,
 * остановки, сводка и нарушения проверок качества. names - названия узлов
 * по номеру узла. Остановки без названия и стоящие на трассе только до
 * предыдущей остановки (ошибка порядка в отношении) отбрасываются и
 * попадают в сводку. Без трассы или остановок - только причина error.
 */
function buildPattern(rel, names, direction) {
  const ways = rel.members
    .filter((m) => m.type === 'way' && (m.role === '' || m.role === 'forward' || m.role === 'backward') && Array.isArray(m.geometry))
    .map((m) => m.geometry.filter((g) => g !== null).map((g) => [g.lat, g.lon]))
    .filter((w) => w.length >= 2);
  if (ways.length === 0) {
    return { error: 'no ways' };
  }
  const { shape, maxGap } = joinWays(ways);
  const cum = cumulative(shape);
  let members = rel.members.filter((m) => m.type === 'node' && m.role.startsWith('stop'));
  if (members.length === 0) {
    members = rel.members.filter((m) => m.type === 'node' && m.role.startsWith('platform'));
  }
  const stops = [];
  const problems = [];
  const outOfOrder = [];
  let unnamed = 0;
  let after = 0;
  for (const m of members) {
    const raw = names.get(m.ref);
    if (!raw) {
      unnamed += 1;
      continue;
    }
    const name = cleanName(raw);
    const pos = [m.lat, m.lon];
    const off = closest(candidates(shape, cum, pos, -Infinity))[0];
    if (off > MAX_STOP_OFF_M) {
      problems.push(`stop ${name} (node ${String(m.ref)}) ${off.toFixed(0)} m from the path > ${String(MAX_STOP_OFF_M)} m`);
    }
    const hit = project(shape, cum, pos, after);
    if (hit === null) {
      if (off <= MAX_STOP_OFF_M) {
        outOfOrder.push(name);
      }
      continue;
    }
    if (hit[0] > MAX_STOP_OFF_M) {
      problems.push(`stop ${name} (node ${String(m.ref)}) placed ${hit[0].toFixed(0)} m from the path > ${String(MAX_STOP_OFF_M)} m`);
    }
    const last = stops.at(-1);
    if (last && last.name === name && hit[1] - last.along < SAME_STOP_M) {
      continue;
    }
    stops.push({ node: m.ref, name, pos, along: hit[1], off: hit[0] });
    after = hit[1];
  }
  if (stops.length < 2) {
    return { error: `${String(stops.length)} named stops` };
  }
  const start = stops[0].along;
  const end = stops.at(-1).along;
  const part = cut(shape, cum, start, end);
  const points = part.points.map(([lat, lon]) => [round6(lat), round6(lon)]);
  const metric = remeasure(points, part.along);
  const fromMiddle = stops.map((s) => Math.abs(s.along - start - (end - start) / 2));
  const mid = fromMiddle.indexOf(Math.min(...fromMiddle));
  const checkpoints = new Set([0, mid, stops.length - 1]);
  const pattern = {
    direction,
    relation: rel.id,
    from: cleanName(rel.tags?.from ?? stops[0].name),
    to: cleanName(rel.tags?.to ?? stops.at(-1).name),
    length: Math.round(metric.length),
    shape: points,
    stops: stops.map((s, i) => ({
      seq: i + 1,
      id: `OSM-N${String(s.node)}`,
      name: s.name,
      lat: round6(s.pos[0]),
      lon: round6(s.pos[1]),
      dist: Math.round(metric.map(s.along - start) * 10) / 10,
      checkpoint: checkpoints.has(i),
    })),
  };
  if (maxGap > MAX_GAP_M) {
    problems.unshift(`gap between ways ${maxGap.toFixed(0)} m > ${String(MAX_GAP_M)} m`);
  }
  const maxOff = Math.max(...stops.map((s) => s.off));
  const dropped = [`unnamed ${String(unnamed)}`, `out of order ${String(outOfOrder.length)}${outOfOrder.length > 0 ? ` (${outOfOrder.join(', ')})` : ''}`].join(', ');
  const report = `${(metric.length / 1000).toFixed(2)} km, ${String(stops.length)} stops, dropped: ${dropped}; max gap ${maxGap.toFixed(1)} m, max stop offset ${maxOff.toFixed(1)} m; ${pattern.stops[0].name} -> ${pattern.stops.at(-1).name}`;
  return { pattern, report, problems };
}

/** Пауза ms миллисекунд. */
function pause(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

/**
 * Ответ Overpass API на запрос query: зеркала по очереди, после неудачного
 * круга пауза, удваивающаяся до MAX_PAUSE_MS. Ответ с ошибкой выполнения
 * в remark считается неудачным.
 */
async function overpass(query) {
  let wait = FIRST_PAUSE_MS;
  for (let round = 1; round <= ROUNDS; round += 1) {
    for (const url of MIRRORS) {
      try {
        const res = await fetch(url, {
          method: 'POST',
          headers: { 'User-Agent': USER_AGENT, 'Content-Type': 'application/x-www-form-urlencoded', Accept: 'application/json' },
          body: new URLSearchParams({ data: query }),
          signal: AbortSignal.timeout(REQUEST_TIMEOUT_MS),
        });
        if (!res.ok) {
          throw new Error(`HTTP ${String(res.status)}`);
        }
        const body = await res.json();
        if (!Array.isArray(body.elements)) {
          throw new Error('no elements');
        }
        if (typeof body.remark === 'string' && /error|timed out/i.test(body.remark)) {
          throw new Error(body.remark);
        }
        process.stdout.write(`overpass: ${url}, round ${String(round)}: ${String(body.elements.length)} elements, data as of ${String(body.osm3s?.timestamp_osm_base ?? 'unknown')}\n`);
        return body;
      } catch (err) {
        process.stdout.write(`overpass: ${url}, round ${String(round)} failed: ${err instanceof Error ? err.message : String(err)}\n`);
      }
    }
    if (round < ROUNDS) {
      await pause(wait);
      wait = Math.min(MAX_PAUSE_MS, wait * 2);
    }
  }
  throw new Error('all Overpass mirrors failed');
}

/** Отношения маршрута [прямое, обратное] из найденных rels или причина пропуска. */
function pairOf(rels) {
  if (rels.length === 2) {
    return { pair: [...rels].sort((a, b) => a.id - b.id) };
  }
  const swapped = [];
  for (const a of rels) {
    for (const b of rels) {
      if (a.id < b.id && a.tags?.from && a.tags.from === b.tags?.to && a.tags.to === b.tags?.from) {
        swapped.push([a, b]);
      }
    }
  }
  return swapped.length === 1 ? { pair: swapped[0] } : { error: `${String(rels.length)} relations` };
}

const refs = (process.argv[2] ?? DEFAULT_REFS.join(','))
  .split(',')
  .map((s) => s.trim())
  .filter((s) => s !== '');
const refRegex = refs.map((r) => r.replace(/[.*+?^${}()|[\]\\"]/g, '\\$&')).join('|');
const query = `[out:json][timeout:180];
relation["type"="route"]["route"="bus"]["ref"~"^(${refRegex})$"](${BBOX.join(',')})->.routes;
.routes out geom;
node(r.routes);
out tags;`;

const body = await overpass(query);
const names = new Map();
for (const e of body.elements) {
  if (e.type === 'node' && typeof e.tags?.name === 'string') {
    names.set(e.id, e.tags.name);
  }
}
const relations = body.elements.filter((e) => e.type === 'relation');
const routes = [];
const skipped = [];
for (const ref of refs) {
  const found = pairOf(relations.filter((r) => r.tags?.ref === ref));
  if (!found.pair) {
    skipped.push(`route ${ref}: ${found.error}`);
    continue;
  }
  const built = found.pair.map((rel, i) => ({ rel, ...buildPattern(rel, names, i === 0 ? 'forward' : 'reverse') }));
  for (const b of built) {
    if (b.report) {
      process.stdout.write(`route ${ref} ${b.pattern.direction} (relation ${String(b.rel.id)}): ${b.report}\n`);
    }
  }
  const problems = built.flatMap((b) => (b.error ? [`relation ${String(b.rel.id)}: ${b.error}`] : b.problems.map((p) => `relation ${String(b.rel.id)}: ${p}`)));
  if (problems.length > 0) {
    skipped.push(`route ${ref}: ${problems.join('; ')}`);
    continue;
  }
  routes.push({ number: ref, patterns: built.map((b) => b.pattern) });
}
for (const s of skipped) {
  process.stdout.write(`skipped ${s}\n`);
}
if (routes.length === 0) {
  throw new Error('no route passed the quality checks');
}
routes.sort((a, b) => a.number.localeCompare(b.number, 'ru', { numeric: true }));
const out = fileURLToPath(new URL('../src/demo/network.json', import.meta.url));
const network = { attribution: ATTRIBUTION, city: CITY, source: 'OpenStreetMap, Overpass API', osm_base: String(body.osm3s?.timestamp_osm_base ?? ''), routes };
writeFileSync(out, `${JSON.stringify(network)}\n`);
process.stdout.write(`written ${out}: routes ${routes.map((r) => r.number).join(', ')}\n`);
