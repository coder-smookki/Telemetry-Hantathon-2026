package routecontrol

import (
	"math"
	"sort"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// excursionMaxS - наибольшая длительность (от последней точки на трассе до
// первой точки после возврата), при которой отлёт с возвратом проверяется
// на физическую достижимость; совпадает с пределом кинематического фильтра.
const excursionMaxS = 120.0

// qualityKind - вид события качества GPS: тип, часть идентификатора,
// признак наблюдения, пояснение и признак краткого списка доказательств
// (sparse: только первое и последнее наблюдение эпизода - для признаков,
// которые относятся ко всему потоку устройства, например смещения часов).
type qualityKind struct {
	typ    domain.EventType
	slug   string
	has    func(o domain.Observation) bool
	note   string
	sparse bool
}

// excursionSpikes возвращает индексы точек отлётов, которые физически
// невозможны для автобуса: ряд точек дальше порога от трассы (по привязке с
// учётом прогресса) между двумя точками на трассе без разрыва наблюдений,
// длительностью не больше excursionMaxS, для которого длина пути через все
// точки (сумма хорд, нижняя граница пройденного пути), делённая на время
// между точками на трассе, больше VehicleMaxKmh. Такой отлёт - выброс
// положения, а не сход. Реальный сход этим правилом не исключается, пока
// автобус не превышает VehicleMaxKmh: путь по хордам не длиннее
// фактического.
func excursionSpikes(pts []domain.Observation, tr tracking, gapS float64, p trackParams) []int {
	var out []int
	n := len(tr.locs)
	for i := 0; i < n; {
		if tr.locs[i].DistanceM <= p.thr+distEpsM {
			i++
			continue
		}
		j := i
		for j+1 < n && tr.locs[j+1].DistanceM > p.thr+distEpsM {
			j++
		}
		prev, next := i-1, j+1
		if prev >= 0 && next < n && returnedFast(pts, prev, next, gapS, p.vmaxMps) {
			for k := i; k <= j; k++ {
				out = append(out, k)
			}
		}
		i = j + 1
	}
	return out
}

// returnedFast сообщает, что путь через точки prev..next без разрывов
// наблюдений требует скорости выше vmaxMps.
func returnedFast(pts []domain.Observation, prev, next int, gapS, vmaxMps float64) bool {
	total := pts[next].EventTime.Sub(pts[prev].EventTime).Seconds()
	if total <= 0 || total > excursionMaxS {
		return false
	}
	path := 0.0
	for k := prev; k < next; k++ {
		if pts[k+1].EventTime.Sub(pts[k].EventTime).Seconds() > gapS {
			return false
		}
		path += geo.DistanceM(*pts[k].Pos, *pts[k+1].Pos)
	}
	return path/total > vmaxMps
}

// qualityMarks - наблюдения окна рейса, исключённые контролем трассы, по
// идентификатору события: отлёт с невозможным возвратом, грубая ошибка
// положения, спутниковая точка в зоне помех (значение - код причины зоны) и
// альтернативная точка с недостаточной точностью или с кругом погрешности,
// пересекающим порог схода.
type qualityMarks struct {
	excursion map[string]bool
	gross     map[string]bool
	zoned     map[string]string
	imprecise map[string]bool
	ambiguous map[string]bool
}

// qualityEvents строит события качества GPS по наблюдениям окна рейса
// (в порядке времени измерения): по одному событию на каждый эпизод одного
// вида нарушения - выброс положения (кинематический или отлёт с невозможным
// возвратом), грубая ошибка положения, невалидные координаты, невалидная и
// подозрительная скорость, точка в зоне помех или групповой подмены
// ГЛОНАСС/GPS, альтернативная точка с недостаточной точностью или с кругом
// погрешности, пересекающим порог схода, и признаки волны 5: заморозка
// позиции, повтор буфера, участок телепорта, переставленные оси, формат
// ddmm, смещение часов и подозрительные единицы скорости (у двух последних
// в доказательствах только первое и последнее наблюдение эпизода). Эпизод -
// наблюдения с нарушением, между которыми не больше mergeS секунд
// (чередование выбросов с нормальными точками даёт одно событие);
// доказательства - только наблюдения с нарушением. Границы события -
// соседние наблюдения без нарушения. События не влияют на критерий C и итог
// рейса.
func qualityEvents(tripID string, line *geo.Polyline, window []domain.Observation, m qualityMarks, mergeS float64, ids eventIDs) []domain.Event {
	excursion := m.excursion
	kinds := []qualityKind{
		{domain.EventPositionSpike, "spike", func(o domain.Observation) bool {
			return o.HasFlag(domain.FlagPositionSpike) || excursion[o.EventID]
		}, "", false},
		{domain.EventGrossPosition, "gross", func(o domain.Observation) bool { return m.gross[o.EventID] }, "дальше предела грубой ошибки от трассы", false},
		{domain.EventGNSSInterference, "zone", func(o domain.Observation) bool { return m.zoned[o.EventID] == domain.ReasonGNSSInterference },
			"точка в зоне помех ГЛОНАСС/GPS не используется как доказательство", false},
		{domain.EventGNSSInterference, "spoof", func(o domain.Observation) bool { return m.zoned[o.EventID] == domain.ReasonGNSSGroupSpoof },
			"точка в зоне групповой подмены ГЛОНАСС/GPS не используется как доказательство", false},
		{domain.EventLowAccuracy, "accuracy", func(o domain.Observation) bool { return m.imprecise[o.EventID] },
			"точность альтернативного источника не передана или хуже предела, точка не используется", false},
		{domain.EventLowAccuracy, "ambiguous", func(o domain.Observation) bool { return m.ambiguous[o.EventID] },
			"круг погрешности альтернативной точки пересекает порог схода: точка не доказывает ни сход, ни движение по трассе", false},
		{domain.EventCoordInvalid, "coord", func(o domain.Observation) bool { return o.HasFlag(domain.FlagCoordInvalid) }, "невалидные координаты", false},
		{domain.EventSpeedInvalid, "speed", func(o domain.Observation) bool { return o.HasFlag(domain.FlagSpeedInvalid) }, "невалидная скорость, координаты используются", false},
		{domain.EventSpeedSuspect, "speed-suspect", func(o domain.Observation) bool { return o.HasFlag(domain.FlagSpeedSuspect) }, "скорость выше правдоподобной для автобуса", false},
		{domain.EventFrozenPosition, "frozen", func(o domain.Observation) bool { return o.HasFlag(domain.FlagFrozenPosition) },
			"позиция заморожена: координаты не менялись, пока ТС двигалось; точки не доказательство, интервал - разрыв наблюдений", false},
		{domain.EventBufferReplay, "replay", func(o domain.Observation) bool { return o.HasFlag(domain.FlagBufferReplay) },
			"повтор буфера: координаты совпадают с более ранним участком трека при новых метках времени; точки не доказательство", false},
		{domain.EventTeleportRun, "teleport", func(o domain.Observation) bool { return o.HasFlag(domain.FlagGNSSSpoofSuspected) },
			"участок телепорта: вход и выход быстрее физически возможного, похоже на подмену ГЛОНАСС/GPS; точки не доказательство", false},
		{domain.EventAxisSwapped, "axes", func(o domain.Observation) bool { return o.HasFlag(domain.FlagAxisSwapped) },
			"широта и долгота источника переставлены: координаты не доказательство до исправления настройки источника", false},
		{domain.EventCoordInvalid, "coord-format", func(o domain.Observation) bool { return o.HasFlag(domain.FlagCoordFormatSuspect) },
			"координаты похожи на запись градусов и минут (ddmm.mmmm) вместо градусов: не доказательство до исправления настройки источника", false},
		{domain.EventClockSkew, "clock", func(o domain.Observation) bool { return o.HasFlag(domain.FlagClockSkew) },
			"часы устройства смещены относительно времени приёма: точки используются, время измерения - как прислано", true},
		{domain.EventSpeedUnitsSuspect, "speed-units", func(o domain.Observation) bool { return o.HasFlag(domain.FlagSpeedUnitsSuspect) },
			"скорость похожа на другие единицы измерения: координаты используются, скорость - нет", true},
	}
	var out []domain.Event
	for _, k := range kinds {
		for i := 0; i < len(window); {
			if !k.has(window[i]) {
				i++
				continue
			}
			j := i
			for x := i + 1; x < len(window); x++ {
				if window[x].EventTime.Sub(window[j].EventTime).Seconds() > mergeS {
					break
				}
				if k.has(window[x]) {
					j = x
				}
			}
			ev := qualityEvent(tripID, line, window, i, j, k, excursion)
			ev.ID = ids.next(tripID, k.slug, ev.Start.Latest)
			out = append(out, ev)
			i = j + 1
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].Start.Latest.Before(out[b].Start.Latest) })
	return out
}

// qualityEvent строит событие качества для ряда наблюдений window[i..j].
func qualityEvent(tripID string, line *geo.Polyline, window []domain.Observation, i, j int, k qualityKind, excursion map[string]bool) domain.Event {
	first, last := window[i].EventTime, window[j].EventTime
	ev := domain.Event{
		Type:              k.typ,
		TripID:            tripID,
		Start:             domain.TimeBound{Earliest: first, Latest: first},
		End:               domain.TimeBound{Earliest: last, Latest: last},
		ObservedDurationS: last.Sub(first).Seconds(),
		Confirmed:         true,
		Note:              k.note,
	}
	if i > 0 {
		ev.Start.Earliest = window[i-1].EventTime
	}
	if j+1 < len(window) {
		ev.End.Latest = window[j+1].EventTime
	}
	ev.MaxDurationS = ev.End.Latest.Sub(ev.Start.Earliest).Seconds()
	fast := false
	for x := i; x <= j; x++ {
		o := window[x]
		if !k.has(o) {
			continue
		}
		if !k.sparse || len(ev.Evidence) == 0 {
			ev.Evidence = append(ev.Evidence, o.EventID)
		} else if len(ev.Evidence) == 1 {
			ev.Evidence = append(ev.Evidence, o.EventID)
		} else {
			ev.Evidence[1] = o.EventID
		}
		fast = fast || excursion[o.EventID]
		if o.Pos != nil && (k.typ == domain.EventPositionSpike || k.typ == domain.EventGrossPosition) {
			ev.MaxDistanceM = math.Max(ev.MaxDistanceM, line.Locate(*o.Pos).DistanceM)
		}
	}
	if k.typ == domain.EventPositionSpike {
		ev.Note = "кинематический выброс: перемещение быстрее физически возможного"
		if fast {
			ev.Note = "отлёт от трассы с возвратом быстрее наибольшей скорости автобуса"
		}
	}
	return ev
}
