package telemetry

import (
	"sort"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// noiseFloorM - смещение, которое считается шумом позиционирования и не
// проверяется на физическую достижимость.
const noiseFloorM = 30.0

// SortByEventTime упорядочивает наблюдения в полном порядке: время
// измерения, затем порядковый номер источника (наблюдение без номера раньше
// наблюдения с номером), затем идентификатор события и источник. Порядок не
// зависит от порядка поступления и совпадает с порядком хранилища наблюдений.
func SortByEventTime(obs []domain.Observation) {
	sort.SliceStable(obs, func(i, j int) bool { return lessObservation(obs[i], obs[j]) })
}

// lessObservation - строгий слабый порядок наблюдений для SortByEventTime.
func lessObservation(a, b domain.Observation) bool {
	if !a.EventTime.Equal(b.EventTime) {
		return a.EventTime.Before(b.EventTime)
	}
	if (a.SourceSeq == nil) != (b.SourceSeq == nil) {
		return a.SourceSeq == nil
	}
	if a.SourceSeq != nil && *a.SourceSeq != *b.SourceSeq {
		return *a.SourceSeq < *b.SourceSeq
	}
	if a.EventID != b.EventID {
		return a.EventID < b.EventID
	}
	return a.SourceID < b.SourceID
}

// FlagKinematics помечает кинематические выбросы координат одного
// устройства. obs должны быть упорядочены SortByEventTime.
//
// Трек делится на участки в местах физически невозможного перемещения
// (средняя скорость между соседними точками выше maxKmh км/ч при смещении
// больше шума). Участок признаётся выбросом (POSITION_SPIKE), если
// окружающие его участки согласованы между собой с учётом прошедшего
// времени, то есть транспорт «вернулся». Крайние несогласованные участки
// получают POSITION_SUSPECT. Выбросом признаётся только участок не длиннее
// maxRunS секунд: длинные согласованные ряды ложных точек кинематикой не
// различимы и отсекаются контролем трассы как грубые ошибки положения.
// Реальный сход с допустимой скоростью не помечается. Точки разных видов
// источника координаты (ГЛОНАСС/GPS, счисление пути, Wi-Fi) проверяются
// отдельно друг от друга: расхождение спутникового трека и трека по колёсам
// - признак подмены, а не выброс одного из них. Возвращает число точек с
// признаком POSITION_SPIKE.
func FlagKinematics(obs []domain.Observation, maxKmh, maxRunS float64) int {
	groups := map[string][]int{}
	var kinds []string
	for i, o := range obs {
		k := o.PositionKind()
		if _, ok := groups[k]; !ok {
			kinds = append(kinds, k)
		}
		groups[k] = append(groups[k], i)
	}
	if len(kinds) <= 1 {
		return flagKinematics(obs, maxKmh, maxRunS)
	}
	sort.Strings(kinds)
	flagged := 0
	for _, k := range kinds {
		idx := groups[k]
		sub := make([]domain.Observation, len(idx))
		for j, i := range idx {
			sub[j] = obs[i]
		}
		flagged += flagKinematics(sub, maxKmh, maxRunS)
		for j, i := range idx {
			obs[i].Flags = sub[j].Flags
		}
	}
	return flagged
}

// flagKinematics выполняет FlagKinematics для точек одного вида источника.
func flagKinematics(obs []domain.Observation, maxKmh, maxRunS float64) int {
	maxMps := maxKmh / 3.6
	flagged := 0
	for iter := 0; iter <= len(obs); iter++ {
		var idx []int
		for i, o := range obs {
			if o.Pos != nil && !o.EventTime.IsZero() && !o.HasFlag(domain.FlagPositionSpike) && !o.HasFlag(domain.FlagTimeFuture) {
				idx = append(idx, i)
			}
		}
		if len(idx) < 2 {
			return flagged
		}
		var runs [][]int
		cur := []int{idx[0]}
		for k := 1; k < len(idx); k++ {
			if plausible(obs[idx[k-1]], obs[idx[k]], maxMps) {
				cur = append(cur, idx[k])
				continue
			}
			runs = append(runs, cur)
			cur = []int{idx[k]}
		}
		runs = append(runs, cur)
		if len(runs) == 1 {
			return flagged
		}
		changed := false
		for r := 1; r+1 < len(runs); r++ {
			prev, next := runs[r-1], runs[r+1]
			run := runs[r]
			short := obs[run[len(run)-1]].EventTime.Sub(obs[run[0]].EventTime).Seconds() <= maxRunS
			if short && len(run) <= len(prev)+len(next) && plausible(obs[prev[len(prev)-1]], obs[next[0]], maxMps) {
				for _, i := range runs[r] {
					obs[i].AddFlag(domain.FlagPositionSpike)
					flagged++
				}
				changed = true
				r++
			}
		}
		if !changed {
			first, last := runs[0], runs[len(runs)-1]
			if len(first) < len(runs[1]) {
				for _, i := range first {
					obs[i].AddFlag(domain.FlagPositionSuspect)
				}
			}
			if len(last) < len(runs[len(runs)-2]) {
				for _, i := range last {
					obs[i].AddFlag(domain.FlagPositionSuspect)
				}
			}
			return flagged
		}
	}
	return flagged
}

func plausible(a, b domain.Observation, maxMps float64) bool {
	d := geo.DistanceM(*a.Pos, *b.Pos)
	if d <= noiseFloorM {
		return true
	}
	dt := b.EventTime.Sub(a.EventTime).Seconds()
	return dt > 0 && d/dt <= maxMps
}
