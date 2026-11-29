package assign

import (
	"fmt"
	"testing"
	"time"

	"transitlab/internal/domain"
)

// order - запись наряда выхода block или рейса trip (одно из двух).
func order(id, trip, block, vehicle string, created time.Time, effective time.Time) domain.VehicleAssignment {
	return domain.VehicleAssignment{ID: id, TenantID: "t1", ServiceDate: "2026-11-24", TripID: trip, BlockID: block, VehicleID: vehicle,
		EffectiveFrom: effective, Source: domain.AssignmentOrder, Reason: "наряд", CreatedBy: "dispatcher-1", CreatedAt: created}
}

// binding - привязка устройства device к ТС vehicle с ролью role.
func binding(id, device, vehicle string, role domain.DeviceRole, from, to, created time.Time) domain.DeviceBinding {
	return domain.DeviceBinding{ID: id, TenantID: "t1", DeviceID: device, VehicleID: vehicle, Role: role, ValidFrom: from, ValidTo: to, CreatedBy: "engineer-1", CreatedAt: created}
}

// blockTrip - рейс выхода block без ТС в плане, с 10:00 + startMin минут.
func blockTrip(id, block string, startMin, endMin int) domain.TripInstance {
	t := domain.TripInstance{TripID: id, PatternID: "F", ServiceDate: "2026-11-24", BlockID: block, PlannedStart: clock(10, startMin, 0), PlannedEnd: clock(10, endMin, 0)}
	return t
}

// sources описывает источники назначения в виде "устройство/роль@ЧЧ:ММ-ЧЧ:ММ".
func sources(r Resolution) string {
	var out []string
	for _, s := range r.Sources {
		out = append(out, fmt.Sprintf("%s/%s@%s-%s", s.DeviceID, s.Role, s.Start.Format("15:04"), s.End.Format("15:04")))
	}
	return fmt.Sprint(out)
}

// TestOrderAssignsBlocksStops03 - строка stops-03: два выхода на одном
// маршруте без ТС в плане. По наряду (выход -> ТС) каждый рейс получает
// точки своего ТС; без наряда при -device-patterns BUS1=* и BUS2=* рейсы
// ждут назначения (StatePending, точки в разбор, ТС не назначается само).
func TestOrderAssignsBlocksStops03(t *testing.T) {
	p := domain.Plan{Trips: []domain.TripInstance{blockTrip("B1-1", "1", 0, 30), blockTrip("B2-1", "2", 5, 35), blockTrip("B1-2", "1", 40, 70)}}
	patterns := map[string][]string{"BUS1": {"F"}, "BUS2": {"F"}}
	noOrder := New(p, Config{EarlyToleranceS: 600, LateToleranceS: 900, DevicePatterns: patterns})
	for _, id := range []string{"B1-1", "B2-1", "B1-2"} {
		r, _ := noOrder.Resolution(id)
		if r.State != StatePending || fmt.Sprint(r.Candidates) != "[BUS1 BUS2]" {
			t.Fatalf("%s without order: %+v", id, r)
		}
		if _, ok := noOrder.Device(id); ok {
			t.Fatalf("%s without order must not get a device", id)
		}
	}
	if got := noOrder.Assign("BUS1", clock(10, 10, 0)); got.Outcome != Ambiguous {
		t.Fatalf("point without order: %+v", got)
	}
	if got := len(noOrder.Unresolved()); got != 3 {
		t.Fatalf("unresolved = %d, want 3", got)
	}
	created := clock(5, 0, 0)
	withOrder := New(p, Config{EarlyToleranceS: 600, LateToleranceS: 900, DevicePatterns: patterns, Assignments: []domain.VehicleAssignment{
		order("a1", "", "1", "BUS1", created, time.Time{}), order("a2", "", "2", "BUS2", created, time.Time{}),
	}})
	want := map[string]string{"B1-1": "BUS1", "B2-1": "BUS2", "B1-2": "BUS1"}
	for id, dev := range want {
		r, _ := withOrder.Resolution(id)
		if d, ok := withOrder.Device(id); !ok || d != dev || r.State != StateAssigned || r.VehicleID != dev || r.AssignmentID == "" {
			t.Fatalf("%s with order: device %q %v resolution %+v", id, d, ok, r)
		}
	}
	if got := withOrder.Assign("BUS2", clock(10, 20, 0)); got.Outcome != Assigned || got.TripID != "B2-1" {
		t.Fatalf("BUS2 point: %+v", got)
	}
	if got := withOrder.Assign("BUS1", clock(10, 20, 0)); got.Outcome != Assigned || got.TripID != "B1-1" {
		t.Fatalf("BUS1 point: %+v", got)
	}
	if len(withOrder.Unresolved()) != 0 {
		t.Fatalf("unresolved with order: %+v", withOrder.Unresolved())
	}
}

// TestSubstitutionDuringTripDecision4 - решение заказчика 4 и
// telemetry-17: подмена ТС во время рейса (запись наряда выхода с
// EffectiveFrom 10:15 при рейсе 10:00-10:30) делит окно рейса: до 10:15
// точки старого ТС, после - нового; поздняя запись с нулевым
// EffectiveFrom заменяет весь день; запись рейса и запись выхода - одна
// цепочка, последняя по CreatedAt побеждает; запись после окончания рейса
// отбирается правилом Applies (применяется только пересчётом человека).
func TestSubstitutionDuringTripDecision4(t *testing.T) {
	p := domain.Plan{Trips: []domain.TripInstance{blockTrip("B1-1", "1", 0, 30), blockTrip("B1-2", "1", 40, 70)}}
	base := []domain.VehicleAssignment{order("a1", "", "1", "BUS1", clock(5, 0, 0), time.Time{})}
	swap := append(append([]domain.VehicleAssignment(nil), base...), order("a2", "", "1", "BUS7", clock(10, 12, 0), clock(10, 15, 0)))
	a := New(p, Config{EarlyToleranceS: 600, LateToleranceS: 900, Assignments: swap})
	r, _ := a.Resolution("B1-1")
	if got := sources(r); got != "[BUS1/primary@09:40-10:15 BUS7/primary@10:15-10:45]" {
		t.Fatalf("B1-1 sources %s", got)
	}
	if r.VehicleID != "BUS1" || r.AssignmentID != "a1" {
		t.Fatalf("vehicle at planned start: %+v", r)
	}
	if _, ok := a.Device("B1-1"); ok {
		t.Fatal("a trip run by two vehicles has no single device")
	}
	r2, _ := a.Resolution("B1-2")
	if got := sources(r2); got != "[BUS7/primary@10:20-11:25]" || r2.AssignmentID != "a2" {
		t.Fatalf("B1-2 sources %s %+v", got, r2)
	}
	if got := a.Assign("BUS1", clock(10, 20, 0)); got.Outcome != Unassigned {
		t.Fatalf("old vehicle after the swap: %+v", got)
	}
	if got := a.Assign("BUS7", clock(10, 20, 0)); got.Outcome != Assigned || got.TripID != "B1-1" {
		t.Fatalf("new vehicle during the trip: %+v", got)
	}
	correction := append(append([]domain.VehicleAssignment(nil), swap...), order("a3", "B1-1", "", "BUS3", clock(12, 0, 0), time.Time{}))
	c := New(p, Config{EarlyToleranceS: 600, LateToleranceS: 900, Assignments: correction})
	if r, _ := c.Resolution("B1-1"); sources(r) != "[BUS3/primary@09:40-10:45]" || r.AssignmentID != "a3" {
		t.Fatalf("trip-level correction: %s %+v", sources(r), r)
	}
	if r, _ := c.Resolution("B1-2"); sources(r) != "[BUS7/primary@10:20-11:25]" {
		t.Fatalf("other trip of the block keeps the block order: %s", sources(r))
	}
	afterTrip := func(trip domain.TripInstance, rec domain.VehicleAssignment) bool {
		return rec.CreatedAt.Before(trip.PlannedEnd.Add(15 * time.Minute))
	}
	late := append(append([]domain.VehicleAssignment(nil), base...), order("a4", "B1-1", "", "BUS5", clock(11, 0, 0), time.Time{}))
	if r, _ := New(p, Config{EarlyToleranceS: 600, LateToleranceS: 900, Assignments: late, Applies: afterTrip}).Resolution("B1-1"); r.VehicleID != "BUS1" || r.AssignmentID != "a1" {
		t.Fatalf("record after the trip ended must not apply automatically: %+v", r)
	}
	if r, _ := New(p, Config{EarlyToleranceS: 600, LateToleranceS: 900, Assignments: late}).Resolution("B1-1"); r.VehicleID != "BUS5" {
		t.Fatalf("recompute started by a person applies every record: %+v", r)
	}
	other := []domain.VehicleAssignment{order("x", "", "1", "BUS9", clock(5, 0, 0), time.Time{})}
	other[0].ServiceDate = "2026-11-25"
	if r, _ := New(p, Config{EarlyToleranceS: 600, LateToleranceS: 900, Assignments: other}).Resolution("B1-1"); r.State != StateNone {
		t.Fatalf("order of another date: %+v", r)
	}
}

// TestBindingsByEventTimeTelemetry17 - строка telemetry-17: перенос
// трекера dev1 с ТС V1 на ТС V2 в 10:20 (новая привязка закрывает
// прежнюю): точки до 10:20 принадлежат рейсам V1, после - рейсам V2; ТС с
// привязками не использует устройство со своим кодом; ТС без привязок
// обслуживает устройство с тем же кодом.
func TestBindingsByEventTimeTelemetry17(t *testing.T) {
	p := domain.Plan{Trips: []domain.TripInstance{
		{TripID: "V1-a", PatternID: "F", VehicleID: "V1", ServiceDate: "2026-11-24", PlannedStart: clock(10, 0, 0), PlannedEnd: clock(10, 30, 0)},
		{TripID: "V2-a", PatternID: "F", VehicleID: "V2", ServiceDate: "2026-11-24", PlannedStart: clock(10, 10, 0), PlannedEnd: clock(10, 40, 0)},
		{TripID: "V3-a", PatternID: "F", VehicleID: "V3", ServiceDate: "2026-11-24", PlannedStart: clock(10, 0, 0), PlannedEnd: clock(10, 30, 0)},
	}}
	bindings := []domain.DeviceBinding{
		binding("b1", "dev1", "V1", domain.DevicePrimary, clock(0, 0, 0), time.Time{}, clock(1, 0, 0)),
		binding("b2", "dev1", "V2", domain.DevicePrimary, clock(10, 20, 0), time.Time{}, clock(10, 19, 0)),
	}
	a := New(p, Config{EarlyToleranceS: 600, LateToleranceS: 900, Bindings: bindings})
	cases := []struct {
		device string
		at     time.Time
		want   string
	}{
		{"dev1", clock(10, 10, 0), "V1-a"},
		{"dev1", clock(10, 19, 59), "V1-a"},
		{"dev1", clock(10, 25, 0), "V2-a"},
		{"V1", clock(10, 10, 0), ""},
		{"V3", clock(10, 10, 0), "V3-a"},
	}
	for _, c := range cases {
		got := a.Assign(c.device, c.at)
		if got.TripID != c.want || (c.want == "" && got.Outcome != Unassigned) {
			t.Errorf("%s@%s = %+v, want %q", c.device, c.at.Format("15:04:05"), got, c.want)
		}
	}
	r, _ := a.Resolution("V1-a")
	if got := sources(r); got != "[dev1/primary@09:40-10:20]" {
		t.Fatalf("V1-a sources %s", got)
	}
	r, _ = a.Resolution("V2-a")
	if got := sources(r); got != "[dev1/primary@10:20-10:55]" {
		t.Fatalf("V2-a sources %s", got)
	}
	expired := append(bindings, binding("b3", "dev1", "V1", domain.DevicePrimary, clock(10, 22, 0), clock(10, 26, 0), clock(10, 21, 0)))
	e := New(p, Config{EarlyToleranceS: 600, LateToleranceS: 900, Bindings: expired})
	for at, want := range map[time.Time]string{clock(10, 24, 0): "V1-a", clock(10, 27, 0): "V2-a"} {
		if got := e.Assign("dev1", at); got.TripID != want {
			t.Errorf("temporary rebinding %s = %+v, want %s", at.Format("15:04"), got, want)
		}
	}
}

// TestTwoPrimaryDevicesTelemetry18 - строка telemetry-18: у ТС два
// устройства с ролью основного одновременно; основным остаётся привязанное
// последним, второе работает как запасное; явное запасное устройство не
// мешает единственному основному.
func TestTwoPrimaryDevicesTelemetry18(t *testing.T) {
	p := domain.Plan{Trips: []domain.TripInstance{{TripID: "T1", PatternID: "F", VehicleID: "V1", ServiceDate: "2026-11-24", PlannedStart: clock(10, 0, 0), PlannedEnd: clock(10, 30, 0)}}}
	a := New(p, Config{EarlyToleranceS: 600, LateToleranceS: 900, Bindings: []domain.DeviceBinding{
		binding("b1", "devA", "V1", domain.DevicePrimary, clock(0, 0, 0), time.Time{}, clock(1, 0, 0)),
		binding("b2", "devB", "V1", domain.DevicePrimary, clock(0, 0, 0), time.Time{}, clock(2, 0, 0)),
		binding("b3", "devC", "V1", domain.DeviceSecondary, clock(0, 0, 0), time.Time{}, clock(3, 0, 0)),
	}})
	r, _ := a.Resolution("T1")
	if got := sources(r); got != "[devA/secondary@09:40-10:45 devB/primary@09:40-10:45 devC/secondary@09:40-10:45]" {
		t.Fatalf("sources %s", got)
	}
	if d, ok := a.Device("T1"); !ok || d != "devB" {
		t.Fatalf("device %q %v", d, ok)
	}
	if got := fmt.Sprint(a.Claims("T1")); got != "[devA devB devC]" {
		t.Fatalf("claims %s", got)
	}
	if got := a.Assign("devC", clock(10, 5, 0)); got.Outcome != Assigned || got.TripID != "T1" {
		t.Fatalf("secondary point: %+v", got)
	}
}

// TestCandidatesInOverlapRoute04 - строка route-04: точка в пересечении
// окон допуска двух рейсов одного ТС - кандидат обоих (без середины
// перерыва), а не неоднозначная точка; точка вне окон кандидатов не имеет.
func TestCandidatesInOverlapRoute04(t *testing.T) {
	p := shuttlePlan(shuttleTrip("T1", "R1-F", "BUS1", clock(10, 0, 0), clock(10, 10, 0)), shuttleTrip("T2", "R1-R", "BUS1", clock(10, 20, 0), clock(10, 30, 0)))
	a := New(p, Config{EarlyToleranceS: 600, LateToleranceS: 900})
	for at, want := range map[time.Time]string{
		clock(9, 45, 0): "[T1]", clock(10, 5, 0): "[T1 T2]", clock(10, 15, 40): "[T1 T2]", clock(10, 40, 0): "[T2]", clock(10, 46, 0): "[]", clock(9, 30, 0): "[]",
	} {
		if got := fmt.Sprint(a.Candidates("BUS1", at)); got != want {
			t.Errorf("candidates at %s = %s, want %s", at.Format("15:04:05"), got, want)
		}
	}
	if got := a.Candidates("BUS1", time.Time{}); len(got) != 0 {
		t.Errorf("zero time: %v", got)
	}
}
