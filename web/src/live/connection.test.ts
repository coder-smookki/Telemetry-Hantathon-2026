import { describe, expect, it } from 'vitest';
import {
  BUCKET_COUNT,
  addApiError,
  addProbe,
  aggregate,
  bucketStatus,
  bucketTooltip,
  emptyHistory,
  formatMs,
  hourStats,
  parseHistory,
  pauseProbes,
  pillView,
  pruneHistory,
  serializeHistory,
  streamDown,
  streamPause,
  streamUp,
  type ConnectionHistory,
  type MinuteBucket,
  type PillInput,
} from './connection';

/** Момент 02:MM:SS 29.11.2026 UTC в мс. */
const t = (m: number, s = 0, ms = 0) => Date.UTC(2026, 10, 29, 2, m, s, ms);

/** Конец часа истории: корзины с 02:00 по 02:59. */
const NOW = t(59, 30);

/** История с ответами задержки ms в моменты ats. */
function answers(h: ConnectionHistory, ms: number, ats: number[]): ConnectionHistory {
  return ats.reduce((acc, at) => addProbe(acc, { start: at - ms, end: at, ms }), h);
}

/** Корзина с полями over поверх пустой минуты 02:14. */
function bucket(over: Partial<MinuteBucket>): MinuteBucket {
  return { start: t(14), probes: 0, failed: 0, slow: 0, min: null, median: null, max: null, noAnswerS: 0, noAnswerRunS: 0, outages: 0, streamDownS: 0, streamRunS: 0, streamBreaks: 0, reconnects: 0, api: {}, ...over };
}

/** Корзина минуты m из корзин часа buckets. */
function minute(buckets: MinuteBucket[], m: number): MinuteBucket {
  const b = buckets.find((x) => x.start === t(m));
  if (!b) {
    throw new Error(`no bucket for 02:${String(m)}`);
  }
  return b;
}

/** История часа с примерами владельца: задержка в 02:14, нет ответа в 02:20, переподключения в 02:31, ошибки 503 в 02:40. */
function ownerHour(): ConnectionHistory {
  let h = answers(emptyHistory, 45, [t(10, 5), t(10, 10), t(10, 15), t(11, 5), t(11, 10), t(12, 5), t(12, 10), t(13, 5), t(13, 10), t(13, 15), t(13, 20), t(13, 25)]);
  h = answers(h, 600, [t(14, 5)]);
  h = answers(h, 640, [t(14, 10)]);
  h = answers(h, 700, [t(14, 15)]);
  h = addProbe(h, { start: t(20, 10), end: t(20, 15), ms: null });
  h = addProbe(h, { start: t(20, 20), end: t(20, 25), ms: null });
  h = addProbe(h, { start: t(20, 30), end: t(20, 30, 50), ms: 50 });
  h = streamUp(streamDown(h, t(31, 5)), t(31, 8));
  h = streamUp(streamDown(h, t(31, 40)), t(31, 44));
  for (const s of [5, 6, 7]) {
    h = addApiError(h, t(40, s), '503');
  }
  return h;
}

describe('connection buckets', () => {
  it('aggregates probes, failures, api errors and stream breaks by minute', () => {
    const buckets = aggregate(ownerHour(), NOW);
    expect(buckets).toHaveLength(BUCKET_COUNT);
    expect(buckets[0]?.start).toBe(t(0));
    expect(buckets[BUCKET_COUNT - 1]?.start).toBe(t(59));
    expect(minute(buckets, 14)).toMatchObject({ probes: 3, failed: 0, slow: 0, min: 600, median: 640, max: 700 });
    expect(minute(buckets, 13)).toMatchObject({ probes: 5, median: 45 });
    expect(minute(buckets, 20)).toMatchObject({ probes: 3, failed: 2, median: 50, noAnswerS: 20, noAnswerRunS: 20, outages: 1 });
    expect(minute(buckets, 31)).toMatchObject({ probes: 0, reconnects: 2, streamDownS: 7, streamRunS: 4, streamBreaks: 2 });
    expect(minute(buckets, 40).api).toEqual({ '503': 3 });
    expect(minute(buckets, 50)).toMatchObject({ probes: 0, median: null, outages: 0, reconnects: 0 });
  });

  it('spreads a break over the minutes it touches and keeps its full length', () => {
    let h = addProbe(emptyHistory, { start: t(5, 50), end: t(5, 55), ms: null });
    h = addProbe(h, { start: t(6, 0), end: t(6, 5), ms: null });
    h = addProbe(h, { start: t(6, 10), end: t(6, 10, 40), ms: 40 });
    const buckets = aggregate(h, NOW);
    expect(minute(buckets, 5)).toMatchObject({ failed: 1, noAnswerS: 10, noAnswerRunS: 20 });
    expect(minute(buckets, 6)).toMatchObject({ failed: 1, noAnswerS: 10, noAnswerRunS: 20 });
    expect(bucketStatus(minute(buckets, 5))).toBe('bad');
    expect(bucketStatus(minute(buckets, 6))).toBe('bad');
  });

  it('runs an open break and an open stream drop up to now', () => {
    const h = streamDown(addProbe(emptyHistory, { start: t(59, 0), end: t(59, 5), ms: null }), t(59, 10));
    const last = aggregate(h, NOW)[BUCKET_COUNT - 1];
    expect(last).toMatchObject({ noAnswerRunS: 30, streamDownS: 20, streamRunS: 20, streamBreaks: 1 });
  });

  it('leaves out records older than the hour', () => {
    const h = answers(emptyHistory, 45, [t(0, 0) - 1000, t(0, 1)]);
    const buckets = aggregate(h, NOW);
    expect(buckets.reduce((n, b) => n + b.probes, 0)).toBe(1);
    expect(pruneHistory(h, NOW).probes).toEqual([[t(0, 1), 45]]);
  });

  it('closes a break at the last failure when probes pause', () => {
    const h = pauseProbes(addProbe(emptyHistory, { start: t(30, 0), end: t(30, 5), ms: null }));
    expect(h.outages).toEqual([[t(30, 0), t(30, 5)]]);
    expect(pauseProbes(emptyHistory)).toBe(emptyHistory);
    expect(streamPause(streamDown(emptyHistory, t(30, 0)), t(30, 9)).stream).toEqual([[t(30, 0), t(30, 9)]]);
    expect(streamPause(streamDown(emptyHistory, t(30, 0)), t(30, 9)).reconnects).toEqual([]);
  });

  it('sums the hour: median, p95 and minutes with problems', () => {
    const h = ownerHour();
    const stats = hourStats(h, aggregate(h, NOW), NOW);
    expect(stats).toMatchObject({ median: 45, p95: 700, problemMinutes: 4, badMinutes: 2, probes: 18, failed: 2 });
  });
});

describe('connection status rules', () => {
  it('is green when every probe answered fast and the stream stayed up', () => {
    expect(bucketStatus(bucket({ probes: 12, median: 45, min: 30, max: 120 }))).toBe('ok');
    expect(bucketStatus(bucket({ probes: 12, median: 299 }))).toBe('ok');
  });

  it('is grey without observations', () => {
    expect(bucketStatus(bucket({}))).toBe('empty');
  });

  it('is yellow for a middling median, a slow or failed probe, a reconnect or one api error', () => {
    expect(bucketStatus(bucket({ probes: 12, median: 300 }))).toBe('warn');
    expect(bucketStatus(bucket({ probes: 12, median: 1000 }))).toBe('warn');
    expect(bucketStatus(bucket({ probes: 12, median: 50, slow: 1, max: 1200 }))).toBe('warn');
    expect(bucketStatus(bucket({ probes: 12, median: 50, failed: 1, outages: 1, noAnswerRunS: 10 }))).toBe('warn');
    expect(bucketStatus(bucket({ probes: 12, median: 50, failed: 2, outages: 2, noAnswerRunS: 5 }))).toBe('warn');
    expect(bucketStatus(bucket({ reconnects: 1, streamBreaks: 1, streamRunS: 4 }))).toBe('warn');
    expect(bucketStatus(bucket({ streamBreaks: 1, streamRunS: 29 }))).toBe('warn');
    expect(bucketStatus(bucket({ probes: 12, median: 50, api: { network: 1 } }))).toBe('warn');
    expect(bucketStatus(bucket({ probes: 12, median: 50, api: { timeout: 2 } }))).toBe('warn');
  });

  it('is red for 15 s without an answer, 3 failed probes, a long stream drop, 5xx or a median over 1 s', () => {
    expect(bucketStatus(bucket({ probes: 2, failed: 1, outages: 1, noAnswerRunS: 15 }))).toBe('bad');
    expect(bucketStatus(bucket({ probes: 9, failed: 3, outages: 3, noAnswerRunS: 5, median: 50 }))).toBe('bad');
    expect(bucketStatus(bucket({ streamBreaks: 1, streamRunS: 30 }))).toBe('bad');
    expect(bucketStatus(bucket({ probes: 12, median: 50, api: { '502': 1 } }))).toBe('bad');
    expect(bucketStatus(bucket({ probes: 12, median: 1001 }))).toBe('bad');
  });

  it('is red when short drops add up inside the minute', () => {
    const flapping = bucket({ reconnects: 20, streamBreaks: 20, streamRunS: 2, streamDownS: 40 });
    expect(bucketStatus(flapping)).toBe('bad');
    expect(bucketTooltip(flapping, null, 'UTC')).toBe('02:14-02:15 · поток событий переподключался 20 раз, всего без потока 40 с');
    expect(bucketStatus(bucket({ probes: 8, failed: 2, outages: 2, noAnswerRunS: 9, noAnswerS: 16, median: 40 }))).toBe('bad');
  });
});

describe('connection tooltip', () => {
  const h = ownerHour();
  const buckets = aggregate(h, NOW);
  const typical = hourStats(h, buckets, NOW).median;
  const tip = (m: number) => bucketTooltip(minute(buckets, m), typical, 'UTC');

  it('explains problem minutes in the owner wording', () => {
    expect(tip(14)).toBe('02:14-02:15 · задержка 640 мс (обычно 45 мс)');
    expect(tip(20)).toBe('02:20-02:21 · нет ответа сервера 20 с');
    expect(tip(31)).toBe('02:31-02:32 · поток событий переподключался 2 раза');
    expect(tip(40)).toBe('02:40-02:41 · ошибки API: 503 ×3');
  });

  it('shows time and delay for green minutes and no data for grey ones', () => {
    expect(tip(10)).toBe('02:10-02:11 · Всё в порядке, задержка 45 мс');
    expect(tip(50)).toBe('02:50-02:51 · нет данных');
  });

  it('joins several problems and names single errors, slow answers and long drops', () => {
    const b = bucket({ probes: 6, failed: 2, outages: 2, noAnswerRunS: 8, median: 50, max: 1400, slow: 1, reconnects: 1, streamBreaks: 1, streamRunS: 42, api: { network: 1 } });
    expect(bucketTooltip(b, 45, 'UTC')).toBe('02:14-02:15 · нет ответа сервера 2 раза, до 8 с; медленный ответ 1400 мс (обычно 45 мс); поток событий переподключался 1 раз, перерыв 42 с; ошибка API: сеть');
    expect(bucketTooltip(bucket({ streamBreaks: 1, streamRunS: 95 }), null, 'UTC')).toBe('02:14-02:15 · поток событий не работал 1 мин 35 с');
    expect(bucketTooltip(bucket({ probes: 3, median: 320, api: { '503': 2, timeout: 1 } }), 300, 'UTC')).toBe('02:14-02:15 · задержка 320 мс; ошибки API: 503 ×2, таймаут ×1');
  });

  it('formats delays from fractions of a millisecond to seconds', () => {
    expect(formatMs(0.04)).toBe('<0,1 мс');
    expect(formatMs(0.26)).toBe('0,3 мс');
    expect(formatMs(4.2)).toBe('4,2 мс');
    expect(formatMs(9.96)).toBe('10 мс');
    expect(formatMs(42.4)).toBe('42 мс');
    expect(formatMs(1200)).toBe('1200 мс');
  });
});

describe('connection storage', () => {
  it('restores the hour after a reload and closes breaks open at save time', () => {
    let h = ownerHour();
    h = addProbe(h, { start: t(58, 0), end: t(58, 5), ms: null });
    h = streamDown(h, t(58, 10));
    const text = serializeHistory(h, t(58, 20));
    const back = parseHistory(text, t(59, 0));
    expect(back.probes).toEqual(h.probes);
    expect(back.api).toEqual(h.api);
    expect(back.reconnects).toEqual(h.reconnects);
    expect(back.outages[back.outages.length - 1]).toEqual([t(58, 0), t(58, 20)]);
    expect(back.stream[back.stream.length - 1]).toEqual([t(58, 10), t(58, 20)]);
    expect(aggregate(back, t(59, 0)).map(bucketStatus)).toEqual(aggregate({ ...h, outages: back.outages, stream: back.stream }, t(59, 0)).map(bucketStatus));
  });

  it('drops malformed, future and stale records and unknown formats', () => {
    const text = JSON.stringify({
      v: 1,
      savedAt: t(59, 0),
      probes: [[t(30), 40], [t(30, 5), -1], [t(30, 10), 'x'], ['a', 1], [t(30, 15), null], [Date.UTC(2026, 10, 29, 1, 0), 20], [t(59) + 3_600_000, 10]],
      api: [[t(31), '503'], [t(31), '404'], [t(31), 'network'], [t(31), 7]],
      outages: [[t(32), t(31)], [t(33), t(33, 20)]],
      stream: 'nope',
      reconnects: [t(34), 'x'],
    });
    const back = parseHistory(text, NOW);
    expect(back.probes).toEqual([
      [t(30), 40],
      [t(30, 15), null],
    ]);
    expect(back.api).toEqual([
      [t(31), '503'],
      [t(31), 'network'],
    ]);
    expect(back.outages).toEqual([[t(33), t(33, 20)]]);
    expect(back.stream).toEqual([]);
    expect(back.reconnects).toEqual([t(34)]);
    expect(parseHistory(JSON.stringify({ v: 2, probes: [[t(30), 40]] }), NOW)).toBe(emptyHistory);
    expect(parseHistory('{broken', NOW)).toBe(emptyHistory);
    expect(parseHistory(null, NOW)).toBe(emptyHistory);
  });
});

describe('connection pill', () => {
  const base: PillInput = { history: emptyHistory, now: NOW, stream: 'up', connectingSince: null, denied: false, online: true, demo: false };

  it('shows the last delay, green below 300 ms, yellow to 1 s and red above', () => {
    const fast = pillView({ ...base, history: answers(emptyHistory, 42, [t(59, 20)]) });
    expect(fast).toMatchObject({ tone: 'ok', kind: 'delay', label: '42 мс', short: '42 мс', description: 'Задержка до сервера 42 мс, связь в норме' });
    expect(pillView({ ...base, history: answers(emptyHistory, 640, [t(59, 20)]) })).toMatchObject({ tone: 'warn', description: 'Задержка до сервера 640 мс, связь медленная' });
    expect(pillView({ ...base, history: answers(emptyHistory, 1500, [t(59, 20)]) })).toMatchObject({ tone: 'bad', label: '1500 мс' });
  });

  it('turns red without answers or network and grey before the first probe', () => {
    const failing = addProbe(answers(emptyHistory, 42, [t(59, 0)]), { start: t(59, 5), end: t(59, 10), ms: null });
    expect(pillView({ ...base, history: failing })).toMatchObject({ tone: 'bad', kind: 'no-link', label: 'нет связи', short: 'нет связи', description: 'Нет связи с сервером: нет ответа 25 с' });
    expect(pillView({ ...base, history: answers(emptyHistory, 42, [t(59, 20)]), online: false })).toMatchObject({ tone: 'bad', description: 'Нет связи с сервером: устройство не в сети' });
    expect(pillView(base)).toMatchObject({ tone: 'idle', label: 'проверка', announce: '' });
    expect(pillView({ ...base, denied: true })).toMatchObject({ tone: 'bad', kind: 'denied', label: 'нет доступа' });
  });

  it('turns yellow while the stream reconnects and for a minute after it', () => {
    const h = answers(emptyHistory, 42, [t(59, 20)]);
    expect(pillView({ ...base, history: h, stream: 'down' })).toMatchObject({ tone: 'warn', kind: 'stream', label: 'переподключение', short: '42 мс', description: 'Переподключение потока событий, задержка до сервера 42 мс' });
    expect(pillView({ ...base, history: h, stream: 'connecting', connectingSince: NOW - 5000 })).toMatchObject({ tone: 'ok' });
    expect(pillView({ ...base, history: h, stream: 'connecting', connectingSince: NOW - 20_000 })).toMatchObject({ tone: 'warn', label: 'подключение' });
    const back = streamUp(streamDown(h, t(59, 0)), t(59, 10));
    expect(pillView({ ...base, history: back })).toMatchObject({ tone: 'warn', label: '42 мс', description: 'Задержка до сервера 42 мс, поток событий недавно переподключался' });
    expect(pillView({ ...base, history: back, now: t(59, 10) + 60_000 })).toMatchObject({ tone: 'ok' });
  });

  it('names the in-browser server in demo mode and ignores the browser network there', () => {
    const h = answers(emptyHistory, 0.3, [t(59, 20)]);
    expect(pillView({ ...base, history: h, demo: true, online: false })).toMatchObject({ tone: 'ok', label: '0,3 мс', description: 'Задержка до демо-сервера в браузере 0,3 мс, связь в норме' });
  });
});
