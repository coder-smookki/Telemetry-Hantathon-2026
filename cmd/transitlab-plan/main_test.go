package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/plan"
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

// nightSchedule - кругорейс, начинающийся до полуночи и кончающийся после
// неё (23:40, 23:55, 00:20), и кругорейс выхода после полуночи, записанный
// временем 00:30 после рейса 23:50.
const nightSchedule = `{"directions": {
 "forward": {"round_trips": [1, 2], "stops": [
  {"order": 1, "name": "A", "planned": {"round_trip_1": "23:00", "round_trip_2": "00:30"}},
  {"order": 2, "name": "B", "planned": {"round_trip_1": "23:10", "round_trip_2": "00:45"}},
  {"order": 3, "name": "C", "planned": {"round_trip_1": "23:20", "round_trip_2": "01:00"}}]},
 "reverse": {"round_trips": [1, 2], "stops": [
  {"order": 1, "name": "C", "planned": {"round_trip_1": "23:40", "round_trip_2": "01:20"}},
  {"order": 2, "name": "B", "planned": {"round_trip_1": "23:55", "round_trip_2": "01:30"}},
  {"order": 3, "name": "A", "planned": {"round_trip_1": "00:20", "round_trip_2": "01:40"}}]}}}`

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
		ServiceDate: "2026-11-24", Timezone: "+05:00", Route: "R-1", Profile: "TEST", CheckpointsRequired: true,
	}
}

// tripTimes описывает рейсы плана в виде "id start-end" (RFC 3339 UTC).
func tripTimes(p domain.Plan) []string {
	var out []string
	for _, tr := range p.Trips {
		out = append(out, fmt.Sprintf("%s %s-%s", tr.TripID, tr.PlannedStart.Format(time.RFC3339), tr.PlannedEnd.Format(time.RFC3339)))
	}
	return out
}

// TestBuildPlan проверяет сборку плана: устойчивые идентификаторы рейсов
// (stops-17), времена в UTC, КП, порядок осей, смещения остановок, поля
// реестра и отсутствие замечаний проверки на синтетических файлах.
func TestBuildPlan(t *testing.T) {
	in := writeInputs(t, testSchedule)
	in.TenantID, in.EffectiveFrom = "t1", "2026-11-24T00:00:00Z"
	p, warnings, err := buildPlan(in)
	if err != nil {
		t.Fatal(err)
	}
	if p.PlanVersion != "TEST/2026-11-24" || p.Timezone != "+05:00" || len(p.Patterns) != 2 || p.ServiceDate != "2026-11-24" || p.Status != domain.PlanPublished ||
		p.TenantID != "t1" || !p.EffectiveFrom.Equal(time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC)) || len(p.Issues) != 0 || p.Schedule != nil || p.Calendar != nil {
		t.Fatalf("plan header: %+v", p)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "reverse") {
		t.Fatalf("warnings = %v, want one swapped-axes warning for reverse", warnings)
	}
	want := []string{
		"R-1/2026-11-24/F/0900 2026-11-24T04:00:00Z-2026-11-24T04:10:00Z",
		"R-1/2026-11-24/R/0940 2026-11-24T04:40:00Z-2026-11-24T04:50:00Z",
		"R-1/2026-11-24/F/1020 2026-11-24T05:20:00Z-2026-11-24T05:30:00Z",
		"R-1/2026-11-24/R/1100 2026-11-24T06:00:00Z-2026-11-24T06:10:00Z",
	}
	if got := tripTimes(p); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("trips\n got %v\nwant %v", got, want)
	}
	for _, tr := range p.Trips {
		if len(tr.StopTimes) != 3 || tr.ServiceDate != "2026-11-24" || tr.ScheduleID == "" {
			t.Errorf("trip %+v", tr)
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

// TestBuildPlanRoundTripIDs проверяет прежний формат идентификаторов
// рейсов (-trip-ids round) и выход в идентификаторе устойчивого формата.
func TestBuildPlanRoundTripIDs(t *testing.T) {
	in := writeInputs(t, testSchedule)
	in.TripIDs = tripIDsRound
	p, _, err := buildPlan(in)
	if err != nil {
		t.Fatal(err)
	}
	if p.Trips[0].TripID != "R-1/2026-11-24/1F" || p.Trips[3].TripID != "R-1/2026-11-24/2R" {
		t.Fatalf("round ids %s %s", p.Trips[0].TripID, p.Trips[3].TripID)
	}
	in.TripIDs, in.BlockID = tripIDsStable, "3"
	p, _, err = buildPlan(in)
	if err != nil {
		t.Fatal(err)
	}
	if p.Trips[0].TripID != "R-1/2026-11-24/F/0900/3" || p.Trips[0].BlockID != "3" {
		t.Fatalf("stable id with block %s %q", p.Trips[0].TripID, p.Trips[0].BlockID)
	}
}

// TestBuildPlanAfterMidnightStops14 - строка stops-14: 24.11, пояс +05:00;
// рейс [23:40, 23:55, 00:20] - 18:40Z-19:20Z, рейс выхода с 00:30 после
// рейса 23:50 - начало 19:30Z; оба с датой обслуживания 24.11; переносы на
// 24 ч объявлены предупреждениями.
func TestBuildPlanAfterMidnightStops14(t *testing.T) {
	in := writeInputs(t, nightSchedule)
	p, warnings, err := buildPlan(in)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"R-1/2026-11-24/F/2300 2026-11-24T18:00:00Z-2026-11-24T18:20:00Z",
		"R-1/2026-11-24/R/2340 2026-11-24T18:40:00Z-2026-11-24T19:20:00Z",
		"R-1/2026-11-24/F/2430 2026-11-24T19:30:00Z-2026-11-24T20:00:00Z",
		"R-1/2026-11-24/R/2520 2026-11-24T20:20:00Z-2026-11-24T20:40:00Z",
	}
	if got := tripTimes(p); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("night trips\n got %v\nwant %v", got, want)
	}
	for _, tr := range p.Trips {
		if tr.ServiceDate != "2026-11-24" {
			t.Errorf("trip %s service date %s", tr.TripID, tr.ServiceDate)
		}
	}
	moved := 0
	for _, w := range warnings {
		if strings.Contains(w, "moved 24 h forward") {
			moved++
		}
	}
	if moved != 3 {
		t.Fatalf("24 h warnings %d, want 3: %v", moved, warnings)
	}
}

// TestBuildPlanCalendarStops15 - строка stops-15: с календарём план хранит
// календарь и строки расписания типа дня; дата другого типа дня (выходной
// по исключению 04.11) отклоняется, а не собирается по будничному
// расписанию.
func TestBuildPlanCalendarStops15(t *testing.T) {
	in := writeInputs(t, testSchedule)
	cal := domain.ServiceCalendar{CalendarID: "c1", DayTypes: []domain.DayType{{ID: "weekday", Weekdays: "1111100"}, {ID: "weekend", Weekdays: "0000011"}},
		Exceptions: []domain.CalendarException{{Date: "2026-11-04", DayType: "weekend", Reason: "перенос"}}}
	raw, _ := json.Marshal(cal)
	in.CalendarPath = filepath.Join(filepath.Dir(in.StopsPath), "calendar.json")
	if err := os.WriteFile(in.CalendarPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	in.DayType = "weekday"
	p, _, err := buildPlan(in)
	if err != nil {
		t.Fatal(err)
	}
	if p.Calendar == nil || len(p.Schedule) != 4 || p.Schedule[0].DayType != "weekday" || len(p.Trips) != 4 || p.Trips[0].DayType != "weekday" {
		t.Fatalf("calendar plan: calendar %v schedule %+v trips %d", p.Calendar, p.Schedule, len(p.Trips))
	}
	other, _, err := plan.Materialize(p, "2026-11-05")
	if err != nil || len(other.Trips) != 4 || other.Trips[0].TripID != "R-1/2026-11-05/F/0900" {
		t.Fatalf("materialized 05.11: %v %v", tripTimes(other), err)
	}
	in.ServiceDate = "2026-11-04"
	if _, _, err := buildPlan(in); !errors.Is(err, errInput) || !strings.Contains(err.Error(), "weekend") {
		t.Fatalf("exception date: %v", err)
	}
}

// TestBuildPlanValidationRoute02 - строки route-02 и stops-19: строка
// остановки с другим порядком осей - ошибка проверки с номером остановки,
// план не собирается; без проверки КП план без КП с временем собирается.
func TestBuildPlanValidationRoute02(t *testing.T) {
	in := writeInputs(t, testSchedule)
	broken := strings.Replace(testStopsCSV, "forward,1,B,56.0,38.01", "forward,1,B,38.01,56.0", 1)
	if err := os.WriteFile(in.StopsPath, []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err := buildPlan(in)
	if !errors.Is(err, errValidation) || !strings.Contains(err.Error(), plan.IssueStopAxesSwapped) || !strings.Contains(err.Error(), "остановка 2") {
		t.Fatalf("err = %v", err)
	}
	out := filepath.Join(t.TempDir(), "plan.json")
	if err := run(in, out); err == nil {
		t.Fatal("run must fail on validation errors")
	}
	if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
		t.Fatalf("plan with errors must not be written: %v", statErr)
	}
}

// TestBuildPlanTrimRoute05 - строка route-05: линия, которая продолжается
// после последней остановки, по умолчанию даёт только предупреждение;
// конец рейса задаётся по первому подходу к остановке только с
// -trim-past-last-stop.
func TestBuildPlanTrimRoute05(t *testing.T) {
	in := writeInputs(t, testSchedule)
	long := "LINESTRING (38.0 56.0, 38.01 56.0, 38.02 56.0, 38.025 56.0, 38.03 56.0, 38.025 56.0003, 38.02 56.0003)"
	if err := os.WriteFile(in.ForwardPath, []byte(long), 0o644); err != nil {
		t.Fatal(err)
	}
	p, warnings, err := buildPlan(in)
	if err != nil {
		t.Fatal(err)
	}
	fwd, _ := p.Pattern("R-1-F")
	if fwd.EndAlongM != nil {
		t.Fatalf("trimming must be off by default: %v", *fwd.EndAlongM)
	}
	found := false
	for _, is := range p.Issues {
		if is.Code == plan.IssueLinePastLastStop && is.PatternID == "R-1-F" && is.Severity == domain.IssueWarning {
			found = true
		}
	}
	if !found {
		t.Fatalf("no LINE_PAST_LAST_STOP warning: %v", warnings)
	}
	in.TrimPastLastStop = true
	p, warnings, err = buildPlan(in)
	if err != nil {
		t.Fatal(err)
	}
	fwd, _ = p.Pattern("R-1-F")
	if fwd.EndAlongM == nil || *fwd.EndAlongM < 1200 || *fwd.EndAlongM > 1300 || !strings.Contains(strings.Join(warnings, "\n"), "-trim-past-last-stop") {
		t.Fatalf("trimmed end %v, warnings %v", fwd.EndAlongM, warnings)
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
		{"bad trip id format", testSchedule, func(in *planInput) { in.TripIDs = "positional" }},
		{"calendar without day type", testSchedule, func(in *planInput) { in.CalendarPath = "c.json" }},
		{"bad service day start", testSchedule, func(in *planInput) { in.ServiceDayStart = "25:00" }},
		{"bad effective from", testSchedule, func(in *planInput) { in.EffectiveFrom = "tomorrow" }},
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
