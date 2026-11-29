package routecontrol

import (
	"fmt"
	"math"
	"slices"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/policy"
)

// onLineTrip возвращает точки автобуса, который едет точно по линии с
// положением вдоль неё pos(s) (s - метры от начала) со скоростью mps и шагом
// stepS секунд; фаза подобрана так, что две соседние точки стоят симметрично
// вокруг положения apexM (угол или вершина поворота), первая точка - в
// начале линии, последняя - на lastM.
func onLineTrip(prefix string, mps, stepS, apexM, lastM float64, pos func(s float64) (float64, float64)) []domain.Observation {
	first := apexM - mps*stepS/2
	alongs := []float64{0}
	var before []float64
	for s := first; s > 0; s -= mps * stepS {
		before = append([]float64{s}, before...)
	}
	alongs = append(alongs, before...)
	for s := first + mps*stepS; s < lastM; s += mps * stepS {
		alongs = append(alongs, s)
	}
	alongs = append(alongs, lastM)
	var out []domain.Observation
	for i, s := range alongs {
		x, y := pos(s)
		p := ref.Inverse(x, y)
		v := mps
		out = append(out, domain.Observation{EventID: fmt.Sprintf("%s%03d", prefix, i), DeviceID: "bus", EventTime: t0.Add(time.Duration(s / mps * float64(time.Second))), Pos: &p, SpeedMps: &v})
	}
	return out
}

// stopsOnLine возвращает вхождения остановок в положениях alongs (метры вдоль
// линии с положением pos) и их плановые времена при скорости mps; первая,
// средняя и последняя остановки - КП.
func stopsOnLine(mps float64, alongs []float64, pos func(s float64) (float64, float64)) ([]domain.StopOccurrence, []time.Time) {
	var stops []domain.StopOccurrence
	var planned []time.Time
	for k, s := range alongs {
		x, y := pos(s)
		stops = append(stops, domain.StopOccurrence{Seq: k + 1, StopID: fmt.Sprintf("S%d", k+1), Name: fmt.Sprintf("S%d", k+1), Pos: ref.Inverse(x, y),
			IsCheckpoint: k == 0 || k == len(alongs)/2 || k == len(alongs)-1})
		planned = append(planned, t0.Add(time.Duration(s/mps*float64(time.Second))))
	}
	return stops, planned
}

// TestCornerStopPassedUnobservedStops06 проверяет stops-06 на углу линии:
// автобус едет точно по Г-образной линии (3000 м на восток, затем 3000 м на
// север), остановка стоит в вершине угла, соседние точки лежат на линии по
// обе стороны угла, а прямая между ними проходит в 160-240 м от остановки.
// Остановку проехали по трассе между точками, поэтому статус -
// PASSED_UNOBSERVED с интервалом проезда, а не доказанный пропуск MISSED
// (WINDOW_COVERED) по прямой между точками, и критерий C выполняется.
func TestCornerStopPassedUnobservedStops06(t *testing.T) {
	pos := func(s float64) (float64, float64) {
		if s <= 3000 {
			return s, 0
		}
		return 3000, s - 3000
	}
	line := metricLine(t, xy{0, 0}, xy{3000, 0}, xy{3000, 3000})
	for _, c := range []struct{ mps, stepS float64 }{{11, 60}, {12, 55}, {15, 30}, {16.7, 30}} {
		t.Run(fmt.Sprintf("%.1f m/s every %.0f s", c.mps, c.stepS), func(t *testing.T) {
			obs := onLineTrip("c", c.mps, c.stepS, 3000, 6000, pos)
			stops, planned := stopsOnLine(c.mps, []float64{0, 1500, 3000, 4500, 6000}, pos)
			in := finished(obs, line, 0, 6000/c.mps+60)
			res := ControlTrip(TripInput{Trace: in, Stops: stops, Planned: planned})
			v := res.Stops[2]
			if v.Status == domain.VisitMissed {
				t.Fatalf("corner stop declared MISSED (%s) although the bus drove the line through it: %+v", v.MissProof, v)
			}
			if v.Status == domain.VisitPassedUnobserved && (v.PassBounds.Earliest.IsZero() || !v.PassBounds.Latest.After(v.PassBounds.Earliest)) {
				t.Fatalf("pass bounds missing: %+v", v)
			}
			if res.Trace.Trace != domain.TriPass {
				t.Fatalf("trace %s %v", res.Trace.Trace, res.Trace.Reasons)
			}
		})
	}
}

// TestSharpTurnCheckpointNotMissedStops06 проверяет stops-06 на крутом
// повороте (внутренний угол 45 градусов) с обычным шагом 30 с при 60 км/ч:
// КП в вершине поворота, весь рейс на линии, автобус прибыл на конечную.
// До исправления КП получал MISSED с доказанной причиной CHECKPOINT_MISSED,
// и при объединении AND рейс получал неверный доказанный «Незачёт». Теперь
// КП - PASSED_UNOBSERVED, критерий A не FAIL и не даёт причину
// CHECKPOINT_MISSED.
func TestSharpTurnCheckpointNotMissedStops06(t *testing.T) {
	a := math.Pi / 4
	pos := func(s float64) (float64, float64) {
		if s <= 3000 {
			return s, 0
		}
		d := s - 3000
		return 3000 - d*math.Cos(a), d * math.Sin(a)
	}
	ex, ey := pos(6000)
	line := metricLine(t, xy{0, 0}, xy{3000, 0}, xy{ex, ey})
	mps, step := 16.7, 30.0
	obs := onLineTrip("v", mps, step, 3000, 5998.7, pos)
	stops, planned := stopsOnLine(mps, []float64{0, 1500, 3000, 4500, 5998.7}, pos)
	in := finished(obs, line, 0, 6000/mps+20)
	res := ControlTrip(TripInput{Trace: in, Stops: stops, Planned: planned})
	if v := res.Stops[2]; v.Status != domain.VisitPassedUnobserved || v.MissProof != "" {
		t.Fatalf("apex checkpoint: %+v", v)
	}
	ca := policy.EvaluateCheckpoints(res.Stops, in.Policy.CheckpointEnabled)
	if ca.State == domain.TriFail || slices.Contains(ca.Reasons, domain.ReasonCheckpointMissed) {
		t.Fatalf("criterion A %s %v: a checkpoint passed on the line is not a proven miss", ca.State, ca.Reasons)
	}
	if res.Trace.Trace != domain.TriPass || !res.Trace.Arrived {
		t.Fatalf("trace %s %v arrived %v", res.Trace.Trace, res.Trace.Reasons, res.Trace.Arrived)
	}
}

// TestCornerBypassStaysMissedStops06 проверяет, что правило проезда по
// трассе не скрывает объезд: автобус уходит с линии за 400 м до угла,
// срезает угол по диагонали в 300-700 м от вершины и возвращается на линию
// через 400 м после угла. Ни одной точки в радиусе остановки и ни одной пары
// соседних точек на трассе вокруг неё: пропуск доказан (MISSED), объезд -
// подтверждённый сход (C FAIL).
func TestCornerBypassStaysMissedStops06(t *testing.T) {
	line := metricLine(t, xy{0, 0}, xy{3000, 0}, xy{3000, 3000})
	mps := 10.0
	path := [][2]float64{{0, 0}, {2600, 0}, {2600, 400}, {3000, 400}}
	var obs []domain.Observation
	for s := 0.0; s <= 5800; s += mps * 10 {
		x, y := alongPath(path, s)
		if s > 3400 {
			x, y = 3000, 400+(s-3400)
		}
		p := ref.Inverse(x, y)
		v := mps
		obs = append(obs, domain.Observation{EventID: fmt.Sprintf("b%04.0f", s), DeviceID: "bus", EventTime: t0.Add(time.Duration(s / mps * float64(time.Second))), Pos: &p, SpeedMps: &v})
	}
	pos := func(s float64) (float64, float64) {
		if s <= 3000 {
			return s, 0
		}
		return 3000, s - 3000
	}
	stops, planned := stopsOnLine(mps, []float64{0, 1500, 3000, 4500, 5800}, pos)
	res := ControlTrip(TripInput{Trace: finished(obs, line, 0, 5800/mps+60), Stops: stops, Planned: planned})
	if v := res.Stops[2]; v.Status != domain.VisitMissed || v.MissProof == "" {
		t.Fatalf("corner cut must stay a proven miss: %+v", v)
	}
	if res.Trace.Trace != domain.TriFail {
		t.Fatalf("trace %s %v", res.Trace.Trace, res.Trace.Reasons)
	}
}

// alongPath возвращает точку на ломаной path на расстоянии s от начала
// (за концом - последняя вершина).
func alongPath(path [][2]float64, s float64) (float64, float64) {
	for i := 1; i < len(path); i++ {
		dx, dy := path[i][0]-path[i-1][0], path[i][1]-path[i-1][1]
		seg := math.Hypot(dx, dy)
		if s <= seg {
			return path[i-1][0] + dx*s/seg, path[i-1][1] + dy*s/seg
		}
		s -= seg
	}
	last := path[len(path)-1]
	return last[0], last[1]
}

// gapTrip строит рейс по прямой линии 10 м/с с точками каждые 10 с до
// beforeS, точками off (секунды от t0 и смещение от линии в метрах) и
// точками каждые 10 с после afterS до 1200 с.
func gapTrip(beforeS, afterS float64, off ...[2]float64) []domain.Observation {
	var obs []domain.Observation
	for s := 0.0; s <= beforeS; s += 10 {
		obs = append(obs, pt(fmt.Sprintf("a%04.0f", s), s, 10*s, 0))
	}
	for k, o := range off {
		obs = append(obs, pt(fmt.Sprintf("off%d", k+1), o[0], 10*o[0], o[1]))
	}
	for s := afterS; s <= 1200; s += 10 {
		obs = append(obs, pt(fmt.Sprintf("b%04.0f", s), s, 10*s, 0))
	}
	return obs
}

// TestDeviationAcrossShortGapRoute12 проверяет route-12: точка в 300 м от
// линии, 70 с без данных и снова точка в 300 м с той же стороны - один
// подтверждённый сход с двумя доказательствами (C FAIL): наблюдённая
// длительность - только наблюдённые части (0 с), наибольшая - весь
// интервал, событие разрыва сохраняется. Те же точки по разные стороны
// линии, за порогом только точка до разрыва, разрыв длиннее TraceMaxGapS и
// одна точка до разрыва после 10 с вне трассы - односторонние кандидаты:
// C UNKNOWN с причиной UNCONFIRMED_DEVIATION (вместе с OBSERVATION_GAP у
// длинного разрыва). Кандидат у разрыва в 120 м (меньше порога плюс 50 м) и
// кандидат без разрыва критерий C не меняют.
func TestDeviationAcrossShortGapRoute12(t *testing.T) {
	line := straightLine(t)
	res := DetectTrace(finished(gapTrip(290, 420, [2]float64{320, 300}, [2]float64{390, 300}), line, 0, 1200))
	if res.Trace != domain.TriFail || len(res.Deviations) != 1 || len(res.Unconfirmed) != 0 {
		t.Fatalf("two points 300 m off on both sides of a 70 s gap: trace %s %v deviations %d candidates %d", res.Trace, res.Reasons, len(res.Deviations), len(res.Unconfirmed))
	}
	d := res.Deviations[0]
	if !slices.Equal(d.Evidence, []string{"off1", "off2"}) || d.ObservedDurationS != 0 || d.MaxDurationS < 70 || !d.Start.Earliest.Equal(at(290)) || !d.End.Latest.Equal(at(420)) {
		t.Fatalf("joined deviation: %+v", d)
	}
	if len(res.Gaps) != 1 || !res.Gaps[0].Start.Earliest.Equal(at(320)) || !res.Gaps[0].End.Earliest.Equal(at(390)) {
		t.Fatalf("the gap event stays: %+v", res.Gaps)
	}
	cases := []struct {
		name    string
		obs     []domain.Observation
		trace   domain.Tri
		reasons []string
	}{
		{"opposite sides of the line", gapTrip(290, 420, [2]float64{320, 300}, [2]float64{390, -300}), domain.TriUnknown, []string{domain.ReasonUnconfirmedDeviation}},
		{"only the point before the gap is off", gapTrip(290, 390, [2]float64{320, 300}), domain.TriUnknown, []string{domain.ReasonUnconfirmedDeviation}},
		{"only the point after the gap is off", gapTrip(320, 420, [2]float64{390, 300}), domain.TriUnknown, []string{domain.ReasonUnconfirmedDeviation}},
		{"gap longer than trace_max_gap_s", gapTrip(290, 680, [2]float64{320, 300}, [2]float64{650, 300}), domain.TriUnknown, []string{domain.ReasonUnconfirmedDeviation, domain.ReasonObservationGap}},
		{"candidate near the corridor edge", gapTrip(290, 420, [2]float64{320, 120}, [2]float64{390, -120}), domain.TriPass, nil},
		{"short candidate without a gap", gapTrip(290, 320, [2]float64{300, 300}, [2]float64{310, 300}), domain.TriPass, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := DetectTrace(finished(c.obs, line, 0, 1200))
			if res.Trace != c.trace || !slices.Equal(res.Reasons, c.reasons) || len(res.Deviations) != 0 {
				t.Fatalf("trace %s reasons %v deviations %d candidates %d", res.Trace, res.Reasons, len(res.Deviations), len(res.Unconfirmed))
			}
		})
	}
}

// TestDeviationAcrossGapBeforeMovementRoute12 проверяет, что объединение
// через разрыв не превращает подачу в сход (решение заказчика 5): точки вне
// трассы по обе стороны разрыва до первого движения вдоль трассы остаются
// событиями PRE_DEPARTURE, критерий C выполняется.
func TestDeviationAcrossGapBeforeMovementRoute12(t *testing.T) {
	line := straightLine(t)
	var obs []domain.Observation
	obs = append(obs, pt("p1", 0, 0, 400), pt("p2", 10, 0, 380), pt("p3", 90, 0, 360))
	for s := 120.0; s <= 1200; s += 10 {
		obs = append(obs, pt(fmt.Sprintf("r%04.0f", s), s, 10*(s-120), 0))
	}
	res := DetectTrace(finished(obs, line, 120, 1200))
	if res.Trace != domain.TriPass || len(res.Deviations)+len(res.Unconfirmed) != 0 || countType(res.QualityEvents, domain.EventPreDeparture) == 0 {
		t.Fatalf("depot run across a gap: trace %s %v deviations %d candidates %d quality %v", res.Trace, res.Reasons, len(res.Deviations), len(res.Unconfirmed), eventTypes(res.QualityEvents))
	}
}
