package qa

import (
	"math"
	"strings"
	"testing"
	"time"

	"transitlab/internal/sim"
)

func tp(sec int) *time.Time {
	t := at(sec)
	return &t
}

func TestTruthStatusBoundaries(t *testing.T) {
	cfg := DefaultStopConfig()
	planned := at(1000)
	cases := []struct {
		visit *time.Time
		plan  *time.Time
		want  string
	}{
		{nil, &planned, StopMissed},
		{tp(1000), nil, StopNoSchedule},
		{tp(400), &planned, StopOnTime},
		{tp(399), &planned, StopEarly},
		{tp(1900), &planned, StopOnTime},
		{tp(1901), &planned, StopLate},
	}
	for _, c := range cases {
		if got := TruthStatus(sim.TruthStop{VisitAt: c.visit, PlannedAt: c.plan}, cfg); got != c.want {
			t.Errorf("visit %v plan %v: %s, want %s", c.visit, c.plan, got, c.want)
		}
	}
	half := at(1900).Add(500 * time.Millisecond)
	if got := TruthStatus(sim.TruthStop{VisitAt: &half, PlannedAt: &planned}, cfg); got != StopLate {
		t.Errorf("900.5 s late: %s, want LATE without rounding", got)
	}
}

func TestEvaluateStops(t *testing.T) {
	truth := []sim.TruthStop{
		{TripID: "T1", Seq: 1, Origin: true, Checkpoint: true, PlannedAt: tp(0), VisitAt: tp(30)},
		{TripID: "T1", Seq: 2, PlannedAt: tp(600), VisitAt: tp(620)},
		{TripID: "T1", Seq: 3, Checkpoint: true, PlannedAt: tp(1200), VisitAt: tp(2200)},
		{TripID: "T1", Seq: 4, PlannedAt: tp(1800), MinDistanceM: 420},
		{TripID: "T1", Seq: 5, PlannedAt: tp(2400), VisitAt: tp(2500)},
		{TripID: "T2", Seq: 1, Origin: true, PlannedAt: tp(0), VisitAt: tp(10)},
	}
	dets := []StopDetection{
		{TripID: "T1", Seq: 1, Status: StopOnTime, ActualTime: tp(25)},
		{TripID: "T1", Seq: 2, Status: StopOnTime, ActualTime: tp(632)},
		{TripID: "T1", Seq: 3, Status: StopLate, ActualTime: tp(2210)},
		{TripID: "T1", Seq: 4, Status: StopOnTime, ActualTime: tp(1810)},
		{TripID: "T1", Seq: 5, Status: StopUnknown},
		{TripID: "T1", Seq: 2, Status: StopMissed},
		{TripID: "T9", Seq: 1, Status: StopOnTime, ActualTime: tp(1)},
	}
	rep := EvaluateStops(truth, dets, DefaultStopConfig())
	a := rep.All
	if a.Stops != 6 || a.WithRecord != 5 || a.Agree != 3 || a.Undecided != 1 {
		t.Fatalf("counts %+v", a)
	}
	if a.VisitTP != 3 || a.VisitFP != 1 || a.VisitFN != 0 || a.VisitTN != 0 {
		t.Errorf("visit counts %+v", a)
	}
	checks := map[string][2]float64{
		"status accuracy":  {val(a.StatusAccuracy), 3.0 / 5},
		"decided accuracy": {val(a.DecidedAccuracy), 3.0 / 4},
		"visit precision":  {val(a.VisitPrecision), 3.0 / 4},
		"visit recall":     {val(a.VisitRecall), 1},
		"timing n":         {float64(a.TimingN), 3},
		"timing mean":      {val(a.TimingMeanS), (-5 + 12 + 10) / 3.0},
		"timing mae":       {val(a.TimingMAES), (5 + 12 + 10) / 3.0},
		"timing p50":       {val(a.TimingP50AbsS), 10},
		"timing max":       {val(a.TimingMaxAbsS), 12},
	}
	for name, c := range checks {
		if math.Abs(c[0]-c[1]) > 1e-9 {
			t.Errorf("%s = %v, want %v", name, c[0], c[1])
		}
	}
	if c := rep.Checkpoints; c.Stops != 2 || c.Agree != 2 || val(c.StatusAccuracy) != 1 || c.TimingN != 2 {
		t.Errorf("checkpoints %+v", c)
	}
	if rep.Origins.Stops != 2 || rep.Arrivals.Stops != 4 || val(rep.Origins.TimingMeanS) != -5 {
		t.Errorf("origins %+v arrivals %+v", rep.Origins, rep.Arrivals)
	}
	if rep.Confusion[StopMissed][StopOnTime] != 1 || rep.Confusion[StopOnTime][StopNoRecord] != 1 || rep.Confusion[StopLate][StopLate] != 1 {
		t.Errorf("confusion %v", rep.Confusion)
	}
	if len(rep.Mismatches) != 3 || rep.Mismatches[0].Seq != 4 || rep.Mismatches[0].MinDistance != 420 {
		t.Errorf("mismatches %+v", rep.Mismatches)
	}
	empty := EvaluateStops(nil, nil, DefaultStopConfig())
	if empty.All.StatusAccuracy != nil || empty.All.TimingMAES != nil {
		t.Errorf("empty input should leave ratios undefined: %+v", empty.All)
	}
}

func TestParseStopVisits(t *testing.T) {
	stop := func(seq int, status, actual string) string {
		s := `{"seq":` + string(rune('0'+seq)) + `,"stop_id":"S` + string(rune('0'+seq)) + `","is_checkpoint":true,"status":"` + status + `"`
		if actual != "" {
			s += `,"actual_time":"` + actual + `"`
		}
		return s + `}`
	}
	doc := `{"policy":{"stops":[]},"verdicts":[{"trip_id":"T1","stops":[` + stop(1, "ON_TIME", "2026-11-28T06:00:30Z") + `,` + stop(2, "MISSED", "") + `]},` +
		`{"trip_id":"T2","stops":[` + stop(1, "UNKNOWN", "") + `,` + stop(1, "ON_TIME", "2026-11-28T06:00:00Z") + `]}],` +
		`"plan":{"patterns":[{"trip_id":"P","stops":[{"seq":1,"stop_id":"S1","pos":{"lat":1,"lon":2}}]}]}}`
	got, err := ParseStopVisits(strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("visits %+v", got)
	}
	if got[0].TripID != "T1" || got[0].Seq != 1 || got[0].Status != StopOnTime || !got[0].ActualTime.Equal(at(30)) || !got[0].Checkpoint || got[0].StopID != "S1" {
		t.Errorf("first visit %+v", got[0])
	}
	if got[1].Status != StopMissed || got[1].ActualTime != nil || got[2].TripID != "T2" || got[2].Status != StopUnknown {
		t.Errorf("visits %+v", got)
	}
	eval := `{"trips":[{"trip_id":"E1","stops":[` + stop(3, "LATE", "2026-11-28T07:00:00Z") + `]}]}`
	if got, err := ParseStopVisits(strings.NewReader(eval)); err != nil || len(got) != 1 || got[0].TripID != "E1" || got[0].Seq != 3 {
		t.Errorf("eval report: %+v %v", got, err)
	}
	if _, err := ParseStopVisits(strings.NewReader(`{"trip_id":"T","stops":[` + stop(1, "ON_TIME", "bad") + `]}`)); err == nil {
		t.Error("bad actual_time accepted")
	}
}
