package qa

import (
	"testing"

	"transitlab/internal/sim"
)

func runSim(t *testing.T, sc sim.Scenario) *sim.Output {
	t.Helper()
	plan, err := sim.NewBuiltinPlan(sc.Builtin)
	if err != nil {
		t.Fatal(err)
	}
	out, err := sim.Run(sc, plan, sim.PlanSourceBuiltin)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func rowsOf(out *sim.Output) []sim.ObservedRow {
	rows := make([]sim.ObservedRow, len(out.Deliveries))
	for i, d := range out.Deliveries {
		rows[i] = d.Row
	}
	return rows
}

func TestShortDeviationBetweenSparsePointsIsUnobservable(t *testing.T) {
	sc := sim.DefaultScenario()
	sc.Builtin.Vehicles, sc.Builtin.RoundTrips = 4, 2
	sc.Emission.Mode, sc.Emission.FixedS = sim.EmissionFixed, 30
	sc.Injections = []sim.Injection{{Type: sim.InjectLateral, AtS: 120, DurationS: 16, DistanceM: 300}}
	out := runSim(t, sc)
	rep := Evaluate(out.Events, nil, ObservedTimes(rowsOf(out)), Config{})
	m := rep.Overall
	if m.Truth == 0 || m.Unobservable == 0 {
		t.Fatalf("expected unobservable deviations with 30 s sampling: %+v", m)
	}
	if m.FN != m.Observable || m.Observable+m.Unobservable != m.Truth {
		t.Fatalf("unobservable deviations counted as misses: %+v", m)
	}
	for _, o := range rep.Truths {
		if (o.PointsInside == 0) != (o.Observability == ObservableNone) {
			t.Errorf("outcome %+v", o)
		}
	}
}
