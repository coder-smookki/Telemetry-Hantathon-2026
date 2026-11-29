package routecontrol

import (
	"fmt"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// Признаки разрыва наблюдений (telemetry-22, route-03): разрыв со
// стоянкой - концы на трассе ближе stationaryGapM друг к другу и разрыв не
// длиннее stationaryGapMaxS; скорость прироста прогресса через разрыв, выше
// которой участок не наблюдался, если Policy.TraceGapServiceKmh не задан, -
// domain.DefaultTraceGapServiceKmh.
const (
	stationaryGapM    = 50.0
	stationaryGapMaxS = 900.0
)

// sectionKind - оценка перехода через разрыв наблюдений по приросту
// прогресса.
type sectionKind int

const (
	transitionNormal sectionKind = iota
	transitionUnobserved
	transitionSkipped
)

// sectionParams - пороги оценки перехода через разрыв: допуск пропуска
// (TraceSkipToleranceM), наибольшая правдоподобная скорость (VehicleMaxKmh)
// и скорость обслуживания (TraceGapServiceKmh) в м/с.
type sectionParams struct {
	skipM, vmaxMps, serviceMps float64
}

func newSectionParams(pol domain.Policy, p trackParams) sectionParams {
	service := pol.TraceGapServiceKmh
	if service <= 0 {
		service = domain.DefaultTraceGapServiceKmh
	}
	return sectionParams{skipM: p.skipM, vmaxMps: p.vmaxMps, serviceMps: service / 3.6}
}

// classify оценивает переход через разрыв длительностью dt секунд, за
// который прогресс вдоль трассы вырос с fromM до toM: скорость прироста
// v = (toM - fromM - допуск пропуска) / dt. v выше VehicleMaxKmh - участок
// нельзя было проехать по трассе за время разрыва, он пропущен
// (SECTION_SKIPPED); v выше TraceGapServiceKmh - участок проезжаем, но не
// наблюдался (SECTION_UNOBSERVED); иначе - обычный разрыв (route-03).
func (sp sectionParams) classify(fromM, toM, dt float64) sectionKind {
	if dt <= 0 {
		return transitionNormal
	}
	v := (toM - fromM - sp.skipM) / dt
	switch {
	case v > sp.vmaxMps:
		return transitionSkipped
	case v > sp.serviceMps:
		return transitionUnobserved
	}
	return transitionNormal
}

// sectionSkipped строит нарушение SECTION_SKIPPED: участок трассы
// [fromM, toM] пропущен во время разрыва наблюдений между точками a и b.
func sectionSkipped(tripID string, a, b domain.Observation, fromM, toM float64, ids eventIDs) domain.Event {
	dt := b.EventTime.Sub(a.EventTime).Seconds()
	return domain.Event{
		ID:                ids.next(tripID, "skip", a.EventTime),
		Type:              domain.EventSectionSkipped,
		TripID:            tripID,
		Start:             domain.TimeBound{Earliest: a.EventTime, Latest: a.EventTime},
		End:               domain.TimeBound{Earliest: b.EventTime, Latest: b.EventTime},
		ObservedDurationS: dt,
		MaxDurationS:      dt,
		RouteFromM:        &fromM,
		RouteToM:          &toM,
		Confirmed:         true,
		Evidence:          []string{a.EventID, b.EventID},
		Note: fmt.Sprintf("участок трассы %.0f-%.0f м пропущен во время разрыва %.0f с: проехать его по трассе можно было только со скоростью %.0f км/ч",
			fromM, toM, dt, (toM-fromM)/dt*3.6),
	}
}

// markUnobserved дополняет событие разрыва ev участком [fromM, toM], через
// который прогресс вырос быстрее скорости обслуживания: подтип
// SECTION_UNOBSERVED, критерий C неизвестен до досылки данных.
func markUnobserved(ev *domain.Event, fromM, toM, dt float64) {
	ev.Subtype = domain.SubtypeSectionUnobserved
	ev.RouteFromM, ev.RouteToM = &fromM, &toM
	ev.Note = joinNotes(ev.Note, fmt.Sprintf("участок трассы %.0f-%.0f м проезжен за %.0f с без наблюдений (%.0f км/ч): выполнение участка не подтверждено",
		fromM, toM, dt, (toM-fromM)/dt*3.6))
}

// stationaryGap сообщает, что разрыв между точками a и b на трассе - вероятная
// стоянка без передачи (telemetry-22): концы ближе stationaryGapM друг к
// другу, разрыв не длиннее stationaryGapMaxS.
func stationaryGap(a, b domain.Observation) bool {
	return b.EventTime.Sub(a.EventTime) <= time.Duration(stationaryGapMaxS)*time.Second && geo.DistanceM(*a.Pos, *b.Pos) <= stationaryGapM
}
