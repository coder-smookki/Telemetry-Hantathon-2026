package routecontrol

import (
	"fmt"
	"math"
	"testing"
	"time"

	"pgregory.net/rapid"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// at возвращает момент через sec секунд после t0.
func at(sec float64) time.Time { return t0.Add(time.Duration(sec * float64(time.Second))) }

// pointsAlong строит точки на линии y = 0 в положениях xs (метры) при
// скорости speed м/с от x = 0.
func pointsAlong(prefix string, xs []float64, speed float64) []domain.Observation {
	var out []domain.Observation
	for i, x := range xs {
		p := ref.Inverse(x, 0)
		v := speed
		out = append(out, domain.Observation{EventID: fmt.Sprintf("%s%02d", prefix, i), DeviceID: "bus", EventTime: at(x / speed), Pos: &p, SpeedMps: &v})
	}
	return out
}

// stopsAt возвращает вхождения в точках (x, y) с плановым временем x / speed
// после t0 (nil в planned - без планового времени).
func stopsAt(speed float64, pos ...xy) ([]domain.StopOccurrence, []time.Time) {
	var stops []domain.StopOccurrence
	var planned []time.Time
	for k, p := range pos {
		stops = append(stops, domain.StopOccurrence{Seq: k + 1, StopID: fmt.Sprintf("S%d", k+1), Name: fmt.Sprintf("Остановка %d", k+1), Pos: ref.Inverse(p[0], p[1]), IsCheckpoint: k == 0 || k == len(pos)-1})
		planned = append(planned, at(p[0]/speed))
	}
	return stops, planned
}

func runTrip(t *testing.T, line *geo.Polyline, obs []domain.Observation, stops []domain.StopOccurrence, planned []time.Time, endS float64) TripResult {
	t.Helper()
	in := finished(obs, line, 0, endS)
	return ControlTrip(TripInput{Trace: in, Stops: stops, Planned: planned})
}

// TestPassedUnobservedStops06 проверяет stops-06 и доказанный пропуск
// (бэклог 15): остановки через 1 500 м, автобус 15 м/с, точки на 1 280 и
// 1 730 м (шаг 30 с) - остановку проехали между точками на трассе: статус
// PASSED_UNOBSERVED с интервалом проезда, а не MISSED. Объезд остановки в
// 400 м от трассы - доказанный пропуск MISSED (BYPASSED) и сход. Остановка
// без планового времени внутри разрыва 4 минуты - не MISSED.
func TestPassedUnobservedStops06(t *testing.T) {
	line := straightLine(t)
	xs := []float64{0, 400, 800, 1280, 1730, 2150, 2600, 3000, 3400, 3800, 4200, 4500, 4900, 5300, 5700, 6000, 6400}
	stops, planned := stopsAt(15, xy{0, 0}, xy{1500, 0}, xy{3000, 0}, xy{4500, 0}, xy{6000, 0})
	res := runTrip(t, line, pointsAlong("p", xs, 15), stops, planned, 6400/15)
	v := res.Stops[1]
	if v.Status != domain.VisitPassedUnobserved || !v.PassBounds.Earliest.Equal(at(1280.0/15)) || !v.PassBounds.Latest.Equal(at(1730.0/15)) || v.MissProof != "" {
		t.Fatalf("passed between points: %+v", v)
	}
	for _, k := range []int{0, 2, 3, 4} {
		if res.Stops[k].Status != domain.VisitOnTime {
			t.Fatalf("stop %d: %+v", k+1, res.Stops[k])
		}
	}
	bypass := leg("b", 0, 600, 10, 10, func(s float64) (float64, float64) {
		x := 10 * s
		switch {
		case x <= 2400 || x >= 3600:
			return x, 0
		case x <= 2600:
			return x, 2 * (x - 2400)
		case x >= 3400:
			return x, 2 * (3600 - x)
		}
		return x, 400
	})
	stops, planned = stopsAt(10, xy{0, 0}, xy{1500, 0}, xy{3000, 0}, xy{4500, 0}, xy{6000, 0})
	res = runTrip(t, line, bypass, stops, planned, 600)
	if v := res.Stops[2]; v.Status != domain.VisitMissed || v.MissProof != domain.MissProofBypassed || res.Trace.Trace != domain.TriFail {
		t.Fatalf("bypassed stop: %+v trace %s", v, res.Trace.Trace)
	}
	gapped := cut(leg("g", 0, 600, 10, 10, func(s float64) (float64, float64) { return 10 * s, 0 }), 180, 420)
	planned[2] = time.Time{}
	res = runTrip(t, line, gapped, stops, planned, 600)
	if v := res.Stops[2]; v.Status == domain.VisitMissed || v.PlannedTime != nil {
		t.Fatalf("stop without a planned time inside a 4 minute gap: %+v", v)
	}
}

// TestOneVisitTimeDecision6 проверяет решение заказчика 6 (stops-11): у
// остановки одно время посещения - отправление для начальной (последняя
// точка первого пребывания в радиусе: стоянка до 120 с и первая точка в
// пути в 150 м) и прибытие для остальных (первая точка в радиусе), даже
// если автобус стоит у промежуточной остановки 5 минут.
func TestOneVisitTimeDecision6(t *testing.T) {
	line := straightLine(t)
	obs := sortedObs(
		leg("o", 0, 120, 15, 0, func(float64) (float64, float64) { return 0, 5 }),
		leg("a", 135, 250, 15, 10, func(s float64) (float64, float64) { return 10 * (s - 120), 0 }),
		leg("w", 255, 555, 15, 0, func(float64) (float64, float64) { return 1350, 0 }),
		leg("b", 570, 900, 15, 10, func(s float64) (float64, float64) { return 1350 + 10*(s-555), 0 }),
	)
	stops, _ := stopsAt(10, xy{0, 0}, xy{1400, 0}, xy{4800, 0})
	planned := []time.Time{at(120), at(300), at(900)}
	res := runTrip(t, line, obs, stops, planned, 900)
	origin, mid := res.Stops[0], res.Stops[1]
	if origin.ActualTime == nil || !origin.ActualTime.Equal(at(135)) || origin.Evidence[0] != "a00135" {
		t.Fatalf("origin must use the departure (last point of the first stay): %+v", origin)
	}
	if mid.ActualTime == nil || !mid.ActualTime.Equal(at(240)) || mid.Evidence[0] != "a00240" {
		t.Fatalf("intermediate stop must use the arrival (first point in the radius): %+v", mid)
	}
	if *mid.DeltaS >= 0 || mid.Status != domain.VisitOnTime {
		t.Fatalf("arrival before the plan: %+v", mid)
	}
}

// TestTripEndsAtArrivalStops09 проверяет stops-09: на прямом ходу точки у
// остановки 2 пропали (разрыв), автобус прибыл на конечную и поехал назад
// по той же улице в парк. Поездка после прибытия посещений не даёт:
// остановка 2 не получает позднее посещение, остановки 3-5 - вовремя.
// Выброс отлёта в радиусе остановки посещения тоже не даёт.
func TestTripEndsAtArrivalStops09(t *testing.T) {
	line := metricLine(t, xy{0, 0}, xy{6000, 0})
	out := cut(leg("f", 0, 600, 10, 10, func(s float64) (float64, float64) { return 10 * s, 0 }), 120, 190)
	back := leg("k", 660, 1300, 10, 10, func(s float64) (float64, float64) { return 6000 - 10*(s-660), 0 })
	stops, planned := stopsAt(10, xy{0, 0}, xy{1500, 0}, xy{3000, 0}, xy{4500, 0}, xy{6000, 0})
	res := runTrip(t, line, sortedObs(out, back), stops, planned, 1300)
	if !res.Trace.Arrived {
		t.Fatalf("trip must arrive: %+v", res.Trace.EndAt)
	}
	if v := res.Stops[1]; v.Status == domain.VisitLate || v.Status == domain.VisitOnTime || v.Status == domain.VisitMissed {
		t.Fatalf("stop 2 must stay open, not visited by the depot run: %+v", v)
	}
	for _, k := range []int{2, 3, 4} {
		if res.Stops[k].Status != domain.VisitOnTime {
			t.Fatalf("stop %d: %+v", k+1, res.Stops[k])
		}
	}
	spike := leg("s", 0, 600, 10, 10, func(s float64) (float64, float64) { return 10 * s, 0 })
	p := ref.Inverse(3000, 350)
	spike = append(spike, domain.Observation{EventID: "spike", DeviceID: "bus", EventTime: at(295), Pos: &p})
	stops, planned = stopsAt(10, xy{0, 0}, xy{1500, 0}, xy{3000, 350}, xy{4500, 0}, xy{6000, 0})
	res = runTrip(t, line, sortedObs(spike), stops, planned, 600)
	if v := res.Stops[2]; v.Status == domain.VisitOnTime || len(v.Evidence) > 0 && v.Evidence[0] == "spike" {
		t.Fatalf("excursion spike must not prove a visit: %+v", v)
	}
}

// TestRightPassOnTurnRoute10 проверяет route-10 и stops-08: маршрут туда и
// обратно по улицам в 150 м друг от друга, точки у разворота пропали.
// Остановка обратного хода в 150 м от прямого прохода засчитывается только
// обратному проходу по привязке вдоль трассы: вовремя, а не «раньше» на
// прямом ходу.
func TestRightPassOnTurnRoute10(t *testing.T) {
	line := metricLine(t, xy{0, 0}, xy{3000, 0}, xy{3000, 150}, xy{0, 150})
	drive := leg("r", 0, 615, 15, 10, func(s float64) (float64, float64) {
		d := 10 * s
		switch {
		case d <= 3000:
			return d, 0
		case d <= 3150:
			return 3000, d - 3000
		}
		return 3000 - (d - 3150), 150
	})
	obs := cut(drive, 255, 345)
	stops, planned := stopsAt(10, xy{0, 0}, xy{1500, 0}, xy{3000, 75})
	more, _ := stopsAt(10, xy{1500, 150}, xy{0, 150})
	for i := range more {
		more[i].Seq = len(stops) + i + 1
	}
	stops = append(stops, more...)
	planned = append(planned, at(465), at(615))
	res := runTrip(t, line, obs, stops, planned, 615)
	v := res.Stops[3]
	if v.Status != domain.VisitOnTime || v.ActualTime == nil || v.ActualTime.Before(at(400)) {
		t.Fatalf("reverse-side stop must be matched to the return pass: %+v", v)
	}
}

// TestNeighbourPointStops07 проверяет stops-07: остановки на 3 000 и
// 3 100 м, единственная точка между ними (3 050 м) засчитана первой;
// вторая остановка - UNKNOWN, а не доказанный пропуск, хотя окно покрыто.
func TestNeighbourPointStops07(t *testing.T) {
	line := straightLine(t)
	xs := []float64{0, 300, 600, 900, 1200, 1500, 1800, 2100, 2450, 2750, 3050, 3350, 3650, 3950}
	stops, planned := stopsAt(10, xy{0, 0}, xy{3000, 0}, xy{3100, 0}, xy{3950, 0})
	res := runTrip(t, line, pointsAlong("p", xs, 10), stops, planned, 395)
	if res.Stops[1].Status != domain.VisitOnTime || res.Stops[2].Status == domain.VisitMissed {
		t.Fatalf("neighbour stops: %+v / %+v", res.Stops[1], res.Stops[2])
	}
}

// TestUnreachableStopNotReached проверяет доказательство недостижимостью
// (бэклог 15): автобус сломался на 5 000 м, связь пропала на 10 минут, затем
// точки снова у 5 000 м. Остановка в 10 км - радиус недостижим за 10 минут
// со скоростью VehicleMaxKmh, пропуск доказан (NOT_REACHED); остановка в
// 2 км достижима за время разрыва - UNKNOWN.
func TestUnreachableStopNotReached(t *testing.T) {
	line := straightLine(t)
	obs := sortedObs(
		leg("r", 0, 500, 10, 10, func(s float64) (float64, float64) { return 10 * s, 0 }),
		leg("w", 1100, 2600, 30, 0, func(float64) (float64, float64) { return 5000, 0 }),
	)
	stops, planned := stopsAt(10, xy{0, 0}, xy{2500, 0}, xy{7000, 0}, xy{15000, 0})
	res := runTrip(t, line, obs, stops, planned, 2600)
	if v := res.Stops[2]; v.Status != domain.VisitUnknown {
		t.Fatalf("reachable stop during the gap: %+v", v)
	}
	if v := res.Stops[3]; v.Status != domain.VisitMissed || v.MissProof != domain.MissProofNotReached {
		t.Fatalf("unreachable stop: %+v", v)
	}
}

// TestMissedImpliesNoPassProperty проверяет свойство доказанного пропуска
// (бэклог 15): при шаге точек не длиннее ObservationGapS и движении по
// прямой между точками статус MISSED ставится, только если ломаная через
// точки ни разу не входила в радиус остановки, а точка в радиусе
// исключает MISSED.
func TestMissedImpliesNoPassProperty(t *testing.T) {
	pol := domain.DefaultPolicy("t", 100)
	stop := ref.Inverse(0, 0)
	rapid.Check(t, func(rt *rapid.T) {
		n := rapid.IntRange(2, 40).Draw(rt, "n")
		x, y := rapid.Float64Range(-3000, 3000).Draw(rt, "x0"), rapid.Float64Range(-3000, 3000).Draw(rt, "y0")
		sec := 0.0
		var obs []domain.Observation
		var xs, ys []float64
		for i := 0; i < n; i++ {
			p := ref.Inverse(x, y)
			obs = append(obs, domain.Observation{EventID: fmt.Sprintf("q%02d", i), DeviceID: "bus", EventTime: at(sec), Pos: &p})
			xs, ys = append(xs, x), append(ys, y)
			dt := float64(rapid.IntRange(5, 60).Draw(rt, "dt"))
			heading := rapid.Float64Range(0, 2*math.Pi).Draw(rt, "heading")
			speed := rapid.Float64Range(0, 20).Draw(rt, "speed")
			sec += dt
			x, y = x+speed*dt*math.Cos(heading), y+speed*dt*math.Sin(heading)
		}
		in := StopInput{
			Stops:   []domain.StopOccurrence{{Seq: 1, StopID: "far", Pos: ref.Inverse(50000, 50000)}, {Seq: 2, StopID: "s", Pos: stop}},
			Planned: []time.Time{{}, at(sec / 2)}, Obs: obs, Policy: pol,
			WindowStart: at(0), WindowEnd: at(sec), Finished: true,
		}
		v := MatchStops(in)[1]
		minD, inside := math.Inf(1), false
		for i := range xs {
			if math.Hypot(xs[i], ys[i]) <= pol.StopRadiusM {
				inside = true
			}
			if i > 0 {
				minD = math.Min(minD, segmentDistance(xs[i-1], ys[i-1], xs[i], ys[i], 0, 0))
			}
		}
		if v.Status == domain.VisitMissed && (inside || minD <= pol.StopRadiusM) {
			rt.Fatalf("MISSED although the track passed %.1f m from the stop (point inside %v)", minD, inside)
		}
	})
}
