package main

import (
	"bytes"
	"encoding/json"
	"testing"

	"transitlab/internal/domain"
	"transitlab/internal/qa"
	"transitlab/internal/sim"
)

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
