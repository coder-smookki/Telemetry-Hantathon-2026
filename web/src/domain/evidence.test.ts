import { describe, expect, it } from 'vitest';
import type { RoutePattern, Track } from '../api/types';
import { makeEvent, makeVerdict } from '../testing/fixtures';
import { evidenceLayers } from './evidence';
import { cumulativeM } from './geometry';

const pattern: RoutePattern = {
  pattern_id: 'SYN-F',
  shape: [
    { lat: 56, lon: 38 },
    { lat: 56, lon: 38.02 },
    { lat: 56.01, lon: 38.02 },
  ],
  stops: [
    { seq: 1, stop_id: 's1', name: 'Первая', pos: { lat: 56, lon: 38 }, is_checkpoint: true },
    { seq: 2, stop_id: 's2', name: 'Вторая', pos: { lat: 56, lon: 38.01 }, is_checkpoint: false },
    { seq: 3, stop_id: 's3', name: 'Третья', pos: { lat: 56, lon: 38.02 }, is_checkpoint: false },
    { seq: 4, stop_id: 's4', name: 'Четвёртая', pos: { lat: 56.01, lon: 38.02 }, is_checkpoint: true },
  ],
};

const layer = <T extends { id: string }>(items: T[], id: string): T => {
  const found = items.find((x) => x.id === id);
  if (!found) {
    throw new Error(`no layer ${id}`);
  }
  return found;
};

describe('evidence layers', () => {
  it('draws deviations and gaps along the planned line by linear reference', () => {
    const total = cumulativeM(pattern.shape)[2] ?? 0;
    const v = makeVerdict({
      violations: [makeEvent({ id: 'd1', route_from_m: 200, route_to_m: 600 }), makeEvent({ id: 'd2', route_from_m: undefined, route_to_m: undefined })],
      gaps: [makeEvent({ id: 'g1', type: 'OBSERVATION_GAP', route_from_m: total - 300, route_to_m: total })],
    });
    const l = evidenceLayers(pattern, null, v);
    expect(layer(l.lines, 'plan').lines[0]).toHaveLength(3);
    expect(layer(l.lines, 'deviations').lines[0]?.length).toBeGreaterThanOrEqual(2);
    expect(layer(l.lines, 'deviations').lines[1]).toEqual([]);
    expect(layer(l.lines, 'gaps').lines[0]?.length).toBeGreaterThanOrEqual(2);
    expect(layer(l.lines, 'gaps').dash).toBeDefined();
    expect(l.drawn).toBe(1);
    expect(l.total).toBe(2);
    expect(l.markers.map((m) => m.label)).toEqual(['Сход 1']);
    expect(l.fit).toHaveLength(3);
  });

  it('splits the track into usable line and excluded points and colours stops by status', () => {
    const track: Track = {
      trip_id: 'SYN-V1-01F',
      items: [
        { event_id: 'a', event_time: '2026-11-28T04:00:00Z', pos: { lat: 56, lon: 38 }, usable: true },
        { event_id: 'b', event_time: '2026-11-28T04:00:10Z', pos: { lat: 56.5, lon: 38.5 }, usable: false, flags: ['POSITION_SPIKE'] },
        { event_id: 'c', event_time: '2026-11-28T04:00:20Z', pos: { lat: 56, lon: 38.001 }, usable: true },
        { event_id: 'd', event_time: '2026-11-28T04:00:30Z', pos: { lat: 0, lon: 0 }, usable: true },
      ],
    };
    const base = makeVerdict();
    const stops = (base.stops ?? []).map((s) => (s.seq === 3 ? { ...s, status: 'MISSED' as const } : s.seq === 4 ? { ...s, status: 'UNKNOWN' as const } : s));
    const l = evidenceLayers(pattern, track, { ...base, stops });
    expect(layer(l.lines, 'track').lines[0]).toEqual([
      [38, 56],
      [38.001, 56],
    ]);
    expect(layer(l.points, 'excluded').points).toEqual([[38.5, 56.5]]);
    expect(layer(l.points, 'stops-ok').points).toHaveLength(2);
    expect(layer(l.points, 'stops-fail').points).toEqual([[38.02, 56]]);
    expect(layer(l.points, 'stops-unknown').points).toEqual([[38.02, 56.01]]);
    expect(layer(l.points, 'stops-pending').points).toEqual([]);
  });
});
