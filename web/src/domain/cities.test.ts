import { describe, expect, it } from 'vitest';
import { CITIES, cityOf, DEFAULT_CITY, patternCity } from './cities';

describe('cities', () => {
  it('finds the city of a point near its centre and nothing far from every city', () => {
    for (const c of CITIES) {
      expect(cityOf(c.centre)?.id).toBe(c.id);
      expect(cityOf({ lat: c.centre.lat + 0.1, lon: c.centre.lon })?.id).toBe(c.id);
    }
    expect(cityOf({ lat: 61.05162, lon: 76.325591 })?.id).toBe('MGN');
    expect(cityOf({ lat: 58.0, lon: 56.25 })).toBeNull();
    expect(cityOf(null)).toBeNull();
    expect(cityOf({ lat: Number.NaN, lon: 37 })).toBeNull();
    expect(cityOf({ lat: 55.7961, lon: 49.1064 })).toBeNull();
    expect(CITIES[0]?.id).toBe(DEFAULT_CITY);
    expect(CITIES.find((c) => c.id === DEFAULT_CITY)?.name).toBe('Сургут');
    expect(CITIES).toHaveLength(19);
  });

  it('takes the city of a pattern from its first stop, then from its path', () => {
    const msk = { lat: 55.75, lon: 37.62 };
    const spb = { lat: 59.94, lon: 30.31 };
    expect(patternCity({ stops: [{ seq: 1, stop_id: 'a', name: 'А', pos: msk, is_checkpoint: true }], shape: [spb] })?.name).toBe('Москва');
    expect(patternCity({ stops: [], shape: [spb] })?.name).toBe('Санкт-Петербург');
    expect(patternCity(undefined)).toBeNull();
  });
});
