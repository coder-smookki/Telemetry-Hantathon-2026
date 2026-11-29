package main

import (
	"fmt"
	"sort"
	"strconv"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
	"transitlab/internal/routecontrol"
	"transitlab/internal/sim"
	"transitlab/internal/telemetry"
)

// tripTrace - результат контроля трассы и сопоставления остановок одного
// рейса в документе обнаружений; формат совместим с отчётом
// transitlab-eval.
type tripTrace struct {
	TripID      string                   `json:"trip_id"`
	VehicleID   string                   `json:"vehicle_id"`
	WindowStart time.Time                `json:"window_start"`
	WindowEnd   time.Time                `json:"window_end"`
	Trace       routecontrol.TraceResult `json:"trace"`
	Stops       []domain.StopVisit       `json:"stops"`
}

// detectionDoc - документ обнаружений базового контроля трассы.
type detectionDoc struct {
	Algorithm string        `json:"algorithm_version"`
	Policy    domain.Policy `json:"policy"`
	Trips     []tripTrace   `json:"trips"`
}

// toObservations переводит строки observed.jsonl в наблюдения канонической
// схемы через telemetry.Normalize с идентификатором источника event_id и
// оставляет первую доставку каждого event_id. Правила проверки полей - те же,
// что в ядре, без дополнительных фильтров. Возвращает наблюдения по ТС,
// упорядоченные по времени измерения, с пометкой кинематических выбросов.
func toObservations(rows []sim.ObservedRow, pol domain.Policy) map[string][]domain.Observation {
	f := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	seen := map[string]bool{}
	byVehicle := map[string][]domain.Observation{}
	for _, r := range rows {
		if seen[r.EventID] {
			continue
		}
		seen[r.EventID] = true
		received, err := time.Parse(time.RFC3339Nano, r.ReceivedAt)
		if err != nil {
			received = time.Time{}
		}
		o := telemetry.Normalize(telemetry.RawPoint{DeviceID: r.VehicleID, Lat: f(r.Latitude), Lon: f(r.Longitude), SpeedKmh: f(r.SpeedKmh),
			Course: f(r.Course), TimeRaw: r.Timestamp, TimeIsUTC: true}, "sim", "sim", nil, received, pol)
		seq := r.SourceSeq
		o.EventID, o.EventIDKind, o.SourceSeq = r.EventID, domain.EventIDSource, &seq
		byVehicle[r.VehicleID] = append(byVehicle[r.VehicleID], o)
	}
	for _, obs := range byVehicle {
		telemetry.SortByEventTime(obs)
		telemetry.FlagKinematics(obs, pol.ImpliedSpeedMaxKmh, 120)
	}
	return byVehicle
}

// plannedStopTimes возвращает плановые времена вхождений рейса trip: его
// StopTimes, если их число совпадает с числом остановок варианта pat, иначе
// плановое начало плюс PlannedOffsetS (нулевое время - нет плана).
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

// detect выполняет базовый контроль завершённого рейса
// (routecontrol.ControlTrip: контроль трассы с движением вдоль трассы,
// концом рейса и сопоставлением остановок, как в transitlab-eval и в ядре)
// для каждого рейса плана по наблюдениям его ТС. Окно рейса - плановое
// время с допусками, разделённое с соседними рейсами ТС посередине
// планового перерыва, как в transitlab-eval. Ошибка возвращается при
// вырожденной геометрии или неизвестном варианте маршрута.
func detect(plan domain.Plan, rows []sim.ObservedRow, pol domain.Policy) (detectionDoc, error) {
	doc := detectionDoc{Algorithm: routecontrol.AlgorithmVersion, Policy: pol}
	lines := map[string]*geo.Polyline{}
	patterns := map[string]domain.RoutePattern{}
	for _, p := range plan.Patterns {
		line, err := geo.NewPolyline(p.Shape)
		if err != nil {
			return doc, fmt.Errorf("pattern %s: %w", p.PatternID, err)
		}
		lines[p.PatternID], patterns[p.PatternID] = line, p
	}
	obs := toObservations(rows, pol)
	byVehicle := map[string][]domain.TripInstance{}
	for _, t := range plan.Trips {
		vid := t.VehicleID
		if vid == "" {
			vid = "SIM-" + t.TripID
		}
		byVehicle[vid] = append(byVehicle[vid], t)
	}
	vids := make([]string, 0, len(byVehicle))
	for v := range byVehicle {
		vids = append(vids, v)
	}
	sort.Strings(vids)
	early, late := time.Duration(pol.EarlyToleranceS)*time.Second, time.Duration(pol.LateToleranceS)*time.Second
	for _, vid := range vids {
		trips := byVehicle[vid]
		sort.SliceStable(trips, func(i, j int) bool { return trips[i].PlannedStart.Before(trips[j].PlannedStart) })
		for i, t := range trips {
			line, ok := lines[t.PatternID]
			if !ok {
				return doc, fmt.Errorf("trip %s: unknown pattern %q", t.TripID, t.PatternID)
			}
			ws := t.PlannedStart.Add(-early)
			if i > 0 {
				ws = trips[i-1].PlannedEnd.Add(t.PlannedStart.Sub(trips[i-1].PlannedEnd) / 2)
			}
			we := t.PlannedEnd.Add(late)
			if i+1 < len(trips) {
				we = t.PlannedEnd.Add(trips[i+1].PlannedStart.Sub(t.PlannedEnd) / 2)
			}
			pat := patterns[t.PatternID]
			var endAlong float64
			if pat.EndAlongM != nil {
				endAlong = *pat.EndAlongM
			}
			ctl := routecontrol.ControlTrip(routecontrol.TripInput{
				Trace: routecontrol.TraceInput{TripID: t.TripID, Line: line, Obs: obs[vid], Policy: pol,
					WindowStart: ws, WindowEnd: we, PlannedStart: t.PlannedStart, Finished: true, EndAlongM: endAlong},
				Stops: pat.Stops, Planned: plannedStopTimes(t, pat),
			})
			tr := ctl.Trace
			tr.Distances = nil
			doc.Trips = append(doc.Trips, tripTrace{TripID: t.TripID, VehicleID: vid, WindowStart: ws, WindowEnd: we, Trace: tr, Stops: ctl.Stops})
		}
	}
	return doc, nil
}
