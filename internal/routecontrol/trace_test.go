package routecontrol

import (
	"fmt"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
	"transitlab/internal/telemetry"
)

var (
	ref = geo.NewLocalProjection(domain.LatLon{Lat: 61.0, Lon: 69.0})
	t0  = time.Date(2026, 11, 24, 4, 0, 0, 0, time.UTC)
)

type step struct {
	dt     int
	offset float64
}

func straightLine(t *testing.T) *geo.Polyline {
	t.Helper()
	l, err := geo.NewPolyline([]domain.LatLon{ref.Inverse(0, 0), ref.Inverse(20000, 0)})
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func track(steps []step, speed float64) []domain.Observation {
	var out []domain.Observation
	now, x := t0, 0.0
	for i, s := range steps {
		now = now.Add(time.Duration(s.dt) * time.Second)
		x += speed * float64(s.dt)
		p := ref.Inverse(x, s.offset)
		v := speed
		out = append(out, domain.Observation{EventID: fmt.Sprintf("e%03d", i), EventTime: now, Pos: &p, SpeedMps: &v})
	}
	return out
}

func input(obs []domain.Observation, line *geo.Polyline, hold int) TraceInput {
	pol := domain.DefaultPolicy("t", 100)
	pol.TraceHoldS = hold
	return TraceInput{TripID: "trip", Line: line, Obs: obs, Policy: pol, WindowStart: obs[0].EventTime, WindowEnd: obs[len(obs)-1].EventTime}
}

func irregular(n int, offset float64) []step {
	dts := []int{5, 30, 5, 29, 17}
	var s []step
	for i := 0; i < n; i++ {
		s = append(s, step{dt: dts[i%len(dts)], offset: offset})
	}
	return s
}

// TestIrregularIntervalNoGaps проверяет U01: шаг 5, 30, 5, 29, 17 с не
// создаёт искусственных разрывов и сходов на трассе.
func TestIrregularIntervalNoGaps(t *testing.T) {
	obs := track(irregular(40, 5), 8)
	res := DetectTrace(input(obs, straightLine(t), 15))
	if res.Coverage.GapCount != 0 || len(res.Deviations) != 0 || res.Trace != domain.TriPass {
		t.Fatalf("gaps=%d deviations=%d trace=%s", res.Coverage.GapCount, len(res.Deviations), res.Trace)
	}
}

// TestTwoSeparateDeviations проверяет, что два схода, разделённые участком
// на трассе, регистрируются как два самостоятельных события с корректной
// максимальной дальностью.
func TestTwoSeparateDeviations(t *testing.T) {
	var steps []step
	steps = append(steps, irregular(10, 0)...)
	steps = append(steps, step{10, 180}, step{10, 220}, step{10, 200})
	steps = append(steps, irregular(10, 0)...)
	steps = append(steps, step{20, 300}, step{20, 350})
	steps = append(steps, irregular(5, 0)...)
	res := DetectTrace(wave5Rule(input(track(steps, 8), straightLine(t), 15)))
	if len(res.Deviations) != 2 {
		t.Fatalf("deviations = %d, want 2: %+v", len(res.Deviations), res.Deviations)
	}
	if d := res.Deviations[0].MaxDistanceM; d < 219 || d > 221 {
		t.Fatalf("first max distance = %.1f", d)
	}
	if d := res.Deviations[1].MaxDistanceM; d < 349 || d > 351 {
		t.Fatalf("second max distance = %.1f", d)
	}
	if res.Deviations[0].ObservedDurationS != 20 || res.Deviations[0].MaxDurationS != 35 {
		t.Fatalf("first durations observed=%.0f max=%.0f", res.Deviations[0].ObservedDurationS, res.Deviations[0].MaxDurationS)
	}
	if res.Trace != domain.TriFail {
		t.Fatalf("trace = %s, want FAIL", res.Trace)
	}
}

// TestThresholdStrict проверяет, что расстояние ровно на пороге не считается
// сходом (нарушение строго d > порога).
func TestThresholdStrict(t *testing.T) {
	steps := append(irregular(5, 0), step{10, 100}, step{10, 100}, step{10, 100})
	steps = append(steps, irregular(5, 0)...)
	res := DetectTrace(input(track(steps, 8), straightLine(t), 15))
	if len(res.Deviations)+len(res.Unconfirmed) != 0 {
		t.Fatalf("threshold must be strict: %+v %+v", res.Deviations, res.Unconfirmed)
	}
}

// TestShortExcursionUnconfirmed проверяет, что одна точка за порогом при
// удержании 15 с остаётся неподтверждённым кандидатом и не валит трассу.
func TestShortExcursionUnconfirmed(t *testing.T) {
	steps := append(irregular(5, 0), step{30, 250})
	steps = append(steps, irregular(5, 0)...)
	res := DetectTrace(input(track(steps, 8), straightLine(t), 15))
	if len(res.Deviations) != 0 || len(res.Unconfirmed) != 1 || res.Trace != domain.TriPass {
		t.Fatalf("deviations=%d unconfirmed=%d trace=%s", len(res.Deviations), len(res.Unconfirmed), res.Trace)
	}
}

// TestSpikeDoesNotCreateDeviation проверяет, что координатный выброс на
// 24 км, помеченный кинематической проверкой, не создаёт схода.
func TestSpikeDoesNotCreateDeviation(t *testing.T) {
	steps := append(irregular(8, 0), step{5, 24000}, step{5, 24100})
	steps = append(steps, irregular(8, 0)...)
	obs := track(steps, 8)
	if n := telemetry.FlagKinematics(obs, 150, 120); n != 2 {
		t.Fatalf("flagged spikes = %d, want 2", n)
	}
	res := DetectTrace(input(obs, straightLine(t), 15))
	if len(res.Deviations)+len(res.Unconfirmed) != 0 || res.Trace != domain.TriPass {
		t.Fatalf("spike produced deviation: %+v", res.Deviations)
	}
}

// TestGapClosesDeviation проверяет, что сход не продлевается через разрыв
// наблюдений: событие закрывается на последней точке перед разрывом, а
// разрыв регистрируется отдельно.
func TestGapClosesDeviation(t *testing.T) {
	steps := append(irregular(5, 0), step{10, 300}, step{10, 300}, step{10, 300}, step{120, 0})
	steps = append(steps, irregular(5, 0)...)
	res := DetectTrace(wave5Rule(input(track(steps, 8), straightLine(t), 15)))
	if len(res.Gaps) != 1 || len(res.Deviations) != 1 {
		t.Fatalf("gaps=%d deviations=%d", len(res.Gaps), len(res.Deviations))
	}
	d := res.Deviations[0]
	if !d.End.Earliest.Equal(d.End.Latest) || d.Note == "" {
		t.Fatalf("deviation must close before the gap: %+v", d)
	}
}

// TestLongGapMakesTraceUnknown проверяет, что разрыв длиннее TraceMaxGapS
// без подтверждённого схода даёт критерий C = UNKNOWN.
func TestLongGapMakesTraceUnknown(t *testing.T) {
	steps := append(irregular(5, 0), step{600, 0})
	steps = append(steps, irregular(5, 0)...)
	res := DetectTrace(input(track(steps, 8), straightLine(t), 15))
	if res.Trace != domain.TriUnknown || len(res.Deviations) != 0 {
		t.Fatalf("trace=%s deviations=%d", res.Trace, len(res.Deviations))
	}
}

// TestLongDwell проверяет регистрацию критической стоянки вне конечных
// остановок и отсутствие стоянки при движении.
func TestLongDwell(t *testing.T) {
	obs := track(irregular(20, 0), 8)
	last := obs[len(obs)-1]
	zero := 0.0
	for i := 1; i <= 30; i++ {
		o := last
		o.EventID = fmt.Sprintf("s%03d", i)
		o.EventTime = last.EventTime.Add(time.Duration(i*20) * time.Second)
		o.SpeedMps = &zero
		obs = append(obs, o)
	}
	res := DetectTrace(input(obs, straightLine(t), 15))
	if len(res.Dwells) != 1 || res.Dwells[0].ObservedDurationS < 580 {
		t.Fatalf("dwells = %+v", res.Dwells)
	}
}

// TestInterleavedSpikes проверяет, что десятки выбросов на 24 км,
// чередующихся с реальными точками, помечаются все и не создают схода.
func TestInterleavedSpikes(t *testing.T) {
	steps := irregular(6, 0)
	for i := 0; i < 60; i++ {
		steps = append(steps, step{5, 0}, step{5, 24000 + float64(i)})
	}
	steps = append(steps, irregular(6, 0)...)
	obs := track(steps, 8)
	if n := telemetry.FlagKinematics(obs, 150, 120); n != 60 {
		t.Fatalf("flagged spikes = %d, want 60", n)
	}
	res := DetectTrace(input(obs, straightLine(t), 15))
	if len(res.Deviations)+len(res.Unconfirmed) != 0 {
		t.Fatalf("interleaved spikes produced deviations: %d/%d", len(res.Deviations), len(res.Unconfirmed))
	}
}

// TestGrossErrorRunExcluded проверяет, что длинный согласованный ряд ложных
// точек в 24 км от трассы, который кинематика не отличает от движения,
// исключается как грубая ошибка положения и не создаёт схода.
func TestGrossErrorRunExcluded(t *testing.T) {
	steps := irregular(10, 0)
	for i := 0; i < 30; i++ {
		steps = append(steps, step{5, 24000})
	}
	steps = append(steps, irregular(10, 0)...)
	obs := track(steps, 8)
	if n := telemetry.FlagKinematics(obs, 150, 120); n != 0 {
		t.Fatalf("long run must not be flagged by kinematics, got %d", n)
	}
	res := DetectTrace(input(obs, straightLine(t), 15))
	if res.GrossErrors != 30 || len(res.Deviations)+len(res.Unconfirmed) != 0 {
		t.Fatalf("gross=%d deviations=%d unconfirmed=%d", res.GrossErrors, len(res.Deviations), len(res.Unconfirmed))
	}
}
