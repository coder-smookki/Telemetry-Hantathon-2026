/**
 * Сборка демо-сети: Сургут (город по умолчанию), все города ХМАО-Югры,
 * Москва и Санкт-Петербург. Города Югры без отношений маршрутов в OSM
 * получают наши линии (osrmCity): путь OSRM по улицам OSM между двумя
 * реальными остановками и остановки OSM вдоль него.
 *
 * - Ханты-Мансийск (город демонстрации по умолчанию) - линия заказчика
 *   CTRL-RZV из data/customer: трассы прямого и обратного направления
 *   (geometry_*.json, WKT LINESTRING), остановки op_coordinates.csv
 *   (столбцы широты и долготы в файле переставлены, порядок осей
 *   выбирается по близости остановок к трассе) и расписание
 *   prepared/schedule.json из Расписание.xls (смещения остановок первого
 *   кругорейса и отстои между рейсами). Ещё три маршрута идут по реальным
 *   улицам через реальные остановки OSM (highway=bus_stop,
 *   public_transport=platform), путь между ними строит OSRM
 *   (router.project-osrm.org, профиль driving): «ХМ1» - действующий маршрут
 *   1 «ОМК - Центр - ОМК» по остановкам его отношения OSM 16035818 (пути
 *   отношения разорваны; остановка узла 1212792906 стоит в отношении не по
 *   порядку и пропускается; из пары одноимённых остановок по разные
 *   стороны улицы берётся правая по ходу), «ХМ-А» и «ХМ-Б» - построенные
 *   маршруты: путь OSRM между двумя конечными и остановки OSM с названием
 *   не дальше 30 м от него в порядке прохода (из одноимённых ближе 300 м -
 *   правая по ходу); это не номера действующих маршрутов;
 * - Мегион (маршрут 5, три кольцевых варианта) и Приобье (маршрут 2, два
 *   направления) - data/routes.json архива заказчика case2-data.zip;
 * - Москва и Санкт-Петербург - автобусные маршруты OpenStreetMap:
 *   отношения type=route route=bus public_transport:version=2 с выбранными
 *   номерами в прямоугольнике центра города (оба направления), по запросу
 *   к Overpass API на город; зеркала опрашиваются по очереди, неудачный
 *   круг повторяется с нарастающей паузой.
 *
 * Трасса маршрута OSM - пути отношения в их порядке, каждый путь развёрнут
 * так, чтобы продолжать предыдущий. Остановки - узлы stop_position с
 * названием в порядке отношения (если таких нет - узлы-платформы).
 * Остановка OSM и остановка заказчика ставятся на ближайшую точку первого
 * прохода трассы после предыдущей остановки: остановку засчитывают по
 * радиусу при первом заезде в него. Повтор той же остановки OSM ближе
 * 80 м вдоль трассы, остановка без названия и остановка, которая лежит на
 * трассе только до предыдущей (ошибка порядка в отношении),
 * отбрасываются; число отброшенных выводится в журнал. Трасса обрезается
 * от первой до последней остановки (у обратной линии CTRL-RZV так
 * отрезаются 6 км после первого прибытия к Промышленной: по расписанию
 * заказчика рейс кончается там). Контрольные пункты - первая, средняя и
 * последняя остановки. Маршрут OSM попадает в сеть, если у обоих
 * направлений разрыв между соседними путями не больше 30 м, каждая
 * остановка не дальше 50 м от трассы, а конечная не дальше 60 м от трассы
 * другого направления и не дальше 100 м от его начала (на отстое ТС стоит
 * на конечной прибытия, дальняя конечная дала бы ложный сход в начале
 * следующего рейса или скачок ТС); остальные пропускаются с причиной в
 * журнале. Расстояния вдоль трассы в результате пересчитаны в проекцию
 * демо-генератора (src/demo/geo.ts).
 *
 * Номер маршрута уникален во всех городах: маршруты OSM получают префикс
 * города (Москва - «М», Санкт-Петербург - «СПб»), маршруты Югры сохраняют
 * номер заказчика (5, 2; линия CTRL-RZV - «RZV»). Идентификатор варианта -
 * латиницей: <код города>-<номер>-<F|R|L1..>, как в живой демонстрации.
 *
 * Результат - src/demo/network.json. Данные: © OpenStreetMap
 * contributors, ODbL (Москва, Санкт-Петербург, остановки и улицы
 * Ханты-Мансийска); маршруты Югры - данные заказчика.
 *
 * Запуск: node scripts/build-demo-network.mjs
 * Адреса Overpass API заменяет переменная OVERPASS_URL (через запятую).
 */
import { createHash } from 'node:crypto';
import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { inflateRawSync } from 'node:zlib';

/** Города сети: код, название, пояс, источник; у городов OSM - префикс номера, прямоугольник (юг, запад, север, восток) и номера маршрутов. */
const CITIES = [
  { code: 'SGT', name: 'Сургут', tz: '+05:00', kind: 'osrm', prefix: 'СУ', centre: [61.2419, 73.3953], radiusKm: 9, lines: 3 },
  { code: 'HMS', name: 'Ханты-Мансийск', tz: '+05:00', kind: 'ctrl', route: 'RZV', prefix: 'ХМ' },
  { code: 'NVR', name: 'Нижневартовск', tz: '+05:00', kind: 'osrm', prefix: 'НВ', centre: [60.9384, 76.5591], radiusKm: 8, lines: 2 },
  { code: 'NFT', name: 'Нефтеюганск', tz: '+05:00', kind: 'osrm', prefix: 'НФ', centre: [61.0903, 72.6101], radiusKm: 6, lines: 2 },
  { code: 'KGL', name: 'Когалым', tz: '+05:00', kind: 'osrm', prefix: 'КГ', centre: [62.268, 74.4889], radiusKm: 5, lines: 2 },
  { code: 'NYA', name: 'Нягань', tz: '+05:00', kind: 'osrm', prefix: 'НЯ', centre: [62.1446, 65.4349], radiusKm: 6, lines: 2 },
  { code: 'MGN', name: 'Мегион', tz: '+05:00', kind: 'rnis', route: '5' },
  { code: 'LNG', name: 'Лангепас', tz: '+05:00', kind: 'osrm', prefix: 'ЛГ', centre: [61.2473, 75.1893], radiusKm: 4, lines: 2 },
  { code: 'RDZ', name: 'Радужный', tz: '+05:00', kind: 'osrm', prefix: 'РД', centre: [62.1353, 77.4626], radiusKm: 4, lines: 2 },
  { code: 'PYH', name: 'Пыть-Ях', tz: '+05:00', kind: 'osrm', prefix: 'ПЯ', centre: [60.7551, 72.84], radiusKm: 6, lines: 2 },
  { code: 'URA', name: 'Урай', tz: '+05:00', kind: 'osrm', prefix: 'УР', centre: [60.1291, 64.8036], radiusKm: 4, lines: 2 },
  { code: 'LNT', name: 'Лянтор', tz: '+05:00', kind: 'osrm', prefix: 'ЛТ', centre: [61.6225, 72.1651], radiusKm: 4, lines: 2 },
  { code: 'SOV', name: 'Советский', tz: '+05:00', kind: 'osrm', prefix: 'СВ', centre: [61.3621, 63.5735], radiusKm: 4, lines: 2 },
  { code: 'BLR', name: 'Белоярский', tz: '+05:00', kind: 'osrm', prefix: 'БЛ', centre: [63.7156, 66.6668], radiusKm: 4, lines: 2 },
  { code: 'YGR', name: 'Югорск', tz: '+05:00', kind: 'osrm', prefix: 'ЮГ', centre: [61.315, 63.3316], radiusKm: 4, lines: 2 },
  { code: 'PKC', name: 'Покачи', tz: '+05:00', kind: 'osrm', prefix: 'ПК', centre: [61.7441, 75.5968], radiusKm: 3, lines: 2 },
  { code: 'PRB', name: 'Приобье', tz: '+05:00', kind: 'rnis', route: '2' },
  { code: 'MSK', name: 'Москва', tz: '+03:00', kind: 'osm', prefix: 'М', bbox: [55.72, 37.55, 55.79, 37.7], refs: ['74', '119', '220', '379'] },
  { code: 'SPB', name: 'Санкт-Петербург', tz: '+03:00', kind: 'osm', prefix: 'СПб', bbox: [59.915, 30.28, 59.95, 30.38], refs: ['3', '10', '24', '50'] },
];

/** Буквы номеров наших линий в городе. */
const LETTERS = [
  ['А', 'A'],
  ['Б', 'B'],
  ['В', 'V'],
];

/** Конечные наших линий не ближе этого расстояния к конечным уже выбранных линий, м. */
const TERMINAL_SPREAD_M = 1500;

/** Наименьшее число остановок в направлении нашей линии. */
const MIN_LINE_STOPS = 2;

/** Наименьшая длина нашей линии, м. */
const MIN_LINE_M = 2000;

/** Название остановки, у которой в OSM нет названия. */
const UNNAMED_STOP = 'Остановка без названия в OSM';

/** Каталог кэша ответов Overpass API и OSRM (переменная BUILD_CACHE); пусто - без кэша. */
const CACHE = process.env.BUILD_CACHE ?? '';

/** Каталог данных заказчика. */
const CUSTOMER = fileURLToPath(new URL('../../data/customer/', import.meta.url));

/** Зеркала Overpass API в порядке обращения. */
const MIRRORS = (process.env.OVERPASS_URL ?? 'https://maps.mail.ru/osm/tools/overpass/api/interpreter,https://overpass-api.de/api/interpreter')
  .split(',')
  .map((s) => s.trim())
  .filter((s) => s !== '');

/** Заголовок User-Agent запросов к Overpass API и OSRM. */
const USER_AGENT = 'transit-demo-builder/1.0';

/** Служба маршрутов OSRM, профиль driving. */
const OSRM = process.env.OSRM_URL ?? 'https://router.project-osrm.org/route/v1/driving/';

/** Прямоугольник остановок Ханты-Мансийска: юг, запад, север, восток. */
const HMS_BBOX = [60.94, 68.9, 61.07, 69.12];

/** Отношение OSM действующего маршрута 1 Ханты-Мансийска. */
const HMS_ROUTE1 = 16035818;

/** Узлы остановок маршрута 1, стоящие в отношении не по порядку. */
const HMS_ROUTE1_SKIP = new Set([1212792906]);

/** Построенные маршруты Ханты-Мансийска: буква номера, буква идентификатора и узлы OSM двух конечных. */
const HMS_BUILT = [
  ['А', 'A', 2530653558, 2548905116],
  ['Б', 'B', 2355682093, 5127669768],
];

/** Остановка не дальше этого расстояния от пути построенного маршрута входит в него, м. */
const BUILT_STOP_M = 30;

/** Атрибуция данных сети. */
const ATTRIBUTION = '© OpenStreetMap contributors, ODbL (маршруты Москвы и Санкт-Петербурга, улицы и остановки городов Югры); маршруты заказчика - CTRL-RZV, 5, 2';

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

/** Наибольшее расстояние от конечной направления до трассы другого направления, м. */
const TERMINAL_M = 60;

/** Наибольшее расстояние от конечной направления до начала другого направления, м. */
const TERMINAL_START_M = 100;

/** Расстояние между точками [широта, долгота] на малых расстояниях, м. */
function dist(a, b) {
  const lat = ((a[0] + b[0]) / 2) * RAD;
  return Math.hypot((b[1] - a[1]) * RAD * Math.cos(lat) * EARTH_M, (b[0] - a[0]) * RAD * EARTH_M);
}

/** Трасса без вершин ближе 0,5 м к предыдущей. */
function dedupe(shape) {
  const clean = [shape[0]];
  for (const p of shape.slice(1)) {
    if (dist(clean.at(-1), p) >= 0.5) {
      clean.push(p);
    }
  }
  return clean;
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
  return { shape: dedupe(shape), maxGap };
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
 * Вариант маршрута id направления direction из трассы shape и остановок
 * stops ({id, name, pos, along}, along - от начала shape): трасса от
 * первой до последней остановки с пересчитанными расстояниями,
 * контрольные пункты - первая, средняя и последняя остановки.
 */
function pattern(id, direction, loop, extra, shape, cum, stops, offsets = null) {
  const start = stops[0].along;
  const end = stops.at(-1).along;
  const part = cut(shape, cum, start, end);
  const points = part.points.map(([lat, lon]) => [round6(lat), round6(lon)]);
  const metric = remeasure(points, part.along);
  const fromMiddle = stops.map((s) => Math.abs(s.along - start - (end - start) / 2));
  const mid = fromMiddle.indexOf(Math.min(...fromMiddle));
  const checkpoints = new Set([0, mid, stops.length - 1]);
  return {
    id,
    direction,
    loop,
    ...extra,
    length: Math.round(metric.length),
    shape: points,
    stops: stops.map((s, i) => ({
      seq: i + 1,
      id: s.id,
      name: s.name,
      lat: round6(s.pos[0]),
      lon: round6(s.pos[1]),
      dist: Math.round(metric.map(s.along - start) * 10) / 10,
      checkpoint: checkpoints.has(i),
      ...(offsets ? { offset: offsets[i] } : {}),
    })),
  };
}

/** Сводка о варианте p для журнала. */
function report(p, note) {
  return `${p.id} ${(p.length / 1000).toFixed(2)} km, ${String(p.stops.length)} stops${note}; ${p.stops[0].name} -> ${p.stops.at(-1).name}`;
}

/**
 * Вариант маршрута из отношения OSM rel направления direction: вариант,
 * сводка и нарушения проверок качества. names - названия узлов по номеру
 * узла. Без трассы или остановок - только причина error.
 */
function buildOsmPattern(id, rel, names, direction) {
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
    stops.push({ id: `OSM-N${String(m.ref)}`, name, pos, along: hit[1], off: hit[0] });
    after = hit[1];
  }
  if (stops.length < 2) {
    return { error: `${String(stops.length)} named stops` };
  }
  if (maxGap > MAX_GAP_M) {
    problems.unshift(`gap between ways ${maxGap.toFixed(0)} m > ${String(MAX_GAP_M)} m`);
  }
  const p = pattern(id, direction, false, { relation: rel.id, from: cleanName(rel.tags?.from ?? stops[0].name), to: cleanName(rel.tags?.to ?? stops.at(-1).name) }, shape, cum, stops);
  p.trimmed = cut(shape, cum, stops[0].along, stops.at(-1).along).points;
  const maxOff = Math.max(...stops.map((s) => s.off));
  const dropped = `unnamed ${String(unnamed)}, out of order ${String(outOfOrder.length)}${outOfOrder.length > 0 ? ` (${outOfOrder.join(', ')})` : ''}`;
  return { pattern: p, report: report(p, `, dropped: ${dropped}; relation ${String(rel.id)}, max gap ${maxGap.toFixed(1)} m, max stop offset ${maxOff.toFixed(1)} m`), problems };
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
  const file = CACHE ? `${CACHE}/overpass-${createHash('sha256').update(query).digest('hex').slice(0, 12)}.json` : '';
  if (file && existsSync(file)) {
    return JSON.parse(readFileSync(file, 'utf8'));
  }
  const body = await overpassFetch(query);
  if (file) {
    writeFileSync(file, JSON.stringify(body));
  }
  return body;
}

/** Ответ Overpass API без кэша: зеркала по очереди с повторами. */
async function overpassFetch(query) {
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

/** Маршруты OSM города city, прошедшие проверки качества, пропущенные маршруты skipped и дата данных OSM. */
async function osmCity(city, skipped) {
  const refRegex = city.refs.map((r) => r.replace(/[.*+?^${}()|[\]\\"]/g, '\\$&')).join('|');
  const query = `[out:json][timeout:180];
relation["type"="route"]["route"="bus"]["public_transport:version"="2"]["ref"~"^(${refRegex})$"](${city.bbox.join(',')})->.routes;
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
  for (const ref of city.refs) {
    const found = pairOf(relations.filter((r) => r.tags?.ref === ref));
    if (!found.pair) {
      skipped.push(`${city.name} route ${ref}: ${found.error}`);
      continue;
    }
    const built = found.pair.map((rel, i) => ({ rel, ...buildOsmPattern(`${city.code}-${ref}-${i === 0 ? 'F' : 'R'}`, rel, names, i === 0 ? 'forward' : 'reverse') }));
    for (const b of built) {
      if (b.report) {
        process.stdout.write(`${city.name} route ${city.prefix}${ref}: ${b.report}\n`);
      }
    }
    const problems = built.flatMap((b) => (b.error ? [`relation ${String(b.rel.id)}: ${b.error}`] : b.problems.map((p) => `relation ${String(b.rel.id)}: ${p}`)));
    if (problems.length === 0) {
      built.forEach((b, i) => {
        const other = built[1 - i].pattern;
        const last = b.pattern.stops.at(-1);
        const end = [last.lat, last.lon];
        const off = closest(candidates(other.trimmed, cumulative(other.trimmed), end, -Infinity))[0];
        const gap = dist(end, [other.stops[0].lat, other.stops[0].lon]);
        if (off > TERMINAL_M || gap > TERMINAL_START_M) {
          problems.push(`relation ${String(b.rel.id)}: terminal ${last.name} ${off.toFixed(0)} m from the other direction, ${gap.toFixed(0)} m from its start`);
        }
      });
    }
    for (const b of built) {
      delete b.pattern?.trimmed;
    }
    if (problems.length > 0) {
      skipped.push(`${city.name} route ${ref}: ${problems.join('; ')}`);
      continue;
    }
    routes.push({ number: `${city.prefix}${ref}`, city: city.code, source: 'OpenStreetMap', patterns: built.map((b) => b.pattern) });
  }
  return { routes, osmBase: String(body.osm3s?.timestamp_osm_base ?? '') };
}

/**
 * Остановки заказчика raw ({id, name, pos}) на ближайшей точке первого
 * прохода трассы после предыдущей остановки (без близкого прохода - на
 * ближайшем месте после неё).
 */
function placeStops(shape, cum, raw) {
  const stops = [];
  let after = 0;
  for (const s of raw) {
    const hit = project(shape, cum, s.pos, after) ?? closest(candidates(shape, cum, s.pos, after));
    stops.push({ ...s, along: hit[1], off: hit[0] });
    after = hit[1];
  }
  return stops;
}

/** Трасса [широта, долгота] из файла WKT LINESTRING с порядком координат «долгота широта». */
function readWkt(path) {
  const text = readFileSync(path, 'utf8');
  const body = text.slice(text.indexOf('(') + 1, text.lastIndexOf(')'));
  return dedupe(
    body.split(',').map((p) => {
      const [lon = 0, lat = 0] = p.trim().split(/\s+/).map(Number);
      return [lat, lon];
    }),
  );
}

/** Строки CSV text с заголовком как объекты; значения в кавычках могут содержать запятые. */
function readCsv(text) {
  const rows = [];
  for (const line of text.replace(/^\uFEFF/, '').split(/\r?\n/)) {
    if (line.trim() === '') {
      continue;
    }
    const cells = [];
    let cell = '';
    let quoted = false;
    for (let i = 0; i < line.length; i += 1) {
      const c = line[i];
      if (quoted && c === '"' && line[i + 1] === '"') {
        cell += '"';
        i += 1;
      } else if (c === '"') {
        quoted = !quoted;
      } else if (c === ',' && !quoted) {
        cells.push(cell);
        cell = '';
      } else {
        cell += c;
      }
    }
    cells.push(cell);
    rows.push(cells);
  }
  const [head = [], ...rest] = rows;
  return rest.map((r) => Object.fromEntries(head.map((h, i) => [h, r[i] ?? ''])));
}

/** Время "ЧЧ:ММ" в минутах от полуночи. */
function minutes(hm) {
  const [h = 0, m = 0] = hm.trim().split(':').map(Number);
  return h * 60 + m;
}

/**
 * Линия CTRL-RZV Ханты-Мансийска: прямое и обратное направления из трасс
 * WKT и остановок op_coordinates.csv; смещения остановок и отстой после
 * рейса - по расписанию заказчика (первый кругорейс).
 */
function ctrlCity(city) {
  const rows = readCsv(readFileSync(`${CUSTOMER}op_coordinates.csv`, 'utf8'));
  const sched = JSON.parse(readFileSync(`${CUSTOMER}prepared/schedule.json`, 'utf8')).directions;
  const times = Object.fromEntries(Object.entries(sched).map(([d, v]) => [d, [...v.stops].sort((a, b) => a.order - b.order).map((st) => minutes(st.planned.round_trip_1))]));
  const second = minutes([...sched.forward.stops].sort((a, b) => a.order - b.order)[0].planned.round_trip_2);
  const layover = { forward: (times.reverse[0] - times.forward.at(-1)) * 60, reverse: (second - times.reverse.at(-1)) * 60 };
  const patterns = [];
  for (const [suffix, direction, file] of [
    ['F', 'forward', 'geometry_forward (LINESTRING).json'],
    ['R', 'reverse', 'geometry_reverse (LINESTRING).json'],
  ]) {
    const shape = readWkt(`${CUSTOMER}${file}`);
    const cum = cumulative(shape);
    const own = rows.filter((r) => r.direction === direction).sort((a, b) => Number(a.point_order) - Number(b.point_order));
    const orders = [own.map((r) => [Number(r.latitude), Number(r.longitude)]), own.map((r) => [Number(r.longitude), Number(r.latitude)])];
    const median = orders.map((pts) => pts.map((p) => closest(candidates(shape, cum, p, -Infinity))[0]).sort((a, b) => a - b)[Math.floor(pts.length / 2)]);
    const points = median[0] <= median[1] ? orders[0] : orders[1];
    const stops = placeStops(
      shape,
      cum,
      own.map((r, i) => ({ id: `${city.code}-${suffix}${String(i + 1).padStart(2, '0')}`, name: cleanName(r.name), pos: points[i] })),
    );
    const offsets = times[direction].map((t) => (t - times[direction][0]) * 60);
    const p = pattern(`${city.code}-${city.route}-${suffix}`, direction, false, { from: stops[0].name, to: stops.at(-1).name, layover: layover[direction] }, shape, cum, stops, offsets);
    const tail = cum.at(-1) - stops.at(-1).along;
    process.stdout.write(`${city.name} route ${city.route}: ${report(p, `, axes ${median[0] <= median[1] ? 'as named' : 'swapped'}, cut after the last stop ${tail.toFixed(0)} m, timetable ${String(offsets.at(-1) / 60)} min, layover ${String(layover[direction] / 60)} min`)}\n`);
    patterns.push(p);
  }
  return [{ number: city.route, city: city.code, source: 'данные заказчика', patterns }];
}

/** Путь [широта, долгота] по дорогам OSM через точки points от OSRM (профиль driving) с повторами. */
async function osrm(points) {
  const key = points.map(([lat, lon]) => `${lon.toFixed(6)},${lat.toFixed(6)}`).join(';');
  const file = CACHE ? `${CACHE}/osrm-${createHash('sha256').update(key).digest('hex').slice(0, 12)}.json` : '';
  if (file && existsSync(file)) {
    return JSON.parse(readFileSync(file, 'utf8'));
  }
  const shape = await osrmFetch(points);
  if (file) {
    writeFileSync(file, JSON.stringify(shape));
  }
  return shape;
}

/** Путь OSRM без кэша. */
async function osrmFetch(points) {
  const url = `${OSRM}${points.map(([lat, lon]) => `${lon.toFixed(6)},${lat.toFixed(6)}`).join(';')}?overview=full&geometries=geojson&continue_straight=true`;
  let wait = FIRST_PAUSE_MS;
  await pause(1000);
  for (let round = 1; round <= ROUNDS; round += 1) {
    try {
      const res = await fetch(url, { headers: { 'User-Agent': USER_AGENT }, signal: AbortSignal.timeout(REQUEST_TIMEOUT_MS) });
      const body = await res.json();
      if (!res.ok || body.code !== 'Ok') {
        throw new Error(`HTTP ${String(res.status)} ${String(body.message ?? body.code ?? '')}`);
      }
      return dedupe(body.routes[0].geometry.coordinates.map(([lon, lat]) => [lat, lon]));
    } catch (err) {
      process.stdout.write(`osrm: round ${String(round)} failed: ${err instanceof Error ? err.message : String(err)}\n`);
      if (round < ROUNDS) {
        await pause(wait);
        wait = Math.min(MAX_PAUSE_MS, wait * 2);
      }
    }
  }
  throw new Error('OSRM failed');
}

/** Насколько точка p правее направления от a к b (положительно - справа), в условных единицах. */
function rightOf(a, b, p) {
  const k = Math.cos(a[0] * RAD);
  return (p[1] - a[1]) * k * (b[0] - a[0]) - (p[0] - a[0]) * (b[1] - a[1]) * k;
}

/**
 * Маршруты Ханты-Мансийска по реальным улицам через реальные остановки
 * OSM: маршрут 1 по остановкам его отношения и построенные ХМ-А, ХМ-Б;
 * дата данных OSM.
 */
async function hmsExtra(city) {
  const box = HMS_BBOX.join(',');
  const body = await overpass(`[out:json][timeout:120];
(node["highway"="bus_stop"](${box});node["public_transport"="platform"](${box}););
out body;
relation(${String(HMS_ROUTE1)})->.r;
.r out body;
node(r.r);
out body;`);
  const nodes = new Map(body.elements.filter((e) => e.type === 'node' && typeof e.tags?.name === 'string').map((e) => [e.id, e]));
  const rel = body.elements.find((e) => e.type === 'relation');
  const stopOf = (n) => ({ id: `OSM-N${String(n.id)}`, name: cleanName(n.tags.name), pos: [n.lat, n.lon] });
  const runs = [];
  for (const m of rel.members) {
    const n = m.type === 'node' ? nodes.get(m.ref) : undefined;
    if (!n || HMS_ROUTE1_SKIP.has(m.ref)) {
      continue;
    }
    const stop = stopOf(n);
    if (runs.length > 0 && runs.at(-1)[0].name === stop.name) {
      runs.at(-1).push(stop);
    } else {
      runs.push([stop]);
    }
  }
  const raw = [];
  runs.forEach((run, i) => {
    const prev = raw.at(-1)?.pos ?? run[0].pos;
    const next = (runs[i + 1] ?? runs[0])[0].pos;
    raw.push(run.reduce((best, st) => (rightOf(prev, next, st.pos) > rightOf(prev, next, best.pos) ? st : best)));
  });
  raw.push({ ...raw[0] });
  const shape1 = await osrm(raw.map((st) => st.pos));
  const cum1 = cumulative(shape1);
  const loop = pattern(`${city.code}-${String(rel.tags.ref)}-L1`, 'forward', true, { relation: rel.id, from: raw[0].name, to: raw[0].name }, shape1, cum1, placeStops(shape1, cum1, raw));
  process.stdout.write(`${city.name} route ${city.prefix}${String(rel.tags.ref)}: ${report(loop, `, stops of relation ${String(rel.id)} (${String(rel.tags.name ?? '')}), path OSRM`)}\n`);
  const routes = [{ number: `${city.prefix}${String(rel.tags.ref)}`, city: city.code, source: `OpenStreetMap: остановки маршрута ${String(rel.tags.ref)} (отношение ${String(rel.id)}), путь OSRM`, patterns: [loop] }];
  for (const [letter, code, a, b] of HMS_BUILT) {
    const built = await builtLine(city, nodes, a, b, letter, code);
    if (built) {
      routes.push(built);
    }
  }
  return { routes, osmBase: String(body.osm3s?.timestamp_osm_base ?? '') };
}

/**
 * Наша линия города city между остановками OSM x и y (узлы из nodes): путь
 * OSRM в каждую сторону и все остановки OSM с названием не дальше
 * BUILT_STOP_M от пути в порядке прохода (из одноимённых ближе 300 м -
 * правая по ходу); null, если в каком-то направлении меньше MIN_LINE_STOPS
 * остановок.
 */
async function builtLine(city, nodes, a, b, letter, code) {
  const stopOf = (n) => ({ id: `OSM-N${String(n.id)}`, name: cleanName(n.tags.name), pos: [n.lat, n.lon] });
  const patterns = [];
  for (const [suffix, direction, x, y] of [
    ['F', 'forward', a, b],
    ['R', 'reverse', b, a],
  ]) {
    const ends = [nodes.get(x), nodes.get(y)];
    const shape = await osrm(ends.map((n) => [n.lat, n.lon]));
    const cum = cumulative(shape);
    const near = [];
    for (const n of nodes.values()) {
      const hits = candidates(shape, cum, [n.lat, n.lon], -Infinity).filter((c) => c[0] <= BUILT_STOP_M);
      if (hits.length > 0 || n.id === x || n.id === y) {
        near.push([n.id === x ? 0 : n.id === y ? cum.at(-1) : Math.min(...hits.map((h) => h[1])), n]);
      }
    }
    near.sort((p, q) => p[0] - q[0]);
    const chosen = [];
    for (const [along, n] of near) {
      const stop = stopOf(n);
      const last = chosen.at(-1);
      if (last && last[1].name === stop.name && along - last[0] < 300) {
        const a0 = pointAt(shape, cum, Math.max(0, along - 30));
        const a1 = pointAt(shape, cum, Math.min(cum.at(-1), along + 30));
        if (n.id === y || (last[1].id !== `OSM-N${String(x)}` && rightOf(a0, a1, stop.pos) > rightOf(a0, a1, last[1].pos))) {
          chosen[chosen.length - 1] = [along, stop];
        }
        continue;
      }
      chosen.push([along, stop]);
    }
    if (chosen.length < MIN_LINE_STOPS || cum.at(-1) < MIN_LINE_M) {
      process.stdout.write(`${city.name} line ${city.prefix}-${letter}: ${String(chosen.length)} stops, ${(cum.at(-1) / 1000).toFixed(2)} km, skipped\n`);
      return null;
    }
    const stops = placeStops(shape, cum, chosen.map((c) => c[1]));
    const p = pattern(`${city.code}-${code}-${suffix}`, direction, false, { from: stops[0].name, to: stops.at(-1).name }, shape, cum, stops);
    process.stdout.write(`${city.name} route ${city.prefix}-${letter}: ${report(p, ', built: OSRM path between two stops, OSM stops along it')}\n`);
    patterns.push(p);
  }
  return { number: `${city.prefix}-${letter}`, city: city.code, source: 'наша линия: путь OSRM по улицам OSM между двумя остановками и остановки OSM вдоль него', patterns };
}

/**
 * Наши линии города без маршрутов OSM: остановки OSM с названием не дальше
 * city.radiusKm от центра, конечные первой линии - самая далёкая пара
 * остановок, второй - крайние остановки поперёк первой, третьей - самая
 * далёкая пара среди остановок дальше TERMINAL_SPREAD_M от прежних
 * конечных; путь каждой линии строит OSRM (builtLine).
 */
async function osrmCity(city) {
  const [lat, lon] = city.centre;
  const dLat = city.radiusKm / 111;
  const dLon = city.radiusKm / (111 * Math.cos(lat * RAD));
  const box = [lat - dLat, lon - dLon, lat + dLat, lon + dLon].map((v) => v.toFixed(4)).join(',');
  const body = await overpass(`[out:json][timeout:120];
(node["highway"="bus_stop"](${box});node["public_transport"="platform"](${box}););
out body;`);
  const inside = body.elements.filter((e) => e.type === 'node' && dist([e.lat, e.lon], city.centre) <= city.radiusKm * 1000);
  const named = inside.filter((e) => typeof e.tags?.name === 'string');
  const usable = named.length >= 6 ? named : inside.map((e) => (typeof e.tags?.name === 'string' ? e : { ...e, tags: { ...e.tags, name: UNNAMED_STOP } }));
  const nodes = new Map(usable.map((e) => [e.id, e]));
  const list = [...nodes.values()];
  const ends = [];
  const far = (n) => ends.every((e) => dist([n.lat, n.lon], [e.lat, e.lon]) >= TERMINAL_SPREAD_M);
  const pairs = [];
  if (list.length >= 2) {
    let best = null;
    for (const p of list) {
      for (const q of list) {
        const d = dist([p.lat, p.lon], [q.lat, q.lon]);
        if (p.id < q.id && (!best || d > best[2])) {
          best = [p, q, d];
        }
      }
    }
    pairs.push([best[0], best[1]]);
    ends.push(best[0], best[1]);
    const k = Math.cos(lat * RAD);
    const ax = (best[1].lon - best[0].lon) * k;
    const ay = best[1].lat - best[0].lat;
    const side = (n) => -ay * (n.lon - lon) * k + ax * (n.lat - lat);
    const free = list.filter(far);
    if (city.lines >= 2 && free.length >= 2) {
      const lo = free.reduce((m, n) => (side(n) < side(m) ? n : m));
      const hi = free.reduce((m, n) => (side(n) > side(m) ? n : m));
      if (lo.id !== hi.id) {
        pairs.push([lo, hi]);
        ends.push(lo, hi);
      }
    }
    const rest = list.filter(far);
    if (city.lines >= 3 && rest.length >= 2) {
      let third = null;
      for (const p of rest) {
        for (const q of rest) {
          const d = dist([p.lat, p.lon], [q.lat, q.lon]);
          if (p.id < q.id && (!third || d > third[2])) {
            third = [p, q, d];
          }
        }
      }
      pairs.push([third[0], third[1]]);
    }
  }
  const routes = [];
  for (const [i, [a, b]] of pairs.entries()) {
    const [letter, code] = LETTERS[i] ?? ['Г', 'G'];
    const built = await builtLine(city, nodes, a.id, b.id, letter, code);
    if (built) {
      routes.push(built);
    }
  }
  return { routes, osmBase: String(body.osm3s?.timestamp_osm_base ?? '') };
}

/** Содержимое файла name из ZIP-архива buf (без сжатия или Deflate). */
function unzip(buf, name) {
  let eocd = buf.length - 22;
  while (eocd >= 0 && buf.readUInt32LE(eocd) !== 0x06054b50) {
    eocd -= 1;
  }
  if (eocd < 0) {
    throw new Error('zip: no end of central directory');
  }
  let at = buf.readUInt32LE(eocd + 16);
  for (let k = buf.readUInt16LE(eocd + 10); k > 0; k -= 1) {
    const method = buf.readUInt16LE(at + 10);
    const size = buf.readUInt32LE(at + 20);
    const nameLen = buf.readUInt16LE(at + 28);
    const extraLen = buf.readUInt16LE(at + 30);
    const commentLen = buf.readUInt16LE(at + 32);
    const local = buf.readUInt32LE(at + 42);
    if (buf.toString('utf8', at + 46, at + 46 + nameLen) === name) {
      const start = local + 30 + buf.readUInt16LE(local + 26) + buf.readUInt16LE(local + 28);
      const data = buf.subarray(start, start + size);
      return method === 0 ? data : inflateRawSync(data);
    }
    at += 46 + nameLen + extraLen + commentLen;
  }
  throw new Error(`zip: no ${name}`);
}

/** Маршрут city.route из data/routes.json архива заказчика case2-data.zip: все варианты движения. */
function rnisCity(city) {
  const data = JSON.parse(unzip(readFileSync(`${CUSTOMER}case2-data.zip`), 'data/routes.json').toString('utf8'));
  const route = data.routes.find((r) => r.route_number === city.route);
  const loops = route.variants.every((v) => v.direction === 'forward');
  const patterns = route.variants.map((v, k) => {
    const shape = dedupe(v.shape.map(([lat, lon]) => [lat, lon]));
    const cum = cumulative(shape);
    const stops = placeStops(
      shape,
      cum,
      v.stops.map((s) => ({ id: `RNIS-${s.stop_id}`, name: cleanName(s.stop_name), pos: [s.lat, s.lon] })),
    );
    const suffix = loops ? `L${String(k + 1)}` : v.direction === 'forward' ? 'F' : 'R';
    const p = pattern(`${city.code}-${city.route}-${suffix}`, v.direction === 'forward' ? 'forward' : 'reverse', loops, { variant: v.route_variant_id, from: stops[0].name, to: stops.at(-1).name }, shape, cum, stops);
    process.stdout.write(`${city.name} route ${city.route}: ${report(p, `, customer variant ${v.route_variant_id}, max stop offset ${Math.max(...stops.map((s) => s.off)).toFixed(1)} m`)}\n`);
    return p;
  });
  return [{ number: city.route, city: city.code, source: 'данные заказчика', patterns }];
}

/** Центр охвата маршрутов routes: середина прямоугольника их трасс. */
function centre(routes) {
  const pts = routes.flatMap((r) => r.patterns.flatMap((p) => p.shape));
  const lats = pts.map((p) => p[0]);
  const lons = pts.map((p) => p[1]);
  return { lat: round6((Math.min(...lats) + Math.max(...lats)) / 2), lon: round6((Math.min(...lons) + Math.max(...lons)) / 2) };
}

const skipped = [];
const osmBase = {};
const cities = [];
const routes = [];
for (const city of CITIES) {
  let own;
  if (city.kind === 'osm') {
    const built = await osmCity(city, skipped);
    own = built.routes;
    osmBase[city.code] = built.osmBase;
  } else if (city.kind === 'osrm') {
    const built = await osrmCity(city);
    own = built.routes;
    osmBase[city.code] = built.osmBase;
  } else if (city.kind === 'ctrl') {
    const extra = await hmsExtra(city);
    own = [...ctrlCity(city), ...extra.routes];
    osmBase[city.code] = extra.osmBase;
  } else {
    own = rnisCity(city);
  }
  if (own.length === 0) {
    skipped.push(`${city.name}: no routes`);
    continue;
  }
  cities.push({ code: city.code, name: city.name, tz: city.tz, source: city.kind === 'osm' ? 'OpenStreetMap' : city.kind === 'osrm' ? 'наши линии по улицам и остановкам OSM' : 'данные заказчика', centre: centre(own) });
  routes.push(...own);
}
for (const s of skipped) {
  process.stdout.write(`skipped ${s}\n`);
}
if (routes.length === 0) {
  throw new Error('no route passed the quality checks');
}
const out = fileURLToPath(new URL('../src/demo/network.json', import.meta.url));
const network = { attribution: ATTRIBUTION, source: 'OpenStreetMap (Overpass API), OSRM, данные заказчика (data/customer)', default_city: CITIES[0].code, osm_base: osmBase, cities, routes };
writeFileSync(out, `${JSON.stringify(network)}\n`);
process.stdout.write(`written ${out}: ${String(cities.length)} cities, routes ${routes.map((r) => r.number).join(', ')}\n`);
