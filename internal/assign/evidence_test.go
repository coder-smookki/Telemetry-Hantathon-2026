package assign

import (
	"errors"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// historyReader возвращает Reader по историям устройств tracks и считает
// вызовы.
func historyReader(tracks map[string][]domain.Observation, calls *int) Reader {
	return func(device string, from, to time.Time) ([]domain.Observation, error) {
		*calls++
		var out []domain.Observation
		for _, o := range tracks[device] {
			if !o.EventTime.Before(from) && !o.EventTime.After(to) {
				out = append(out, o)
			}
		}
		return out, nil
	}
}

// TestTripEvidenceTelemetry18 - строка telemetry-18: доказательства рейса
// из основного устройства dev1 с разрывом 6 минут и запасного dev2:
// точки dev2 закрывают разрыв, окно - наблюдённые границы dev1, рейс PASS.
func TestTripEvidenceTelemetry18(t *testing.T) {
	trip := shuttleTrip("T1", "R1-F", "V1", clock(10, 0, 0), clock(10, 20, 0))
	p := shuttlePlan(trip)
	prim := &trackBuilder{device: "dev1"}
	prim.stay(clock(9, 56, 0), clock(10, 0, 0), 10*time.Second, 0, 0)
	prim.drive(clock(10, 0, 10), clock(10, 6, 0), 10*time.Second, 0, 1800, 0)
	prim.drive(clock(10, 12, 0), clock(10, 20, 0), 10*time.Second, 3600, 6000, 0)
	sec := &trackBuilder{device: "dev2"}
	sec.drive(clock(10, 0, 5), clock(10, 19, 55), 10*time.Second, 0, 6000, 4)
	a := New(p, Config{EarlyToleranceS: 600, LateToleranceS: 900, Bindings: []domain.DeviceBinding{
		binding("b1", "dev1", "V1", domain.DevicePrimary, clock(0, 0, 0), time.Time{}, clock(1, 0, 0)),
		binding("b2", "dev2", "V1", domain.DeviceSecondary, clock(0, 0, 0), time.Time{}, clock(1, 0, 0)),
	}})
	calls := 0
	pol := testPolicy(domain.CombineAND)
	ev, err := a.TripEvidence("T1", historyReader(map[string][]domain.Observation{"dev1": prim.obs, "dev2": sec.obs}, &calls), pol)
	if err != nil {
		t.Fatal(err)
	}
	if ev.State != StateAssigned || ev.VehicleID != "V1" || len(ev.Bounds) != 1 || ev.Window.DeviceID != "dev1" || calls != 2 {
		t.Fatalf("evidence %+v (calls %d)", ev, calls)
	}
	if len(ev.Secondary) == 0 || len(ev.Obs) != len(prim.obs)+len(ev.Secondary) {
		t.Fatalf("secondary %d, obs %d of primary %d", len(ev.Secondary), len(ev.Obs), len(prim.obs))
	}
	without := evaluateTrip(t, p, trip, ev.Window, prim.obs, pol)
	with := evaluateTrip(t, p, trip, ev.Window, ev.Obs, pol)
	if without.c != domain.TriUnknown || with.result != domain.TriPass {
		t.Fatalf("without secondary C=%s, with secondary %+v", without.c, with)
	}
}

// TestTripEvidenceStates проверяет рейс в ожидании назначения (точек нет,
// читатель не вызывается), подмену во время рейса (точки двух ТС по своим
// интервалам) и неизвестный рейс.
func TestTripEvidenceStates(t *testing.T) {
	trip := shuttleTrip("T1", "R1-F", "", clock(10, 0, 0), clock(10, 20, 0))
	trip.BlockID = "7"
	p := shuttlePlan(trip)
	calls := 0
	tracks := map[string][]domain.Observation{"BUS1": onSchedule("BUS1").Obs, "BUS2": onSchedule("BUS2").Obs}
	pending := New(p, Config{EarlyToleranceS: 600, LateToleranceS: 900, DevicePatterns: map[string][]string{"BUS1": {"R1-F"}, "BUS2": {"R1-F"}}})
	ev, err := pending.TripEvidence("T1", historyReader(tracks, &calls), testPolicy(domain.CombineOR))
	if err != nil || ev.State != StatePending || len(ev.Obs) != 0 || calls != 0 {
		t.Fatalf("pending evidence %+v %v calls %d", ev, err, calls)
	}
	swap := New(p, Config{EarlyToleranceS: 600, LateToleranceS: 900, Assignments: []domain.VehicleAssignment{
		order("a1", "", "7", "BUS1", clock(5, 0, 0), time.Time{}), order("a2", "", "7", "BUS2", clock(10, 9, 0), clock(10, 10, 0)),
	}})
	ev, err = swap.TripEvidence("T1", historyReader(tracks, &calls), testPolicy(domain.CombineOR))
	if err != nil || len(ev.Bounds) != 2 || ev.Window.DeviceID != "" {
		t.Fatalf("swap evidence %+v %v", ev, err)
	}
	for _, o := range ev.Obs {
		if (o.DeviceID == "BUS1" && !o.EventTime.Before(clock(10, 10, 0))) || (o.DeviceID == "BUS2" && o.EventTime.Before(clock(10, 10, 0))) {
			t.Fatalf("point %s of %s at %s outside its vehicle interval", o.EventID, o.DeviceID, o.EventTime.Format("15:04:05"))
		}
	}
	if _, err := swap.TripEvidence("nope", historyReader(tracks, &calls), testPolicy(domain.CombineOR)); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("unknown trip: %v", err)
	}
}
