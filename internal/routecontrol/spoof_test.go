package routecontrol

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// spoofFleet - точки устройств bus0..bus(n-1) с собственными линиями вдоль
// y = 5000 x i: точка на своей трассе за 60 с и скачок в одну точку
// (20000, 30000) со сдвигом dx метров на устройство и dt секунд на
// устройство.
func spoofFleet(t *testing.T, n int, dx float64, dt int) []SpoofPoint {
	t.Helper()
	var out []SpoofPoint
	for i := 0; i < n; i++ {
		y := 5000 * float64(i)
		line := metricLine(t, xy{0, y}, xy{10000, y})
		for _, o := range []domain.Observation{pt(fmt.Sprintf("a%d", i), float64(dt*i)-60, 10000, y), pt(fmt.Sprintf("e%d", i), float64(dt*i), 20000+dx*float64(i), 30000)} {
			o.DeviceID, o.TenantID = fmt.Sprintf("bus%d", i), "t"
			out = append(out, SpoofPoint{Obs: o, TripID: fmt.Sprintf("trip%d", i), Line: line, PlannedStart: t0.Add(-time.Hour), PlannedEnd: t0.Add(time.Hour)})
		}
	}
	return out
}

// detect вызывает DetectGroupSpoof без отмены и проверяет отсутствие
// ошибки.
func detect(t *testing.T, pts []SpoofPoint, pol domain.Policy, now time.Time) []SpoofSuggestion {
	t.Helper()
	got, err := DetectGroupSpoof(context.Background(), "t", pts, pol, now)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// TestDetectGroupSpoof проверяет обнаружение групповой подмены: три
// устройства в пределах 100 м за 60 с вдали от своих трасс дают одну
// предложенную зону с причиной GNSS_GROUP_SPOOF; два устройства, точки
// дальше 100 м друг от друга, разнесённые больше чем на 60 с, точки другого
// арендатора, вне планового времени, у своей трассы и точки счисления пути
// группы не дают.
func TestDetectGroupSpoof(t *testing.T) {
	pol := domain.DefaultPolicy("t", 100)
	now := t0.Add(5 * time.Minute)
	got := detect(t, spoofFleet(t, 3, 30, 10), pol, now)
	if len(got) != 1 {
		t.Fatalf("suggestions %d", len(got))
	}
	s := got[0]
	z := s.Zone
	if z.Kind != domain.ZoneKindGroupSpoof || z.ReasonCode() != domain.ReasonGNSSGroupSpoof || z.Reason == "" || z.CreatedBy != domain.ZoneCreatedByAuto || z.TenantID != "t" || !z.CreatedAt.Equal(now) || len(s.Devices) != 3 || len(s.TripIDs) != 3 || len(s.Evidence) != 3 {
		t.Fatalf("suggestion %+v", s)
	}
	if d := geo.DistanceM(z.Center, ref.Inverse(20030, 30000)); d > 1 || z.RadiusM < 125 || z.RadiusM > 135 || !z.ActiveAt(t0) || !z.ActiveAt(t0.Add(80*time.Second)) || z.ActiveAt(t0.Add(-61*time.Second)) {
		t.Fatalf("zone %+v center offset %.1f", z, d)
	}
	cases := map[string][]SpoofPoint{
		"two devices":     spoofFleet(t, 2, 30, 10),
		"too far apart":   spoofFleet(t, 3, 120, 10),
		"too long a time": spoofFleet(t, 3, 30, 40),
	}
	other := spoofFleet(t, 3, 30, 10)
	other[4].Obs.TenantID = "other"
	other[5].Obs.TenantID = "other"
	cases["other tenant"] = other
	late := spoofFleet(t, 3, 30, 10)
	late[3].PlannedEnd = t0
	cases["outside planned time"] = late
	near := spoofFleet(t, 3, 30, 10)
	near[1].Line = metricLine(t, xy{19000, 29500}, xy{21000, 29500})
	cases["near own line"] = near
	dr := spoofFleet(t, 3, 30, 10)
	dr[1].Obs = alt(dr[1].Obs, domain.SourceKindDeadReckoning, 10)
	cases["dead reckoning"] = dr
	for name, pts := range cases {
		if got := detect(t, pts, pol, now); len(got) != 0 {
			t.Fatalf("%s: %+v", name, got)
		}
	}
}

// TestGroupSpoofMergesAndAppliesAsZone проверяет, что продолжающаяся
// подмена (две волны точек тех же устройств) даёт одну зону, и что
// подтверждённая зона из предложения делает участок рейса неизвестным с
// причиной GNSS_GROUP_SPOOF.
func TestGroupSpoofMergesAndAppliesAsZone(t *testing.T) {
	pol := domain.DefaultPolicy("t", 100)
	first, second := spoofFleet(t, 4, 20, 5), spoofFleet(t, 4, 20, 5)
	for i := range second {
		second[i].Obs.EventID += "b"
		second[i].Obs.EventTime = second[i].Obs.EventTime.Add(50 * time.Second)
	}
	got := detect(t, append(first, second...), pol, t0)
	if len(got) != 1 || len(got[0].Devices) != 4 || len(got[0].Evidence) != 8 {
		t.Fatalf("suggestions %+v", got)
	}
	var obs []domain.Observation
	obs = append(obs, drive("g", 0, 200, 10, 30000-4000)...)
	for s := 210.0; s <= 400; s += 10 {
		o := pt(fmt.Sprintf("z%04.0f", s), s, 20030, 30000)
		obs = append(obs, o)
	}
	obs = append(obs, drive("h", 410, 700, 10, 30000-4000)...)
	z := got[0].Zone
	z.From, z.To = t0, t0.Add(time.Hour)
	in := lineInput(obs, metricLine(t, xy{0, 30000 - 4000}, xy{40000, 30000 - 4000}), pol)
	in.Zones = []domain.InterferenceZone{z}
	res := DetectTrace(in)
	if res.Trace != domain.TriUnknown || len(res.Reasons) != 1 || res.Reasons[0] != domain.ReasonGNSSGroupSpoof {
		t.Fatalf("trace=%s reasons=%v", res.Trace, res.Reasons)
	}
}

// depotFleet - n ТС, которые стоят в одной точке парка в 2 км от своих
// трасс с 5 минут до планового начала рейса до 3 минут после него (поздний
// выезд), с точками каждые 15 с; approach - перед стоянкой есть точка на
// своей трассе за 10 с до первой точки в парке (скачок).
func depotFleet(t *testing.T, n int, approach bool) []SpoofPoint {
	t.Helper()
	var pts []SpoofPoint
	for i := 0; i < n; i++ {
		y := 5000 * float64(i)
		line := metricLine(t, xy{0, y}, xy{10000, y})
		add := func(o domain.Observation) {
			zero := 0.0
			o.SpeedMps = &zero
			o.DeviceID, o.TenantID = fmt.Sprintf("bus%d", i), "t"
			pts = append(pts, SpoofPoint{Obs: o, TripID: fmt.Sprintf("trip%d", i), Line: line, PlannedStart: t0, PlannedEnd: t0.Add(time.Hour)})
		}
		if approach {
			add(pt(fmt.Sprintf("a%d", i), -310, 4000, y))
		}
		for s := -300.0; s <= 180; s += 15 {
			add(pt(fmt.Sprintf("d%d-%04.0f", i, s+300), s, 4000+25*float64(i), -2000))
		}
	}
	return pts
}

// TestDepotStayIsNotGroupSpoof проверяет, что ТС, стоящие в парке вдали от
// трасс с начала данных (поздний выезд), не дают предложения групповой
// подмены, хотя после планового начала их точки в одном месте дальше
// 1000 м от трасс; те же точки после скачка с трассы дают предложение.
func TestDepotStayIsNotGroupSpoof(t *testing.T) {
	pol := domain.DefaultPolicy("t", 100)
	if got := detect(t, depotFleet(t, 3, false), pol, t0.Add(4*time.Minute)); len(got) != 0 {
		t.Fatalf("parked buses suggested as group spoofing: %+v", got)
	}
	if got := detect(t, depotFleet(t, 3, true), pol, t0.Add(4*time.Minute)); len(got) != 1 || len(got[0].Devices) != 3 {
		t.Fatalf("jump into one point: %+v", got)
	}
}

// TestGroupSpoofDetectionCost проверяет время обнаружения при подмене у
// всего парка: 60 ТС каждые 10 с два часа в одной точке (43 200 точек) -
// одно предложение со всеми устройствами за доли секунды процессорного
// времени (с детектором гонок, который замедляет этот код в 15 раз, предел
// в двадцать раз больше; квадратичный рост дал бы минуты); отменённый
// контекст прерывает поиск.
func TestGroupSpoofDetectionCost(t *testing.T) {
	pol := domain.DefaultPolicy("t", 100)
	var pts []SpoofPoint
	for i := 0; i < 60; i++ {
		y := 5000 * float64(i)
		line := metricLine(t, xy{0, y}, xy{10000, y})
		add := func(o domain.Observation) {
			o.DeviceID, o.TenantID = fmt.Sprintf("bus%02d", i), "t"
			pts = append(pts, SpoofPoint{Obs: o, TripID: fmt.Sprintf("trip%02d", i), Line: line, PlannedStart: t0.Add(-time.Hour), PlannedEnd: t0.Add(3 * time.Hour)})
		}
		add(pt(fmt.Sprintf("a%02d", i), -60, 10000, y))
		for s := 0.0; s < 7200; s += 10 {
			add(pt(fmt.Sprintf("s%02d-%04.0f", i, s), s, 20000+0.5*float64(i), 30000))
		}
	}
	limit := time.Second
	if raceDetector {
		limit *= 20
	}
	started := processCPU()
	got := detect(t, pts, pol, t0.Add(2*time.Hour))
	took := processCPU() - started
	t.Logf("detection CPU time %s", took)
	if len(got) != 1 || len(got[0].Devices) != 60 || !got[0].Truncated || len(got[0].Evidence) != maxSpoofCandidates {
		t.Fatalf("suggestions %d, first devices %d truncated %v evidence %d", len(got), len(got[0].Devices), got[0].Truncated, len(got[0].Evidence))
	}
	if took > limit {
		t.Fatalf("detection took %s for %d points, limit %s", took, len(pts), limit)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := DetectGroupSpoof(ctx, "t", pts, pol, t0); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled context: %v", err)
	}
}
