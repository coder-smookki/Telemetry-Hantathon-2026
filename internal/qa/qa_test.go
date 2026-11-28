package qa

import (
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"transitlab/internal/sim"
)

var base = time.Date(2026, 11, 28, 6, 0, 0, 0, time.UTC)

func at(sec int) time.Time { return base.Add(time.Duration(sec) * time.Second) }

func trip(id, vehicle string) sim.TruthEvent {
	return sim.TruthEvent{ID: id + "/trip", Type: sim.TruthTrip, VehicleID: vehicle, TripID: id, Start: at(0), End: at(3600)}
}

func dev(id, tripID string, from, to int, maxD float64) sim.TruthEvent {
	return sim.TruthEvent{ID: id, Type: sim.TruthLateral, VehicleID: "V1", TripID: tripID, Start: at(from), End: at(to), MaxDistanceM: maxD, Deviation: true}
}

func det(id, tripID string, s0, s1, e0, e1 int, maxD float64) Detection {
	return Detection{ID: id, TripID: tripID, StartEarliest: at(s0), StartLatest: at(s1), EndEarliest: at(e0), EndLatest: at(e1), MaxDistanceM: maxD}
}

func every(step, from, to int) []time.Time {
	var ts []time.Time
	for s := from; s <= to; s += step {
		ts = append(ts, at(s))
	}
	return ts
}

func val(p *float64) float64 {
	if p == nil {
		return math.NaN()
	}
	return *p
}

func outcome(t *testing.T, rep Report, id string) TruthOutcome {
	t.Helper()
	for _, o := range rep.Truths {
		if o.TruthID == id {
			return o
		}
	}
	t.Fatalf("no outcome for truth %s in %+v", id, rep.Truths)
	return TruthOutcome{}
}

func TestOneToOneMatching(t *testing.T) {
	obs := map[string][]time.Time{"V1": every(10, 0, 3600)}
	tests := []struct {
		name                  string
		truth                 []sim.TruthEvent
		dets                  []Detection
		tp, fp, fn, split, mg int
	}{
		{"exact", []sim.TruthEvent{dev("a", "T1", 100, 200, 150)}, []Detection{det("d1", "T1", 95, 105, 195, 205, 140)}, 1, 0, 0, 0, 0},
		{"split detection", []sim.TruthEvent{dev("a", "T1", 100, 300, 150)},
			[]Detection{det("d1", "T1", 95, 105, 175, 185, 150), det("d2", "T1", 215, 225, 295, 305, 150)}, 1, 1, 0, 1, 0},
		{"merged detection", []sim.TruthEvent{dev("a", "T1", 100, 160, 150), dev("b", "T1", 180, 260, 150)},
			[]Detection{det("d1", "T1", 95, 105, 255, 265, 150)}, 1, 0, 1, 0, 1},
		{"other trip", []sim.TruthEvent{dev("a", "T1", 100, 200, 150)}, []Detection{det("d1", "T2", 95, 105, 195, 205, 150)}, 0, 1, 1, 0, 0},
		{"no overlap", []sim.TruthEvent{dev("a", "T1", 100, 200, 150)}, []Detection{det("d1", "T1", 395, 405, 495, 505, 150)}, 0, 1, 1, 0, 0},
		{"duplicate detections, one truth", []sim.TruthEvent{dev("a", "T1", 100, 200, 150)},
			[]Detection{det("d1", "T1", 95, 105, 195, 205, 150), det("d2", "T1", 95, 105, 195, 205, 150)}, 1, 1, 0, 1, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			truth := append([]sim.TruthEvent{trip("T1", "V1"), trip("T2", "V1")}, tc.truth...)
			rep := Evaluate(truth, tc.dets, obs, Config{})
			m := rep.Overall
			if m.TP != tc.tp || m.FP != tc.fp || m.FN != tc.fn || rep.SplitDetections != tc.split || rep.MergedTruths != tc.mg {
				t.Fatalf("tp/fp/fn/split/merged = %d/%d/%d/%d/%d, want %d/%d/%d/%d/%d",
					m.TP, m.FP, m.FN, rep.SplitDetections, rep.MergedTruths, tc.tp, tc.fp, tc.fn, tc.split, tc.mg)
			}
			truthUsed, detUsed := map[string]bool{}, map[string]bool{}
			for _, mt := range rep.Matches {
				if truthUsed[mt.TruthID] || detUsed[mt.DetectionID] {
					t.Fatalf("pair reuses an event: %+v", rep.Matches)
				}
				truthUsed[mt.TruthID], detUsed[mt.DetectionID] = true, true
			}
		})
	}
}

func TestMatchingPrefersHigherIoU(t *testing.T) {
	obs := map[string][]time.Time{"V1": every(5, 0, 3600)}
	truth := []sim.TruthEvent{trip("T1", "V1"), dev("a", "T1", 100, 200, 150)}
	dets := []Detection{det("loose", "T1", 50, 60, 150, 160, 150), det("tight", "T1", 98, 102, 198, 202, 150)}
	rep := Evaluate(truth, dets, obs, Config{})
	if len(rep.Matches) != 1 || rep.Matches[0].DetectionID != "tight" {
		t.Fatalf("matches %+v, want the tight detection", rep.Matches)
	}
	if rep.FalsePositives[0].Reason != FPSplit {
		t.Errorf("loose detection reason %s, want %s", rep.FalsePositives[0].Reason, FPSplit)
	}
}

func TestMatchingMaximisesCardinalityOverGreedy(t *testing.T) {
	obs := map[string][]time.Time{"V1": every(5, 0, 3600)}
	truth := []sim.TruthEvent{trip("T1", "V1"), dev("a", "T1", 100, 199, 200), dev("b", "T1", 150, 229, 200)}
	dets := []Detection{det("x", "T1", 105, 105, 200, 200, 200), det("y", "T1", 80, 80, 160, 160, 200)}
	rep := Evaluate(truth, dets, obs, Config{})
	got := map[string]string{}
	for _, mt := range rep.Matches {
		got[mt.TruthID] = mt.DetectionID
	}
	if rep.Overall.TP != 2 || rep.Overall.FP != 0 || rep.Overall.FN != 0 || got["a"] != "y" || got["b"] != "x" {
		t.Fatalf("matches %v, metrics %+v; greedy by IoU would pair a-x and leave b and y unmatched", got, rep.Overall)
	}
}

func bruteForce(iou [][]float64, tau float64) (int, int64) {
	bestN, bestW := 0, int64(0)
	var walk func(i int, used []bool, n int, w int64)
	walk = func(i int, used []bool, n int, w int64) {
		if i == len(iou) {
			if n > bestN || (n == bestN && w > bestW) {
				bestN, bestW = n, w
			}
			return
		}
		walk(i+1, used, n, w)
		for j, v := range iou[i] {
			if used[j] || v < tau || v <= 0 {
				continue
			}
			used[j] = true
			walk(i+1, used, n+1, w+int64(math.Round(v*iouScale)))
			used[j] = false
		}
	}
	if len(iou) > 0 {
		walk(0, make([]bool, len(iou[0])), 0, 0)
	}
	return bestN, bestW
}

func TestMatchPairsAgainstBruteForce(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		n, m := rapid.IntRange(1, 5).Draw(rt, "n"), rapid.IntRange(1, 5).Draw(rt, "m")
		tau := rapid.SampledFrom([]float64{0.3, 0.5}).Draw(rt, "tau")
		mat := make([][]float64, n)
		for i := range mat {
			mat[i] = make([]float64, m)
			for j := range mat[i] {
				if rapid.Bool().Draw(rt, "edge") {
					mat[i][j] = float64(rapid.IntRange(0, 100).Draw(rt, "iou")) / 100
				}
			}
		}
		got := matchPairs(mat, tau)
		used := map[int]bool{}
		count, weight := 0, int64(0)
		for i, j := range got {
			if j < 0 {
				continue
			}
			if used[j] || mat[i][j] < tau || mat[i][j] <= 0 {
				rt.Fatalf("row %d got column %d (iou %.2f, used %v)", i, j, mat[i][j], used[j])
			}
			used[j] = true
			count++
			weight += int64(math.Round(mat[i][j] * iouScale))
		}
		wantN, wantW := bruteForce(mat, tau)
		if count != wantN || weight != wantW {
			rt.Fatalf("matrix %v tau %.1f: got %d pairs weight %d, optimum %d pairs weight %d", mat, tau, count, weight, wantN, wantW)
		}
	})
}

func TestEvaluateIndependentOfInputOrder(t *testing.T) {
	obs := map[string][]time.Time{"V1": every(7, 0, 3600)}
	truth := []sim.TruthEvent{trip("T1", "V1"), trip("T2", "V1"), dev("a", "T1", 100, 199, 200), dev("b", "T1", 150, 229, 200),
		dev("c", "T2", 500, 620, 180), dev("d", "T2", 640, 700, 160)}
	dets := []Detection{det("x", "T1", 105, 105, 200, 200, 200), det("y", "T1", 80, 80, 160, 160, 200), det("z", "T2", 490, 510, 690, 710, 170),
		det("w", "T2", 495, 505, 615, 625, 175)}
	want := Evaluate(truth, dets, obs, Config{})
	revT := make([]sim.TruthEvent, len(truth))
	for i := range truth {
		revT[i] = truth[len(truth)-1-i]
	}
	revD := make([]Detection, len(dets))
	for i := range dets {
		revD[i] = dets[len(dets)-1-i]
	}
	got := Evaluate(revT, revD, obs, Config{})
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("report depends on input order:\n%+v\n%+v", want.Matches, got.Matches)
	}
}

func TestThresholdSummaries(t *testing.T) {
	obs := map[string][]time.Time{"V1": every(5, 0, 3600)}
	truth := []sim.TruthEvent{trip("T1", "V1"), dev("a", "T1", 100, 199, 200)}
	dets := []Detection{det("d", "T1", 140, 140, 240, 240, 200)}
	rep := Evaluate(truth, dets, obs, Config{})
	if len(rep.Thresholds) != 2 || rep.Thresholds[0].MinIoU != DefaultMinIoU || rep.Thresholds[1].MinIoU != StrictMinIoU {
		t.Fatalf("thresholds %+v, want 0.3 then 0.5", rep.Thresholds)
	}
	if rep.MinIoU != DefaultMinIoU || rep.Overall.TP != 1 || len(rep.Matches) != 1 || math.Abs(rep.Matches[0].IoU-60.0/140) > 1e-9 {
		t.Fatalf("primary threshold %+v matches %+v", rep.Overall, rep.Matches)
	}
	strict := rep.Thresholds[1].Overall
	if strict.TP != 0 || strict.FP != 1 || strict.FN != 1 {
		t.Errorf("IoU %.3f must not match at 0.5: %+v", 60.0/140, strict)
	}
	custom := Evaluate(truth, dets, obs, Config{MinIoU: 0.5, ReportIoU: []float64{0.1, 0.5, 0.3}})
	var got []float64
	for _, th := range custom.Thresholds {
		got = append(got, th.MinIoU)
	}
	if !reflect.DeepEqual(got, []float64{0.5, 0.1, 0.3}) || custom.Overall.TP != 0 {
		t.Errorf("custom thresholds %v, primary %+v", got, custom.Overall)
	}
}

func TestUnobservableIsNotAMiss(t *testing.T) {
	obs := map[string][]time.Time{"V1": every(30, 0, 3600)}
	truth := []sim.TruthEvent{trip("T1", "V1"), dev("short", "T1", 101, 111, 120), dev("long", "T1", 300, 420, 150)}
	rep := Evaluate(truth, nil, obs, Config{})
	m := rep.Overall
	if m.Truth != 2 || m.Unobservable != 1 || m.Observable != 1 || m.FN != 1 {
		t.Fatalf("metrics %+v", m)
	}
	if o := outcome(t, rep, "short"); o.Observability != ObservableNone || o.PointsInside != 0 {
		t.Errorf("short deviation outcome %+v", o)
	}
	if val(m.Recall) != 0 {
		t.Errorf("recall %v, want 0 over the observable deviation", val(m.Recall))
	}
	rep = Evaluate(truth, []Detection{det("d", "T1", 90, 100, 120, 130, 120)}, obs, Config{})
	if rep.Overall.TP != 0 || rep.FalsePositives[0].Reason != FPUnobservable {
		t.Errorf("detection on an unobservable truth: tp %d reason %v", rep.Overall.TP, rep.FalsePositives)
	}
}

func TestMetricsAndErrors(t *testing.T) {
	obs := map[string][]time.Time{"V1": every(10, 0, 3600)}
	truth := []sim.TruthEvent{trip("T1", "V1"), trip("T2", "V1"), trip("T3", "V1"), trip("T4", "V1"),
		dev("a", "T1", 100, 200, 150), dev("b", "T2", 100, 200, 150), dev("c", "T3", 100, 200, 150),
		{ID: "drift", Type: sim.TruthDrift, VehicleID: "V1", TripID: "T4", Start: at(1000), End: at(1600), MaxDistanceM: 300}}
	dets := []Detection{
		det("d1", "T1", 100, 110, 190, 200, 160),
		det("d2", "T2", 80, 100, 200, 220, 130),
		det("fp", "T4", 1200, 1210, 1500, 1510, 250),
	}
	rep := Evaluate(truth, dets, obs, Config{})
	m := rep.Overall
	if m.TP != 2 || m.FP != 1 || m.FN != 1 {
		t.Fatalf("tp/fp/fn %d/%d/%d", m.TP, m.FP, m.FN)
	}
	checks := map[string][2]float64{
		"precision":    {val(m.Precision), 2.0 / 3},
		"recall":       {val(m.Recall), 2.0 / 3},
		"f1":           {val(m.F1), 2.0 / 3},
		"fp/100":       {val(rep.FPPer100Trips), 25},
		"trips w/ fp":  {float64(rep.TripsWithFP), 1},
		"fp share":     {val(rep.TripsWithFPShare), 0.25},
		"start mae":    {val(m.StartMAES), 7.5},
		"end mae":      {val(m.EndMAES), 7.5},
		"duration mae": {val(m.DurationMAES), 15},
		"distance ae":  {val(m.MaxDistMAEM), 15},
	}
	for name, c := range checks {
		if math.Abs(c[0]-c[1]) > 1e-9 {
			t.Errorf("%s = %v, want %v", name, c[0], c[1])
		}
	}
	if rep.FPByReason[FPDrift] != 1 {
		t.Errorf("fp reasons %v, want one GPS_DRIFT", rep.FPByReason)
	}
	if got := Evaluate(truth, dets, obs, Config{Trips: 10}); val(got.FPPer100Trips) != 10 {
		t.Errorf("fp per 100 trips with override %v", val(got.FPPer100Trips))
	}
}

func TestBootstrapByTrips(t *testing.T) {
	obs := map[string][]time.Time{"V1": every(10, 0, 3600)}
	truth := []sim.TruthEvent{trip("T1", "V1"), trip("T2", "V1"), trip("T3", "V1"), trip("T4", "V1"),
		dev("a", "T1", 100, 200, 150), dev("b", "T2", 100, 200, 150), dev("c", "T3", 100, 200, 150)}
	dets := []Detection{det("d1", "T1", 100, 110, 190, 200, 160), det("d2", "T2", 80, 100, 200, 220, 130), det("fp", "T4", 1200, 1210, 1500, 1510, 250)}
	a := Evaluate(truth, dets, obs, Config{})
	b := Evaluate(truth, dets, obs, Config{})
	ci := a.CI95
	if ci == nil || ci.Reps != BootstrapReps || ci.Seed != BootstrapSeed || ci.Precision == nil || ci.Recall == nil || ci.F1 == nil {
		t.Fatalf("bootstrap %+v", ci)
	}
	if !reflect.DeepEqual(a.CI95, b.CI95) {
		t.Errorf("bootstrap is not reproducible: %+v vs %+v", a.CI95, b.CI95)
	}
	for name, iv := range map[string]*[2]float64{"precision": ci.Precision, "recall": ci.Recall, "f1": ci.F1} {
		if iv[0] > 2.0/3 || iv[1] < 2.0/3 || iv[0] < 0 || iv[1] > 1 {
			t.Errorf("%s interval %v does not contain the point estimate 2/3", name, *iv)
		}
	}
	if Evaluate(nil, nil, nil, Config{}).CI95 != nil {
		t.Error("bootstrap without trips should be absent")
	}
}

func TestEmptyInputsUndefinedRatios(t *testing.T) {
	rep := Evaluate(nil, nil, nil, Config{})
	if rep.Overall.Precision != nil || rep.Overall.Recall != nil || rep.Overall.F1 != nil || rep.FPPer100Trips != nil {
		t.Errorf("ratios on empty input should be undefined: %+v", rep.Overall)
	}
}

func TestBins(t *testing.T) {
	intervals := []struct {
		mean float64
		want string
	}{{-1, "no_data"}, {1, "1-4"}, {4.4, "1-4"}, {5, "5-10"}, {10.4, "5-10"}, {10.6, "11-20"}, {20, "11-20"}, {21, "21-30"}, {30, "21-30"}, {31, ">30"}}
	for _, c := range intervals {
		if got := intervalBin(c.mean); got != c.want {
			t.Errorf("intervalBin(%v) = %s, want %s", c.mean, got, c.want)
		}
	}
	durations := []struct {
		d    float64
		want string
	}{{0, "<15"}, {14.9, "<15"}, {15, "15-30"}, {59, "30-60"}, {60, "60-120"}, {299, "120-300"}, {300, ">=300"}}
	for _, c := range durations {
		if got := durationBin(c.d); got != c.want {
			t.Errorf("durationBin(%v) = %s, want %s", c.d, got, c.want)
		}
	}
}

func TestStratification(t *testing.T) {
	obs := map[string][]time.Time{"V1": append(every(5, 0, 1000), every(30, 1020, 3600)...)}
	truth := []sim.TruthEvent{trip("T1", "V1"), dev("fast", "T1", 100, 200, 150), dev("slow", "T1", 2000, 2100, 150)}
	rep := Evaluate(truth, []Detection{det("d", "T1", 95, 100, 200, 205, 150)}, obs, Config{})
	bins := map[string]Metrics{}
	for _, s := range rep.ByInterval {
		bins[s.Bin] = s.Metrics
	}
	if bins["5-10"].TP != 1 || bins["21-30"].FN != 1 {
		t.Errorf("interval strata %+v", rep.ByInterval)
	}
	if len(rep.ByDuration) != 1 || rep.ByDuration[0].Bin != "60-120" || rep.ByDuration[0].Truth != 2 {
		t.Errorf("duration strata %+v", rep.ByDuration)
	}
	if strict := rep.Thresholds[1]; len(strict.ByInterval) != len(rep.ByInterval) || strict.ByInterval[0].Truth == 0 {
		t.Errorf("strata missing at the strict threshold: %+v", strict.ByInterval)
	}
}

func TestParseDetectionFormats(t *testing.T) {
	ev := func(id, trip string, confirmed bool) string {
		c := "true"
		if !confirmed {
			c = "false"
		}
		s := `{"id":"` + id + `","type":"OFF_ROUTE",`
		if trip != "" {
			s += `"trip_id":"` + trip + `",`
		}
		return s + `"start":{"earliest":"2026-11-28T06:00:00Z","latest":"2026-11-28T06:00:10Z"},"end":{"earliest":"2026-11-28T06:02:00Z","latest":"2026-11-28T06:02:10Z"},"max_distance_m":151.5,"confirmed":` + c + `}`
	}
	gap := `{"id":"g","type":"OBSERVATION_GAP","trip_id":"T1","start":{"earliest":"2026-11-28T06:00:00Z","latest":"2026-11-28T06:00:00Z"},"end":{"earliest":"2026-11-28T06:05:00Z","latest":"2026-11-28T06:05:00Z"}}`
	tests := []struct {
		name string
		doc  string
		want []string
	}{
		{"verdict", `{"trip_id":"T1","violations":[` + ev("v1", "T1", true) + `]}`, []string{"T1/v1"}},
		{"route control", `{"trip_id":"T1","deviations":[` + ev("r1", "", true) + `],"gaps":[` + gap + `]}`, []string{"T1/r1"}},
		{"eval report", `{"trips":[{"trip_id":"T1","trace":{"deviations":[` + ev("e1", "T1", true) + `],"unconfirmed":[` + ev("c1", "T1", false) + `]}},{"trip_id":"T2","trace":{"deviations":[]}}]}`, []string{"T1/e1"}},
		{"event array", `[` + ev("a1", "T1", true) + `,` + ev("a2", "T2", false) + `,` + ev("a1", "T1", true) + `]`, []string{"T1/a1"}},
		{"verdict array", `[{"trip_id":"T1","violations":[` + ev("x", "", true) + `]},{"trip_id":"T2","violations":[` + ev("x", "", true) + `]}]`, []string{"T1/x", "T2/x"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseDetections(strings.NewReader(tc.doc))
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("got %+v, want %v", got, tc.want)
			}
			for i, d := range got {
				if d.TripID+"/"+d.ID != tc.want[i] {
					t.Errorf("detection %d = %s/%s, want %s", i, d.TripID, d.ID, tc.want[i])
				}
				if d.MaxDistanceM != 151.5 || !d.StartLatest.Equal(at(10)) || !d.EndEarliest.Equal(at(120)) {
					t.Errorf("detection fields %+v", d)
				}
			}
		})
	}
	if _, err := ParseDetections(strings.NewReader(`{"foo":1}`)); !errors.Is(err, ErrNoEvents) {
		t.Errorf("document without events: %v", err)
	}
	if _, err := ParseDetections(strings.NewReader(`[` + strings.Replace(ev("b", "T1", true), "06:00:10Z", "bad", 1) + `]`)); err == nil {
		t.Error("bad time accepted")
	}
}

func TestObservedTimesDedupAndValidity(t *testing.T) {
	row := func(id, ts string, lat, lon float64) sim.ObservedRow {
		return sim.ObservedRow{DevicePoint: sim.DevicePoint{VehicleID: "V1", EventID: id, Timestamp: ts, Latitude: lat, Longitude: lon}}
	}
	rows := []sim.ObservedRow{
		row("b", "2026-11-28T06:00:20Z", 56, 38), row("a", "2026-11-28T06:00:10Z", 56, 38), row("a", "2026-11-28T06:00:10Z", 56, 38),
		row("z", "2026-11-28T06:00:30Z", 0, 0), row("o", "2026-11-28T06:00:40Z", 91, 181), row("bad", "nope", 56, 38),
	}
	got := ObservedTimes(rows)["V1"]
	if len(got) != 2 || !got[0].Equal(at(10)) || !got[1].Equal(at(20)) {
		t.Errorf("observed times %v", got)
	}
}

func TestMinDurationExcludesShortMisses(t *testing.T) {
	obs := map[string][]time.Time{"V1": every(5, 0, 3600)}
	truth := []sim.TruthEvent{trip("T1", "V1"), dev("short", "T1", 100, 110, 150), dev("long", "T1", 300, 400, 150), dev("short-hit", "T1", 600, 610, 150)}
	dets := []Detection{det("d1", "T1", 295, 300, 400, 405, 150), det("d2", "T1", 595, 600, 610, 615, 150)}
	rep := Evaluate(truth, dets, obs, Config{MinDurationS: 15})
	m := rep.Overall
	if m.Short != 1 || m.FN != 0 || m.TP != 2 || m.Observable != 2 || val(m.Recall) != 1 {
		t.Fatalf("metrics %+v", m)
	}
	rep = Evaluate(truth, dets, obs, Config{})
	if rep.Overall.Short != 0 || rep.Overall.FN != 1 {
		t.Fatalf("without minimum duration: %+v", rep.Overall)
	}
}
