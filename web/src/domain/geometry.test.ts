import { describe, expect, it } from 'vitest';
import type { LatLon } from '../api/types';
import { boundsOf, cumulativeM, distanceM, sliceByDistance } from './geometry';

function at(points: LatLon[], i: number): LatLon {
  const p = points[i];
  if (!p) {
    throw new Error(`no point ${i}`);
  }
  return p;
}

const line = [
  { lat: 56, lon: 38 },
  { lat: 56, lon: 38.01 },
  { lat: 56.01, lon: 38.01 },
];

describe('geometry', () => {
  it('measures distances on the sphere', () => {
    const d = distanceM({ lat: 56, lon: 38 }, { lat: 56, lon: 38.01 });
    expect(d).toBeGreaterThan(620);
    expect(d).toBeLessThan(625);
    expect(distanceM({ lat: 56, lon: 38 }, { lat: 56.01, lon: 38 })).toBeCloseTo(1111.95, 0);
  });

  it('accumulates line length per vertex', () => {
    const cum = cumulativeM(line);
    expect(cum).toHaveLength(3);
    expect(cum[0]).toBe(0);
    expect(cum[2]).toBeCloseTo((cum[1] ?? 0) + 1111.95, 0);
  });

  it('slices a section of the line by distance along it', () => {
    const cum = cumulativeM(line);
    const first = cum[1] ?? 0;
    const part = sliceByDistance(line, first - 100, first + 100);
    expect(part).toHaveLength(3);
    expect(part[1]).toEqual(line[1]);
    expect(distanceM(at(part, 0), at(line, 1))).toBeCloseTo(100, 0);
    expect(distanceM(at(line, 1), at(part, 2))).toBeCloseTo(100, 0);
  });

  it('clamps and orders slice bounds and rejects degenerate input', () => {
    const total = cumulativeM(line)[2] ?? 0;
    expect(sliceByDistance(line, total + 50, -10)).toHaveLength(3);
    expect(sliceByDistance(line, 10, 10)).toEqual([]);
    expect(sliceByDistance(line.slice(0, 1), 0, 10)).toEqual([]);
    expect(sliceByDistance(line, Number.NaN, 10)).toEqual([]);
  });

  it('computes bounds', () => {
    expect(boundsOf([])).toBeNull();
    expect(boundsOf(line)).toEqual([
      [38, 56],
      [38.01, 56.01],
    ]);
  });
});
