package assign

import (
	"fmt"
	"testing"
	"time"

	"transitlab/internal/domain"
)

var base = time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)

func at(min int) time.Time { return base.Add(time.Duration(min) * time.Minute) }

func trip(id, pattern, vehicle string, start, end int) domain.TripInstance {
	return domain.TripInstance{TripID: id, PatternID: pattern, VehicleID: vehicle, PlannedStart: at(start), PlannedEnd: at(end)}
}

// TestAssignWindows проверяет окна допуска [-10 мин, +15 мин], разделение
// середины короткого перерыва (граница принадлежит следующему рейсу),
// сохранение допуска при длинном перерыве и L08: поздняя точка прошлого
// рейса назначается историческому рейсу по времени измерения.
func TestAssignWindows(t *testing.T) {
	p := domain.Plan{Trips: []domain.TripInstance{
		trip("T1", "F", "BUS1", 0, 20),
		trip("T2", "R", "BUS1", 40, 60),
		trip("T3", "F", "BUS1", 180, 200),
	}}
	a := New(p, Config{EarlyToleranceS: 600, LateToleranceS: 900})
	tests := []struct {
		device string
		t      time.Time
		want   Assignment
	}{
		{"BUS1", at(-10), Assignment{Outcome: Assigned, TripID: "T1"}},
		{"BUS1", at(-11), Assignment{Outcome: Unassigned}},
		{"BUS1", at(29).Add(59 * time.Second), Assignment{Outcome: Assigned, TripID: "T1"}},
		{"BUS1", at(30), Assignment{Outcome: Assigned, TripID: "T2"}},
		{"BUS1", at(75), Assignment{Outcome: Assigned, TripID: "T2"}},
		{"BUS1", at(76), Assignment{Outcome: Unassigned}},
		{"BUS1", at(170), Assignment{Outcome: Assigned, TripID: "T3"}},
		{"BUS2", at(5), Assignment{Outcome: Unassigned}},
		{"BUS1", time.Time{}, Assignment{Outcome: Unassigned}},
	}
	for _, tc := range tests {
		t.Run(fmt.Sprintf("%s@%s", tc.device, tc.t.Format("15:04:05")), func(t *testing.T) {
			got := a.Assign(tc.device, tc.t)
			if got.Outcome != tc.want.Outcome || got.TripID != tc.want.TripID {
				t.Fatalf("got %+v want %+v", got, tc.want)
			}
		})
	}
	w, ok := a.Window("T1")
	if !ok || !w.Start.Equal(at(-10)) || !w.End.Equal(at(30)) || !w.EndExclusive {
		t.Fatalf("T1 window %+v", w)
	}
	if d, ok := a.Device("T2"); !ok || d != "BUS1" {
		t.Fatalf("T2 device %q %v", d, ok)
	}
}

// TestAssignPatternSetsAndAmbiguity проверяет назначение рейсов без
// VehicleID по набору вариантов устройства и неоднозначность, если рейс
// заявлен двумя устройствами или окна рейсов перекрываются.
func TestAssignPatternSetsAndAmbiguity(t *testing.T) {
	p := domain.Plan{Trips: []domain.TripInstance{
		trip("A1", "F", "", 0, 20),
		trip("A2", "R", "", 40, 60),
		trip("S1", "X", "", 100, 120),
		trip("O1", "Y", "BUS9", 0, 120),
		trip("O2", "Y", "BUS9", 10, 30),
		trip("O3", "Y", "BUS9", 20, 200),
	}}
	a := New(p, Config{EarlyToleranceS: 600, LateToleranceS: 900, DevicePatterns: map[string][]string{
		"BUS1": {"F", "R", "X"},
		"BUS2": {"X"},
	}})
	if got := a.Assign("BUS1", at(45)); got.Outcome != Assigned || got.TripID != "A2" {
		t.Fatalf("pattern set: %+v", got)
	}
	if got := a.Assign("BUS2", at(45)); got.Outcome != Unassigned {
		t.Fatalf("other device: %+v", got)
	}
	got := a.Assign("BUS2", at(110))
	if got.Outcome != Ambiguous || fmt.Sprint(got.Candidates) != "[S1]" {
		t.Fatalf("shared trip: %+v", got)
	}
	if _, ok := a.Device("S1"); ok || fmt.Sprint(a.Claims("S1")) != "[BUS1 BUS2]" {
		t.Fatalf("shared trip claims %v", a.Claims("S1"))
	}
	if w, ok := a.Window("S1"); !ok || !w.Start.Equal(at(90)) || !w.End.Equal(at(135)) {
		t.Fatalf("shared trip window %+v", w)
	}
	if got := a.Assign("BUS9", at(60)); got.Outcome != Ambiguous || len(got.Candidates) != 2 {
		t.Fatalf("overlapping trips: %+v", got)
	}
}

// TestNearWindows проверяет окрестности окон рейсов: момент попадает в
// окрестность своего рейса и соседнего рейса того же устройства в пределах
// запаса, момент вне окон - в окрестность ближайшего окна; рейс,
// заявленный двумя устройствами, нулевое время и чужое устройство дают
// пустой результат.
func TestNearWindows(t *testing.T) {
	p := domain.Plan{Trips: []domain.TripInstance{
		trip("T1", "F", "BUS1", 0, 20),
		trip("T2", "R", "BUS1", 40, 60),
		trip("T3", "F", "BUS1", 180, 200),
		trip("S1", "S", "", 0, 20),
	}}
	a := New(p, Config{EarlyToleranceS: 600, LateToleranceS: 900, DevicePatterns: map[string][]string{"BUS1": {"S"}, "BUS2": {"S"}}})
	margin := 4 * time.Minute
	tests := []struct {
		device string
		t      time.Time
		want   string
	}{
		{"BUS1", at(10), "[T1]"},
		{"BUS1", at(28), "[T1 T2]"},
		{"BUS1", at(33), "[T1 T2]"},
		{"BUS1", at(36), "[T2]"},
		{"BUS1", at(78), "[T2]"},
		{"BUS1", at(80), "[]"},
		{"BUS1", at(166), "[T3]"},
		{"BUS1", time.Time{}, "[]"},
		{"BUS3", at(10), "[]"},
	}
	for _, tc := range tests {
		got := fmt.Sprint(a.Near(tc.device, tc.t, margin))
		if got != tc.want {
			t.Errorf("Near(%s, %s) = %s, want %s", tc.device, tc.t.Format("15:04"), got, tc.want)
		}
	}
}
