package sim

import (
	"math"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// radiusPrefilterM - запас в метрах к радиусу остановки для быстрого отбора
// точек по плоской проекции перед точной проверкой геодезическим
// расстоянием.
const radiusPrefilterM = 5.0

// TruthStop - истина по вхождению остановки выполненного рейса. VisitAt -
// момент посещения по правилу заказчика (только радиус, граница
// включительно, строго в порядке следования) по точкам истинной траектории
// с шагом 1 с: для начальной остановки - последний момент первого
// пребывания в радиусе (отправление), для остальных - первый момент в
// радиусе после момента, засчитанного предыдущему вхождению; nil -
// остановка ни разу не попала в радиус (истинный пропуск). PlannedAt -
// плановое время вхождения. MinDistanceM - наименьшее истинное расстояние
// до остановки за рейс. Served - ТС действительно обслужило остановку
// (стоянка, отправление с начальной или прибытие на конечную), ArrivalAt и
// DepartureAt - начало и конец обслуживания.
type TruthStop struct {
	VehicleID    string     `json:"vehicle_id"`
	TripID       string     `json:"trip_id"`
	Seq          int        `json:"seq"`
	StopID       string     `json:"stop_id"`
	Checkpoint   bool       `json:"is_checkpoint"`
	Origin       bool       `json:"origin"`
	PlannedAt    *time.Time `json:"planned_at,omitempty"`
	VisitAt      *time.Time `json:"visit_at,omitempty"`
	MinDistanceM float64    `json:"min_distance_m"`
	Served       bool       `json:"served"`
	ArrivalAt    *time.Time `json:"arrival_at,omitempty"`
	DepartureAt  *time.Time `json:"departure_at,omitempty"`
}

// plannedStopTimes возвращает плановые времена вхождений остановок рейса:
// StopTimes рейса, если их число совпадает с числом вхождений, иначе
// плановое начало плюс PlannedOffsetS вхождения (нулевое время - нет плана).
func plannedStopTimes(trip domain.TripInstance, pat domain.RoutePattern) []time.Time {
	if len(trip.StopTimes) == len(pat.Stops) {
		return trip.StopTimes
	}
	out := make([]time.Time, len(pat.Stops))
	for i, st := range pat.Stops {
		if st.PlannedOffsetS != nil {
			out[i] = trip.PlannedStart.Add(time.Duration(*st.PlannedOffsetS) * time.Second)
		}
	}
	return out
}

// timePtr возвращает указатель на копию момента t в UTC.
func timePtr(t time.Time) *time.Time {
	u := t.UTC()
	return &u
}

// stopTruth формирует истину по всем вхождениям остановок выполненных
// рейсов ТС (TruthStop) по истинной траектории и профилю рейса.
func (vr *vehicleRun) stopTruth(sc *Scenario) {
	radius := sc.TruthStopRadiusM
	for k, tp := range vr.trips {
		i0 := vr.index(tp.departure)
		if i0 < 0 {
			continue
		}
		i1 := i0
		for i1 < len(vr.samples) && vr.samples[i1].trip == k {
			i1++
		}
		if i1 == i0 {
			continue
		}
		proj := tp.line.Projection()
		xy := make([][2]float64, i1-i0)
		for i := i0; i < i1; i++ {
			x, y := proj.Forward(vr.samples[i].Pos)
			xy[i-i0] = [2]float64{x, y}
		}
		served := map[int][2]time.Time{}
		if len(tp.occAlong) > 0 && tp.occAlong[0] <= 1 {
			served[0] = [2]time.Time{tp.departure, tp.departure}
		}
		for _, p := range tp.prof.pieces {
			if p.stop < 0 || tp.prof.stops[p.stop].occ < 0 || math.IsInf(p.dur, 1) {
				continue
			}
			from := tp.departure.Add(time.Duration(p.t0 * float64(time.Second)))
			served[tp.prof.stops[p.stop].occ] = [2]time.Time{from, from.Add(time.Duration(p.dur * float64(time.Second)))}
		}
		if last := len(tp.occAlong) - 1; !tp.prof.broken && last >= 0 && tp.occAlong[last] >= tp.line.Length()-1 {
			served[last] = [2]time.Time{tp.arrival(), tp.arrival()}
		}
		planned := plannedStopTimes(tp.trip, tp.pattern)
		next := i0
		for o, st := range tp.pattern.Stops {
			sx, sy := proj.Forward(st.Pos)
			inside := func(i int) bool {
				p := xy[i-i0]
				if math.Hypot(p[0]-sx, p[1]-sy) > radius+radiusPrefilterM {
					return false
				}
				return geo.DistanceM(vr.samples[i].Pos, st.Pos) <= radius
			}
			ts := TruthStop{VehicleID: vr.id, TripID: tp.trip.TripID, Seq: st.Seq, StopID: st.StopID, Checkpoint: st.IsCheckpoint, Origin: o == 0,
				MinDistanceM: math.Inf(1)}
			if o < len(planned) && !planned[o].IsZero() {
				ts.PlannedAt = timePtr(planned[o])
			}
			for _, p := range xy {
				ts.MinDistanceM = math.Min(ts.MinDistanceM, math.Hypot(p[0]-sx, p[1]-sy))
			}
			ts.MinDistanceM = math.Round(ts.MinDistanceM*10) / 10
			hit := -1
			for i := next; i < i1; i++ {
				if inside(i) {
					hit = i
					break
				}
			}
			if hit >= 0 {
				at := hit
				if o == 0 {
					for at+1 < i1 && inside(at+1) {
						at++
					}
				}
				ts.VisitAt = timePtr(vr.samples[at].Time)
				next = at + 1
			}
			if sv, ok := served[o]; ok {
				ts.Served, ts.ArrivalAt, ts.DepartureAt = true, timePtr(sv[0].Truncate(time.Millisecond)), timePtr(sv[1].Truncate(time.Millisecond))
			}
			vr.stops = append(vr.stops, ts)
		}
	}
}
