package assign

import (
	"testing"
	"time"

	"pgregory.net/rapid"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
	"transitlab/internal/plan"
	"transitlab/internal/policy"
	"transitlab/internal/routecontrol"
)

// testPolicy - политика заказчика с порогом схода 100 м и объединением
// критериев combine.
func testPolicy(combine domain.CombineMode) domain.Policy {
	pol := domain.DefaultPolicy("test", 100)
	pol.Combine = combine
	return pol
}

// outcome - итог оценки рейса по окну: критерии, итог и статус КП.
type outcome struct {
	a, b, c, result domain.Tri
	stops           []domain.StopVisit
}

// evaluateTrip оценивает завершённый рейс trip плана p по точкам obs в окне
// w так же, как ядро: контроль трассы и остановок, критерии A и B,
// объединение и решение по завершённому рейсу.
func evaluateTrip(t *testing.T, p domain.Plan, trip domain.TripInstance, w Window, obs []domain.Observation, pol domain.Policy) outcome {
	t.Helper()
	pat, _ := plan.PatternFor(p, trip)
	line, err := geo.NewPolyline(pat.Shape)
	if err != nil {
		t.Fatal(err)
	}
	var in []domain.Observation
	for _, o := range obs {
		if w.Contains(o.EventTime) {
			in = append(in, o)
		}
	}
	ctl := routecontrol.ControlTrip(routecontrol.TripInput{
		Trace: routecontrol.TraceInput{TripID: trip.TripID, Line: line, Obs: in, Policy: pol, WindowStart: w.Start, WindowEnd: w.End, PlannedStart: trip.PlannedStart, Finished: true},
		Stops: pat.Stops, Planned: plan.PlannedStopTimes(trip, pat),
	})
	a := policy.EvaluateCheckpoints(ctl.Stops, pol.CheckpointEnabled)
	b, _ := policy.EvaluateStops(ctl.Stops, pol)
	raw := policy.ApplyTrace(policy.CombineAB(pol.Combine, a, b), ctl.Trace.Trace)
	result, _, _ := policy.Decide(raw, domain.LifecycleFinished)
	return outcome{a: a.State, b: b.State, c: ctl.Trace.Trace, result: result, stops: ctl.Stops}
}

// shuttleDay - синтетический день «челнока»: T1 A->B по плану
// [t1s, t1e], T2 B->A по плану [t2s, t2e], ТС BUS1. Трек: стоянка у A с
// from до dep1, движение до B с прибытием arr1, стоянка у B до dep2,
// движение до A за dur2; шаг 10 с.
func shuttleDay(t1s, t1e, t2s, t2e, from, dep1, arr1, dep2 time.Time, dur2 time.Duration) (domain.Plan, []domain.Observation) {
	p := shuttlePlan(shuttleTrip("T1", "R1-F", "BUS1", t1s, t1e), shuttleTrip("T2", "R1-R", "BUS1", t2s, t2e))
	b := &trackBuilder{device: "BUS1"}
	step := 10 * time.Second
	b.stay(from, dep1, step, 0, 0)
	b.drive(dep1.Add(step), arr1, step, 0, 6000, 0)
	b.stay(arr1.Add(step), dep2, step, 6000, 0)
	b.drive(dep2.Add(step), dep2.Add(dur2), step, 6000, 0, 0)
	return p, b.obs
}

// stopStatus возвращает статус вхождения seq.
func stopStatus(o outcome, seq int) domain.VisitStatus {
	for _, s := range o.stops {
		if s.Seq == seq {
			return s.Status
		}
	}
	return ""
}

// TestBoundsLateArrivalRoute04 - строки route-04 и stops-01: T1 10:00-10:10
// и T2 10:20-10:30 одного ТС; T1 приходит на конечную на 340 с позже
// плана, после середины перерыва (10:15). По середине перерыва конечный
// КП T1 «пропущен» (AND - FAIL); по наблюдённым границам конец T1 -
// отправление T2, начало T2 - прибытие T1: конечная ON_TIME, T1 PASS при
// OR и AND, T2 PASS (начало T2 - стоянка перед его отправлением, которая
// начинается прибытием T1).
func TestBoundsLateArrivalRoute04(t *testing.T) {
	p, obs := shuttleDay(clock(10, 0, 0), clock(10, 10, 0), clock(10, 20, 0), clock(10, 30, 0),
		clock(9, 55, 0), clock(10, 0, 0), clock(10, 15, 40), clock(10, 20, 30), 10*time.Minute)
	pol := testPolicy(domain.CombineAND)
	a := New(p, Config{EarlyToleranceS: pol.EarlyToleranceS, LateToleranceS: pol.LateToleranceS})
	b1, ok1 := a.ObservedBounds("T1", "BUS1", obs, pol)
	b2, ok2 := a.ObservedBounds("T2", "BUS1", obs, pol)
	if !ok1 || !ok2 {
		t.Fatal("bounds not computed")
	}
	if b1.EndBy != BoundDeparture || b1.End.Before(clock(10, 20, 30)) || b1.End.After(clock(10, 21, 0)) || b1.Arrival.IsZero() {
		t.Fatalf("T1 bounds %+v", b1)
	}
	if b2.StartBy != BoundStay || !b2.Start.Equal(b1.Arrival) || !b2.PrevArrival.Equal(b1.Arrival) || !b2.Departure.Equal(b1.End) || b2.EndBy != BoundTolerance {
		t.Fatalf("T2 bounds %+v (T1 arrival %s)", b2, b1.Arrival.Format("15:04:05"))
	}
	if b1.Arrival.Before(clock(10, 15, 0)) || b1.Arrival.After(clock(10, 15, 40)) {
		t.Fatalf("T1 arrival %s", b1.Arrival.Format("15:04:05"))
	}
	legacy, _ := a.Window("T1")
	if got := evaluateTrip(t, p, p.Trips[0], legacy, obs, pol); got.result != domain.TriFail || stopStatus(got, 5) == domain.VisitOnTime {
		t.Fatalf("midpoint window must reproduce the false terminal miss: %+v", got)
	}
	for _, combine := range []domain.CombineMode{domain.CombineOR, domain.CombineAND} {
		pol := testPolicy(combine)
		o1 := evaluateTrip(t, p, p.Trips[0], b1.Window, obs, pol)
		o2 := evaluateTrip(t, p, p.Trips[1], b2.Window, obs, pol)
		if o1.result != domain.TriPass || o1.a != domain.TriPass || stopStatus(o1, 5) != domain.VisitOnTime {
			t.Errorf("%s: T1 %+v", combine, o1)
		}
		if o2.result != domain.TriPass || stopStatus(o2, 1) != domain.VisitOnTime {
			t.Errorf("%s: T2 %+v", combine, o2)
		}
	}
}

// TestBoundsEarlyDepartureStops02 - строка stops-02: T1 прибывает вовремя
// (10:10), T2 с планом 10:20 уходит в 10:13:20 (около -400 с), раньше
// середины перерыва. По наблюдённым границам начало T2 - его отправление, и
// начальная остановка T2 ON_TIME, T2 PASS при AND.
func TestBoundsEarlyDepartureStops02(t *testing.T) {
	p, obs := shuttleDay(clock(10, 0, 0), clock(10, 10, 0), clock(10, 20, 0), clock(10, 30, 0),
		clock(9, 55, 0), clock(10, 0, 0), clock(10, 10, 0), clock(10, 13, 20), 10*time.Minute)
	pol := testPolicy(domain.CombineAND)
	a := New(p, Config{EarlyToleranceS: pol.EarlyToleranceS, LateToleranceS: pol.LateToleranceS})
	b2, _ := a.ObservedBounds("T2", "BUS1", obs, pol)
	if b2.StartBy != BoundDeparture || !b2.Start.Equal(b2.Departure) || b2.Start.After(clock(10, 14, 0)) || b2.PrevArrival.IsZero() {
		t.Fatalf("T2 bounds %+v", b2)
	}
	legacy, _ := a.Window("T2")
	if got := evaluateTrip(t, p, p.Trips[1], legacy, obs, pol); got.result == domain.TriPass {
		t.Fatalf("midpoint window must miss the early departure: %+v", got)
	}
	o2 := evaluateTrip(t, p, p.Trips[1], b2.Window, obs, pol)
	if o2.result != domain.TriPass || stopStatus(o2, 1) != domain.VisitOnTime {
		t.Fatalf("T2 %+v", o2)
	}
	b1, _ := a.ObservedBounds("T1", "BUS1", obs, pol)
	if o1 := evaluateTrip(t, p, p.Trips[0], b1.Window, obs, pol); o1.result != domain.TriPass || b1.EndBy != BoundDeparture || b1.End.After(clock(10, 14, 0)) {
		t.Fatalf("T1 %+v bounds %+v", o1, b1)
	}
}

// TestBoundsBackToBackStops02 - строка stops-02: рейсы встык (T1 до 10:36,
// T2 с 10:36), прибытие T1 в 10:36 и отправление T2 в 10:37: обе
// конечные ON_TIME, оба рейса PASS при AND.
func TestBoundsBackToBackStops02(t *testing.T) {
	p, obs := shuttleDay(clock(10, 6, 0), clock(10, 36, 0), clock(10, 36, 0), clock(11, 6, 0),
		clock(10, 1, 0), clock(10, 6, 0), clock(10, 36, 0), clock(10, 37, 0), 30*time.Minute)
	pol := testPolicy(domain.CombineAND)
	a := New(p, Config{EarlyToleranceS: pol.EarlyToleranceS, LateToleranceS: pol.LateToleranceS})
	b1, _ := a.ObservedBounds("T1", "BUS1", obs, pol)
	b2, _ := a.ObservedBounds("T2", "BUS1", obs, pol)
	o1 := evaluateTrip(t, p, p.Trips[0], b1.Window, obs, pol)
	o2 := evaluateTrip(t, p, p.Trips[1], b2.Window, obs, pol)
	if o1.result != domain.TriPass || stopStatus(o1, 5) != domain.VisitOnTime || o2.result != domain.TriPass || stopStatus(o2, 1) != domain.VisitOnTime {
		t.Fatalf("T1 %+v %+v / T2 %+v %+v", o1, b1, o2, b2)
	}
}

// TestBoundsDepartureBeforeToleranceStops02 - строка stops-02: первый рейс
// дня, ТС уходит из радиуса начальной в 09:48:20 при плане 10:00 (-700 с,
// раньше окна допуска). Начало окна переносится на точку отправления (не
// раньше плана - 1 200 с, стоянка до неё в окно не входит): начальная
// остановка EARLY с фактическим временем, а не пропуск.
func TestBoundsDepartureBeforeToleranceStops02(t *testing.T) {
	p := shuttlePlan(shuttleTrip("T1", "R1-F", "BUS1", clock(10, 0, 0), clock(10, 20, 0)))
	b := &trackBuilder{device: "BUS1"}
	b.stay(clock(9, 41, 0), clock(9, 48, 20), 10*time.Second, 0, 0)
	b.drive(clock(9, 48, 30), clock(10, 18, 0), 10*time.Second, 300, 6000, 0)
	pol := testPolicy(domain.CombineAND)
	a := New(p, Config{EarlyToleranceS: pol.EarlyToleranceS, LateToleranceS: pol.LateToleranceS})
	bounds, _ := a.ObservedBounds("T1", "BUS1", b.obs, pol)
	if bounds.StartBy != BoundDeparture || !bounds.Start.Equal(clock(9, 48, 20)) || !bounds.Departure.Equal(bounds.Start) {
		t.Fatalf("bounds %+v", bounds)
	}
	o := evaluateTrip(t, p, p.Trips[0], bounds.Window, b.obs, pol)
	if stopStatus(o, 1) != domain.VisitEarly {
		t.Fatalf("origin status %s, want EARLY (%+v)", stopStatus(o, 1), o.stops[0])
	}
	if d := o.stops[0].DeltaS; d == nil || *d != -700 {
		t.Fatalf("origin delta %v, want -700 s", o.stops[0].DeltaS)
	}
	legacy, _ := a.Window("T1")
	if got := stopStatus(evaluateTrip(t, p, p.Trips[0], legacy, b.obs, pol), 1); got == domain.VisitEarly {
		t.Fatalf("tolerance window cannot see the early departure, got %s", got)
	}
}

// TestBoundsFallbackWithoutObservation проверяет, что без наблюдений
// границ (нет точек у конечной) окна остаются прежними: середина перерыва
// и окно допуска.
func TestBoundsFallbackWithoutObservation(t *testing.T) {
	p := shuttlePlan(shuttleTrip("T1", "R1-F", "BUS1", clock(10, 0, 0), clock(10, 10, 0)), shuttleTrip("T2", "R1-R", "BUS1", clock(10, 20, 0), clock(10, 30, 0)))
	a := New(p, Config{EarlyToleranceS: 600, LateToleranceS: 900})
	pol := testPolicy(domain.CombineOR)
	for _, id := range []string{"T1", "T2"} {
		b, ok := a.ObservedBounds(id, "BUS1", nil, pol)
		w, _ := a.Window(id)
		if !ok || b.Window != w {
			t.Errorf("%s: bounds %+v, legacy window %+v", id, b, w)
		}
	}
	if b, _ := a.ObservedBounds("T1", "BUS1", nil, pol); b.StartBy != BoundTolerance || b.EndBy != BoundMidpoint {
		t.Errorf("T1 kinds %s %s", b.StartBy, b.EndBy)
	}
	if _, ok := a.ObservedBounds("T1", "BUS9", nil, pol); ok {
		t.Error("unrelated device must give false")
	}
	if from, to, ok := a.HistorySpan("T2", "BUS1"); !ok || !from.Equal(clock(9, 40, 0)) || !to.Equal(clock(10, 45, 0)) {
		t.Errorf("history span %s-%s %v", from.Format("15:04"), to.Format("15:04"), ok)
	}
}

// TestBoundsProperty проверяет на случайных опозданиях прибытия, стоянках
// и шаге телематики 5-30 с, что окно T1 содержит его прибытие (первую точку
// в радиусе конечной), окно T2 - его отправление (последнюю точку в
// радиусе начальной перед уходом), а начало окна не позже конца.
func TestBoundsProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		delay := rapid.IntRange(-300, 780).Draw(t, "arrival_delay_s")
		layover := rapid.IntRange(30, 1500).Draw(t, "layover_s")
		stepS := rapid.IntRange(5, 30).Draw(t, "step_s")
		t1e := clock(10, 10, 0)
		arr := t1e.Add(time.Duration(delay) * time.Second)
		dep := arr.Add(time.Duration(layover) * time.Second)
		if dep.After(clock(10, 20, 0).Add(890 * time.Second)) {
			dep = clock(10, 20, 0).Add(890 * time.Second)
		}
		if !dep.After(arr) {
			t.Skip("departure before arrival")
		}
		p := shuttlePlan(shuttleTrip("T1", "R1-F", "BUS1", clock(10, 0, 0), t1e), shuttleTrip("T2", "R1-R", "BUS1", clock(10, 20, 0), clock(10, 30, 0)))
		step := time.Duration(stepS) * time.Second
		b := &trackBuilder{device: "BUS1"}
		b.stay(clock(9, 55, 0), clock(10, 0, 0), step, 0, 0)
		b.drive(clock(10, 0, 0).Add(step), arr, step, 0, 6000, 0)
		b.stay(arr.Add(step), dep, step, 6000, 0)
		b.drive(dep.Add(step), dep.Add(10*time.Minute), step, 6000, 0, 0)
		pol := testPolicy(domain.CombineAND)
		a := New(p, Config{EarlyToleranceS: 600, LateToleranceS: 900})
		b1, _ := a.ObservedBounds("T1", "BUS1", b.obs, pol)
		b2, _ := a.ObservedBounds("T2", "BUS1", b.obs, pol)
		if b1.End.Before(b1.Start) || b2.End.Before(b2.Start) {
			t.Fatalf("empty window: %+v %+v", b1, b2)
		}
		var firstIn, lastIn time.Time
		for _, o := range b.obs {
			if geo.DistanceM(*o.Pos, pt(6000, 0)) <= 200 {
				if firstIn.IsZero() {
					firstIn = o.EventTime
				}
				lastIn = o.EventTime
			}
		}
		if !b1.Contains(firstIn) {
			t.Fatalf("T1 window %s-%s misses its arrival %s (%+v)", b1.Start.Format("15:04:05"), b1.End.Format("15:04:05"), firstIn.Format("15:04:05"), b1)
		}
		if !b2.Contains(lastIn) {
			t.Fatalf("T2 window %s-%s misses its departure %s (%+v)", b2.Start.Format("15:04:05"), b2.End.Format("15:04:05"), lastIn.Format("15:04:05"), b2)
		}
	})
}

// TestBoundsSilentLayoverRoute04 - строка route-04 (молчащий на стоянке
// трекер): T1 прибывает вовремя, трекер молчит на стоянке 8 минут и
// просыпается перед отправлением T2. Начало T2 - пребывание перед
// отправлением после молчания, поэтому молчание не становится разрывом T2
// (C PASS); окно от прибытия T1 дало бы C UNKNOWN.
func TestBoundsSilentLayoverRoute04(t *testing.T) {
	p := shuttlePlan(shuttleTrip("T1", "R1-F", "BUS1", clock(10, 0, 0), clock(10, 10, 0)), shuttleTrip("T2", "R1-R", "BUS1", clock(10, 20, 0), clock(10, 30, 0)))
	b := &trackBuilder{device: "BUS1"}
	step := 10 * time.Second
	b.stay(clock(9, 55, 0), clock(10, 0, 0), step, 0, 0)
	b.drive(clock(10, 0, 10), clock(10, 10, 0), step, 0, 6000, 0)
	b.stay(clock(10, 10, 10), clock(10, 11, 0), step, 6000, 0)
	b.stay(clock(10, 19, 30), clock(10, 20, 10), step, 6000, 0)
	b.drive(clock(10, 20, 20), clock(10, 30, 10), step, 6000, 0, 0)
	pol := testPolicy(domain.CombineAND)
	a := New(p, Config{EarlyToleranceS: 600, LateToleranceS: 900})
	b2, _ := a.ObservedBounds("T2", "BUS1", b.obs, pol)
	if b2.StartBy != BoundStay || !b2.Start.Equal(clock(10, 19, 30)) || b2.PrevArrival.IsZero() {
		t.Fatalf("T2 bounds %+v", b2)
	}
	if o := evaluateTrip(t, p, p.Trips[1], b2.Window, b.obs, pol); o.c != domain.TriPass || o.result != domain.TriPass {
		t.Fatalf("T2 %+v", o)
	}
	fromArrival := b2.Window
	fromArrival.Start = b2.PrevArrival
	if o := evaluateTrip(t, p, p.Trips[1], fromArrival, b.obs, pol); o.c != domain.TriUnknown {
		t.Fatalf("a window from the arrival must expose the layover gap: C=%s", o.c)
	}
	b1, _ := a.ObservedBounds("T1", "BUS1", b.obs, pol)
	if o := evaluateTrip(t, p, p.Trips[0], b1.Window, b.obs, pol); o.result != domain.TriPass || b1.EndBy != BoundDeparture {
		t.Fatalf("T1 %+v bounds %+v", o, b1)
	}
}

// TestBoundsTerminalManoeuvreStops10 - строка stops-10: ТС прибывает на
// конечную, через 3 минуты выезжает из радиуса вдоль линии на 700 м,
// возвращается и уходит в рейс T2 в 10:20:10. Отправление - последний
// выход из радиуса перед уходом, а не манёвр: начальная T2 ON_TIME, а не
// EARLY.
func TestBoundsTerminalManoeuvreStops10(t *testing.T) {
	p := shuttlePlan(shuttleTrip("T1", "R1-F", "BUS1", clock(10, 0, 0), clock(10, 10, 0)), shuttleTrip("T2", "R1-R", "BUS1", clock(10, 20, 0), clock(10, 30, 0)))
	b := &trackBuilder{device: "BUS1"}
	step := 10 * time.Second
	b.stay(clock(9, 55, 0), clock(10, 0, 0), step, 0, 0)
	b.drive(clock(10, 0, 10), clock(10, 10, 0), step, 0, 6000, 0)
	b.stay(clock(10, 10, 10), clock(10, 13, 0), step, 6000, 0)
	b.drive(clock(10, 13, 10), clock(10, 14, 30), step, 6000, 5300, 0)
	b.drive(clock(10, 14, 40), clock(10, 16, 0), step, 5300, 6000, 0)
	b.stay(clock(10, 16, 10), clock(10, 20, 10), step, 6000, 0)
	b.drive(clock(10, 20, 20), clock(10, 30, 10), step, 6000, 0, 0)
	pol := testPolicy(domain.CombineAND)
	a := New(p, Config{EarlyToleranceS: 600, LateToleranceS: 900})
	b2, _ := a.ObservedBounds("T2", "BUS1", b.obs, pol)
	if b2.Departure.Before(clock(10, 20, 10)) || b2.Departure.After(clock(10, 20, 40)) || b2.Start.Before(clock(10, 15, 30)) || b2.Start.After(clock(10, 16, 10)) {
		t.Fatalf("T2 bounds %+v", b2)
	}
	o := evaluateTrip(t, p, p.Trips[1], b2.Window, b.obs, pol)
	if stopStatus(o, 1) != domain.VisitOnTime || o.result != domain.TriPass {
		t.Fatalf("T2 %+v", o)
	}
}

// TestBoundsLayoverNotCoverageRoute04 - строка route-04 (покрытие): ТС
// стоит у общей конечной весь перерыв с наблюдениями, а на рейсе T2 есть
// разрыв 270 с, при котором покрытие рейса ниже 80 % (C UNKNOWN). Начало
// окна не сдвигается к прибытию T1 раньше прежней границы, поэтому
// наблюдённая стоянка не пополняет покрытие T2 и C остаётся UNKNOWN.
func TestBoundsLayoverNotCoverageRoute04(t *testing.T) {
	p := shuttlePlan(shuttleTrip("T1", "R1-F", "BUS1", clock(10, 0, 0), clock(10, 10, 0)), shuttleTrip("T2", "R1-R", "BUS1", clock(10, 30, 0), clock(10, 40, 0)))
	b := &trackBuilder{device: "BUS1"}
	step := 10 * time.Second
	b.stay(clock(9, 55, 0), clock(10, 0, 0), step, 0, 0)
	b.drive(clock(10, 0, 10), clock(10, 10, 0), step, 0, 6000, 0)
	b.stay(clock(10, 10, 10), clock(10, 30, 0), step, 6000, 0)
	b.drive(clock(10, 30, 10), clock(10, 33, 0), step, 6000, 4300, 0)
	b.drive(clock(10, 37, 30), clock(10, 40, 10), step, 1600, 0, 0)
	pol := testPolicy(domain.CombineOR)
	a := New(p, Config{EarlyToleranceS: 600, LateToleranceS: 900})
	b2, _ := a.ObservedBounds("T2", "BUS1", b.obs, pol)
	legacy, _ := a.Window("T2")
	if b2.Start.Before(legacy.Start) {
		t.Fatalf("T2 start %s before the old boundary %s", b2.Start.Format("15:04:05"), legacy.Start.Format("15:04:05"))
	}
	o, l := evaluateTrip(t, p, p.Trips[1], b2.Window, b.obs, pol), evaluateTrip(t, p, p.Trips[1], legacy, b.obs, pol)
	if o.c != l.c || o.c != domain.TriUnknown {
		t.Fatalf("C with observed bounds %s, with the midpoint %s, want UNKNOWN for both", o.c, l.c)
	}
	fromArrival := b2.Window
	fromArrival.Start = b2.PrevArrival
	if c := evaluateTrip(t, p, p.Trips[1], fromArrival, b.obs, pol).c; c != domain.TriPass {
		t.Fatalf("a window from the arrival would hide the gap behind the observed layover: C=%s", c)
	}
}

// TestBoundsStartNotAfterPlannedRoute04 - строка route-04 (покрытие от
// планового начала): ТС приходит к начальной на 12 минут позже планового
// начала, и трекер молчит до этого. Окно не начинается позже планового
// начала, поэтому время без наблюдений от планового начала остаётся
// разрывом (C UNKNOWN), как и по середине перерыва.
func TestBoundsStartNotAfterPlannedRoute04(t *testing.T) {
	p := shuttlePlan(shuttleTrip("T1", "R1-F", "BUS1", clock(10, 0, 0), clock(10, 20, 0)))
	b := &trackBuilder{device: "BUS1"}
	step := 10 * time.Second
	b.stay(clock(10, 12, 0), clock(10, 13, 0), step, 0, 0)
	b.drive(clock(10, 13, 10), clock(10, 33, 0), step, 0, 6000, 0)
	pol := testPolicy(domain.CombineOR)
	a := New(p, Config{EarlyToleranceS: 600, LateToleranceS: 900})
	bounds, _ := a.ObservedBounds("T1", "BUS1", b.obs, pol)
	if bounds.Start.After(clock(10, 0, 0)) {
		t.Fatalf("start %s after the planned start", bounds.Start.Format("15:04:05"))
	}
	legacy, _ := a.Window("T1")
	o, l := evaluateTrip(t, p, p.Trips[0], bounds.Window, b.obs, pol), evaluateTrip(t, p, p.Trips[0], legacy, b.obs, pol)
	if o.c != domain.TriUnknown || l.c != domain.TriUnknown {
		t.Fatalf("C observed %s, midpoint %s, want UNKNOWN for both", o.c, l.c)
	}
}
