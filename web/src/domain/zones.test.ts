import { describe, expect, it } from 'vitest';
import { distanceM } from './geometry';
import { circlePolygon, emptyZoneForm, localInputValue, reasonCharsError, suggestionForm, validateZone, zoneInput, zoneKindLabel, zoneState, zoneStateLabel, type ZoneForm } from './zones';

const form = (over: Partial<ZoneForm> = {}): ZoneForm => ({
  kind: 'interference',
  lat: '61.0',
  lon: '69.0',
  radius: '1000',
  from: '2026-11-28T10:00',
  to: '2026-11-28T12:00',
  reason: 'Глушение ГЛОНАСС/GPS у аэропорта',
  ...over,
});

describe('interference zones', () => {
  it('builds a closed circle whose vertices lie at the radius', () => {
    const ring = circlePolygon({ lat: 61, lon: 69 }, 1500, 32);
    expect(ring).toHaveLength(33);
    expect(ring[0]).toEqual(ring[32]);
    for (const [lon, lat] of ring) {
      expect(Math.abs(distanceM({ lat: 61, lon: 69 }, { lat, lon }) - 1500)).toBeLessThan(1);
    }
  });

  it('accepts a correct form and converts it to the request body', () => {
    expect(validateZone(form())).toEqual({});
    const body = zoneInput(form({ lat: '61,5', reason: '  причина  ' }));
    expect(body.center).toEqual({ lat: 61.5, lon: 69 });
    expect(body.radius_m).toBe(1000);
    expect(body.reason).toBe('причина');
    expect(Date.parse(body.to) - Date.parse(body.from)).toBe(2 * 3600 * 1000);
    expect(body.from.endsWith('Z')).toBe(true);
  });

  it('rejects missing centre, bad radius, reversed window and empty reason', () => {
    expect(Object.keys(validateZone(form({ lat: '', lon: '' })))).toEqual(['lat']);
    expect(Object.keys(validateZone(form({ lat: '0', lon: '0' })))).toEqual(['lat']);
    expect(Object.keys(validateZone(form({ radius: '10' })))).toEqual(['radius']);
    expect(Object.keys(validateZone(form({ radius: '100000' })))).toEqual(['radius']);
    expect(validateZone(form({ to: '2026-11-28T09:00' })).to).toBe('Конец должен быть позже начала.');
    expect(validateZone(form({ to: '2027-01-28T09:00' })).to).toContain('31 суток');
    expect(Object.keys(validateZone(form({ reason: ' ' })))).toEqual(['reason']);
  });

  it('tells active, upcoming and expired zones apart', () => {
    const z = { from: '2026-11-28T10:00:00Z', to: '2026-11-28T12:00:00Z' };
    expect(zoneState(z, Date.parse('2026-11-28T09:00:00Z'))).toBe('upcoming');
    expect(zoneState(z, Date.parse('2026-11-28T11:00:00Z'))).toBe('active');
    expect(zoneState(z, Date.parse('2026-11-28T13:00:00Z'))).toBe('expired');
    expect(zoneStateLabel('active')).toBe('действует');
  });

  it('prefills a three-hour window in local time', () => {
    const now = Date.parse('2026-11-28T10:15:00Z');
    const f = emptyZoneForm(now);
    expect(f.from).toBe(localInputValue(now));
    expect(Date.parse(f.to) - Date.parse(f.from)).toBe(3 * 3600 * 1000);
    expect(f.from).toBe('2026-11-28T10:15');
  });

  it('keeps the zone kind for a confirmed group spoofing suggestion and allows multi-line reasons', () => {
    expect(zoneInput(form({ kind: 'group_spoof' })).kind).toBe('group_spoof');
    expect(zoneInput(emptyZoneForm(Date.parse('2026-11-28T10:00:00Z'))).kind).toBe('interference');
    expect(zoneKindLabel('group_spoof')).toBe('групповая подмена');
    expect(zoneKindLabel(undefined)).toBe('помехи');
    expect(validateZone(form({ reason: 'Глушение\nу аэропорта' }))).toEqual({});
    expect(validateZone(form({ reason: 'Глушение \u001b[31m' })).reason).toMatch(/служебные символы/);
    expect(reasonCharsError('строка 1\r\n\tстрока 2')).toBeNull();
  });

  it('turns an adopted group spoofing suggestion into a group_spoof zone request', () => {
    const adopted = suggestionForm({
      zone: { id: 'spoof/x', tenant_id: 'default', kind: 'group_spoof', center: { lat: 61.123456, lon: 69.654321 }, radius_m: 125.4, from: '2026-11-28T10:00:00Z', to: '2026-11-28T10:30:00Z', reason: 'групповая подмена ГЛОНАСС/GPS', created_by: 'auto', created_at: '2026-11-28T10:31:00Z' },
      devices: ['bus0', 'bus1', 'bus2'],
      trip_ids: ['t0', 't1', 't2'],
      points: 9,
      note: 'проверьте',
    });
    const input = zoneInput({ ...form(), ...adopted });
    expect(input.kind).toBe('group_spoof');
    expect(input.radius_m).toBe(125);
    expect(input.reason).toContain('3 ТС');
  });
});
