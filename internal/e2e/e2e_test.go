package e2e

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
	"transitlab/internal/sim"
)

func standFor(t *testing.T, p domain.Plan, pol domain.Policy) *Stand {
	t.Helper()
	start := p.Trips[0].PlannedStart.Add(-time.Hour)
	st, err := NewStand(p, pol, NewManualClock(start), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	return st
}

func runScenario(t *testing.T, name string, p domain.Plan, pol domain.Policy) SimResult {
	t.Helper()
	st := standFor(t, p, pol)
	run, err := BuildScenario(name, p, 7, "sim")
	if err != nil {
		t.Fatal(err)
	}
	res, err := RunSim(context.Background(), st.Client(), run, pol, st.Before, st.AdvanceAt)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestScenariosBuiltinPlan(t *testing.T) {
	p, err := BuiltinPlan(2, 1)
	if err != nil {
		t.Fatal(err)
	}
	pol := domain.DefaultPolicy("e2e", 100)
	first := p.Trips[0].TripID
	for _, name := range ScenarioNames {
		t.Run(name, func(t *testing.T) {
			res := runScenario(t, name, p, pol)
			d := res.Delivery
			t.Logf("requests %d points %d accepted %d duplicates %d conflicts %d rejected %d; qa tp %d fp %d fn %d",
				d.Requests, d.Points, d.Accepted, d.Duplicates, d.Conflicts, d.Rejected, res.QA.TP, res.QA.FP, res.QA.FN)
			if d.Rejected != 0 || d.Conflicts != 0 || d.Accepted == 0 {
				t.Errorf("delivery = %+v, want accepted points without rejects or conflicts", d)
			}
			if len(res.ReferenceDiff) != 0 {
				t.Errorf("API decisions differ from the sorted reference for %v", res.ReferenceDiff)
			}
			if len(res.NonContiguous) != 0 {
				t.Errorf("revision numbers are not contiguous for %v", res.NonContiguous)
			}
			if len(res.ExpectedMismatch) != 0 {
				t.Errorf("results differ from truth for %v: %+v", res.ExpectedMismatch, res.Trips)
			}
			if res.QA.FP != 0 || res.QA.FN != 0 {
				t.Errorf("qa = %+v, want no false positives or misses", res.QA)
			}
			for _, l := range res.Trips {
				if l.Lifecycle != string(domain.LifecycleFinished) || l.Status != string(domain.StatusFinal) {
					t.Errorf("trip %s is %s/%s, want FINISHED/FINAL", l.TripID, l.Lifecycle, l.Status)
				}
			}
			line := lineOf(res.Trips, first)
			switch name {
			case ScenarioTwoDeviations:
				if line.Deviations != 2 || res.QA.TP != 2 {
					t.Errorf("trip %s deviations = %d, qa tp = %d, want 2 separate deviations", first, line.Deviations, res.QA.TP)
				}
			case ScenarioOutageBackfill:
				if d.Requests >= d.Points {
					t.Errorf("requests = %d, points = %d: history was not delivered in batches", d.Requests, d.Points)
				}
				if !lateRevision(res.Outcomes, first) {
					t.Errorf("trip %s has no revision caused by late data", first)
				}
			case ScenarioDuplicates:
				if d.Duplicates == 0 {
					t.Error("no duplicates were delivered")
				}
			}
		})
	}
}

func lineOf(lines []TripLine, id string) TripLine {
	for _, l := range lines {
		if l.TripID == id {
			return l
		}
	}
	return TripLine{}
}

func lateRevision(outcomes []TripOutcome, id string) bool {
	for _, o := range outcomes {
		if o.Summary.TripID != id {
			continue
		}
		for _, r := range o.Revisions {
			if strings.HasPrefix(r.ChangeReason, "late data") {
				return true
			}
		}
	}
	return false
}

func TestSplitCSV(t *testing.T) {
	raw := []byte("\"DeviceCode\",\"Longitude\"\n\"A\",1\n\"A\",2\n\n\"A\",3\r\n")
	cases := []struct {
		rows int
		want []string
	}{
		{1, []string{"\"DeviceCode\",\"Longitude\"\n\"A\",1\n", "\"DeviceCode\",\"Longitude\"\n\"A\",2\n", "\"DeviceCode\",\"Longitude\"\n\"A\",3\n"}},
		{2, []string{"\"DeviceCode\",\"Longitude\"\n\"A\",1\n\"A\",2\n", "\"DeviceCode\",\"Longitude\"\n\"A\",3\n"}},
		{10, []string{"\"DeviceCode\",\"Longitude\"\n\"A\",1\n\"A\",2\n\"A\",3\n"}},
	}
	for _, tc := range cases {
		parts, err := SplitCSV(raw, tc.rows)
		if err != nil {
			t.Fatal(err)
		}
		got := make([]string, len(parts))
		for i, p := range parts {
			got[i] = string(p)
		}
		if strings.Join(got, "|") != strings.Join(tc.want, "|") {
			t.Errorf("rows=%d: got %q, want %q", tc.rows, got, tc.want)
		}
	}
	if _, err := SplitCSV(nil, 5); err == nil {
		t.Error("empty CSV must fail")
	}
	if _, err := SplitCSV(raw, 0); err == nil {
		t.Error("zero rows must fail")
	}
}

func TestGroupBatches(t *testing.T) {
	at := time.Date(2026, 11, 28, 4, 0, 0, 0, time.UTC)
	pt := func(v string, seq int64) sim.DevicePoint {
		return sim.DevicePoint{VehicleID: v, Timestamp: at.Format(time.RFC3339), EventID: v + "-" + string(rune('a'+seq)), SourceSeq: seq}
	}
	ds := []sim.Delivery{
		{Row: sim.ObservedRow{DevicePoint: pt("V1", 1)}, ReceivedAt: at},
		{Row: sim.ObservedRow{DevicePoint: pt("V1", 2)}, ReceivedAt: at},
		{Row: sim.ObservedRow{DevicePoint: pt("V1", 3)}, ReceivedAt: at},
		{Row: sim.ObservedRow{DevicePoint: pt("V2", 1)}, ReceivedAt: at},
		{Row: sim.ObservedRow{DevicePoint: pt("V1", 4)}, ReceivedAt: at.Add(2 * time.Second)},
	}
	cases := []struct {
		max  int
		want []int
	}{
		{0, []int{3, 1, 1}},
		{2, []int{2, 1, 1, 1}},
	}
	for _, tc := range cases {
		got, err := FromDeliveries(ds, DefaultBatchWindow, tc.max)
		if err != nil {
			t.Fatal(err)
		}
		sizes := make([]int, len(got))
		for i, b := range got {
			sizes[i] = len(b.Points)
		}
		if len(sizes) != len(tc.want) {
			t.Fatalf("max=%d: sizes %v, want %v", tc.max, sizes, tc.want)
		}
		for i := range sizes {
			if sizes[i] != tc.want[i] {
				t.Fatalf("max=%d: sizes %v, want %v", tc.max, sizes, tc.want)
			}
		}
	}
	var arr []map[string]any
	if err := json.Unmarshal(Batch{Points: [][]byte{[]byte(`{"a":1}`), []byte(`{"a":2}`)}}.Body(), &arr); err != nil || len(arr) != 2 {
		t.Fatalf("body = %v (%v)", arr, err)
	}
	rows := []sim.ObservedRow{{DevicePoint: pt("V1", 1), ReceivedAt: "2026-11-28T04:00:00.250Z"}, {DevicePoint: pt("V1", 2), ReceivedAt: "bad"}}
	if _, err := FromObserved(rows, DefaultBatchWindow, 0); err == nil {
		t.Fatal("bad received_at must fail")
	}
	sorted := SortedByEventTime(append(ds, ds[0]))
	if len(sorted) != 5 {
		t.Fatalf("sorted = %d points, want 5 unique", len(sorted))
	}
}

func TestTripIDWithSlash(t *testing.T) {
	p, err := BuiltinPlan(1, 1)
	if err != nil {
		t.Fatal(err)
	}
	for i := range p.Trips {
		p.Trips[i].TripID = "R-1/2026-11-28/" + p.Trips[i].TripID
	}
	pol := domain.DefaultPolicy("e2e", 100)
	st := standFor(t, p, pol)
	ctx := context.Background()
	st.Clock.Set(FinishAfter(p, pol))
	if _, err := st.Client().Advance(ctx, time.Time{}); err != nil {
		t.Fatal(err)
	}
	id := p.Trips[0].TripID
	view, err := st.Client().Trip(ctx, id)
	if err != nil {
		t.Fatalf("trip %q: %v", id, err)
	}
	if view.TripID != id || view.Result != domain.TriFail {
		t.Fatalf("view = %s %s, want %s FAIL (no data, finished)", view.TripID, view.Result, id)
	}
	revs, err := st.Client().Revisions(ctx, id)
	if err != nil || len(revs) != 1 {
		t.Fatalf("revisions = %d (%v)", len(revs), err)
	}
	if _, err := st.Client().Trip(ctx, "R-1/unknown"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown trip err = %v, want ErrNotFound", err)
	}
	viewer := NewClient(st.Server.URL, StandViewerKey)
	var se *StatusError
	if _, err := viewer.Advance(ctx, time.Time{}); !errors.As(err, &se) || se.Status != 403 {
		t.Fatalf("viewer advance err = %v, want 403", err)
	}
}

func TestCompareEval(t *testing.T) {
	at := time.Date(2026, 11, 24, 4, 10, 0, 0, time.UTC)
	dev := domain.Event{Type: domain.EventOffRoute, Confirmed: true,
		Start: domain.TimeBound{Earliest: at, Latest: at.Add(5 * time.Second)},
		End:   domain.TimeBound{Earliest: at.Add(60 * time.Second), Latest: at.Add(65 * time.Second)}}
	visit := domain.StopVisit{Seq: 1, Status: domain.VisitOnTime, ActualTime: &at}
	base := domain.Verdict{TripID: "T1", Result: domain.TriFail, ReasonCodes: []string{"OFF_ROUTE"},
		A: domain.Criterion{State: domain.TriPass}, B: domain.Criterion{State: domain.TriPass}, C: domain.Criterion{State: domain.TriFail},
		Combined: domain.TriPass, Stops: []domain.StopVisit{visit}, Violations: []domain.Event{dev}}
	var et EvalTrip
	et.TripID, et.Result, et.Reasons = "T1", domain.TriFail, []string{"OFF_ROUTE", "OFF_ROUTE"}
	et.A.State, et.B.State, et.Combined = domain.TriPass, domain.TriPass, domain.TriPass
	et.Trace.Trace, et.Trace.Deviations, et.Stops = domain.TriFail, []domain.Event{dev}, []domain.StopVisit{visit}
	shifted := dev
	shifted.End.Latest = dev.End.Latest.Add(2 * time.Second)
	later := at.Add(time.Minute)
	cases := []struct {
		name   string
		mutate func(*domain.Verdict)
		want   string
	}{
		{"equal", func(*domain.Verdict) {}, ""},
		{"result and b", func(v *domain.Verdict) { v.Result, v.B.State = domain.TriPass, domain.TriUnknown }, "result,b"},
		{"reasons", func(v *domain.Verdict) { v.ReasonCodes = []string{"OFF_ROUTE", "INSUFFICIENT_EVIDENCE"} }, "reasons"},
		{"deviation count", func(v *domain.Verdict) { v.Violations = nil }, "deviations"},
		{"deviation bounds", func(v *domain.Verdict) { v.Violations = []domain.Event{shifted} }, "deviation_bounds"},
		{"stop time", func(v *domain.Verdict) {
			v.Stops = []domain.StopVisit{{Seq: 1, Status: domain.VisitOnTime, ActualTime: &later}}
		}, "stops"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := base
			tc.mutate(&v)
			got := CompareEval(EvalReport{Trips: []EvalTrip{et}}, map[string]domain.Verdict{"T1": v})
			if len(got) != 1 || strings.Join(got[0].Diff, ",") != tc.want || got[0].Equal != (tc.want == "") {
				t.Fatalf("comparison = %+v, want diff %q", got, tc.want)
			}
		})
	}
	missing := CompareEval(EvalReport{Trips: []EvalTrip{et}}, nil)
	if len(missing) != 1 || missing[0].Equal || strings.Join(missing[0].Diff, ",") != "missing" {
		t.Fatalf("missing trip comparison = %+v", missing)
	}
	if diff := SameDecisions(map[string]domain.Verdict{"T1": base}, map[string]domain.Verdict{"T1": base, "T2": base}); strings.Join(diff, ",") != "T2" {
		t.Fatalf("SameDecisions diff = %v, want [T2]", diff)
	}
	gap := []TripOutcome{{Summary: ports.TripSummary{TripID: "T1"}, Revisions: []RevisionBrief{{Revision: 1}, {Revision: 3}}}}
	if bad := RevisionsContiguous(gap); strings.Join(bad, ",") != "T1" {
		t.Fatalf("RevisionsContiguous = %v, want [T1]", bad)
	}
}

// TestRecentPlanInAutoWindow проверяет план сквозной проверки относительно
// текущего момента (решение заказчика 2): все рейсы завершены по плану с
// допуском, относятся к одной дате обслуживания, и момент запуска лежит в
// окне автоматического пересчёта каждого рейса, в том числе когда план
// пересекает полночь UTC.
func TestRecentPlanInAutoWindow(t *testing.T) {
	cfg := sim.DefaultScenario().Builtin
	cfg.Vehicles, cfg.RoundTrips = 4, 2
	pol := domain.DefaultPolicy("e2e", 100)
	for _, now := range []time.Time{
		time.Date(2026, 12, 3, 14, 7, 31, 0, time.UTC),
		time.Date(2026, 12, 4, 1, 30, 0, 0, time.UTC),
		time.Date(2026, 12, 4, 23, 59, 0, 0, time.UTC),
	} {
		p, err := RecentPlan(cfg, now, pol.FinalizeGraceS)
		if err != nil {
			t.Fatal(err)
		}
		loc := time.UTC
		for _, tr := range p.Trips {
			if !tr.PlannedEnd.Add(time.Duration(pol.FinalizeGraceS) * time.Second).Before(now) {
				t.Fatalf("now %v: trip %s ends at %v, not finished by plan", now, tr.TripID, tr.PlannedEnd)
			}
			if tr.ServiceDate != p.ServiceDate || domain.ServiceDateOf(tr.PlannedStart, loc, p.ServiceDayStartS) != p.ServiceDate {
				t.Fatalf("now %v: trip %s date %s, plan %s, by service day %s", now, tr.TripID, tr.ServiceDate, p.ServiceDate,
					domain.ServiceDateOf(tr.PlannedStart, loc, p.ServiceDayStartS))
			}
			w, err := domain.NewRecomputeWindow(tr.ServiceDate, loc, p.ServiceDayStartS, tr.PlannedEnd, pol.FinalizeGraceS, pol.CorrectionHorizonDays)
			if err != nil || w.Stage(now.Add(10*time.Minute)) != domain.RecomputeAuto {
				t.Fatalf("now %v: trip %s window %+v (%v), want AUTO for the run", now, tr.TripID, w, err)
			}
		}
	}
}
