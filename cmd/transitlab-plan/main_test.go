package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"transitlab/internal/domain"
)

const (
	testForwardWKT = "LINESTRING (38.0 56.0, 38.01 56.0, 38.02 56.0)"
	testReverseWKT = "LINESTRING (38.02 56.0, 38.01 56.0, 38.0 56.0)"
)

// testStopsCSV - остановки синтетической трассы; в строках обратного
// направления оси записаны в порядке «долгота, широта».
const testStopsCSV = "\ufeffdirection,point_order,name,latitude,longitude\n" +
	"forward,0,A,56.0,38.0\n" +
	"forward,1,B,56.0,38.01\n" +
	"forward,2,C,56.0,38.02\n" +
	"reverse,0,C,38.02,56.0\n" +
	"reverse,1,B,38.01,56.0\n" +
	"reverse,2,A,38.0,56.0\n"

const testSchedule = `{"directions": {
 "forward": {"round_trips": [1, 2], "stops": [
  {"order": 1, "name": "A", "planned": {"round_trip_1": "09:00", "round_trip_2": "10:20"}},
  {"order": 2, "name": "B", "planned": {"round_trip_1": "09:04", "round_trip_2": "10:24"}},
  {"order": 3, "name": "C", "planned": {"round_trip_1": "09:10", "round_trip_2": "10:30"}}]},
 "reverse": {"round_trips": [1, 2], "stops": [
  {"order": 1, "name": "C", "planned": {"round_trip_1": "09:40", "round_trip_2": "11:00"}},
  {"order": 2, "name": "B", "planned": {"round_trip_1": "09:45", "round_trip_2": "11:06"}},
  {"order": 3, "name": "A", "planned": {"round_trip_1": "09:50", "round_trip_2": "11:10"}}]}}}`

func writeInputs(t *testing.T, schedule string) planInput {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{"fwd.wkt": testForwardWKT, "rev.wkt": testReverseWKT, "stops.csv": testStopsCSV, "schedule.json": schedule}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return planInput{
		ForwardPath: filepath.Join(dir, "fwd.wkt"), ReversePath: filepath.Join(dir, "rev.wkt"),
		StopsPath: filepath.Join(dir, "stops.csv"), SchedulePath: filepath.Join(dir, "schedule.json"),
		ServiceDate: "2026-11-24", Timezone: "+05:00", Route: "R-1", Profile: "TEST",
	}
}

func TestBuildPlan(t *testing.T) {
	in := writeInputs(t, testSchedule)
	p, warnings, err := buildPlan(in)
	if err != nil {
		t.Fatal(err)
	}
	if p.PlanVersion != "TEST/2026-11-24" || p.Timezone != "+05:00" || len(p.Patterns) != 2 {
		t.Fatalf("plan header: %+v", p)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "reverse") {
		t.Fatalf("warnings = %v, want one swapped-axes warning for reverse", warnings)
	}
	wantTrips := []struct {
		id         string
		pattern    string
		start, end string
	}{
		{"R-1/2026-11-24/1F", "R-1-F", "2026-11-24T04:00:00Z", "2026-11-24T04:10:00Z"},
		{"R-1/2026-11-24/1R", "R-1-R", "2026-11-24T04:40:00Z", "2026-11-24T04:50:00Z"},
		{"R-1/2026-11-24/2F", "R-1-F", "2026-11-24T05:20:00Z", "2026-11-24T05:30:00Z"},
		{"R-1/2026-11-24/2R", "R-1-R", "2026-11-24T06:00:00Z", "2026-11-24T06:10:00Z"},
	}
	if len(p.Trips) != len(wantTrips) {
		t.Fatalf("trips = %d, want %d", len(p.Trips), len(wantTrips))
	}
	for i, w := range wantTrips {
		got := p.Trips[i]
		if got.TripID != w.id || got.PatternID != w.pattern || got.PlannedStart.Format(time.RFC3339) != w.start || got.PlannedEnd.Format(time.RFC3339) != w.end {
			t.Errorf("trip %d = %s %s %s-%s, want %+v", i, got.TripID, got.PatternID, got.PlannedStart.Format(time.RFC3339), got.PlannedEnd.Format(time.RFC3339), w)
		}
		if len(got.StopTimes) != 3 {
			t.Errorf("trip %s stop times = %d", got.TripID, len(got.StopTimes))
		}
	}
	for _, pat := range p.Patterns {
		if !pat.Stops[0].IsCheckpoint || pat.Stops[1].IsCheckpoint || !pat.Stops[2].IsCheckpoint {
			t.Errorf("pattern %s checkpoints: %v %v %v", pat.PatternID, pat.Stops[0].IsCheckpoint, pat.Stops[1].IsCheckpoint, pat.Stops[2].IsCheckpoint)
		}
		if pat.Stops[2].Pos.Lat != 56.0 {
			t.Errorf("pattern %s stop 3 position %+v: axes not oriented", pat.PatternID, pat.Stops[2].Pos)
		}
	}
	fwd, _ := p.Pattern("R-1-F")
	if fwd.Stops[1].PlannedOffsetS == nil || *fwd.Stops[1].PlannedOffsetS != 240 {
		t.Errorf("forward stop 2 offset = %v, want 240", fwd.Stops[1].PlannedOffsetS)
	}
	rev, _ := p.Pattern("R-1-R")
	if rev.Stops[1].PlannedOffsetS != nil {
		t.Errorf("reverse stop 2 offset = %d, want nil (5 and 6 minutes disagree)", *rev.Stops[1].PlannedOffsetS)
	}
}

func TestBuildPlanErrors(t *testing.T) {
	missingLast := strings.Replace(testSchedule, `"round_trip_2": "10:30"`, `"round_trip_2": ""`, 1)
	badTime := strings.Replace(testSchedule, `"10:24"`, `"10h24"`, 1)
	extraStop := strings.Replace(testSchedule, `{"order": 3, "name": "C", "planned": {"round_trip_1": "09:10", "round_trip_2": "10:30"}}`,
		`{"order": 3, "name": "C", "planned": {"round_trip_1": "09:10", "round_trip_2": "10:30"}}, {"order": 4, "name": "D", "planned": {}}`, 1)
	cases := []struct {
		name     string
		schedule string
		mutate   func(*planInput)
	}{
		{"missing route", testSchedule, func(in *planInput) { in.Route = "" }},
		{"bad date", testSchedule, func(in *planInput) { in.ServiceDate = "24.11.2026" }},
		{"bad timezone", testSchedule, func(in *planInput) { in.Timezone = "Mars/Olympus" }},
		{"missing last stop time", missingLast, nil},
		{"bad planned time", badTime, nil},
		{"stop count mismatch", extraStop, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := writeInputs(t, tc.schedule)
			if tc.mutate != nil {
				tc.mutate(&in)
			}
			if _, _, err := buildPlan(in); !errors.Is(err, errInput) {
				t.Fatalf("err = %v, want errInput", err)
			}
		})
	}
}

func TestRunWritesPlan(t *testing.T) {
	in := writeInputs(t, testSchedule)
	in.VehicleID = "BUS-1"
	out := filepath.Join(t.TempDir(), "plans", "plan.json")
	if err := run(in, out); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var p domain.Plan
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	for _, tr := range p.Trips {
		if tr.VehicleID != "BUS-1" {
			t.Fatalf("trip %s vehicle = %q", tr.TripID, tr.VehicleID)
		}
	}
	if err := run(in, ""); err == nil {
		t.Fatal("run without -out must fail")
	}
}
