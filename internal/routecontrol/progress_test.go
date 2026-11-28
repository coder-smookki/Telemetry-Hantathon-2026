package routecontrol

import (
	"fmt"
	"math"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

type xy [2]float64

// waypoint - точка маршрута движения автобуса в метрах проекции ref и
// стоянка в ней в секундах.
type waypoint struct {
	x, y  float64
	dwell int
}

func metricLine(t *testing.T, pts ...xy) *geo.Polyline {
	t.Helper()
	var ll []domain.LatLon
	for _, p := range pts {
		ll = append(ll, ref.Inverse(p[0], p[1]))
	}
	l, err := geo.NewPolyline(ll)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func along(pts ...xy) []waypoint {
	var w []waypoint
	for _, p := range pts {
		w = append(w, waypoint{x: p[0], y: p[1]})
	}
	return w
}

// positionAt возвращает положение и скорость автобуса, который едет по
// точкам w со скоростью speed м/с и стоит в каждой точке её dwell секунд,
// через sec секунд после начала движения.
func positionAt(w []waypoint, speed, sec float64) (float64, float64, float64) {
	x, y := w[0].x, w[0].y
	for i := 0; i < len(w); i++ {
		if sec <= float64(w[i].dwell) {
			return w[i].x, w[i].y, 0
		}
		sec -= float64(w[i].dwell)
		if i+1 == len(w) {
			return w[i].x, w[i].y, 0
		}
		dx, dy := w[i+1].x-w[i].x, w[i+1].y-w[i].y
		leg := math.Hypot(dx, dy)
		if legS := leg / speed; sec <= legS {
			f := sec / legS
			return w[i].x + f*dx, w[i].y + f*dy, speed
		} else {
			sec -= legS
		}
		x, y = w[i+1].x, w[i+1].y
	}
	return x, y, 0
}

// driveTime возвращает полное время проезда по точкам w в секундах.
func driveTime(w []waypoint, speed float64) float64 {
	total := 0.0
	for i := range w {
		total += float64(w[i].dwell)
		if i+1 < len(w) {
			total += math.Hypot(w[i+1].x-w[i].x, w[i+1].y-w[i].y) / speed
		}
	}
	return total
}

// simulate строит наблюдения проезда по точкам w: шаг по времени
// равномерно 5-30 с (seed), шум положения с СКО noise метров по каждой оси.
func simulate(w []waypoint, speed, noise float64, seed uint64) []domain.Observation {
	r := rand.New(rand.NewPCG(seed, 7))
	total := driveTime(w, speed)
	var out []domain.Observation
	for sec, i := 0.0, 0; sec <= total; i++ {
		x, y, v := positionAt(w, speed, sec)
		x += r.NormFloat64() * noise
		y += r.NormFloat64() * noise
		p := ref.Inverse(x, y)
		vv := v
		out = append(out, domain.Observation{EventID: fmt.Sprintf("p%04d", i), EventTime: t0.Add(time.Duration(sec * float64(time.Second))), Pos: &p, SpeedMps: &vv})
		sec += float64(5 + r.IntN(26))
	}
	return out
}

func traceOf(line *geo.Polyline, obs []domain.Observation) TraceResult {
	pol := domain.DefaultPolicy("t", 100)
	return DetectTrace(TraceInput{TripID: "trip", Line: line, Obs: obs, Policy: pol, WindowStart: obs[0].EventTime, WindowEnd: obs[len(obs)-1].EventTime, PlannedStart: obs[0].EventTime})
}

// maxWholeLineDistance возвращает наибольшее расстояние точек до всей линии
// без учёта прогресса.
func maxWholeLineDistance(line *geo.Polyline, obs []domain.Observation) float64 {
	m := 0.0
	for _, o := range obs {
		m = math.Max(m, line.Locate(*o.Pos).DistanceM)
	}
	return m
}

// Линии проверки: петля на конце прямого участка (отрезок туда, петля,
// отрезок обратно по другой стороне улицы), маршрут туда и обратно по одной
// улице и восьмёрка с подъездом и выездом.
func loopLine(t *testing.T) *geo.Polyline {
	return metricLine(t, xy{0, 0}, xy{2000, 0}, xy{3000, -500}, xy{3000, 500}, xy{2000, 10}, xy{0, 10})
}

func outAndBackLine(t *testing.T) *geo.Polyline {
	return metricLine(t, xy{0, 0}, xy{3000, 0}, xy{3000, 10}, xy{0, 10})
}

var figureEight = []xy{{0, -1500}, {0, 0}, {1000, 1000}, {2000, 0}, {1000, -1000}, {0, 0}, {-1000, 1000}, {-2000, 0}, {-1000, -1000}, {0, 0}, {0, 1500}}

func figureEightLine(t *testing.T) *geo.Polyline {
	return metricLine(t, figureEight...)
}

func assertShortcutDetected(t *testing.T, line *geo.Polyline, obs []domain.Observation) {
	t.Helper()
	if d := maxWholeLineDistance(line, obs); d > 40 {
		t.Fatalf("shortcut must stay near another part of the line, max whole-line distance %.1f m", d)
	}
	res := traceOf(line, obs)
	if res.Trace != domain.TriFail || len(res.Deviations) == 0 {
		t.Fatalf("shortcut along another part of the line not detected: trace=%s deviations=%d unconfirmed=%d", res.Trace, len(res.Deviations), len(res.Unconfirmed))
	}
	if !strings.Contains(res.Deviations[0].Note, "вне порядка следования") {
		t.Fatalf("deviation note must explain the out-of-sequence movement: %q", res.Deviations[0].Note)
	}
}

// TestShortcutSkippingLoop проверяет TC-14 на петле: автобус разворачивается у
// входа в петлю и возвращается по обратной стороне улицы. Все точки ближе
// 40 м к линии, но участок петли пропущен - это сход.
func TestShortcutSkippingLoop(t *testing.T) {
	line := loopLine(t)
	for seed := uint64(1); seed <= 5; seed++ {
		obs := simulate(along(xy{0, 0}, xy{2000, 0}, xy{2000, 10}, xy{0, 10}), 8, 5, seed)
		assertShortcutDetected(t, line, obs)
	}
}

// TestShortcutOutAndBack проверяет TC-14 на маршруте туда и обратно по одной
// улице: разворот на середине вместо конца маршрута - сход.
func TestShortcutOutAndBack(t *testing.T) {
	line := outAndBackLine(t)
	for seed := uint64(1); seed <= 5; seed++ {
		obs := simulate(along(xy{0, 0}, xy{1500, 0}, xy{1500, 10}, xy{0, 10}), 8, 5, seed)
		assertShortcutDetected(t, line, obs)
	}
}

// TestShortcutFigureEight проверяет TC-14 на восьмёрке: автобус пропускает
// первую петлю и сразу едет по второй, то есть вдоль другой части линии.
func TestShortcutFigureEight(t *testing.T) {
	line := figureEightLine(t)
	for seed := uint64(1); seed <= 5; seed++ {
		obs := simulate(along(xy{0, -1500}, xy{0, 0}, xy{-1000, 1000}, xy{-2000, 0}, xy{-1000, -1000}, xy{0, 0}, xy{0, 1500}), 8, 5, seed)
		assertShortcutDetected(t, line, obs)
	}
}

// withStopsAndManoeuvres добавляет к проезду по вершинам линии стоянку и
// манёвр на начальной конечной (вперёд и назад до отправления), стоянки на
// промежуточных вершинах и отъезд в сторону после прибытия.
func withStopsAndManoeuvres(v []xy) []waypoint {
	dx, dy := v[1][0]-v[0][0], v[1][1]-v[0][1]
	n := math.Hypot(dx, dy)
	ux, uy := dx/n, dy/n
	w := []waypoint{{x: v[0][0], y: v[0][1], dwell: 90}, {x: v[0][0] + 120*ux, y: v[0][1] + 120*uy, dwell: 20}, {x: v[0][0], y: v[0][1], dwell: 60}}
	for i := 1; i < len(v); i++ {
		dwell := 0
		if i%2 == 0 && i+1 < len(v) {
			dwell = 45
		}
		w = append(w, waypoint{x: v[i][0], y: v[i][1], dwell: dwell})
	}
	last := v[len(v)-1]
	w = append(w, waypoint{x: last[0] - 400*uy, y: last[1] + 400*ux})
	return w
}

// TestNoisyOnRouteRunsHaveNoDeviation проверяет отсутствие ложных сходов на
// петле, маршруте туда и обратно и восьмёрке: шум GPS 8 м, шаг 5-30 с,
// стоянки, манёвр на начальной конечной и отъезд после прибытия.
func TestNoisyOnRouteRunsHaveNoDeviation(t *testing.T) {
	cases := []struct {
		name  string
		line  *geo.Polyline
		verts []xy
	}{
		{"loop", loopLine(t), []xy{{0, 0}, {2000, 0}, {3000, -500}, {3000, 500}, {2000, 10}, {0, 10}}},
		{"out-and-back", outAndBackLine(t), []xy{{0, 0}, {3000, 0}, {3000, 10}, {0, 10}}},
		{"figure-eight", figureEightLine(t), figureEight},
	}
	for _, c := range cases {
		for seed := uint64(1); seed <= 8; seed++ {
			obs := simulate(withStopsAndManoeuvres(c.verts), 8, 8, seed)
			res := traceOf(c.line, obs)
			if len(res.Deviations)+len(res.Unconfirmed) != 0 || res.Trace != domain.TriPass {
				t.Fatalf("%s seed %d: false deviations %d, candidates %d, trace %s: %+v", c.name, seed, len(res.Deviations), len(res.Unconfirmed), res.Trace, res.Deviations)
			}
			if !res.Arrived || res.ProgressM < c.line.Length()-terminalRadiusM {
				t.Fatalf("%s seed %d: arrived=%v progress %.0f of %.0f", c.name, seed, res.Arrived, res.ProgressM, c.line.Length())
			}
		}
	}
}

// TestRecoveryAfterGapOnReturnLeg проверяет восстановление после разрыва:
// связь пропадает на прямом проходе и появляется, когда автобус уже едет
// обратно по той же улице; ложного схода нет, прогресс продолжается по
// обратному проходу.
func TestRecoveryAfterGapOnReturnLeg(t *testing.T) {
	line := outAndBackLine(t)
	for seed := uint64(1); seed <= 5; seed++ {
		full := simulate(along(xy{0, 0}, xy{3000, 0}, xy{3000, 10}, xy{0, 10}), 8, 5, seed)
		var obs []domain.Observation
		for _, o := range full {
			x, _ := ref.Forward(*o.Pos)
			sec := o.EventTime.Sub(t0).Seconds()
			if sec > 1000/8.0 && (sec < 4100/8.0 || x > 2050) {
				continue
			}
			obs = append(obs, o)
		}
		res := traceOf(line, obs)
		if len(res.Deviations) != 0 || len(res.Gaps) != 1 {
			t.Fatalf("seed %d: deviations %d gaps %d: %+v", seed, len(res.Deviations), len(res.Gaps), res.Deviations)
		}
		if !res.Arrived {
			t.Fatalf("seed %d: trip must arrive after the gap, progress %.0f", seed, res.ProgressM)
		}
	}
}

// TestWrongDirectionBeyondBacktrack проверяет ограничение отката: движение
// назад по трассе дальше допустимого отката и порога - сход, хотя точки лежат
// на линии.
func TestWrongDirectionBeyondBacktrack(t *testing.T) {
	line := straightLine(t)
	obs := simulate(along(xy{0, 0}, xy{3000, 0}, xy{2000, 0}), 8, 5, 3)
	res := traceOf(line, obs)
	if len(res.Deviations) != 1 || res.Trace != domain.TriFail {
		t.Fatalf("backward run of 1000 m: deviations %d trace %s", len(res.Deviations), res.Trace)
	}
	short := simulate(along(xy{0, 0}, xy{3000, 0}, xy{2900, 0}, xy{5000, 0}), 8, 5, 3)
	if res := traceOf(line, short); len(res.Deviations) != 0 {
		t.Fatalf("backtrack of 100 m must be tolerated: %+v", res.Deviations)
	}
}

// TestSpikeAheadOnRouteDoesNotPullProgress проверяет редкую телеметрию (шаг
// 30 с): одиночная ошибочная точка на трассе в 800 м впереди автобуса
// проходит кинематический фильтр и попадает в окно прогресса, но не
// переносит прогресс вперёд, и следующие точки не становятся сходом.
func TestSpikeAheadOnRouteDoesNotPullProgress(t *testing.T) {
	var steps []step
	for i := 0; i < 40; i++ {
		steps = append(steps, step{30, 0})
	}
	obs := track(steps, 8)
	x, _ := ref.Forward(*obs[20].Pos)
	ahead := ref.Inverse(x+800, 0)
	obs[20].Pos = &ahead
	res := DetectTrace(input(obs, straightLine(t), 15))
	if len(res.Deviations)+len(res.Unconfirmed) != 0 || res.Trace != domain.TriPass {
		t.Fatalf("spike ahead created deviations: %+v %+v", res.Deviations, res.Unconfirmed)
	}
}

// TestPreviousTripTailInWindow проверяет окно рейса, в которое попал
// хвост опоздавшего предыдущего рейса: автобус доезжает до начальной
// конечной навстречу направлению линии, стоит и затем выполняет рейс. До
// отправления движение назад не считается сходом.
func TestPreviousTripTailInWindow(t *testing.T) {
	line := straightLine(t)
	w := []waypoint{{x: 2600, y: 0}, {x: 0, y: 0, dwell: 240}, {x: 20000, y: 0}}
	for seed := uint64(1); seed <= 5; seed++ {
		res := traceOf(line, simulate(w, 8, 8, seed))
		if len(res.Deviations)+len(res.Unconfirmed) != 0 || !res.Arrived {
			t.Fatalf("seed %d: deviations %+v candidates %d arrived %v", seed, res.Deviations, len(res.Unconfirmed), res.Arrived)
		}
	}
}
