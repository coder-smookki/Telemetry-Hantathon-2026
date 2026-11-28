package sim

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// Источники плана в манифесте.
const (
	PlanSourceBuiltin = "builtin"
	PlanSourceFile    = "file"
)

// kindOrder задаёт порядок видов доставки при равном времени приёма.
var kindOrder = map[string]int{DeliveryLive: 0, DeliveryCurrent: 1, DeliveryHistory: 2, DeliveryResend: 3, DeliveryDuplicate: 4}

// Run выполняет прогон сценария sc по плану plan. planSource - источник
// плана для манифеста (PlanSourceBuiltin или PlanSourceFile). Рейсы
// группируются по VehicleID (рейс без ТС получает собственное ТС
// "SIM-<trip_id>"), каждое ТС моделируется с независимыми потоками
// случайных чисел. Возвращает ошибку при недопустимом сценарии, неизвестном
// рейсе или варианте маршрута и вырожденной геометрии.
func Run(sc Scenario, plan domain.Plan, planSource string) (*Output, error) {
	if err := sc.Validate(); err != nil {
		return nil, err
	}
	patterns := map[string]domain.RoutePattern{}
	lines := map[string]*geo.Polyline{}
	for _, p := range plan.Patterns {
		line, err := geo.NewPolyline(p.Shape)
		if err != nil {
			return nil, fmt.Errorf("sim: pattern %s: %w", p.PatternID, err)
		}
		patterns[p.PatternID], lines[p.PatternID] = p, line
	}
	want := map[string]bool{}
	for _, id := range sc.Trips {
		want[id] = true
	}
	byVehicle := map[string][]domain.TripInstance{}
	found := 0
	for _, t := range plan.Trips {
		if len(want) > 0 && !want[t.TripID] {
			continue
		}
		if _, ok := patterns[t.PatternID]; !ok {
			return nil, fmt.Errorf("sim: trip %s: unknown pattern %q", t.TripID, t.PatternID)
		}
		found++
		vid := t.VehicleID
		if vid == "" {
			vid = "SIM-" + t.TripID
		}
		byVehicle[vid] = append(byVehicle[vid], t)
	}
	if len(want) > 0 && found != len(want) {
		return nil, fmt.Errorf("%w: %d of %d requested trips are not in the plan", ErrInvalidScenario, len(want)-found, len(want))
	}
	if found == 0 {
		return nil, fmt.Errorf("%w: no trips to simulate", ErrInvalidScenario)
	}
	vids := make([]string, 0, len(byVehicle))
	for v := range byVehicle {
		vids = append(vids, v)
	}
	sort.Strings(vids)
	out := &Output{Plan: plan}
	var counts Counts
	for _, vid := range vids {
		trips := byVehicle[vid]
		sort.SliceStable(trips, func(i, j int) bool {
			if !trips[i].PlannedStart.Equal(trips[j].PlannedStart) {
				return trips[i].PlannedStart.Before(trips[j].PlannedStart)
			}
			return trips[i].TripID < trips[j].TripID
		})
		vr := buildVehicle(&sc, vid, trips, patterns, lines)
		vr.tripEvents(&sc)
		vr.stopTruth(&sc)
		vr.emit(&sc)
		vr.transmit(&sc)
		out.Truth = append(out.Truth, vr.samples...)
		out.Events = append(out.Events, vr.events...)
		out.Stops = append(out.Stops, vr.stops...)
		out.Deliveries = append(out.Deliveries, vr.deliveries...)
		out.Manifest.Vehicles = append(out.Manifest.Vehicles, vr.man)
		counts.Vehicles++
		counts.Trips += len(vr.trips)
		counts.TripsCancelled += vr.cancelled
		for _, tp := range vr.trips {
			if !tp.prof.broken {
				counts.TripsCompleted++
			}
		}
		counts.Emitted += vr.man.Emitted
		counts.UniqueDelivered += vr.man.Delivered
		counts.Duplicates += vr.man.Duplicates
		counts.Resent += vr.man.Resent
		counts.Buffered += vr.man.Buffered
		counts.Lost += vr.man.Lost
		counts.InvalidSpeed += vr.counts.InvalidSpeed
		counts.InvalidCoords += vr.counts.InvalidCoords
		counts.SpikePoints += vr.counts.SpikePoints
		counts.DriftPoints += vr.counts.DriftPoints
	}
	sort.SliceStable(out.Deliveries, func(i, j int) bool {
		a, b := out.Deliveries[i], out.Deliveries[j]
		if !a.ReceivedAt.Equal(b.ReceivedAt) {
			return a.ReceivedAt.Before(b.ReceivedAt)
		}
		if a.Row.VehicleID != b.Row.VehicleID {
			return a.Row.VehicleID < b.Row.VehicleID
		}
		if a.Row.SourceSeq != b.Row.SourceSeq {
			return a.Row.SourceSeq < b.Row.SourceSeq
		}
		return kindOrder[a.Kind] < kindOrder[b.Kind]
	})
	sortEvents(out.Events)
	counts.TruthSamples = len(out.Truth)
	counts.ObservedRows = len(out.Deliveries)
	counts.TruthEvents = len(out.Events)
	for _, ev := range out.Events {
		if ev.Deviation {
			counts.TruthDeviations++
		}
	}
	counts.TruthStops = len(out.Stops)
	for _, st := range out.Stops {
		if st.VisitAt != nil {
			counts.TruthStopVisits++
		}
	}
	planJSON, err := json.Marshal(plan)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(planJSON)
	out.Manifest = Manifest{
		Generator:      Generator,
		RunID:          sc.RunID,
		Seed:           sc.Seed,
		ScenarioSHA256: sc.Hash(),
		PlanSHA256:     hex.EncodeToString(sum[:]),
		PlanVersion:    plan.PlanVersion,
		PlanSource:     planSource,
		TruthThreshold: sc.TruthThresholdM,
		EmissionMode:   sc.Emission.Mode,
		Counts:         counts,
		Vehicles:       out.Manifest.Vehicles,
	}
	return out, nil
}
