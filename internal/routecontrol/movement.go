package routecontrol

import (
	"math"
	"sort"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// movementParams - определение движения вдоль трассы (решение заказчика 5):
// непрерывная серия точек в коридоре трассы с наблюдённой длительностью не
// меньше minS секунд и приростом прогресса не меньше minM метров; шаг между
// точками серии не длиннее gapS секунд (ObservationGapS), коридор - порог
// схода thr.
type movementParams struct {
	minS, minM, gapS, thr float64
}

func newMovementParams(pol domain.Policy) movementParams {
	p := movementParams{minS: float64(pol.RouteMovementMinS), minM: pol.RouteMovementMinM, gapS: float64(pol.ObservationGapS), thr: pol.TraceThresholdM}
	if p.minS <= 0 {
		p.minS = domain.DefaultRouteMovementMinS
	}
	if p.minM <= 0 {
		p.minM = domain.DefaultRouteMovementMinM
	}
	return p
}

// firstMovement возвращает индекс первой точки серии в коридоре трассы, в
// которой наблюдалось первое движение вдоль трассы, и -1, если движения не
// было. Точка в коридоре - точка на трассе в цепочке привязки (on) после
// начала контроля прогресса (ctl), круг погрешности которой лежит в пределах
// порога; серия - такие точки подряд без разрыва наблюдений. Движение -
// пара точек серии i <= j, между которыми прошло не меньше minS секунд, а
// привязка вдоль трассы выросла не меньше чем на minM метров: стоянка и
// манёвры у конечной, разворот назад и колебания привязки движением не
// считаются. Сход возможен только после этой серии: внутри серии точек вне
// трассы нет, а точки вне трассы до неё - подача (PRE_DEPARTURE).
func firstMovement(pts []domain.Observation, locs []geo.Location, on, ctl []bool, p movementParams) int {
	corridor := func(i int) bool {
		return on[i] && ctl[i] && locs[i].DistanceM+accuracyMargin(pts[i]) <= p.thr+distEpsM
	}
	for a := 0; a < len(pts); {
		if !corridor(a) {
			a++
			continue
		}
		b := a
		for b+1 < len(pts) && corridor(b+1) && (p.gapS <= 0 || pts[b+1].EventTime.Sub(pts[b].EventTime).Seconds() <= p.gapS) {
			b++
		}
		low, k := math.Inf(1), a
		for j := a; j <= b; j++ {
			for k <= j && pts[j].EventTime.Sub(pts[k].EventTime).Seconds() >= p.minS {
				low = math.Min(low, locs[k].AlongM)
				k++
			}
			if locs[j].AlongM-low >= p.minM {
				return a
			}
		}
		a = b + 1
	}
	return -1
}

// preDeparture строит событие PRE_DEPARTURE из эпизода точек вне трассы до
// первого движения вдоль неё (подача из парка, решение заказчика 5):
// границы и доказательства - как у эпизода схода, событие наблюдено и на
// критерий C не влияет.
func preDeparture(ev domain.Event, ids eventIDs) domain.Event {
	ev.Type = domain.EventPreDeparture
	ev.Confirmed = true
	ev.Subtype = ""
	ev.ID = ids.next(ev.TripID, "pre", ev.Start.Latest)
	ev.Note = joinNotes("точки вне трассы до первого движения вдоль неё (подача): сходом не считаются", ev.Note)
	return ev
}

// medianOf возвращает медиану значений xs; xs не меняется.
func medianOf(xs []float64) float64 {
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	n := len(s)
	if n == 0 {
		return 0
	}
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}
