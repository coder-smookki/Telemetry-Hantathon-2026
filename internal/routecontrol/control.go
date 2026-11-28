package routecontrol

import (
	"sort"
	"time"

	"transitlab/internal/domain"
)

// TripInput - входные данные полного контроля одного рейса: контроль трассы
// Trace (наблюдения, окно, политика, зоны помех, явный конец рейса),
// вхождения остановок варианта Stops с плановыми временами Planned и
// посещения остановок по Bluetooth-маякам Beacons (только устройства рейса).
type TripInput struct {
	Trace   TraceInput
	Stops   []domain.StopOccurrence
	Planned []time.Time
	Beacons []domain.StopBeaconVisit
}

// TripResult - результат полного контроля рейса: контроль трассы с итоговым
// критерием C (включая объезд по одометру) и посещения остановок.
type TripResult struct {
	Trace TraceResult
	Stops []domain.StopVisit
}

// ControlTrip выполняет полный контроль рейса: DetectTrace, затем
// MatchStops по тем же наблюдениям, зонам и окну (с посещениями по маякам;
// непосещённая остановка без плана считается пропущенной, только если
// критерий C известен), затем проверку объезда по одометру между соседними
// посещёнными остановками. В режиме OdometerDetourMode FAIL (по умолчанию)
// каждое событие ODOMETER_DETOUR - подтверждённое нарушение: критерий C
// становится FAIL с причиной ODOMETER_DETOUR (причины неизвестности при
// этом снимаются, как и при сходе); в режиме EVENT событие попадает в
// неподтверждённые кандидаты и на критерий не влияет; в режиме OFF проверка
// не выполняется. Без вхождений остановок выполняется только DetectTrace.
func ControlTrip(in TripInput) TripResult {
	ti := in.Trace
	res := TripResult{Trace: DetectTrace(ti)}
	if len(in.Stops) == 0 {
		return res
	}
	res.Stops = MatchStops(StopInput{
		Line: ti.Line, Stops: in.Stops, Planned: in.Planned, Obs: ti.Obs, Policy: ti.Policy,
		WindowStart: ti.WindowStart, WindowEnd: ti.WindowEnd, Finished: ti.Finished,
		CoverageKnown: res.Trace.Trace != domain.TriUnknown, Beacons: in.Beacons, Zones: ti.Zones,
	})
	mode := ti.Policy.OdometerDetourMode
	if mode == domain.OdometerDetourOff {
		return res
	}
	along := make(map[string]float64, len(res.Trace.Distances))
	for _, d := range res.Trace.Distances {
		along[d.EventID] = d.AlongM
	}
	detours := odometerDetours(odometerInput{
		tripID: ti.TripID, line: ti.Line, stops: in.Stops, visits: res.Stops, obs: ti.Obs,
		alongByEvent: along, policy: ti.Policy, from: ti.WindowStart, to: ti.WindowEnd,
	})
	if len(detours) == 0 {
		return res
	}
	tr := &res.Trace
	if mode == domain.OdometerDetourEvent {
		for i := range detours {
			detours[i].Confirmed = false
		}
		tr.Unconfirmed = sortedEvents(append(tr.Unconfirmed, detours...))
		return res
	}
	tr.Deviations = sortedEvents(append(tr.Deviations, detours...))
	tr.Trace = domain.TriFail
	tr.Reasons = deviationReasons(tr.Deviations)
	return res
}

// sortedEvents упорядочивает события по раннему моменту начала, затем по
// идентификатору.
func sortedEvents(evs []domain.Event) []domain.Event {
	sort.SliceStable(evs, func(i, j int) bool {
		if !evs[i].Start.Earliest.Equal(evs[j].Start.Earliest) {
			return evs[i].Start.Earliest.Before(evs[j].Start.Earliest)
		}
		return evs[i].ID < evs[j].ID
	})
	return evs
}
