package routecontrol

import (
	"math"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

var stopPos = domain.LatLon{Lat: 61.0, Lon: 69.0}

// atDistance возвращает точку к северу от stopPos на геодезическом
// расстоянии d метров (бисекция по широте с точностью до 1e-9 м).
func atDistance(d float64) domain.LatLon {
	lo, hi := 0.0, 0.01
	for i := 0; i < 200; i++ {
		mid := (lo + hi) / 2
		if geo.DistanceM(stopPos, domain.LatLon{Lat: stopPos.Lat + mid, Lon: stopPos.Lon}) < d {
			lo = mid
		} else {
			hi = mid
		}
	}
	return domain.LatLon{Lat: stopPos.Lat + (lo+hi)/2, Lon: stopPos.Lon}
}

func obsAt(id string, at time.Time, p domain.LatLon) domain.Observation {
	return domain.Observation{EventID: id, EventTime: at, Pos: &p}
}

// oneStop сопоставляет одно вхождение (не начальное) с наблюдениями obs.
func oneStop(obs []domain.Observation, planned time.Time, finished bool) domain.StopVisit {
	far := atDistance(1500)
	first := obsAt("origin", planned.Add(-3000*time.Second), far)
	all := append([]domain.Observation{first}, obs...)
	in := StopInput{
		Stops:       []domain.StopOccurrence{{Seq: 1, StopID: "s1", Pos: far}, {Seq: 2, StopID: "s2", Pos: stopPos, IsCheckpoint: true}},
		Planned:     []time.Time{planned.Add(-3000 * time.Second), planned},
		Obs:         all,
		Policy:      domain.DefaultPolicy("t", 100),
		WindowStart: planned.Add(-3600 * time.Second),
		WindowEnd:   planned.Add(3600 * time.Second),
		Finished:    finished,
	}
	return MatchStops(in)[1]
}

// TestStopRadiusInclusive проверяет BR-06 и B05: точка ровно в 200 м от
// остановки - посещение, в 200,5 м - нет.
func TestStopRadiusInclusive(t *testing.T) {
	planned := t0.Add(time.Hour)
	at := atDistance(200)
	if d := geo.DistanceM(stopPos, at); math.Abs(d-200) > 1e-6 {
		t.Fatalf("fixture distance %.9f", d)
	}
	v := oneStop([]domain.Observation{obsAt("in", planned, at)}, planned, true)
	if v.Status != domain.VisitOnTime || v.MinDistanceM == nil || math.Abs(*v.MinDistanceM-200) > 1e-6 {
		t.Fatalf("200 m: %+v", v)
	}
	v = oneStop([]domain.Observation{obsAt("out", planned, atDistance(200.5))}, planned, true)
	if v.Status == domain.VisitOnTime || v.ActualTime != nil {
		t.Fatalf("200.5 m must not be a visit: %+v", v)
	}
}

// TestStopWindowInclusiveWithFractions проверяет BR-07, B04 и EC-G13: окно
// [-600, +900] с включительно, сравнение по точной разности с долями
// секунды; DeltaS округляется от нуля и согласован со статусом.
func TestStopWindowInclusiveWithFractions(t *testing.T) {
	planned := t0.Add(time.Hour)
	cases := []struct {
		offset time.Duration
		status domain.VisitStatus
		delta  int
	}{
		{-600 * time.Second, domain.VisitOnTime, -600},
		{-600*time.Second - 200*time.Millisecond, domain.VisitEarly, -601},
		{-601 * time.Second, domain.VisitEarly, -601},
		{-599*time.Second - 900*time.Millisecond, domain.VisitOnTime, -600},
		{900 * time.Second, domain.VisitOnTime, 900},
		{900*time.Second + 400*time.Millisecond, domain.VisitLate, 901},
		{901 * time.Second, domain.VisitLate, 901},
		{899*time.Second + 500*time.Millisecond, domain.VisitOnTime, 900},
		{0, domain.VisitOnTime, 0},
	}
	for _, c := range cases {
		v := oneStop([]domain.Observation{obsAt("v", planned.Add(c.offset), stopPos)}, planned, true)
		if v.Status != c.status || v.DeltaS == nil || *v.DeltaS != c.delta {
			t.Errorf("offset %v: status %s delta %v, want %s %d", c.offset, v.Status, v.DeltaS, c.status, c.delta)
		}
	}
}

// TestStopMissedOnlyWithCoverage проверяет SC-05: непосещённая остановка на
// завершённом рейсе - MISSED только при покрытии всего окна допуска без
// разрывов; при разрыве - UNKNOWN; на незавершённом рейсе - PENDING.
func TestStopMissedOnlyWithCoverage(t *testing.T) {
	planned := t0.Add(time.Hour)
	elsewhere := atDistance(800)
	var covered []domain.Observation
	for s := -700; s <= 1000; s += 30 {
		covered = append(covered, obsAt("c", planned.Add(time.Duration(s)*time.Second), elsewhere))
	}
	if v := oneStop(covered, planned, true); v.Status != domain.VisitMissed {
		t.Fatalf("covered window: %s", v.Status)
	}
	var holed []domain.Observation
	for _, o := range covered {
		if d := o.EventTime.Sub(planned); d < 100*time.Second || d > 300*time.Second {
			holed = append(holed, o)
		}
	}
	if v := oneStop(holed, planned, true); v.Status != domain.VisitUnknown {
		t.Fatalf("window with a gap: %s", v.Status)
	}
	if v := oneStop(covered, planned, false); v.Status != domain.VisitPending {
		t.Fatalf("unfinished trip: %s", v.Status)
	}
}

// TestStopOrderAndOriginDeparture проверяет порядок следования и время
// начальной остановки: для начальной остановки берётся отправление
// (последняя точка первого пребывания в радиусе), одна точка не
// засчитывается двум вхождениям, повторное вхождение той же остановки на
// петле получает своё посещение.
func TestStopOrderAndOriginDeparture(t *testing.T) {
	far := atDistance(1500)
	obs := []domain.Observation{
		obsAt("a1", t0, stopPos), obsAt("a2", t0.Add(60*time.Second), stopPos),
		obsAt("b1", t0.Add(400*time.Second), far),
		obsAt("a3", t0.Add(900*time.Second), stopPos),
	}
	in := StopInput{
		Stops:       []domain.StopOccurrence{{Seq: 1, StopID: "A", Pos: stopPos}, {Seq: 2, StopID: "B", Pos: far}, {Seq: 3, StopID: "A", Pos: stopPos}},
		Planned:     []time.Time{t0.Add(60 * time.Second), t0.Add(400 * time.Second), t0.Add(900 * time.Second)},
		Obs:         obs,
		Policy:      domain.DefaultPolicy("t", 100),
		WindowStart: t0, WindowEnd: t0.Add(time.Hour), Finished: true,
	}
	v := MatchStops(in)
	if v[0].Evidence[0] != "a2" || v[1].Evidence[0] != "b1" || v[2].Evidence[0] != "a3" {
		t.Fatalf("evidence = %v %v %v", v[0].Evidence, v[1].Evidence, v[2].Evidence)
	}
	for _, x := range v {
		if x.Status != domain.VisitOnTime || *x.DeltaS != 0 {
			t.Fatalf("visit %+v", x)
		}
	}
}
