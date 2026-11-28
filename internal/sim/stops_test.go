package sim

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

func samplesByTrip(out *Output) map[string]map[time.Time]TruthSample {
	res := map[string]map[time.Time]TruthSample{}
	for _, s := range out.Truth {
		if s.TripID == "" {
			continue
		}
		if res[s.TripID] == nil {
			res[s.TripID] = map[time.Time]TruthSample{}
		}
		res[s.TripID][s.Time] = s
	}
	return res
}

func stopPositions(out *Output) map[string]map[int]domain.LatLon {
	pat := map[string]domain.RoutePattern{}
	for _, p := range out.Plan.Patterns {
		pat[p.PatternID] = p
	}
	res := map[string]map[int]domain.LatLon{}
	for _, tr := range out.Plan.Trips {
		res[tr.TripID] = map[int]domain.LatLon{}
		for _, st := range pat[tr.PatternID].Stops {
			res[tr.TripID][st.Seq] = st.Pos
		}
	}
	return res
}

func TestStopTruthRadiusRule(t *testing.T) {
	sc := DefaultScenario()
	sc.Builtin.Vehicles, sc.Builtin.RoundTrips = 1, 1
	out := mustRun(t, sc)
	samples, pos := samplesByTrip(out), stopPositions(out)
	r := sc.TruthStopRadiusM
	if len(out.Stops) != 32 || out.Manifest.Counts.TruthStops != 32 || out.Manifest.Counts.TruthStopVisits != 32 {
		t.Fatalf("stops %d, counts %+v, want 32 visited occurrences", len(out.Stops), out.Manifest.Counts)
	}
	prev := map[string]time.Time{}
	for _, st := range out.Stops {
		where := fmt.Sprintf("%s seq %d", st.TripID, st.Seq)
		if st.VisitAt == nil || st.PlannedAt == nil || !st.Served || st.ArrivalAt == nil || st.MinDistanceM > r {
			t.Fatalf("%s: %+v", where, st)
		}
		at := *st.VisitAt
		if !at.After(prev[st.TripID]) && !prev[st.TripID].IsZero() {
			t.Errorf("%s: visit %v not after the previous occurrence %v", where, at, prev[st.TripID])
		}
		prev[st.TripID] = at
		in := func(tm time.Time) (bool, bool) {
			s, ok := samples[st.TripID][tm]
			return ok && geo.DistanceM(s.Pos, pos[st.TripID][st.Seq]) <= r, ok
		}
		if inside, _ := in(at); !inside {
			t.Errorf("%s: truth position at the visit is outside the radius", where)
		}
		switch {
		case st.Origin:
			if inside, ok := in(at.Add(time.Second)); inside || !ok {
				t.Errorf("%s: origin visit is not the departure from the radius", where)
			}
		default:
			if inside, ok := in(at.Add(-time.Second)); inside && ok {
				t.Errorf("%s: visit is not the first entry into the radius", where)
			}
			if at.After(*st.ArrivalAt) {
				t.Errorf("%s: radius entry %v after the arrival %v", where, at, *st.ArrivalAt)
			}
		}
	}
}

func TestStopTruthSkippedAndBrokenDown(t *testing.T) {
	sc := DefaultScenario()
	sc.Builtin.Vehicles, sc.Builtin.RoundTrips = 1, 1
	sc.Injections = []Injection{
		{Type: InjectShortcut, TripID: "SYN-V1-01F", AtS: 300, LengthM: 1800},
		{Type: InjectBreakdown, TripID: "SYN-V1-01R", AtS: 300},
	}
	out := mustRun(t, sc)
	r := sc.TruthStopRadiusM
	unserved := map[string]int{}
	missed := map[string]int{}
	for _, st := range out.Stops {
		if !st.Served {
			unserved[st.TripID]++
		}
		if st.VisitAt == nil {
			missed[st.TripID]++
			if st.MinDistanceM <= r || st.Served {
				t.Errorf("%s seq %d missed by the radius rule but min distance %.1f, served %t", st.TripID, st.Seq, st.MinDistanceM, st.Served)
			}
		} else if st.MinDistanceM > r+1 {
			t.Errorf("%s seq %d visited with min distance %.1f", st.TripID, st.Seq, st.MinDistanceM)
		}
	}
	if unserved["SYN-V1-01F"] == 0 || missed["SYN-V1-01F"] == 0 {
		t.Errorf("shortcut: unserved %d, missed %d stops; want both above zero", unserved["SYN-V1-01F"], missed["SYN-V1-01F"])
	}
	if missed["SYN-V1-01F"] >= unserved["SYN-V1-01F"] {
		t.Errorf("shortcut: every skipped stop is missed (%d); the chord should pass within the radius of some", missed["SYN-V1-01F"])
	}
	if missed["SYN-V1-01R"] == 0 || missed["SYN-V1-01R"] > unserved["SYN-V1-01R"] {
		t.Errorf("breakdown: missed %d, unserved %d", missed["SYN-V1-01R"], unserved["SYN-V1-01R"])
	}
}

func fixedPhysics(sc *Scenario) {
	sc.Builtin.Vehicles, sc.Builtin.RoundTrips = 1, 1
	sc.Physics.CruiseMinKmh, sc.Physics.CruiseMaxKmh = 40, 40
	sc.Physics.SlowdownsPerTrip = 0
	sc.Physics.DwellMinS, sc.Physics.DwellMaxS = 20, 20
	sc.StartDelay = DelayRange{}
}

func tripDuration(t *testing.T, out *Output, id string) time.Duration {
	t.Helper()
	for _, ev := range out.Events {
		if ev.Type == TruthTrip && ev.TripID == id {
			return ev.End.Sub(ev.Start)
		}
	}
	t.Fatalf("no trip %s", id)
	return 0
}

func TestShortcutSavesTimeAtNormalSpeed(t *testing.T) {
	plain := DefaultScenario()
	fixedPhysics(&plain)
	cut := plain
	cut.Injections = []Injection{{Type: InjectShortcut, TripID: "SYN-V1-01F", AtS: 300, LengthM: 1800}}
	a, b := mustRun(t, plain), mustRun(t, cut)
	var ev TruthEvent
	for _, e := range b.Events {
		if e.Type == TruthShortcut && e.Deviation {
			ev = e
		}
	}
	var savedM float64
	for _, part := range strings.Split(ev.Notes, " ") {
		if v, ok := strings.CutPrefix(part, "saved_m="); ok {
			fmt.Sscanf(v, "%f", &savedM)
		}
	}
	_, list, _ := strings.Cut(ev.Notes, "skipped_stop_seq=[")
	list, _, _ = strings.Cut(list, "]")
	nSkipped := len(strings.Fields(list))
	if ev.Type == "" || savedM < 100 || nSkipped == 0 {
		t.Fatalf("shortcut truth %+v, saved %.0f m, skipped %d stops", ev, savedM, nSkipped)
	}
	cruise := 40 / 3.6
	want := time.Duration((savedM/cruise + float64(nSkipped*plain.Physics.DwellMinS) - 0.5) * float64(time.Second))
	got := tripDuration(t, a, "SYN-V1-01F") - tripDuration(t, b, "SYN-V1-01F")
	t.Logf("shortcut saved %.0f m and %v, lower bound %v", savedM, got, want)
	if got < want {
		t.Errorf("shortcut saved %v, want at least %v (%.0f m at cruise plus %d skipped dwells)", got, want, savedM, nSkipped)
	}
	var speeds []float64
	for i := 1; i < len(b.Truth); i++ {
		p, s := b.Truth[i-1], b.Truth[i]
		if s.TripID != "SYN-V1-01F" || s.Time.Before(ev.Start) || s.Time.After(ev.End) {
			continue
		}
		speeds = append(speeds, s.SpeedKmh)
		if s.State != StateDriving {
			t.Fatalf("state %s on the chord at %v", s.State, s.Time)
		}
		if moved, avg := geo.DistanceM(p.Pos, s.Pos), (p.SpeedKmh+s.SpeedKmh)/2/3.6; math.Abs(moved-avg) > 1 {
			t.Errorf("%v: moved %.2f m in 1 s at mean speed %.2f m/s", s.Time, moved, avg)
		}
	}
	sort.Float64s(speeds)
	if len(speeds) == 0 || math.Abs(speeds[len(speeds)/2]-40) > 0.01 {
		t.Errorf("median speed on the chord %v km/h, want the cruise speed 40", speeds)
	}
	ph := cut.Physics
	for i := 1; i < len(b.Truth); i++ {
		p, s := b.Truth[i-1], b.Truth[i]
		if s.SpeedKmh > ph.LimitKmh+1e-6 {
			t.Fatalf("%v speed %.2f km/h above the limit", s.Time, s.SpeedKmh)
		}
		if p.TripID == s.TripID && s.TripID != "" {
			if acc := (s.SpeedKmh - p.SpeedKmh) / 3.6; acc > ph.MaxAccelMps2+1e-6 || -acc > ph.MaxDecelMps2+1e-6 {
				t.Fatalf("%v acceleration %.3f m/s2 outside limits", s.Time, acc)
			}
		}
	}
}
