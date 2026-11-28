package mlquality

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"runtime"
	"slices"
	"testing"
	"time"

	"transitlab/internal/domain"
)

const (
	envParityPath = "TRANSITLAB_MLQ_PARITY"
	envReportPath = "TRANSITLAB_MLQ_REPORT"
	envScoresPath = "TRANSITLAB_MLQ_SCORES_OUT"
)

type parityReport struct {
	Model                 string             `json:"model"`
	Trips                 int                `json:"trips"`
	Points                int                `json:"points"`
	GoArch                string             `json:"goarch"`
	FeatureMaxAbsDiff     map[string]float64 `json:"feature_max_abs_diff"`
	FeatureUnequal        map[string]int     `json:"feature_unequal_values"`
	ProbMaxAbsDiffPyFeat  float64            `json:"prob_max_abs_diff_python_features"`
	ProbMaxAbsDiffGoFeat  float64            `json:"prob_max_abs_diff_go_features"`
	RawMaxAbsDiffPyFeat   float64            `json:"raw_max_abs_diff_python_features"`
	ProbAbove1e5          int                `json:"points_prob_diff_above_1e-5"`
	LatencyTotalUs        map[string]float64 `json:"latency_per_point_us"`
	LatencyModelUs        map[string]float64 `json:"latency_model_only_us"`
	OriginalLiveNeRetro   int                `json:"original_delivery_live_ne_retro"`
	ScenarioLiveNeRetro   int                `json:"reconnect_scenario_live_ne_retro"`
	ScenarioReorderedPts  int                `json:"reconnect_scenario_points_redelivered"`
	ScenarioCurrentFirsts int                `json:"reconnect_scenario_current_first_points"`
}

func percentiles(ns []int64) map[string]float64 {
	s := slices.Clone(ns)
	slices.Sort(s)
	at := func(q float64) float64 { return float64(s[int(q*float64(len(s)-1))]) / 1e3 }
	sum := 0.0
	for _, v := range s {
		sum += float64(v)
	}
	return map[string]float64{"p50": at(0.50), "p95": at(0.95), "p99": at(0.99), "mean": sum / float64(len(s)) / 1e3}
}

func stamp(sec float64) time.Time {
	return timeEpoch.Add(time.Duration(math.Round(sec * 1e9)))
}

func orderObservations(n int) []domain.Observation {
	obs := make([]domain.Observation, n)
	for i := range obs {
		obs[i].EventID = fmt.Sprintf("%08d", i)
	}
	return obs
}

func liveProbabilities(sc *Scorer, pts []Point, recv []float64) []float64 {
	st := sc.newStream()
	st.obs = orderObservations(len(pts))
	for i := range st.obs {
		st.obs[i].EventTime = stamp(pts[i].T)
	}
	for i, p := range pts {
		st.pending = append(st.pending, timedPoint{p: p, decide: stamp(math.Max(recv[i], p.T)), key: i})
	}
	out := make([]float64, len(pts))
	for i := range out {
		out[i] = math.NaN()
	}
	for _, r := range st.advance(timeEpoch.Add(1000*time.Hour), map[string]int{}) {
		out[r.key] = r.prob
	}
	return out
}

func retroProbabilities(sc *Scorer, pts []Point) []float64 {
	tps := make([]timedPoint, len(pts))
	for i, p := range pts {
		tps[i] = timedPoint{p: p, key: i}
	}
	out := make([]float64, len(pts))
	for i := range out {
		out[i] = math.NaN()
	}
	for _, r := range retrospective(sc.model, sc.route, tps, map[string]int{}) {
		out[r.key] = r.prob
	}
	return out
}

func reconnectDelivery(t, recv []float64, rng *rand.Rand) ([]float64, int, int) {
	out := slices.Clone(recv)
	moved, currents := 0, 0
	for i := 0; i < len(t); {
		if recv[i]-t[i] <= 10 {
			i++
			continue
		}
		j := i
		for j < len(t) && recv[j]-t[j] > 10 {
			j++
		}
		if j < len(t) {
			currents++
			for k := i; k < j; k++ {
				out[k] = recv[j] + 1 + float64(rng.IntN(3))
				moved++
			}
		}
		i = j
	}
	return out, moved, currents
}

func TestFullModelParity(t *testing.T) {
	modelPath, parityPath := os.Getenv(EnvModelPath), os.Getenv(envParityPath)
	if modelPath == "" || parityPath == "" {
		t.Skipf("set %s (full model JSON) and %s (parity JSONL) to run", EnvModelPath, envParityPath)
	}
	m, err := LoadFile(modelPath)
	if err != nil {
		t.Fatal(err)
	}
	var scoresOut *gzip.Writer
	if path := os.Getenv(envScoresPath); path != "" {
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		scoresOut = gzip.NewWriter(f)
		defer scoresOut.Close()
		line, _ := json.Marshal(map[string]string{"scenario": "reconnect: current point first, buffered history in up to 3 shuffled batches 1-3 s later"})
		fmt.Fprintf(scoresOut, "%s\n", line)
	}
	rep := parityReport{Model: m.Manifest().ModelID, GoArch: runtime.GOARCH, FeatureMaxAbsDiff: map[string]float64{}, FeatureUnequal: map[string]int{}}
	var diff featureDiff
	var totalNs, modelNs []int64
	rng := rand.New(rand.NewPCG(20261128, 14))
	forEachParityTrip(t, parityPath, func(p *parityTrip) {
		pts := p.points()
		route := p.route(t)
		rows, err := Features(pts, route)
		if err != nil {
			t.Fatalf("trip %d: %v", p.Trip, err)
		}
		rep.Trips++
		rep.Points += len(pts)
		for i := range rows {
			py := p.pythonRow(i)
			diff.add(rows[i], py)
			raw := m.Raw(&py)
			pPy := m.Probability(&py)
			pGo := m.Probability(&rows[i])
			rep.RawMaxAbsDiffPyFeat = math.Max(rep.RawMaxAbsDiffPyFeat, math.Abs(raw-float64(p.Raw[i])))
			rep.ProbMaxAbsDiffPyFeat = math.Max(rep.ProbMaxAbsDiffPyFeat, math.Abs(pPy-float64(p.Prob[i])))
			d := math.Abs(pGo - float64(p.Prob[i]))
			rep.ProbMaxAbsDiffGoFeat = math.Max(rep.ProbMaxAbsDiffGoFeat, d)
			if d > 1e-5 {
				rep.ProbAbove1e5++
			}
		}
		sc := &Scorer{model: m, route: route}
		st := sc.newStream()
		skipped := map[string]int{}
		for i, pt := range pts {
			at := stamp(math.Max(float64(p.Recv[i]), pt.T))
			st.pending = append(st.pending[:0], timedPoint{p: pt, decide: at, key: i})
			start := time.Now()
			res := st.advance(at, skipped)
			totalNs = append(totalNs, time.Since(start).Nanoseconds())
			if len(res) != 1 {
				t.Fatalf("trip %d point %d: %d live results", p.Trip, i, len(res))
			}
			row := res[0].row
			start = time.Now()
			m.Probability(&row)
			modelNs = append(modelNs, time.Since(start).Nanoseconds())
		}
		recv := make([]float64, len(pts))
		ts := make([]float64, len(pts))
		for i := range pts {
			recv[i], ts[i] = float64(p.Recv[i]), pts[i].T
		}
		retro := retroProbabilities(sc, pts)
		live := liveProbabilities(sc, pts, recv)
		for i := range live {
			if math.Float64bits(live[i]) != math.Float64bits(retro[i]) {
				rep.OriginalLiveNeRetro++
			}
		}
		recon, moved, currents := reconnectDelivery(ts, recv, rng)
		rep.ScenarioReorderedPts += moved
		rep.ScenarioCurrentFirsts += currents
		liveRecon := liveProbabilities(sc, pts, recon)
		for i := range liveRecon {
			if math.Float64bits(liveRecon[i]) != math.Float64bits(retro[i]) {
				rep.ScenarioLiveNeRetro++
			}
		}
		if scoresOut != nil {
			line, err := json.Marshal(map[string]any{"trip": p.Trip, "live": liveRecon, "retro": retro})
			if err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(scoresOut, "%s\n", line)
		}
	})
	for k, name := range FeatureNames {
		rep.FeatureMaxAbsDiff[name] = diff.maxAbs[k]
		rep.FeatureUnequal[name] = diff.unequal[k]
	}
	rep.LatencyTotalUs = percentiles(totalNs)
	rep.LatencyModelUs = percentiles(modelNs)
	out, _ := json.MarshalIndent(rep, "", "  ")
	t.Logf("%s", out)
	if path := os.Getenv(envReportPath); path != "" {
		if err := os.WriteFile(path, append(out, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	nanMismatch := 0
	for _, v := range diff.nanMatch {
		nanMismatch += v
	}
	if nanMismatch > 0 || rep.ProbMaxAbsDiffPyFeat > 1e-12 || rep.ProbAbove1e5 > 0 || rep.OriginalLiveNeRetro > 0 {
		t.Fatalf("parity failed: NaN mismatches %d, prob diff on Python features %g, points with prob diff > 1e-5: %d, live != retro on original delivery: %d",
			nanMismatch, rep.ProbMaxAbsDiffPyFeat, rep.ProbAbove1e5, rep.OriginalLiveNeRetro)
	}
	if rep.ScenarioLiveNeRetro == 0 && rep.ScenarioCurrentFirsts > 0 {
		t.Fatal("reconnect scenario: live must differ from retrospective for points scored before the history arrived")
	}
}
