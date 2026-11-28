package busload

import (
	"strconv"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/telemetry"
)

// TestFleetPlanAndTrack проверяет план парка (рейс на ТС, 9 остановок,
// контрольные пункты на концах) и трек: шаги в пределах модели, стабильные
// номера точек при разных окнах, разбор point-json ядром и объезд только у
// выбранных ТС.
func TestFleetPlanAndTrack(t *testing.T) {
	start := time.Date(2026, 11, 28, 6, 0, 0, 0, time.UTC)
	f := Fleet{Vehicles: 3, TripStart: start, TripDuration: 40 * time.Minute, DetourEvery: 2}
	plan := f.Plan()
	if len(plan.Trips) != 3 || len(plan.Patterns) != 1 || len(plan.Patterns[0].Stops) != 9 {
		t.Fatalf("plan: %d trips, %d patterns", len(plan.Trips), len(plan.Patterns))
	}
	stops := plan.Patterns[0].Stops
	if !stops[0].IsCheckpoint || !stops[8].IsCheckpoint || stops[4].IsCheckpoint || *stops[8].PlannedOffsetS != 2400 {
		t.Fatalf("stops: %+v", stops)
	}
	if plan.Trips[1].VehicleID != "V0002" || plan.Trips[1].TripID != "L13/V0002" || !plan.Trips[1].PlannedEnd.Equal(start.Add(40*time.Minute)) {
		t.Fatalf("trip: %+v", plan.Trips[1])
	}
	step := Step{MinS: 5, MaxS: 30}
	full := f.Track(1, start, start.Add(40*time.Minute), step, 7)
	part := f.Track(1, start.Add(10*time.Minute), start.Add(20*time.Minute), step, 7)
	if len(full) < 80 || len(full) > 480 || len(part) == 0 {
		t.Fatalf("track sizes %d and %d", len(full), len(part))
	}
	bySeq := map[int64]Point{}
	for i, p := range full {
		bySeq[p.Seq] = p
		if i > 0 {
			d := p.EventTime.Sub(full[i-1].EventTime)
			if d < 5*time.Second || d > 30*time.Second {
				t.Fatalf("step %v outside [5 s, 30 s]", d)
			}
		}
	}
	for _, p := range part {
		if q, ok := bySeq[p.Seq]; !ok || string(q.Payload) != string(p.Payload) {
			t.Fatalf("point %d differs between windows", p.Seq)
		}
	}
	opt := telemetry.PointOptions{TenantID: "t1", SourceID: "sim", ReceivedAt: start.Add(time.Hour), Policy: domain.DefaultPolicy("p", 100)}
	maxOff := func(i int) float64 {
		var worst float64
		for _, p := range f.Track(i, start, start.Add(40*time.Minute), Step{MinS: 10, MaxS: 10}, 1) {
			pp, err := telemetry.ParsePointJSON(p.Payload, opt)
			if err != nil {
				t.Fatalf("ParsePointJSON: %v", err)
			}
			if pp.Observation.EventID != p.VehicleID+"-"+strconv.FormatInt(p.Seq, 10) || !pp.Observation.UsableForGeometry() {
				t.Fatalf("parsed %+v", pp.Observation)
			}
			if d := (pp.Observation.Pos.Lat - Origin.Lat) * 111_000; d > worst {
				worst = d
			}
		}
		return worst
	}
	if off := maxOff(0); off < 200 || off > 300 {
		t.Fatalf("detour vehicle max offset %.0f m, want about 250", off)
	}
	if off := maxOff(1); off > 1 {
		t.Fatalf("straight vehicle max offset %.0f m, want 0", off)
	}
}
