package mlquality

import (
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"reflect"
	"slices"
	"sort"
	"testing"
	"time"

	"pgregory.net/rapid"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

var (
	testRef   = domain.LatLon{Lat: 55.75, Lon: 37.60}
	testStart = time.Date(2026, 11, 20, 6, 0, 0, 0, time.UTC)
	testPath  = [][2]float64{{0, 0}, {3000, 0}, {3000, 2000}, {5000, 2000}}
)

func testShape() []domain.LatLon {
	proj := geo.NewLocalProjection(testRef)
	out := make([]domain.LatLon, len(testPath))
	for i, p := range testPath {
		out[i] = proj.Inverse(p[0], p[1])
	}
	return out
}

func testScorer(t testing.TB) *Scorer {
	t.Helper()
	sc, err := NewScorer(loadTestModel(t), testShape())
	if err != nil {
		t.Fatal(err)
	}
	return sc
}

func alongPath(s float64) (x, y, heading float64) {
	for i := 0; i+1 < len(testPath); i++ {
		a, b := testPath[i], testPath[i+1]
		l := math.Hypot(b[0]-a[0], b[1]-a[1])
		if s <= l || i+2 == len(testPath) {
			f := math.Min(s/l, 1)
			return a[0] + f*(b[0]-a[0]), a[1] + f*(b[1]-a[1]), math.Mod(90-math.Atan2(b[1]-a[1], b[0]-a[0])*180/math.Pi+360, 360)
		}
		s -= l
	}
	return 0, 0, 0
}

type tripSpec struct {
	n          int
	seed       uint64
	outage     bool
	outageFrom int
	outageLen  int
	lateEvery  int
}

func drawSpec(rt *rapid.T) tripSpec {
	n := rapid.IntRange(8, 70).Draw(rt, "n")
	spec := tripSpec{n: n, seed: rapid.Uint64().Draw(rt, "seed"), outage: rapid.Bool().Draw(rt, "outage"), lateEvery: rapid.IntRange(0, 9).Draw(rt, "lateEvery")}
	spec.outageFrom = rapid.IntRange(1, n-2).Draw(rt, "outageFrom")
	spec.outageLen = rapid.IntRange(1, n-1-spec.outageFrom).Draw(rt, "outageLen")
	return spec
}

func genTrip(spec tripSpec) []domain.Observation {
	rng := rand.New(rand.NewPCG(spec.seed, 7))
	proj := geo.NewLocalProjection(testRef)
	obs := make([]domain.Observation, spec.n)
	et := testStart
	s := 0.0
	for i := range obs {
		if i > 0 {
			step := 5 + rng.IntN(26)
			et = et.Add(time.Duration(step) * time.Second)
			s += float64(step) * (8 + 4*rng.Float64())
		}
		x, y, heading := alongPath(s)
		x += rng.NormFloat64() * 4
		y += rng.NormFloat64() * 4
		if rng.Float64() < 0.08 {
			x += 300 + 3000*rng.Float64()
		}
		pos := proj.Inverse(x, y)
		o := domain.Observation{
			TenantID: "t1", SourceID: "src", DeviceID: "bus-1", EventID: fmt.Sprintf("e%04d", i),
			EventTime: et, ReceivedAt: et.Add(time.Duration(300+rng.IntN(2700)) * time.Millisecond), Pos: &pos,
		}
		switch r := rng.Float64(); {
		case r < 0.05:
			o.AddFlag(domain.FlagSpeedInvalid)
		case r < 0.08:
		default:
			v := 8 + 4*rng.Float64()
			o.SpeedMps = &v
		}
		c := math.Mod(heading+rng.NormFloat64()*3+360, 360)
		o.BearingDeg = &c
		obs[i] = o
	}
	if spec.lateEvery > 0 {
		for i := spec.lateEvery; i < len(obs); i += spec.lateEvery + 3 {
			obs[i].ReceivedAt = obs[i].ReceivedAt.Add(time.Duration(30+rng.IntN(200)) * time.Second)
		}
	}
	if spec.outage {
		cur := spec.outageFrom + spec.outageLen
		if cur < len(obs) {
			base := obs[cur].ReceivedAt
			for k := spec.outageFrom; k < cur; k++ {
				obs[k].ReceivedAt = base.Add(time.Duration(1+rng.IntN(3)) * time.Second)
			}
		}
	}
	return obs
}

func receivedTimes(obs []domain.Observation) []time.Time {
	var out []time.Time
	for _, o := range obs {
		out = append(out, o.ReceivedAt)
	}
	slices.SortFunc(out, func(a, b time.Time) int { return a.Compare(b) })
	return slices.CompactFunc(out, func(a, b time.Time) bool { return a.Equal(b) })
}

func sameScore(a, b Score) bool {
	return a.EventID == b.EventID && a.SourceID == b.SourceID && a.EventTime.Equal(b.EventTime) &&
		a.ReceivedAt.Equal(b.ReceivedAt) && a.DecidedAt.Equal(b.DecidedAt) &&
		math.Float64bits(a.Probability) == math.Float64bits(b.Probability) && sameRow(a.Features, b.Features)
}

func sameResult(a, b Result) bool {
	if a.Mode != b.Mode || len(a.Scores) != len(b.Scores) || !reflect.DeepEqual(a.Skipped, b.Skipped) {
		return false
	}
	for i := range a.Scores {
		if !sameScore(a.Scores[i], b.Scores[i]) {
			return false
		}
	}
	return true
}

func TestLiveIgnoresDataReceivedAfterAsOf(t *testing.T) {
	sc := testScorer(t)
	rapid.Check(t, func(rt *rapid.T) {
		obs := genTrip(drawSpec(rt))
		recv := receivedTimes(obs)
		asOf := recv[rapid.IntRange(0, len(recv)-1).Draw(rt, "asOfIndex")]
		if rapid.Bool().Draw(rt, "between") {
			asOf = asOf.Add(time.Duration(rapid.IntRange(1, 999).Draw(rt, "ms")) * time.Millisecond)
		}
		full := sc.Live(obs, asOf)
		var avail, mutated []domain.Observation
		rng := rand.New(rand.NewPCG(uint64(len(obs)), 3))
		for _, o := range obs {
			if !o.ReceivedAt.After(asOf) {
				avail = append(avail, o)
				mutated = append(mutated, o)
				continue
			}
			m := o
			pos := domain.LatLon{Lat: o.Pos.Lat + rng.Float64()*0.05, Lon: o.Pos.Lon - rng.Float64()*0.05}
			m.Pos = &pos
			m.EventTime = asOf.Add(-time.Duration(rng.IntN(3600)) * time.Second)
			mutated = append(mutated, m)
		}
		extra := obs[0]
		extra.EventID, extra.ReceivedAt, extra.EventTime = "late-extra", asOf.Add(time.Nanosecond), asOf.Add(-time.Second)
		mutated = append(mutated, extra)
		if got := sc.Live(avail, asOf); !sameResult(full, got) {
			rt.Fatalf("live result depends on observations received after as_of")
		}
		if got := sc.Live(mutated, asOf); !sameResult(full, got) {
			rt.Fatalf("live result changed when data received after as_of was replaced")
		}
		for _, s := range full.Scores {
			if s.ReceivedAt.After(asOf) || s.EventTime.After(asOf) || s.DecidedAt.After(asOf) {
				rt.Fatalf("score %s uses data after as_of", s.EventID)
			}
		}
	})
}

func TestLiveScoresAreFrozen(t *testing.T) {
	sc := testScorer(t)
	rapid.Check(t, func(rt *rapid.T) {
		obs := genTrip(drawSpec(rt))
		recv := receivedTimes(obs)
		i := rapid.IntRange(0, len(recv)-1).Draw(rt, "i")
		j := rapid.IntRange(i, len(recv)-1).Draw(rt, "j")
		early := sc.Live(obs, recv[i])
		late := map[string]Score{}
		for _, s := range sc.Live(obs, recv[j]).Scores {
			late[s.EventID] = s
		}
		for _, s := range early.Scores {
			if l, ok := late[s.EventID]; !ok || !sameScore(s, l) {
				rt.Fatalf("live score of %s was revised by later data", s.EventID)
			}
		}
	})
}

func asOfReference(t testing.TB, sc *Scorer, obs []domain.Observation, s Score) Row {
	var view []domain.Observation
	for i := range obs {
		o := &obs[i]
		if eligibility(o) == "" && !decisionTime(o).After(s.DecidedAt) && !o.EventTime.After(s.EventTime) {
			view = append(view, *o)
		}
	}
	sort.Slice(view, func(a, b int) bool { return canonicalLess(&view[a], &view[b]) })
	pts := make([]Point, len(view))
	for i := range view {
		pts[i] = sc.point(&view[i])
	}
	rows, err := Features(pts, sc.route)
	if err != nil {
		t.Fatal(err)
	}
	return rows[len(rows)-1]
}

func TestLiveMatchesNaiveAsOfReference(t *testing.T) {
	sc := testScorer(t)
	rapid.Check(t, func(rt *rapid.T) {
		obs := genTrip(drawSpec(rt))
		res := sc.Live(obs, testStart.Add(48*time.Hour))
		if len(res.Scores) != len(obs) {
			rt.Fatalf("scored %d of %d observations", len(res.Scores), len(obs))
		}
		for _, s := range res.Scores {
			if want := asOfReference(t, sc, obs, s); !sameRow(s.Features, want) {
				rt.Fatalf("live features of %s differ from the batch features over its as-of view", s.EventID)
			}
		}
	})
}

func TestStreamMatchesLive(t *testing.T) {
	sc := testScorer(t)
	rapid.Check(t, func(rt *rapid.T) {
		obs := genTrip(drawSpec(rt))
		order := slices.Clone(obs)
		slices.SortStableFunc(order, func(a, b domain.Observation) int { return a.ReceivedAt.Compare(b.ReceivedAt) })
		st := sc.NewStream()
		var got []Score
		for i := 0; i < len(order); {
			j := i
			for j < len(order) && order[j].ReceivedAt.Equal(order[i].ReceivedAt) {
				j++
			}
			st.Push(order[i:j]...)
			got = append(got, st.Advance(order[i].ReceivedAt)...)
			i = j
		}
		got = append(got, st.Advance(testStart.Add(48*time.Hour))...)
		want := sc.Live(obs, testStart.Add(48*time.Hour)).Scores
		if len(got) != len(want) {
			rt.Fatalf("stream scored %d, live %d", len(got), len(want))
		}
		for k := range got {
			if !sameScore(got[k], want[k]) {
				rt.Fatalf("stream score %d (%s) differs from live", k, got[k].EventID)
			}
		}
	})
}

func TestRetrospectiveIgnoresDeliveryOrder(t *testing.T) {
	sc := testScorer(t)
	rapid.Check(t, func(rt *rapid.T) {
		obs := genTrip(drawSpec(rt))
		perm := rapid.Permutation(obs).Draw(rt, "perm")
		for i := range perm {
			perm[i].ReceivedAt = perm[i].EventTime.Add(time.Duration(rapid.IntRange(0, 7200).Draw(rt, "delay")) * time.Second)
		}
		a, b := sc.Retrospective(obs), sc.Retrospective(perm)
		if len(a.Scores) != len(b.Scores) {
			rt.Fatalf("scored %d vs %d", len(a.Scores), len(b.Scores))
		}
		for i := range a.Scores {
			if a.Scores[i].EventID != b.Scores[i].EventID || a.Scores[i].Probability != b.Scores[i].Probability || !sameRow(a.Scores[i].Features, b.Scores[i].Features) {
				rt.Fatalf("retrospective score %s depends on delivery", a.Scores[i].EventID)
			}
		}
	})
}

func TestLiveEqualsRetrospectiveForInOrderDelivery(t *testing.T) {
	sc := testScorer(t)
	rapid.Check(t, func(rt *rapid.T) {
		spec := drawSpec(rt)
		spec.outage, spec.lateEvery = false, 0
		obs := genTrip(spec)
		live := sc.Live(obs, testStart.Add(48*time.Hour)).Scores
		retro := sc.Retrospective(obs).Scores
		if len(live) != len(retro) {
			rt.Fatalf("scored %d vs %d", len(live), len(retro))
		}
		for i := range live {
			if live[i].EventID != retro[i].EventID || math.Float64bits(live[i].Probability) != math.Float64bits(retro[i].Probability) || !sameRow(live[i].Features, retro[i].Features) {
				rt.Fatalf("in-order delivery: live and retrospective differ at %s", live[i].EventID)
			}
		}
	})
}

func reconnectTrip() []domain.Observation {
	proj := geo.NewLocalProjection(testRef)
	var obs []domain.Observation
	for k := 0; k <= 30; k++ {
		et := testStart.Add(time.Duration(10*k) * time.Second)
		pos := proj.Inverse(float64(100*k), 0)
		v, c := 10.0, 90.0
		o := domain.Observation{SourceID: "src", EventID: fmt.Sprintf("e%02d", k), EventTime: et, ReceivedAt: et.Add(500 * time.Millisecond), Pos: &pos, SpeedMps: &v, BearingDeg: &c}
		if k >= 10 && k <= 25 {
			o.ReceivedAt = testStart.Add(262 * time.Second)
		}
		obs = append(obs, o)
	}
	return obs
}

func TestReconnectCurrentFirstSeparatesLiveFromRetrospective(t *testing.T) {
	sc := testScorer(t)
	obs := reconnectTrip()
	byID := func(r Result) map[string]Score {
		out := map[string]Score{}
		for _, s := range r.Scores {
			out[s.EventID] = s
		}
		return out
	}
	before := byID(sc.Live(obs, testStart.Add(261*time.Second)))
	if _, ok := before["e12"]; ok || len(before) != 11 {
		t.Fatalf("as of 261 s only the 11 points received in time are scored, got %d", len(before))
	}
	live := byID(sc.Live(obs, testStart.Add(400*time.Second)))
	retro := byID(sc.Retrospective(obs))
	cur := live["e26"]
	if got := cur.Features[0]; got != 170 {
		t.Errorf("live dt_s of the current point = %v, want 170 (history not received yet)", got)
	}
	if got := retro["e26"].Features[0]; got != 10 {
		t.Errorf("retrospective dt_s of the current point = %v, want 10", got)
	}
	if !sameScore(cur, before["e26"]) {
		t.Error("live score of the current point must not change after the history arrives")
	}
	if got := live["e27"].Features[21]; got != 6 {
		t.Errorf("live n_60 of the next point = %v, want 6 (history arrived before it)", got)
	}
	for k := 10; k <= 25; k++ {
		id := fmt.Sprintf("e%02d", k)
		if !sameRow(live[id].Features, retro[id].Features) {
			t.Errorf("%s: a point of the history batch sees the whole batch prefix in both modes", id)
		}
		if want := testStart.Add(262 * time.Second); !live[id].DecidedAt.Equal(want) {
			t.Errorf("%s decided at %v, want %v", id, live[id].DecidedAt, want)
		}
	}
}

func TestEligibilityAndSkips(t *testing.T) {
	sc := testScorer(t)
	obs := reconnectTrip()[:12]
	for i := range obs {
		obs[i].ReceivedAt = obs[i].EventTime.Add(time.Second)
	}
	obs[1].Pos = nil
	obs[2].AddFlag(domain.FlagCoordInvalid)
	obs[3].EventTime = time.Time{}
	obs[3].AddFlag(domain.FlagTimeUnconfirmedTZ)
	obs[4].AddFlag(domain.FlagTimeFuture)
	obs[5].AddFlag(domain.FlagPositionSpike)
	obs[6].SpeedMps = nil
	obs[6].AddFlag(domain.FlagSpeedInvalid)
	obs[7].SpeedMps = nil
	dupID := obs[8]
	dupID.ReceivedAt = dupID.ReceivedAt.Add(time.Minute)
	dupTime := obs[9]
	dupTime.EventID = "z-same-time"
	obs = append(obs, dupID, dupTime)
	for _, res := range []Result{sc.Live(obs, testStart.Add(time.Hour)), sc.Retrospective(obs)} {
		want := map[string]int{SkipNoPosition: 2, SkipTimeInvalid: 2, SkipDuplicateID: 1, SkipDuplicateTime: 1}
		if !reflect.DeepEqual(res.Skipped, want) {
			t.Errorf("%s skipped %v, want %v", res.Mode, res.Skipped, want)
		}
		got := map[string]Score{}
		for _, s := range res.Scores {
			got[s.EventID] = s
		}
		if _, ok := got["e05"]; !ok {
			t.Errorf("%s: a POSITION_SPIKE point must still be scored", res.Mode)
		}
		if f := got["e06"].Features; f[9] != float32(invalidSpeedImputeMps) || f[10] != 1 || f[11] == f[11] {
			t.Errorf("%s: invalid speed without value: spd_meas %v, spd_invalid %v, log_ratio %v", res.Mode, f[9], f[10], f[11])
		}
		if f := got["e07"].Features; f[9] == f[9] || f[10] != 0 {
			t.Errorf("%s: missing speed must be NaN with spd_invalid 0: %v %v", res.Mode, f[9], f[10])
		}
		if _, ok := got["z-same-time"]; ok {
			t.Errorf("%s: the second observation with the same event time must be skipped", res.Mode)
		}
	}
}

func TestAdvisoryLeavesObservationsAndEvidenceUntouched(t *testing.T) {
	m := loadTestModel(t)
	adv, err := NewAdvisor(m, "test_half", []domain.RoutePattern{{PatternID: "p1", Shape: testShape()}})
	if err != nil {
		t.Fatal(err)
	}
	obs := genTrip(tripSpec{n: 40, seed: 11, outage: true, outageFrom: 10, outageLen: 12, lateEvery: 4})
	obs[3].AddFlag(domain.FlagPositionSpike)
	before := make([]domain.Observation, len(obs))
	usable := make([]bool, len(obs))
	for i, o := range obs {
		c := o
		p := *o.Pos
		c.Pos = &p
		c.Flags = slices.Clone(o.Flags)
		before[i] = c
		usable[i] = o.UsableForGeometry()
	}
	live, err := adv.Live("p1", obs, testStart.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	retro, err := adv.Retrospective("p1", obs)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(obs, before) {
		t.Fatal("advisory scoring modified the observations")
	}
	for i, o := range obs {
		if o.UsableForGeometry() != usable[i] {
			t.Fatalf("UsableForGeometry of %s changed", o.EventID)
		}
	}
	for _, a := range []Advisory{live, retro} {
		if a.ModelID != "go-test-seed7" || a.Threshold != 0.5 || a.OperatingPoint != "test_half" || len(a.Scores) != len(obs) {
			t.Fatalf("%s advisory header %+v", a.Mode, a)
		}
		var suspect []string
		for _, s := range a.Scores {
			if s.Probability >= 0.5 {
				suspect = append(suspect, s.EventID)
			}
		}
		if !slices.Equal(suspect, a.Suspect) && !(len(suspect) == 0 && len(a.Suspect) == 0) {
			t.Fatalf("%s suspect list %v, want %v", a.Mode, a.Suspect, suspect)
		}
	}
	if live.Mode != ModeLive || retro.Mode != ModeRetrospective || live.AsOf.IsZero() || !retro.AsOf.IsZero() {
		t.Fatal("advisory modes must be kept apart")
	}
	if _, err := adv.Live("unknown", obs, testStart); err == nil {
		t.Fatal("unknown pattern must fail")
	}
}

func TestAdvisorRejectsUnsafeOrUnknownOperatingPoint(t *testing.T) {
	m := loadTestModel(t)
	m.manifest.OperatingPoints = map[string]float64{"op2_max_f1": 0.8, "op1_best_rule_recall": 0.9997}
	patterns := []domain.RoutePattern{{PatternID: "p1", Shape: testShape()}}
	for _, op := range []string{"op2_max_f1", "op9"} {
		if _, err := NewAdvisor(m, op, patterns); !errors.Is(err, ErrOperatingPoint) {
			t.Errorf("%s: err = %v, want ErrOperatingPoint", op, err)
		}
	}
	if _, err := NewAdvisor(m, "op1_best_rule_recall", patterns); err != nil {
		t.Errorf("op1_best_rule_recall: %v", err)
	}
	if _, err := NewAdvisor(m, "op1_best_rule_recall", []domain.RoutePattern{{PatternID: "bad", Shape: testShape()[:1]}}); !errors.Is(err, ErrShortRoute) {
		t.Errorf("short shape: err = %v, want ErrShortRoute", err)
	}
}

func TestTrackerMatchesLiveAcrossCalls(t *testing.T) {
	adv, err := NewAdvisor(loadTestModel(t), "test_half", []domain.RoutePattern{{PatternID: "p1", Shape: testShape()}, {PatternID: "p2", Shape: testShape()}})
	if err != nil {
		t.Fatal(err)
	}
	tr := adv.NewTracker()
	rapid.Check(t, func(rt *rapid.T) {
		obs := genTrip(drawSpec(rt))
		tripID := fmt.Sprintf("trip-%d", rapid.IntRange(0, 1<<30).Draw(rt, "trip"))
		order := slices.Clone(obs)
		slices.SortStableFunc(order, func(a, b domain.Observation) int { return a.ReceivedAt.Compare(b.ReceivedAt) })
		var got []Score
		for i := 0; i < len(order); {
			j := i
			for j < len(order) && order[j].ReceivedAt.Equal(order[i].ReceivedAt) {
				j++
			}
			a, err := tr.Observe(tripID, "p1", order[i:j], order[i].ReceivedAt)
			if err != nil {
				rt.Fatal(err)
			}
			if a.Mode != ModeLive || !a.AsOf.Equal(order[i].ReceivedAt) {
				rt.Fatalf("advisory header %v %v", a.Mode, a.AsOf)
			}
			got = append(got, a.Scores...)
			i = j
		}
		want := adv.scorers["p1"].Live(obs, testStart.Add(48*time.Hour)).Scores
		if len(got) != len(want) {
			rt.Fatalf("tracker scored %d, live %d", len(got), len(want))
		}
		for k := range got {
			if !sameScore(got[k], want[k]) {
				rt.Fatalf("tracker score %d differs from live", k)
			}
		}
		if _, err := tr.Observe(tripID, "p2", nil, testStart); err == nil {
			rt.Fatal("a tracked trip must not change its pattern")
		}
		tr.Forget(tripID)
	})
	if tr.Tracked() != 0 {
		t.Fatalf("forgotten trips still tracked: %d", tr.Tracked())
	}
	if _, err := tr.Observe("x", "unknown", nil, testStart); err == nil {
		t.Fatal("unknown pattern must fail")
	}
}
