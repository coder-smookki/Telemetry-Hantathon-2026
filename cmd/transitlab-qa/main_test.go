package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"transitlab/internal/domain"
	"transitlab/internal/qa"
	"transitlab/internal/sim"
)

func TestBaselineStopsAgreeWithTruth(t *testing.T) {
	sc := sim.DefaultScenario()
	sc.Builtin.Vehicles, sc.Builtin.RoundTrips = 3, 2
	plan, err := sim.NewBuiltinPlan(sc.Builtin)
	if err != nil {
		t.Fatal(err)
	}
	out, err := sim.Run(sc, plan, sim.PlanSourceBuiltin)
	if err != nil {
		t.Fatal(err)
	}
	rows := make([]sim.ObservedRow, len(out.Deliveries))
	for i, d := range out.Deliveries {
		rows[i] = d.Row
	}
	doc, err := detect(plan, rows, domain.DefaultPolicy("test", 100))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	visits, err := qa.ParseStopVisits(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	rep := qa.EvaluateStops(out.Stops, visits, qa.DefaultStopConfig())
	a := rep.All
	if a.Stops != 12*16 || a.WithRecord != a.Stops || a.Agree != a.Stops || a.VisitTP != a.Stops || a.TimingN != a.Stops {
		t.Fatalf("clean run stops %+v, mismatches %+v", a, rep.Mismatches)
	}
	if mae := *rep.Arrivals.TimingMAES; mae <= 0 || mae > 30 || *rep.Arrivals.TimingMeanS < 0 {
		t.Errorf("arrival timing %+v: radius entry is observed after the true entry, within one 5-30 s step", rep.Arrivals)
	}
	if *rep.Origins.TimingMeanS > 0 || *rep.Origins.TimingMaxAbsS > 30 {
		t.Errorf("origin timing %+v: the last point in the radius precedes the true departure", rep.Origins)
	}
}

func TestRunWritesDeviationAndStopReports(t *testing.T) {
	sc := sim.DefaultScenario()
	sc.Injections = []sim.Injection{{Type: sim.InjectLateral, AtS: 450, DurationS: 150, DistanceM: 220}}
	plan, err := sim.NewBuiltinPlan(sc.Builtin)
	if err != nil {
		t.Fatal(err)
	}
	out, err := sim.Run(sc, plan, sim.PlanSourceBuiltin)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := out.WriteDir(dir, true); err != nil {
		t.Fatal(err)
	}
	in := inputs{truth: filepath.Join(dir, sim.FileEvents), observed: filepath.Join(dir, sim.FileObserved), plan: filepath.Join(dir, sim.FilePlan),
		out: filepath.Join(dir, "qa.json"), detectedOut: filepath.Join(dir, "detected.json")}
	if err := run(in, 100, 15, false, qa.Config{ReportIoU: []float64{0.3, 0.5}, MinDurationS: 15}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(in.out)
	if err != nil {
		t.Fatal(err)
	}
	var rep report
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatal(err)
	}
	d := rep.Deviations
	if len(d.Thresholds) != 2 || d.Thresholds[1].MinIoU != 0.5 || d.Overall.TP != 8 || d.Overall.FP != 0 || d.CI95 == nil {
		t.Fatalf("deviation report %+v", d.ThresholdReport)
	}
	if rep.Stops == nil || rep.Stops.All.Stops != len(out.Stops) || rep.Stops.All.WithRecord != len(out.Stops) {
		t.Fatalf("stop report %+v", rep.Stops)
	}
	in.detected, in.plan, in.truthStops, in.out = in.detectedOut, "", "none", ""
	if err := run(in, 100, 15, false, qa.Config{}); err != nil {
		t.Fatalf("rerun on saved detections: %v", err)
	}
	if _, err := parseIoU("0.3,abc"); err == nil {
		t.Error("bad IoU list accepted")
	}
	if got, err := parseIoU(" 0.3, 0.5 ,"); err != nil || len(got) != 2 {
		t.Errorf("IoU list %v, %v", got, err)
	}
}

func TestBaselineDetectsLongDeviations(t *testing.T) {
	sc := sim.DefaultScenario()
	sc.Builtin.Vehicles, sc.Builtin.RoundTrips = 3, 2
	sc.Injections = []sim.Injection{
		{Type: sim.InjectLateral, AtS: 450, DurationS: 150, DistanceM: 220},
		{Type: sim.InjectSpike, AtS: 900, DistanceM: 900},
	}
	plan, err := sim.NewBuiltinPlan(sc.Builtin)
	if err != nil {
		t.Fatal(err)
	}
	out, err := sim.Run(sc, plan, sim.PlanSourceBuiltin)
	if err != nil {
		t.Fatal(err)
	}
	rows := make([]sim.ObservedRow, len(out.Deliveries))
	for i, d := range out.Deliveries {
		rows[i] = d.Row
	}
	doc, err := detect(plan, rows, domain.DefaultPolicy("test", 100))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	dets, err := qa.ParseDetections(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	rep := qa.Evaluate(out.Events, dets, qa.ObservedTimes(rows), qa.Config{MinDurationS: 15})
	m := rep.Overall
	if m.Truth != 12 || m.TP != 12 || m.FP != 0 || m.FN != 0 {
		t.Fatalf("baseline on long deviations: %+v, fp reasons %v", m, rep.FPByReason)
	}
}

func TestEngineReplayMatchesSortedReference(t *testing.T) {
	sc := sim.DefaultScenario()
	sc.Builtin.Vehicles, sc.Builtin.RoundTrips = 2, 1
	sc.Transport.DuplicateProb, sc.Transport.ResendBatchProb = 0.05, 0.5
	sc.Injections = []sim.Injection{
		{Type: sim.InjectOutage, TripID: "SYN-V1-01F", AtS: 300, DurationS: 2700},
		{Type: sim.InjectOutage, TripID: "SYN-V2-01F", AtS: 300, DurationS: 2700},
		{Type: sim.InjectLateral, TripID: "SYN-V2-01F", AtS: 500, DurationS: 120, DistanceM: 220},
	}
	plan, err := sim.NewBuiltinPlan(sc.Builtin)
	if err != nil {
		t.Fatal(err)
	}
	out, err := sim.Run(sc, plan, sim.PlanSourceBuiltin)
	if err != nil {
		t.Fatal(err)
	}
	rows := make([]sim.ObservedRow, len(out.Deliveries))
	for i, d := range out.Deliveries {
		rows[i] = d.Row
	}
	pol := domain.DefaultPolicy("test", 100)
	got, err := replay(plan, rows, pol, replayReceived)
	if err != nil {
		t.Fatal(err)
	}
	ref, err := replay(plan, rows, pol, replaySorted)
	if err != nil {
		t.Fatal(err)
	}
	if diffs := compareReplays(got, ref); len(diffs) > 0 || len(got.Verdicts) != 4 {
		t.Fatalf("replay differs from sorted reference: %v", diffs)
	}
	c := out.Manifest.Counts
	if got.Accepted != c.UniqueDelivered || got.Duplicate != c.Duplicates+c.Resent {
		t.Errorf("accepted %d duplicates %d, want %d and %d", got.Accepted, got.Duplicate, c.UniqueDelivered, c.Duplicates+c.Resent)
	}
	if got.FinalChanges == 0 {
		t.Errorf("late history did not revise a FINAL verdict: %v", got.History)
	}
	for _, v := range got.Verdicts {
		if v.TripID == "SYN-V2-01F" && offRouteCount(v) != 1 {
			t.Errorf("deviation in late history not detected: %+v", v.ReasonCodes)
		}
	}
}
