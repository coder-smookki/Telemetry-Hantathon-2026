package assign

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
	"transitlab/internal/ports"
)

// fitInput возвращает входные данные оценки рейса trip плана p.
func fitInput(t *testing.T, p domain.Plan, trip domain.TripInstance) FitInput {
	t.Helper()
	pat, _ := p.Pattern(trip.PatternID)
	line, err := geo.NewPolyline(pat.Shape)
	if err != nil {
		t.Fatal(err)
	}
	return FitInput{Trip: trip, Pattern: pat, Line: line, Policy: testPolicy(domain.CombineOR)}
}

// onSchedule возвращает трек устройства device, проходящего рейс R1-F
// 10:00-10:20 по расписанию, со стоянкой у начальной с 09:55.
func onSchedule(device string) Track {
	b := &trackBuilder{device: device}
	b.stay(clock(9, 55, 0), clock(10, 0, 0), 10*time.Second, 0, 0)
	b.drive(clock(10, 0, 10), clock(10, 20, 0), 10*time.Second, 0, 6000, 0)
	return Track{DeviceID: device, Obs: b.obs}
}

// parked возвращает трек устройства device, стоящего в (x, y) метров.
func parked(device string, x, y float64) Track {
	b := &trackBuilder{device: device}
	b.stay(clock(9, 50, 0), clock(10, 35, 0), 30*time.Second, x, y)
	return Track{DeviceID: device, Obs: b.obs}
}

// TestSuggestPendingStops03 - строка stops-03: два ТС на маршруте без
// наряда; BUS1 проходит рейс по расписанию, BUS2 стоит в парке в 1,2 км.
// Предложение - BUS1 с оценкой 1,0 против 0,0 (отрыв 1,0); автоматического
// назначения нет, пока выключен AssignAutoAccept.
func TestSuggestPendingStops03(t *testing.T) {
	trip := shuttleTrip("T1", "R1-F", "", clock(10, 0, 0), clock(10, 20, 0))
	p := shuttlePlan(trip)
	in := fitInput(t, p, trip)
	fits, s, ok := Suggest(SuggestInput{FitInput: in, TenantID: "t1", Code: domain.ReasonAssignmentPending,
		Candidates: []Track{parked("BUS2", 3000, 1200), onSchedule("BUS1")}, Now: clock(10, 40, 0)})
	if !ok || s.DeviceID != "BUS1" || s.VehicleID != "BUS1" || s.Score != 1 || s.Margin != 1 || s.Code != domain.ReasonAssignmentPending {
		t.Fatalf("suggestion %+v ok=%v fits=%+v", s, ok, fits)
	}
	if fits[1].DeviceID != "BUS2" || fits[1].Score != 0 || fits[1].Visited != 0 {
		t.Fatalf("second fit %+v", fits[1])
	}
	if s.ID != SuggestionID("t1", "2026-11-24", "T1", "BUS1", domain.ReasonAssignmentPending) || !strings.HasPrefix(s.ID, "sg-") || s.Note == "" {
		t.Fatalf("suggestion id %q note %q", s.ID, s.Note)
	}
	if AutoAccept(in.Policy, s) {
		t.Fatal("auto accept is off by default (customer decision 4)")
	}
	in.Policy.AssignAutoAccept = true
	if !AutoAccept(in.Policy, s) {
		t.Fatal("auto accept on: pending suggestion is accepted")
	}
	asg, err := AcceptSuggestion(s, "dispatcher-1", "")
	if err != nil || asg.TripID != "T1" || asg.VehicleID != "BUS1" || asg.Source != domain.AssignmentSuggested || !strings.Contains(asg.Reason, s.ID) {
		t.Fatalf("accepted %+v %v", asg, err)
	}
	store := NewStore(func() time.Time { return clock(10, 41, 0) })
	saved, err := store.AddAssignment(context.Background(), asg)
	if err != nil {
		t.Fatal(err)
	}
	after := New(p, Config{EarlyToleranceS: 600, LateToleranceS: 900, DevicePatterns: map[string][]string{"BUS1": {"R1-F"}, "BUS2": {"R1-F"}}, Assignments: []domain.VehicleAssignment{saved}})
	if r, _ := after.Resolution("T1"); r.State != StateAssigned || r.VehicleID != "BUS1" || r.AssignmentID != saved.ID {
		t.Fatalf("after acceptance %+v", r)
	}
}

// TestSuggestThresholds проверяет пороги предложения: близкие оценки двух
// кандидатов (отрыв меньше 0,2) и низкая оценка не дают предложения;
// единственный кандидат получает отрыв 1.
func TestSuggestThresholds(t *testing.T) {
	trip := shuttleTrip("T1", "R1-F", "", clock(10, 0, 0), clock(10, 20, 0))
	in := fitInput(t, shuttlePlan(trip), trip)
	if _, _, ok := Suggest(SuggestInput{FitInput: in, Code: domain.ReasonAssignmentPending, Candidates: []Track{onSchedule("BUS1"), onSchedule("BUS2")}}); ok {
		t.Fatal("two identical tracks must not give a suggestion")
	}
	half := onSchedule("BUS3")
	half.Obs = half.Obs[:len(half.Obs)/2]
	fits, _, ok := Suggest(SuggestInput{FitInput: in, Code: domain.ReasonAssignmentPending, Candidates: []Track{half}})
	if ok || fits[0].Score >= 0.8 {
		t.Fatalf("half a trip: %+v ok=%v", fits, ok)
	}
	_, s, ok := Suggest(SuggestInput{FitInput: in, Code: domain.ReasonAssignmentPending, Candidates: []Track{onSchedule("BUS1")}})
	if !ok || s.Margin != 1 {
		t.Fatalf("single candidate %+v %v", s, ok)
	}
	if _, _, ok := Suggest(SuggestInput{FitInput: in, Code: domain.ReasonAssignmentPending}); ok {
		t.Fatal("no candidates")
	}
}

// TestTripFitFormula проверяет формулу оценки: трек вне расписания (на час
// позже) и трек вне коридора (параллельно в 300 м) получают 0, точки в
// коридоре считаются между первым и последним посещением.
func TestTripFitFormula(t *testing.T) {
	trip := shuttleTrip("T1", "R1-F", "", clock(10, 0, 0), clock(10, 20, 0))
	in := fitInput(t, shuttlePlan(trip), trip)
	late := &trackBuilder{device: "L"}
	late.drive(clock(11, 0, 0), clock(11, 20, 0), 10*time.Second, 0, 6000, 0)
	if f := TripFit(in, Track{DeviceID: "L", Obs: late.obs}); f.Score != 0 || f.Points != 0 {
		t.Fatalf("late track %+v", f)
	}
	side := &trackBuilder{device: "S"}
	side.drive(clock(10, 0, 0), clock(10, 20, 0), 10*time.Second, 0, 6000, 150)
	if f := TripFit(in, Track{DeviceID: "S", Obs: side.obs}); f.Score != 0 || f.Visited != 5 || f.CorridorShare != 0 {
		t.Fatalf("parallel track %+v", f)
	}
	depot := onSchedule("D")
	extra := &trackBuilder{device: "D"}
	extra.stay(clock(9, 50, 0), clock(9, 54, 50), 10*time.Second, -800, 600)
	depot.Obs = append(extra.obs, depot.Obs...)
	if f := TripFit(in, depot); f.Score != 1 || f.CorridorShare != 1 || math.IsInf(f.NearestLineM, 1) {
		t.Fatalf("depot run before the trip must not lower the score: %+v", f)
	}
}

// TestSubstitutionTelemetry17 - строки telemetry-17 и stops-04: назначенное
// ТС (dev12) стоит в 1,2 км от трассы, устройство без своего рейса (dev34)
// проходит рейс по расписанию: SUBSTITUTION_SUSPECTED с текущим ТС dev12 и
// предложением dev34; подтверждение - запись наряда; если назначенное ТС
// было на трассе, подозрения нет.
func TestSubstitutionTelemetry17(t *testing.T) {
	trip := shuttleTrip("T1", "R1-F", "V12", clock(10, 0, 0), clock(10, 20, 0))
	in := fitInput(t, shuttlePlan(trip), trip)
	s, ok := DetectSubstitution(SubstitutionInput{FitInput: in, TenantID: "t1", Assigned: Track{DeviceID: "dev12", VehicleID: "V12", Obs: parked("dev12", 3000, 1200).Obs},
		Free: []Track{{DeviceID: "dev34", VehicleID: "V34", Obs: onSchedule("dev34").Obs}, parked("dev56", -2000, 0)}, Now: clock(10, 40, 0)})
	if !ok || s.Code != domain.ReasonSubstitutionSuspected || s.CurrentVehicleID != "V12" || s.VehicleID != "V34" || s.DeviceID != "dev34" || s.Score != 1 {
		t.Fatalf("substitution %+v %v", s, ok)
	}
	if !strings.Contains(s.Note, "1200 м") {
		t.Fatalf("note %q", s.Note)
	}
	if AutoAccept(domain.Policy{AssignAutoAccept: true}, s) {
		t.Fatal("substitution is never accepted automatically")
	}
	if asg, err := AcceptSuggestion(s, "dispatcher-1", "подмена подтверждена"); err != nil || asg.VehicleID != "V34" || asg.Reason != "подмена подтверждена" {
		t.Fatalf("confirmation %+v %v", asg, err)
	}
	if _, ok := DetectSubstitution(SubstitutionInput{FitInput: in, Assigned: Track{DeviceID: "dev12", Obs: onSchedule("dev12").Obs}, Free: []Track{{DeviceID: "dev34", Obs: onSchedule("dev34").Obs}}}); ok {
		t.Fatal("assigned vehicle on the route: no substitution")
	}
	if s, ok := DetectSubstitution(SubstitutionInput{FitInput: in, Assigned: Track{DeviceID: "dev12"}, Free: []Track{{DeviceID: "dev34", Obs: onSchedule("dev34").Obs}}}); !ok || !strings.Contains(s.Note, "не передавало точек") {
		t.Fatalf("assigned vehicle without points: %+v %v", s, ok)
	}
	if _, ok := DetectSubstitution(SubstitutionInput{FitInput: in, Assigned: Track{DeviceID: "dev12", Obs: parked("dev12", 3000, 1200).Obs}, Free: []Track{parked("dev56", -2000, 0)}}); ok {
		t.Fatal("no free device runs the trip: no substitution")
	}
}

// TestCollisionSuggestionNotAccepted проверяет пункт разбора общего кода
// устройства: его нельзя принять как назначение.
func TestCollisionSuggestionNotAccepted(t *testing.T) {
	trip := shuttleTrip("T1", "R1-F", "V1", clock(10, 0, 0), clock(10, 20, 0))
	s := CollisionSuggestion("t1", trip, "V1", Collision{DeviceID: "dev1", From: clock(10, 0, 0), To: clock(10, 10, 0), Major: 40, Minor: 40, MedianSeparationM: 2000}, clock(10, 30, 0))
	if s.Code != domain.ReasonDeviceIDCollision || s.Score != 1 || !strings.Contains(s.Note, "2000 м") {
		t.Fatalf("collision suggestion %+v", s)
	}
	if _, err := AcceptSuggestion(s, "dispatcher-1", "x"); !errors.Is(err, ports.ErrInvalid) {
		t.Fatalf("accepting a collision: %v", err)
	}
}

// TestTripFitDeviationAndGrossStops03 - строка stops-03: ТС, выполнившее
// рейс со сходом (около 20 % точек вне коридора), остаётся лучшим
// кандидатом (оценка - доля посещённых остановок), а выбросы положения
// дальше 5 км от линии не снижают долю коридора; трек, у которого больше
// четверти точек вне коридора, получает 0.
func TestTripFitDeviationAndGrossStops03(t *testing.T) {
	trip := shuttleTrip("T1", "R1-F", "", clock(10, 0, 0), clock(10, 20, 0))
	in := fitInput(t, shuttlePlan(trip), trip)
	b := &trackBuilder{device: "BUS1"}
	b.stay(clock(9, 56, 0), clock(10, 0, 0), 10*time.Second, 0, 0)
	b.drive(clock(10, 0, 10), clock(10, 6, 0), 10*time.Second, 0, 1800, 0)
	b.drive(clock(10, 6, 10), clock(10, 9, 0), 10*time.Second, 1800, 2700, 300)
	b.drive(clock(10, 9, 10), clock(10, 20, 0), 10*time.Second, 2700, 6000, 0)
	for k := 0; k < 15; k++ {
		b.at(clock(10, 10, 5).Add(time.Duration(k*30)*time.Second), 3000, 25000)
	}
	f := TripFit(in, Track{DeviceID: "BUS1", Obs: b.obs})
	if f.CorridorShare < FitMinCorridorShare || f.CorridorShare > 0.9 || f.Score != 1 {
		t.Fatalf("trip with a deviation: %+v", f)
	}
	_, s, ok := Suggest(SuggestInput{FitInput: in, Code: domain.ReasonAssignmentPending, Candidates: []Track{{DeviceID: "BUS1", Obs: b.obs}, parked("BUS2", 3000, 1200)}})
	if !ok || s.DeviceID != "BUS1" {
		t.Fatalf("suggestion %+v %v", s, ok)
	}
	far := &trackBuilder{device: "BUS3"}
	far.stay(clock(9, 56, 0), clock(10, 0, 0), 10*time.Second, 0, 0)
	far.drive(clock(10, 0, 10), clock(10, 4, 0), 10*time.Second, 0, 1200, 0)
	far.drive(clock(10, 4, 10), clock(10, 12, 0), 10*time.Second, 1200, 3600, 400)
	far.drive(clock(10, 12, 10), clock(10, 20, 0), 10*time.Second, 3600, 6000, 0)
	if f := TripFit(in, Track{DeviceID: "BUS3", Obs: far.obs}); f.Score != 0 || f.CorridorShare >= FitMinCorridorShare {
		t.Fatalf("track mostly off the corridor: %+v", f)
	}
}
