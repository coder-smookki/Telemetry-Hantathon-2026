import { describe, expect, it } from 'vitest';
import type { RoutePattern, Track } from '../api/types';
import { makeEvent, makeVerdict } from '../testing/fixtures';
import { beaconConfirmed, evidenceLayers, isInterference, isSpoofed, navigationSummary, sourceKind, trackRuns } from './evidence';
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

  it('draws dead-reckoned and Wi-Fi segments apart from satellite track, joined at the switch', () => {
    const track: Track = {
      trip_id: 'SYN-V1-01F',
      items: [
        { event_id: 'a', event_time: '2026-11-28T04:00:00Z', pos: { lat: 56, lon: 38 }, usable: true },
        { event_id: 'b', event_time: '2026-11-28T04:00:10Z', pos: { lat: 56, lon: 38.001 }, usable: true, source_kind: 'gnss' },
        { event_id: 'c', event_time: '2026-11-28T04:00:20Z', pos: { lat: 56, lon: 38.002 }, usable: true, source_kind: 'dead_reckoning', accuracy_m: 15 },
        { event_id: 'd', event_time: '2026-11-28T04:00:30Z', pos: { lat: 56, lon: 38.003 }, usable: true, source_kind: 'dead_reckoning', accuracy_m: 30 },
        { event_id: 'e', event_time: '2026-11-28T04:00:40Z', pos: { lat: 56, lon: 38.004 }, usable: true, source_kind: 'wifi', accuracy_m: 60 },
        { event_id: 'f', event_time: '2026-11-28T04:00:50Z', pos: { lat: 56, lon: 38.005 }, usable: true, source_kind: '' },
      ],
    };
    const runs = trackRuns(track.items);
    expect(runs.map((r) => [r.kind, r.coords.length])).toEqual([
      ['gnss', 2],
      ['dead_reckoning', 3],
      ['wifi', 2],
      ['gnss', 2],
    ]);
    expect(runs[1]?.coords[0]).toEqual([38.001, 56]);
    const l = evidenceLayers(pattern, track, makeVerdict());
    expect(layer(l.lines, 'track').lines).toHaveLength(2);
    expect(layer(l.lines, 'track-dr').lines).toHaveLength(1);
    expect(layer(l.lines, 'track-dr').dash).toBeDefined();
    expect(layer(l.lines, 'track-wifi').lines).toHaveLength(1);
    expect(layer(l.polygons, 'accuracy').polygons).toHaveLength(3);
    expect(l.navigation).toEqual({ gnss: 3, deadReckoning: 2, wifi: 1, worstAccuracyM: 60, interference: 0, spoofed: 0 });
    expect(sourceKind({ source_kind: null })).toBe('gnss');
  });

  it('marks points in an interference zone and spoofed points separately from other excluded points', () => {
    const track: Track = {
      trip_id: 'SYN-V1-01F',
      items: [
        { event_id: 'a', event_time: '2026-11-28T04:00:00Z', pos: { lat: 56, lon: 38 }, usable: false, flags: ['GNSS_INTERFERENCE'] },
        { event_id: 'b', event_time: '2026-11-28T04:00:10Z', pos: { lat: 56.2, lon: 38.4 }, usable: false, flags: ['GNSS_GROUP_SPOOF'] },
        { event_id: 'c', event_time: '2026-11-28T04:00:20Z', pos: { lat: 56.5, lon: 38.5 }, usable: false, flags: ['POSITION_SPIKE'] },
      ],
    };
    const l = evidenceLayers(pattern, track, makeVerdict());
    expect(layer(l.points, 'interference').points).toEqual([[38, 56]]);
    expect(layer(l.points, 'spoofed').points).toEqual([[38.4, 56.2]]);
    expect(layer(l.points, 'excluded').points).toEqual([[38.5, 56.5]]);
    expect(isInterference({ flags: ['GNSS_INTERFERENCE'] })).toBe(true);
    expect(isSpoofed({ flags: ['POSITION_SPIKE'] })).toBe(false);
    expect(navigationSummary(track)).toMatchObject({ interference: 1, spoofed: 1 });
    expect(navigationSummary(null)).toBeNull();
  });

  it('rings stops whose visit a Bluetooth beacon confirmed', () => {
    const base = makeVerdict();
    const stops = (base.stops ?? []).map((s) => (s.seq === 2 ? { ...s, beacon_id: 'BLE-2', beacon_time: '2026-11-28T04:05:55Z' } : s));
    const l = evidenceLayers(pattern, null, { ...base, stops });
    expect(layer(l.points, 'stops-beacon').points).toEqual([[38.01, 56]]);
    expect(beaconConfirmed({ beacon_id: null, beacon_time: null })).toBe(false);
    expect(beaconConfirmed({ beacon_id: 'BLE-1' })).toBe(true);
  });
});
