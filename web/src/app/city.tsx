/**
 * Фильтр «Город» для обзора, рейсов и событий: выбранный город общий для
 * этих экранов и сохраняется на устройстве. Город рейса или события -
 * город его варианта маршрута по координатам (domain/cities.ts), пока
 * вариант не загружен - город последнего положения его ТС; город ТС - по
 * его последнему положению. Пока пользователь не выбрал город, экраны
 * открываются на Сургуте (город по умолчанию); выбор «Все города»
 * тоже сохраняется. Выбор показывается, когда в данных больше одного
 * города; выбранный город, которого нет в данных, не фильтрует.
 */
import { createContext, useCallback, useContext, useMemo, useState, type ReactNode } from 'react';
import type { LatLon, RoutePattern } from '../api/types';
import { FilterSelect } from '../components/ui';
import { CITIES, cityOf, DEFAULT_CITY, patternCity, type City } from '../domain/cities';
import { useLive } from './context';

/** Имя записи с выбранным городом. */
const CITY_KEY = 'transitlab.city';

/** Выбранный город ("" - все города) и его смена. */
interface CityChoice {
  city: string;
  setCity: (city: string) => void;
}

const CityContext = createContext<CityChoice | null>(null);

/** Поставщик выбранного города для экранов сессии. */
export function CityProvider({ children }: { children: ReactNode }) {
  const [city, setState] = useState(() => {
    try {
      return window.localStorage.getItem(CITY_KEY) ?? DEFAULT_CITY;
    } catch {
      return DEFAULT_CITY;
    }
  });
  const setCity = useCallback((next: string) => {
    setState(next);
    try {
      window.localStorage.setItem(CITY_KEY, next);
    } catch {
      return;
    }
  }, []);
  const value = useMemo(() => ({ city, setCity }), [city, setCity]);
  return <CityContext.Provider value={value}>{children}</CityContext.Provider>;
}

/** Выбранный город ("" - все города) и его смена; вне поставщика - все города без смены. */
export function useCityChoice(): CityChoice {
  return useContext(CityContext) ?? { city: '', setCity: () => undefined };
}

/** Фильтр по городу на экране: действующий город, города в данных и проверки рейса, события и положения. */
export interface CityScope {
  city: string;
  cities: City[];
  setCity: (city: string) => void;
  matches: (item: { pattern_id: string; vehicle_id?: string }) => boolean;
  near: (pos: LatLon) => boolean;
}

/** Фильтр по городу для данных экрана с вариантами маршрутов patterns и положениями ТС из потока. */
export function useCityScope(patterns: Record<string, RoutePattern>): CityScope {
  const choice = useContext(CityContext);
  if (!choice) {
    throw new Error('useCityScope outside CityProvider');
  }
  const { state } = useLive();
  const byPattern = useMemo(() => new Map(Object.values(patterns).map((p) => [p.pattern_id, patternCity(p)?.id ?? ''])), [patterns]);
  const byVehicle = useMemo(() => new Map(Object.values(state.fleet).map((p) => [p.device_id, cityOf(p.pos)?.id ?? ''])), [state.fleet]);
  const cities = useMemo(() => {
    const seen = new Set([...byPattern.values(), ...byVehicle.values()]);
    return CITIES.filter((c) => seen.has(c.id));
  }, [byPattern, byVehicle]);
  const city = cities.some((c) => c.id === choice.city) ? choice.city : '';
  return useMemo(
    () => ({
      city,
      cities,
      setCity: choice.setCity,
      matches: (item: { pattern_id: string; vehicle_id?: string }) => city === '' || (byPattern.get(item.pattern_id) || byVehicle.get(item.vehicle_id ?? '') || '') === city,
      near: (pos: LatLon) => city === '' || cityOf(pos)?.id === city,
    }),
    [city, cities, choice.setCity, byPattern, byVehicle],
  );
}

/** Выбор города для панели фильтров; не показывается, если в данных один город. */
export function CitySelect({ scope }: { scope: CityScope }) {
  if (scope.cities.length < 2) {
    return null;
  }
  return <FilterSelect label="Город" value={scope.city} onChange={scope.setCity} keepCase={scope.city !== ''} options={[...scope.cities.map((c) => ({ value: c.id, label: c.name })), { value: '', label: 'Все города' }]} />;
}
