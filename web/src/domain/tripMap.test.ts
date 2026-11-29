import { describe, expect, it } from 'vitest';
import type { RoutePattern } from '../api/types';
import { makeVerdict } from '../testing/fixtures';
import { tripLayers } from './tripMap';

const pattern: RoutePattern = {
  pattern_id: 'SYN-F',
  shape: [
    { lat: 55.79, lon: 49.1 },
    { lat: 55.79, lon: 49.12 },
    { lat: 55.8, lon: 49.12 },
  ],
  stops: [
    { seq: 1, stop_id: 's1', name: 'Первая', pos: { lat: 55.79, lon: 49.1 }, is_checkpoint: true },
    { seq: 2, stop_id: 's2', name: 'Вторая', pos: { lat: 55.79, lon: 49.11 }, is_checkpoint: false },
    { seq: 3, stop_id: 's3', name: 'Третья', pos: { lat: 55.795, lon: 49.12 }, is_checkpoint: true },
    { seq: 4, stop_id: 's4', name: 'Четвёртая', pos: { lat: 55.8, lon: 49.12 }, is_checkpoint: false },
  ],
};

const layer = <T extends { id: string }>(items: T[], id: string): T => {
  const found = items.find((x) => x.id === id);
  if (!found) {
    throw new Error(`no layer ${id}`);
  }
  return found;
};

describe('trip map layers', () => {
  it('draws stops and checkpoints as map layers from the same pattern as the planned line', () => {
    const l = tripLayers(pattern, null, makeVerdict(), null, null);
    expect(layer(l.points, 'stops').points).toEqual([
      [49.11, 55.79],
      [49.12, 55.8],
    ]);
    const cps = layer(l.points, 'checkpoints');
    expect(cps.shape).toBe('diamond');
    expect(cps.points).toEqual([
      [49.1, 55.79],
      [49.12, 55.795],
    ]);
    expect(layer(l.points, 'stops').shape).toBeUndefined();
    expect(layer(l.lines, 'plan').lines[0]?.[0]).toEqual(cps.points[0]);
  });

  it('keeps checkpoints out of the DOM markers, which would drift off the line', () => {
    const l = tripLayers(pattern, null, makeVerdict(), null, null);
    expect(l.markers.filter((m) => m.description.startsWith('КП'))).toEqual([]);
    expect(l.points.map((p) => p.id)).toEqual(['excluded', 'stops', 'checkpoints']);
  });

  it('skips stops without valid coordinates', () => {
    const broken: RoutePattern = { ...pattern, stops: [...pattern.stops, { seq: 5, stop_id: 's5', name: 'Без координат', pos: { lat: 0, lon: 0 }, is_checkpoint: true }] };
    const l = tripLayers(broken, null, makeVerdict(), null, null);
    expect(layer(l.points, 'checkpoints').points).toHaveLength(2);
  });
});
