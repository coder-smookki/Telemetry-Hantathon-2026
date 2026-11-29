package routecontrol

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// simulateStep строит наблюдения проезда по точкам w с постоянным шагом
// stepS секунд и шумом положения с СКО noise метров по каждой оси.
func simulateStep(w []waypoint, speed, noise float64, stepS int, seed uint64) []domain.Observation {
	r := rand.New(rand.NewPCG(seed, 11))
	total := driveTime(w, speed)
	var out []domain.Observation
	for sec, i := 0.0, 0; sec <= total; i++ {
		x, y, v := positionAt(w, speed, sec)
		x += r.NormFloat64() * noise
		y += r.NormFloat64() * noise
		p := ref.Inverse(x, y)
		vv := v
		out = append(out, domain.Observation{EventID: fmt.Sprintf("s%04d", i), EventTime: t0.Add(time.Duration(sec * float64(time.Second))), Pos: &p, SpeedMps: &vv})
		sec += float64(stepS)
	}
	return out
}

// spurLine - прямой маршрут 10 км с тупиковым заездом 2 x 500 м к
// остановке посередине (туда и обратно по одной улице).
func spurLine(t *testing.T) *geo.Polyline {
	return metricLine(t, xy{0, 0}, xy{5000, 0}, xy{5000, 500}, xy{5010, 500}, xy{5010, 0}, xy{10000, 0})
}

// blockLoopLine - прямой маршрут 10 км с объездом квартала 500 x 400 м
// посередине: линия уходит с улицы, огибает квартал и возвращается на
// улицу в 500 м дальше.
func blockLoopLine(t *testing.T) *geo.Polyline {
	return metricLine(t, xy{0, 0}, xy{4000, 0}, xy{4000, 400}, xy{4500, 400}, xy{4500, 0}, xy{10000, 0})
}

// TestDeviationNeedsTwoPointsBeyondThreshold проверяет, что сход
// подтверждают только точки строго дальше порога: одна точка в 103 м и три
// точки в полосе гистерезиса выхода (98, 96 и 95 м) за 30 с не дают
// подтверждённого схода, а доказательства кандидата - одна точка.
func TestDeviationNeedsTwoPointsBeyondThreshold(t *testing.T) {
	steps := append(irregular(10, 0), step{10, 103}, step{10, 98}, step{10, 96}, step{10, 95}, step{10, 0})
	steps = append(steps, irregular(10, 0)...)
	res := DetectTrace(input(track(steps, 8), straightLine(t), 15))
	if len(res.Deviations) != 0 || res.Trace != domain.TriPass {
		t.Fatalf("one point beyond the threshold confirmed a deviation: trace %s %+v", res.Trace, res.Deviations)
	}
	if len(res.Unconfirmed) != 1 || len(res.Unconfirmed[0].Evidence) != 1 || res.Unconfirmed[0].ObservedDurationS != 0 {
		t.Fatalf("candidate must hold only the point beyond the threshold: %+v", res.Unconfirmed)
	}
}

// TestHoldCountsOnlyPointsBeyondThreshold проверяет, что удержание
// считается по точкам дальше порога: 103, 106 и 104 м за 10 с, затем 99 и
// 92 м в полосе гистерезиса. Наблюдённая длительность 10 с меньше 15 с;
// конец схода лежит между последней точкой за порогом и следующей точкой.
func TestHoldCountsOnlyPointsBeyondThreshold(t *testing.T) {
	steps := append(irregular(10, 0), step{5, 0}, step{5, 103}, step{5, 106}, step{5, 104}, step{5, 99}, step{5, 92}, step{5, 0})
	steps = append(steps, irregular(10, 0)...)
	obs := track(steps, 8)
	in := wave5Rule(input(obs, straightLine(t), 15))
	res := DetectTrace(in)
	if len(res.Deviations) != 0 || len(res.Unconfirmed) != 1 {
		t.Fatalf("hold reached only through points inside the threshold: deviations %+v candidates %d", res.Deviations, len(res.Unconfirmed))
	}
	c := res.Unconfirmed[0]
	if c.ObservedDurationS != 10 || len(c.Evidence) != 3 {
		t.Fatalf("observed span and evidence must use points beyond the threshold: %+v", c)
	}
	k := len(irregular(10, 0)) + 1
	if !c.End.Earliest.Equal(obs[k+2].EventTime) || !c.End.Latest.Equal(obs[k+3].EventTime) {
		t.Fatalf("end bounds %v..%v, want %v..%v", c.End.Earliest, c.End.Latest, obs[k+2].EventTime, obs[k+3].EventTime)
	}
	in.Policy.TraceConfirmMode = domain.ConfirmEstimatedDuration
	res = DetectTrace(in)
	if len(res.Deviations) != 1 || res.Deviations[0].MaxDurationS != 20 || res.Deviations[0].ObservedDurationS != 10 {
		t.Fatalf("estimated duration must use bounds around the points beyond the threshold: %+v", res.Deviations)
	}
}

// TestArrivalDuringGapThenBackAlongLine проверяет прибытие на конечную во
// время разрыва наблюдений: связь пропадает за 400 м до конца линии и
// появляется, когда автобус уже едет обратно по той же улице. Рейс
// завершается на последней точке перед разрывом, ложного схода нет.
func TestArrivalDuringGapThenBackAlongLine(t *testing.T) {
	line := straightLine(t)
	for seed := uint64(1); seed <= 5; seed++ {
		full := simulate(along(xy{0, 0}, xy{20000, 0}, xy{18000, 0}), 8, 5, seed)
		var obs []domain.Observation
		for _, o := range full {
			if sec := o.EventTime.Sub(t0).Seconds(); sec > 19600/8.0 && sec < 20800/8.0 {
				continue
			}
			obs = append(obs, o)
		}
		res := traceOf(line, obs)
		if len(res.Deviations) != 0 || res.Trace != domain.TriPass {
			t.Fatalf("seed %d: points back along the line after an arrival in a gap became deviations: trace %s %+v", seed, res.Trace, res.Deviations)
		}
		if !res.Arrived || res.ProgressM < 19000 {
			t.Fatalf("seed %d: trip must end before the gap: arrived %v progress %.0f", seed, res.Arrived, res.ProgressM)
		}
	}
}

// TestDeviationAfterGapNearEndStillDetected проверяет, что предположение о
// прибытии во время разрыва не скрывает сход: после разрыва у конца линии
// автобус в 300 м от трассы, затем возвращается и прибывает на конечную.
func TestDeviationAfterGapNearEndStillDetected(t *testing.T) {
	line := straightLine(t)
	w := along(xy{0, 0}, xy{19000, 0}, xy{19300, 300}, xy{19700, 300}, xy{19800, 0}, xy{20000, 0})
	for seed := uint64(1); seed <= 5; seed++ {
		var obs []domain.Observation
		for _, o := range simulate(w, 8, 5, seed) {
			if sec := o.EventTime.Sub(t0).Seconds(); sec > 18600/8.0 && sec < 19500/8.0 {
				continue
			}
			obs = append(obs, o)
		}
		res := traceOf(line, obs)
		if len(res.Deviations) == 0 || res.Trace != domain.TriFail {
			t.Fatalf("seed %d: deviation after a gap near the end hidden: trace %s candidates %d", seed, res.Trace, len(res.Unconfirmed))
		}
	}
}

// TestSkippedSpurIsDeviation проверяет пропуск тупикового заезда 2 x 500 м:
// автобус проезжает мимо по прямой. Пропуск участка длиннее допуска - сход
// при любом шаге телеметрии.
func TestSkippedSpurIsDeviation(t *testing.T) {
	line := spurLine(t)
	for _, stepS := range []int{5, 10, 15, 20, 30} {
		obs := simulateStep(along(xy{0, 0}, xy{10000, 0}), 8, 5, stepS, uint64(stepS))
		res := traceOf(line, obs)
		if res.Trace != domain.TriFail || len(res.Deviations) == 0 {
			t.Fatalf("step %d s: skipped spur not detected: trace %s deviations %d candidates %d", stepS, res.Trace, len(res.Deviations), len(res.Unconfirmed))
		}
		if !strings.Contains(res.Deviations[0].Note, "вне порядка следования") {
			t.Fatalf("step %d s: note must explain the out-of-sequence movement: %q", stepS, res.Deviations[0].Note)
		}
	}
}

// TestSkippedBlockLoopIsDeviation проверяет пропуск объезда квартала
// (1300 м линии вместо 500 м по улице): лишние 800 м больше суммы допуска
// пропуска, запаса хорды и порога (650 м).
func TestSkippedBlockLoopIsDeviation(t *testing.T) {
	line := blockLoopLine(t)
	for _, stepS := range []int{5, 10, 15, 20, 25, 30} {
		obs := simulateStep(along(xy{0, 0}, xy{10000, 0}), 8, 5, stepS, uint64(stepS))
		res := traceOf(line, obs)
		if res.Trace != domain.TriFail || len(res.Deviations) == 0 {
			t.Fatalf("step %d s: skipped loop not detected: trace %s deviations %d candidates %d", stepS, res.Trace, len(res.Deviations), len(res.Unconfirmed))
		}
	}
}

// TestSpurAndLoopDrivenHaveNoDeviation проверяет отсутствие ложных сходов,
// когда автобус проезжает заезд и объезд квартала полностью, при шагах
// 5-30 с и шуме 8 м.
func TestSpurAndLoopDrivenHaveNoDeviation(t *testing.T) {
	cases := []struct {
		name  string
		line  *geo.Polyline
		verts []xy
	}{
		{"spur", spurLine(t), []xy{{0, 0}, {5000, 0}, {5000, 500}, {5010, 500}, {5010, 0}, {10000, 0}}},
		{"block-loop", blockLoopLine(t), []xy{{0, 0}, {4000, 0}, {4000, 400}, {4500, 400}, {4500, 0}, {10000, 0}}},
	}
	for _, c := range cases {
		for _, stepS := range []int{5, 10, 20, 30} {
			for seed := uint64(1); seed <= 4; seed++ {
				w := along(c.verts...)
				w[len(w)-1].dwell = 60
				res := traceOf(c.line, simulateStep(w, 12, 8, stepS, seed*31+uint64(stepS)))
				if len(res.Deviations) != 0 || res.Trace != domain.TriPass || !res.Arrived {
					t.Fatalf("%s step %d seed %d: trace %s deviations %+v arrived %v", c.name, stepS, seed, res.Trace, res.Deviations, res.Arrived)
				}
			}
		}
		for seed := uint64(1); seed <= 6; seed++ {
			w := along(c.verts...)
			w[len(w)-1].dwell = 60
			res := traceOf(c.line, simulate(w, 8, 8, seed))
			if len(res.Deviations) != 0 || res.Trace != domain.TriPass || !res.Arrived {
				t.Fatalf("%s random steps seed %d: trace %s deviations %+v arrived %v", c.name, seed, res.Trace, res.Deviations, res.Arrived)
			}
		}
	}
}

// TestShortcutWithoutObservedDeparture проверяет TC-14 без наблюдённого
// отправления: первые точки появляются через 50 с после планового начала
// в 800 м от начала линии, затем автобус разворачивается у входа в петлю.
// Контроль прогресса начинается по первой точке, пропуск петли - сход.
func TestShortcutWithoutObservedDeparture(t *testing.T) {
	line := loopLine(t)
	for seed := uint64(1); seed <= 5; seed++ {
		var obs []domain.Observation
		for _, o := range simulate(along(xy{0, 0}, xy{2000, 0}, xy{2000, 10}, xy{0, 10}), 8, 5, seed) {
			if o.EventTime.Sub(t0).Seconds() >= 100 {
				obs = append(obs, o)
			}
		}
		planned := obs[0].EventTime.Add(-50 * time.Second)
		pol := domain.DefaultPolicy("t", 100)
		res := DetectTrace(TraceInput{TripID: "trip", Line: line, Obs: obs, Policy: pol, WindowStart: planned, WindowEnd: obs[len(obs)-1].EventTime, PlannedStart: planned})
		if !res.ProgressControlled {
			t.Fatalf("seed %d: progress control must start without an observed departure", seed)
		}
		if res.Trace != domain.TriFail || len(res.Deviations) == 0 || !strings.Contains(res.Deviations[0].Note, "вне порядка следования") {
			t.Fatalf("seed %d: shortcut without an observed departure not detected: trace %s %+v", seed, res.Trace, res.Deviations)
		}
	}
}

// TestPreviousTripTailBeforePlannedStart проверяет, что зона отправления не
// растёт до планового начала: хвост предыдущего рейса, который едет к
// начальной конечной навстречу направлению линии до планового начала, не
// начинает контроль прогресса и не становится сходом.
func TestPreviousTripTailBeforePlannedStart(t *testing.T) {
	line := straightLine(t)
	w := []waypoint{{x: 2600, y: 0}, {x: 0, y: 0, dwell: 240}, {x: 20000, y: 0}}
	for seed := uint64(1); seed <= 5; seed++ {
		obs := simulate(w, 8, 8, seed)
		planned := t0.Add(400 * time.Second)
		pol := domain.DefaultPolicy("t", 100)
		res := DetectTrace(TraceInput{TripID: "trip", Line: line, Obs: obs, Policy: pol, WindowStart: obs[0].EventTime, WindowEnd: obs[len(obs)-1].EventTime, PlannedStart: planned})
		if len(res.Deviations)+len(res.Unconfirmed) != 0 || !res.Arrived || !res.ProgressControlled {
			t.Fatalf("seed %d: deviations %+v candidates %d arrived %v controlled %v", seed, res.Deviations, len(res.Unconfirmed), res.Arrived, res.ProgressControlled)
		}
	}
}

// TestOpenGapsAreEvidenceForFinishedTrip проверяет U03: данные пропадают
// через 9 минут после начала 20-минутного рейса. У завершённого рейса
// открытый разрыв до конца окна - событие OBSERVATION_GAP с одной границей
// по наблюдению и учётом в числе разрывов; открытый разрыв от планового
// начала до первой точки - тоже. У незавершённого рейса событий нет.
func TestOpenGapsAreEvidenceForFinishedTrip(t *testing.T) {
	obs := track(irregular(30, 0), 1)
	for i := range obs {
		obs[i].EventTime = obs[i].EventTime.Add(120 * time.Second)
	}
	pol := domain.DefaultPolicy("t", 100)
	in := TraceInput{TripID: "trip", Line: straightLine(t), Obs: obs, Policy: pol, WindowStart: t0, WindowEnd: t0.Add(20 * time.Minute), PlannedStart: t0}
	res := DetectTrace(in)
	if len(res.Gaps) != 0 || res.Coverage.GapCount != 0 {
		t.Fatalf("trip in progress must not report open gaps: %+v", res.Gaps)
	}
	in.Finished = true
	res = DetectTrace(in)
	if res.Trace != domain.TriUnknown || len(res.Gaps) != 2 || res.Coverage.GapCount != 2 {
		t.Fatalf("finished trip: trace %s gaps %+v gap_count %d", res.Trace, res.Gaps, res.Coverage.GapCount)
	}
	lead, trail := res.Gaps[0], res.Gaps[1]
	if !lead.Start.Earliest.Equal(t0) || !lead.End.Latest.Equal(obs[0].EventTime) || len(lead.Evidence) != 1 || lead.Evidence[0] != obs[0].EventID {
		t.Fatalf("lead gap: %+v", lead)
	}
	last := obs[len(obs)-1]
	if !trail.Start.Latest.Equal(last.EventTime) || !trail.End.Earliest.Equal(in.WindowEnd) || len(trail.Evidence) != 1 || trail.Evidence[0] != last.EventID {
		t.Fatalf("trail gap: %+v", trail)
	}
	if !strings.Contains(lead.Note, "открытый разрыв") || !strings.Contains(trail.Note, "открытый разрыв") {
		t.Fatalf("open gaps need a note: %q %q", lead.Note, trail.Note)
	}
	if want := in.WindowEnd.Sub(last.EventTime).Seconds() + obs[0].EventTime.Sub(t0).Seconds(); res.Coverage.UnknownS != want {
		t.Fatalf("unknown_s %.0f, want %.0f", res.Coverage.UnknownS, want)
	}
}
