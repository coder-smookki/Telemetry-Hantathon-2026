package routecontrol

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// pt строит наблюдение в метрах проекции ref через sec секунд после t0.
func pt(id string, sec, x, y float64) domain.Observation {
	p := ref.Inverse(x, y)
	v := 10.0
	return domain.Observation{EventID: id, DeviceID: "bus", EventTime: t0.Add(time.Duration(sec * float64(time.Second))), Pos: &p, SpeedMps: &v}
}

// alt помечает наблюдение как альтернативный источник kind с точностью acc
// (acc < 0 - точность не передана).
func alt(o domain.Observation, kind string, acc float64) domain.Observation {
	o.SourceKind = kind
	if acc >= 0 {
		o.AccuracyM = &acc
	}
	return o
}

// drive возвращает точки каждые step секунд на интервале [from, to] при
// движении вдоль оси x со скоростью 10 м/с на расстоянии y от линии.
func drive(prefix string, from, to, step, y float64) []domain.Observation {
	var out []domain.Observation
	for s := from; s <= to; s += step {
		out = append(out, pt(fmt.Sprintf("%s%04.0f", prefix, s), s, 10*s, y))
	}
	return out
}

func lineInput(obs []domain.Observation, line *geo.Polyline, pol domain.Policy) TraceInput {
	return TraceInput{TripID: "trip", Line: line, Obs: obs, Policy: pol, WindowStart: obs[0].EventTime, WindowEnd: obs[len(obs)-1].EventTime, PlannedStart: obs[0].EventTime}
}

func sortedObs(parts ...[]domain.Observation) []domain.Observation {
	var out []domain.Observation
	for _, p := range parts {
		out = append(out, p...)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].EventTime.Before(out[j-1].EventTime); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func withKind(obs []domain.Observation, kind string, acc float64) []domain.Observation {
	out := make([]domain.Observation, len(obs))
	for i, o := range obs {
		out[i] = alt(o, kind, acc)
	}
	return out
}

func hasEvent(evs []domain.Event, typ domain.EventType) bool {
	for _, e := range evs {
		if e.Type == typ {
			return true
		}
	}
	return false
}

// TestAlternativePointsUseStatedAccuracy проверяет правило точности точек
// счисления пути и Wi-Fi: в 130 м от трассы с точностью 50 м круг
// погрешности пересекает порог (80-180 м), точка не доказывает ни сход, ни
// движение по трассе - событие LOW_ACCURACY и разрыв 110 с, который короче
// TraceMaxGapS, поэтому C выполняется; с точностью 20 м - вне трассы и сход
// подтверждается; точки с точностью хуже 150 м или без неё не используются
// и дают событие LOW_ACCURACY, а не сход в 300 м.
func TestAlternativePointsUseStatedAccuracy(t *testing.T) {
	line := straightLine(t)
	pol := domain.DefaultPolicy("t", 100)
	before, after := drive("g", 0, 300, 10, 0), drive("h", 410, 700, 10, 0)
	cases := []struct {
		name    string
		section []domain.Observation
		trace   domain.Tri
		devs    int
		lowAcc  bool
	}{
		{"wide accuracy is not evidence of a deviation", withKind(drive("d", 310, 400, 10, 130), domain.SourceKindDeadReckoning, 50), domain.TriPass, 0, true},
		{"narrow accuracy proves a deviation", withKind(drive("d", 310, 400, 10, 130), domain.SourceKindWiFi, 20), domain.TriFail, 1, false},
		{"accuracy worse than the limit", withKind(drive("d", 310, 400, 10, 300), domain.SourceKindDeadReckoning, 200), domain.TriPass, 0, true},
		{"accuracy not stated", withKind(drive("d", 310, 400, 10, 300), domain.SourceKindWiFi, -1), domain.TriPass, 0, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := DetectTrace(lineInput(sortedObs(before, c.section, after), line, pol))
			if res.Trace != c.trace || len(res.Deviations) != c.devs || hasEvent(res.QualityEvents, domain.EventLowAccuracy) != c.lowAcc {
				t.Fatalf("trace=%s reasons=%v deviations=%d quality=%v", res.Trace, res.Reasons, len(res.Deviations), eventTypes(res.QualityEvents))
			}
			if c.devs > 0 && (res.Deviations[0].MaxDistanceM < 129 || len(res.Deviations[0].Evidence) < 2) {
				t.Fatalf("deviation %+v", res.Deviations[0])
			}
		})
	}
}

// spoofedSection - спутниковые точки, «улетевшие» на 3 км от трассы с 200
// по 400 с, вокруг spoofCenter.
func spoofedSection() []domain.Observation {
	var out []domain.Observation
	for s := 210.0; s <= 400; s += 10 {
		out = append(out, pt(fmt.Sprintf("z%04.0f", s), s, 3000+(s-300), 3000))
	}
	return out
}

var spoofCenter = ref.Inverse(3000, 3000)

func zone(reason string, from, to time.Time) domain.InterferenceZone {
	return domain.InterferenceZone{ID: "z1", TenantID: "t", Center: spoofCenter, RadiusM: 1500, From: from, To: to, Reason: reason, CreatedBy: "dispatcher"}
}

// TestInterferenceZoneMakesSectionUnknown проверяет зоны помех: без зоны
// улетевшие скачком на 3 км и вернувшиеся скачком точки - участок телепорта
// (telemetry-10), а не сход: событие TELEPORT_RUN, точки не доказательство,
// интервал - разрыв; в действующей зоне они не доказательство,
// критерий C - UNKNOWN с причиной GNSS_INTERFERENCE (GNSS_GROUP_SPOOF для
// зоны групповой подмены), разрыв помечен, событие качества
// GNSS_INTERFERENCE; недействующая зона ничего не меняет; точки счисления
// пути на трассе в тот же интервал - доказательство без разрыва, но они
// одни доказывают 30 % рейса, поэтому по решению заказчика 7 критерий C
// выполняется автоматически только при разрешённом виде источника
// (AltAutoPassKinds), а по умолчанию - UNKNOWN с причиной ALT_EVIDENCE_ONLY
// (ручное решение); реальный сход вне зоны остаётся незачётом.
func TestInterferenceZoneMakesSectionUnknown(t *testing.T) {
	line := straightLine(t)
	pol := domain.DefaultPolicy("t", 100)
	obs := sortedObs(drive("g", 0, 200, 10, 0), spoofedSection(), drive("h", 410, 700, 10, 0))
	in := lineInput(obs, line, pol)
	teleport := func(name string, res TraceResult) {
		t.Helper()
		if res.Trace == domain.TriFail || len(res.Deviations) != 0 || !hasEvent(res.QualityEvents, domain.EventTeleportRun) || len(res.Gaps) != 1 {
			t.Fatalf("%s: trace=%s deviations=%d gaps=%d quality=%v", name, res.Trace, len(res.Deviations), len(res.Gaps), eventTypes(res.QualityEvents))
		}
	}
	teleport("without a zone", DetectTrace(in))
	active := zone("Глушение у аэропорта", t0, t0.Add(time.Hour))
	in.Zones = []domain.InterferenceZone{active}
	res := DetectTrace(in)
	if res.Trace != domain.TriUnknown || strings.Join(res.Reasons, ",") != domain.ReasonGNSSInterference || len(res.Deviations) != 0 {
		t.Fatalf("zone: trace=%s reasons=%v deviations=%d", res.Trace, res.Reasons, len(res.Deviations))
	}
	if !hasEvent(res.QualityEvents, domain.EventGNSSInterference) || len(res.Gaps) != 1 || !strings.Contains(res.Gaps[0].Note, "зоне помех") {
		t.Fatalf("quality=%v gaps=%+v", eventTypes(res.QualityEvents), res.Gaps)
	}
	spoofZone := zone("подтверждённая групповая подмена", t0, t0.Add(time.Hour))
	spoofZone.Kind = domain.ZoneKindGroupSpoof
	in.Zones = []domain.InterferenceZone{spoofZone}
	if res := DetectTrace(in); strings.Join(res.Reasons, ",") != domain.ReasonGNSSGroupSpoof {
		t.Fatalf("group spoof zone: reasons=%v", res.Reasons)
	}
	in.Zones = []domain.InterferenceZone{zone(domain.ReasonGNSSGroupSpoof, t0, t0.Add(time.Hour))}
	if res := DetectTrace(in); strings.Join(res.Reasons, ",") != domain.ReasonGNSSInterference {
		t.Fatalf("reason text equal to the code does not change the zone kind: reasons=%v", res.Reasons)
	}
	in.Zones = []domain.InterferenceZone{zone("старая зона", t0.Add(-2*time.Hour), t0.Add(-time.Hour))}
	teleport("inactive zone", DetectTrace(in))
	in.Zones = []domain.InterferenceZone{active}
	in.Obs = sortedObs(obs, withKind(drive("d", 205, 405, 10, 5), domain.SourceKindDeadReckoning, 30))
	if res := DetectTrace(in); res.Trace != domain.TriUnknown || strings.Join(res.Reasons, ",") != domain.ReasonAltEvidenceOnly || len(res.Gaps) != 0 {
		t.Fatalf("dead reckoning covers the zone, default policy: trace=%s reasons=%v gaps=%d", res.Trace, res.Reasons, len(res.Gaps))
	}
	allowed := in
	allowed.Policy.AltAutoPassKinds = []string{domain.SourceKindDeadReckoning}
	if res := DetectTrace(allowed); res.Trace != domain.TriPass || len(res.Gaps) != 0 {
		t.Fatalf("dead reckoning covers the zone, source allowed: trace=%s reasons=%v gaps=%d", res.Trace, res.Reasons, len(res.Gaps))
	}
	in.Obs = sortedObs(drive("g", 0, 90, 10, 0), drive("x", 100, 160, 10, 250), drive("k", 170, 200, 10, 0), spoofedSection(), drive("h", 410, 700, 10, 0))
	in = wave5Rule(in)
	if res := DetectTrace(in); res.Trace != domain.TriFail || strings.Join(res.Reasons, ",") != domain.ReasonOffRoute {
		t.Fatalf("real deviation outside the zone: trace=%s reasons=%v", res.Trace, res.Reasons)
	}
}

// TestAllPointsInZoneGiveInterferenceReason проверяет, что рейс, все
// спутниковые точки которого в зоне помех, получает UNKNOWN с причиной
// GNSS_INTERFERENCE, а не только INSUFFICIENT_EVIDENCE.
func TestAllPointsInZoneGiveInterferenceReason(t *testing.T) {
	in := lineInput(spoofedSection(), straightLine(t), domain.DefaultPolicy("t", 100))
	in.Zones = []domain.InterferenceZone{zone("помехи", time.Time{}, time.Time{})}
	res := DetectTrace(in)
	if res.Trace != domain.TriUnknown || strings.Join(res.Reasons, ",") != domain.ReasonGNSSInterference || res.Coverage.UsablePoints != 0 {
		t.Fatalf("trace=%s reasons=%v usable=%d", res.Trace, res.Reasons, res.Coverage.UsablePoints)
	}
}

// TestRouteCompletionRequired проверяет требование полноты маршрута: рейс
// встал на половине трассы и продолжал передавать точки до конца окна - без
// требования C выполняется, с требованием C = FAIL с причиной
// ROUTE_NOT_COMPLETED и непройденным участком; если данные кончились раньше
// конца окна (разрыв в конце), C = UNKNOWN с OBSERVATION_GAP.
func TestRouteCompletionRequired(t *testing.T) {
	line := straightLine(t)
	var obs []domain.Observation
	for s := 0.0; s <= 1000; s += 10 {
		obs = append(obs, pt(fmt.Sprintf("m%04.0f", s), s, 5*s, 0))
	}
	for s := 1010.0; s <= 1400; s += 10 {
		o := pt(fmt.Sprintf("s%04.0f", s), s, 5000, 0)
		zero := 0.0
		o.SpeedMps = &zero
		obs = append(obs, o)
	}
	pol := domain.DefaultPolicy("t", 100)
	in := lineInput(obs, line, pol)
	in.Finished = true
	if res := DetectTrace(in); res.Trace != domain.TriPass || res.Arrived {
		t.Fatalf("default: trace=%s reasons=%v arrived=%v", res.Trace, res.Reasons, res.Arrived)
	}
	in.Policy.RouteCompletionRequired = true
	res := DetectTrace(in)
	if res.Trace != domain.TriFail || strings.Join(res.Reasons, ",") != domain.ReasonRouteNotCompleted || len(res.Deviations) != 1 {
		t.Fatalf("required: trace=%s reasons=%v deviations=%d", res.Trace, res.Reasons, len(res.Deviations))
	}
	d := res.Deviations[0]
	if d.Type != domain.EventRouteIncomplete || *d.RouteFromM < 4900 || *d.RouteFromM > 5100 || *d.RouteToM < 19999 || !d.Confirmed {
		t.Fatalf("event %+v from=%v to=%v", d, *d.RouteFromM, *d.RouteToM)
	}
	short := lineInput(obs[:101], line, in.Policy)
	short.Finished, short.WindowEnd = true, obs[100].EventTime.Add(200*time.Second)
	if res := DetectTrace(short); res.Trace != domain.TriUnknown || strings.Join(res.Reasons, ",") != domain.ReasonObservationGap {
		t.Fatalf("trailing gap: trace=%s reasons=%v", res.Trace, res.Reasons)
	}
	short.Policy.RouteCompletionRequired = false
	if res := DetectTrace(short); res.Trace != domain.TriPass {
		t.Fatalf("trailing gap without the requirement: trace=%s reasons=%v", res.Trace, res.Reasons)
	}
}

// TestExplicitEndOnLassoLine проверяет явный конец рейса на линии-«лассо»
// (конец кольца рядом с его входом за половиной длины): без EndAlongM
// точка у входа в кольцо, привязанная ко всей линии рядом с концом,
// засчитывается как прибытие, и сход внутри кольца не оценивается; с
// EndAlongM прибытие - только по прогрессу, кольцо проверяется, сход
// подтверждается, прибытие на настоящем конце.
func TestExplicitEndOnLassoLine(t *testing.T) {
	line := metricLine(t, xy{0, 0}, xy{0, 5000}, xy{1000, 5000}, xy{1000, 6000}, xy{0, 6000}, xy{0, 5050})
	path := along(xy{0, 0}, xy{0, 5000}, xy{1000, 5000}, xy{1300, 5200}, xy{1300, 5800}, xy{1000, 6000}, xy{0, 6000}, xy{0, 5050})
	obs := simulateStep(path, 10, 0, 10, 1)
	corner := pt("corner", 500.5, 15, 5030)
	obs = sortedObs(obs, []domain.Observation{corner})
	pol := domain.DefaultPolicy("t", 100)
	in := lineInput(obs, line, pol)
	legacy := DetectTrace(in)
	if !legacy.Arrived || legacy.ProgressM > 6000 || len(legacy.Deviations) != 0 {
		t.Fatalf("legacy arrival: arrived=%v progress=%.0f deviations=%d", legacy.Arrived, legacy.ProgressM, len(legacy.Deviations))
	}
	in.EndAlongM = line.Length()
	res := DetectTrace(in)
	if !res.Arrived || res.ProgressM < line.Length()-200 || len(res.Deviations) != 1 || res.Trace != domain.TriFail {
		t.Fatalf("explicit end: arrived=%v progress=%.0f deviations=%d trace=%s", res.Arrived, res.ProgressM, len(res.Deviations), res.Trace)
	}
}

func beaconStops() []domain.StopOccurrence {
	mk := func(seq int, x float64, beacon string) domain.StopOccurrence {
		d := x
		return domain.StopOccurrence{Seq: seq, StopID: fmt.Sprintf("S%d", seq), Name: fmt.Sprintf("Остановка %d", seq), Pos: ref.Inverse(x, 0), DistAlongM: &d, BeaconID: beacon}
	}
	return []domain.StopOccurrence{mk(1, 0, "b1"), mk(2, 3000, "b2"), mk(3, 6000, "b3")}
}

func visit(beacon string, sec float64) domain.StopBeaconVisit {
	return domain.StopBeaconVisit{TenantID: "t", SourceID: "ble", DeviceID: "bus", BeaconID: beacon, EventTime: t0.Add(time.Duration(sec * float64(time.Second)))}
}

// TestBeaconVisitsProveStops проверяет посещения по маякам без спутниковых
// данных: начальная остановка - последняя связь первого пребывания (пауза
// длиннее 300 с его заканчивает), статус по времени маяка, способ "beacon",
// поздняя связь - LATE, посещение вне окна рейса не учитывается, остановка
// без маяка и без наблюдений - UNKNOWN.
func TestBeaconVisitsProveStops(t *testing.T) {
	stops := beaconStops()
	planned := []time.Time{t0, t0.Add(300 * time.Second), t0.Add(600 * time.Second)}
	in := StopInput{Stops: stops, Planned: planned, Policy: domain.DefaultPolicy("t", 100), WindowStart: t0.Add(-600 * time.Second), WindowEnd: t0.Add(1500 * time.Second), Finished: true,
		Beacons: []domain.StopBeaconVisit{visit("b1", -120), visit("b1", 30), visit("b1", 400), visit("b2", 1300), visit("b3", 5000)}}
	got := MatchStops(in)
	if v := got[0]; v.Method != domain.VisitByBeacon || v.Status != domain.VisitOnTime || !v.ActualTime.Equal(t0.Add(30*time.Second)) || *v.DeltaS != 30 || !strings.HasPrefix(v.Evidence[0], "beacon/b1/") {
		t.Fatalf("origin %+v", v)
	}
	if v := got[1]; v.Method != domain.VisitByBeacon || v.Status != domain.VisitLate || *v.DeltaS != 1000 {
		t.Fatalf("second %+v", v)
	}
	if v := got[2]; v.Status != domain.VisitUnknown || v.Method != "" {
		t.Fatalf("third %+v", v)
	}
}

// TestBeaconOfLaterPassStaysForLaterOccurrence проверяет повторную
// остановку на маршруте туда и обратно: связь с маяком при втором проезде
// (позже входа в радиус при первом проезде больше чем на 300 с) не
// засчитывается первому вхождению, а засчитывается второму.
func TestBeaconOfLaterPassStaysForLaterOccurrence(t *testing.T) {
	line := metricLine(t, xy{0, 0}, xy{3000, 0}, xy{3000, 10}, xy{0, 10})
	a := domain.StopOccurrence{Seq: 1, StopID: "A", Pos: ref.Inverse(0, 5), BeaconID: "ba"}
	b := domain.StopOccurrence{Seq: 2, StopID: "B", Pos: ref.Inverse(3000, 5)}
	a2 := a
	a2.Seq = 3
	obs := simulateStep(along(xy{0, 0}, xy{3000, 0}, xy{3000, 10}, xy{0, 10}), 10, 0, 10, 1)
	in := StopInput{Line: line, Stops: []domain.StopOccurrence{a, b, a2}, Obs: obs, Policy: domain.DefaultPolicy("t", 100), WindowStart: obs[0].EventTime, WindowEnd: obs[len(obs)-1].EventTime, Finished: true,
		Beacons: []domain.StopBeaconVisit{visit("ba", 600)}}
	got := MatchStops(in)
	methods := fmt.Sprint(got[0].Method, got[1].Method, got[2].Method)
	if methods != fmt.Sprint(domain.VisitByRadius, domain.VisitByRadius, domain.VisitByBeacon) || !got[2].ActualTime.Equal(t0.Add(600*time.Second)) {
		t.Fatalf("methods %s third %+v", methods, got[2])
	}
}

// TestAlternativePointStopVisit проверяет посещение по точке счисления
// пути: засчитывается, только если круг погрешности целиком в радиусе
// (150 + 30 <= 200); при точности 80 м посещение не доказано, и пропуск
// тоже не доказан (точка могла быть в радиусе) - UNKNOWN, а не MISSED.
func TestAlternativePointStopVisit(t *testing.T) {
	stop := domain.StopOccurrence{Seq: 1, StopID: "S", Pos: ref.Inverse(1000, 0)}
	origin := domain.StopOccurrence{Seq: 0, StopID: "O", Pos: ref.Inverse(0, 0)}
	planned := []time.Time{t0, t0.Add(100 * time.Second)}
	for _, c := range []struct {
		acc    float64
		status domain.VisitStatus
	}{{30, domain.VisitOnTime}, {80, domain.VisitUnknown}} {
		obs := append([]domain.Observation{pt("o", 0, 0, 0)}, withKind(drive("d", 10, 200, 10, 150), domain.SourceKindDeadReckoning, c.acc)...)
		got := MatchStops(StopInput{Stops: []domain.StopOccurrence{origin, stop}, Planned: planned, Obs: obs, Policy: domain.DefaultPolicy("t", 100),
			WindowStart: t0, WindowEnd: t0.Add(200 * time.Second), Finished: true, CoverageKnown: true})
		if got[1].Status != c.status {
			t.Fatalf("accuracy %.0f: %+v", c.acc, got[1])
		}
	}
}

// odometerTrack - проезд 0..6000 м по прямой каждые 10 с; между второй и
// третьей остановкой одометр прибавляет ещё половину пройденного (объезд,
// скрытый подменой: спутниковый трек на трассе).
func odometerTrack(reset bool) []domain.Observation {
	var out []domain.Observation
	for s := 0.0; s <= 600; s += 10 {
		x := 10 * s
		o := pt(fmt.Sprintf("p%04.0f", s), s, x, 0)
		odo := 100000 + x
		if x > 3000 {
			odo += (x - 3000) * 0.5
		}
		if reset && s == 450 {
			odo = 10
		}
		o.OdometerM = &odo
		out = append(out, o)
	}
	return out
}

func odometerInputFor(t *testing.T, obs []domain.Observation, pol domain.Policy) TripInput {
	t.Helper()
	in := lineInput(obs, straightLine(t), pol)
	in.Finished = true
	return TripInput{Trace: in, Stops: beaconStops()}
}

// TestOdometerDetour проверяет объезд по одометру: пробег между второй и
// третьей остановкой в 1,47 раза и на 1400 м больше трассы - событие
// ODOMETER_DETOUR и C = FAIL (режим по умолчанию); в режиме EVENT -
// неподтверждённый кандидат и C выполняется; в режиме OFF, при пороге
// превышения 2000 м или отношения 1,6, при сбросе одометра события нет.
func TestOdometerDetour(t *testing.T) {
	pol := domain.DefaultPolicy("t", 100)
	res := ControlTrip(odometerInputFor(t, odometerTrack(false), pol))
	tr := res.Trace
	if tr.Trace != domain.TriFail || strings.Join(tr.Reasons, ",") != domain.ReasonOdometerDetour || len(tr.Deviations) != 1 {
		t.Fatalf("trace=%s reasons=%v deviations=%+v", tr.Trace, tr.Reasons, tr.Deviations)
	}
	d := tr.Deviations[0]
	if d.Type != domain.EventOdometerDetour || *d.StopSeq != 3 || *d.RouteFromM < 2700 || *d.RouteToM > 6000 || len(d.Evidence) != 2 || !strings.Contains(d.Note, "Остановка 2") {
		t.Fatalf("event %+v", d)
	}
	event := pol
	event.OdometerDetourMode = domain.OdometerDetourEvent
	if r := ControlTrip(odometerInputFor(t, odometerTrack(false), event)); r.Trace.Trace != domain.TriPass || len(r.Trace.Unconfirmed) != 1 || r.Trace.Unconfirmed[0].Confirmed {
		t.Fatalf("event mode: trace=%s unconfirmed=%+v", r.Trace.Trace, r.Trace.Unconfirmed)
	}
	for name, p := range map[string]func(*domain.Policy){
		"off":          func(p *domain.Policy) { p.OdometerDetourMode = domain.OdometerDetourOff },
		"excess limit": func(p *domain.Policy) { p.OdometerDetourMinExcessM = 2000 },
		"ratio limit":  func(p *domain.Policy) { p.OdometerDetourRatio = 1.6 },
	} {
		q := pol
		p(&q)
		if r := ControlTrip(odometerInputFor(t, odometerTrack(false), q)); r.Trace.Trace != domain.TriPass || hasEvent(r.Trace.Deviations, domain.EventOdometerDetour) {
			t.Fatalf("%s: trace=%s deviations=%d", name, r.Trace.Trace, len(r.Trace.Deviations))
		}
	}
	if r := ControlTrip(odometerInputFor(t, odometerTrack(true), pol)); r.Trace.Trace != domain.TriPass {
		t.Fatalf("odometer reset: trace=%s reasons=%v", r.Trace.Trace, r.Trace.Reasons)
	}
}

// TestOdometerDetourWithoutSatellites проверяет объезд при заглушённой
// спутниковой навигации: координат нет, посещения доказаны маяками, пробег
// пришёл в тех же сообщениях - объезд обнаружен, хотя по трассе
// доказательств нет.
func TestOdometerDetourWithoutSatellites(t *testing.T) {
	var obs []domain.Observation
	for _, o := range odometerTrack(false) {
		o.Pos = nil
		o.AddFlag(domain.FlagCoordInvalid)
		obs = append(obs, o)
	}
	in := odometerInputFor(t, obs, domain.DefaultPolicy("t", 100))
	in.Beacons = []domain.StopBeaconVisit{visit("b1", 0), visit("b2", 300), visit("b3", 600)}
	res := ControlTrip(in)
	if res.Stops[1].Method != domain.VisitByBeacon || res.Trace.Trace != domain.TriFail || strings.Join(res.Trace.Reasons, ",") != domain.ReasonOdometerDetour {
		t.Fatalf("stops=%+v trace=%s reasons=%v", res.Stops, res.Trace.Trace, res.Trace.Reasons)
	}
}

// TestOdometerUsesOneDevice проверяет, что показания одометра разных
// устройств не смешиваются: чужие показания с другим отсчётом пробега не
// создают объезда.
func TestOdometerUsesOneDevice(t *testing.T) {
	obs := drive("g", 0, 600, 10, 0)
	for i := range obs {
		odo := 5000 + 10*float64(i)*10
		obs[i].OdometerM = &odo
	}
	other := pt("other", 450, 4500, 0)
	other.DeviceID = "spare"
	far := 900000.0
	other.OdometerM = &far
	res := ControlTrip(odometerInputFor(t, sortedObs(obs, []domain.Observation{other}), domain.DefaultPolicy("t", 100)))
	if res.Trace.Trace != domain.TriPass || len(res.Trace.Deviations) != 0 {
		t.Fatalf("trace=%s deviations=%+v", res.Trace.Trace, res.Trace.Deviations)
	}
}

// TestUncertainAlternativePointsDoNotProveRoute проверяет двустороннее
// правило точности на трассе: точки счисления пути в 200 м от линии с
// точностью 120 м (автобус в 80-320 м) не доказывают ни сход, ни движение
// по трассе. Без них тот же участок - разрыв 1000 с и C = UNKNOWN; с ними C
// тоже UNKNOWN, а не PASS: интервал точек - разрыв, точки отмечены
// LOW_ACCURACY.
func TestUncertainAlternativePointsDoNotProveRoute(t *testing.T) {
	line := straightLine(t)
	pol := domain.DefaultPolicy("t", 100)
	before, after := drive("g", 0, 200, 10, 0), drive("h", 1210, 1500, 10, 0)
	gapOnly := lineInput(sortedObs(before, after), line, pol)
	gapOnly.Finished = true
	if res := DetectTrace(gapOnly); res.Trace != domain.TriUnknown {
		t.Fatalf("baseline without the section: trace=%s reasons=%v", res.Trace, res.Reasons)
	}
	uncertain := withKind(drive("d", 210, 1200, 10, 200), domain.SourceKindDeadReckoning, 120)
	in := lineInput(sortedObs(before, uncertain, after), line, pol)
	in.Finished = true
	res := DetectTrace(in)
	if res.Trace != domain.TriUnknown || strings.Join(res.Reasons, ",") != domain.ReasonObservationGap || len(res.Deviations) != 0 {
		t.Fatalf("trace=%s reasons=%v observed %.0f s deviations %d", res.Trace, res.Reasons, res.Coverage.ObservedS, len(res.Deviations))
	}
	if !hasEvent(res.QualityEvents, domain.EventLowAccuracy) || len(res.Gaps) != 1 || !strings.Contains(res.Gaps[0].Note, "круг") {
		t.Fatalf("quality=%v gaps=%+v", eventTypes(res.QualityEvents), res.Gaps)
	}
	precise := withKind(drive("d", 210, 1200, 10, 200), domain.SourceKindDeadReckoning, 20)
	in.Obs = sortedObs(before, precise, after)
	if res := DetectTrace(in); res.Trace != domain.TriFail || len(res.Deviations) != 1 {
		t.Fatalf("precise points 200 m away: trace=%s deviations=%d", res.Trace, len(res.Deviations))
	}
}

// TestShortZoneSectionFollowsGapTolerance проверяет, что исключённые зоной
// точки не делают решение строже, чем их отсутствие: зона исключила 80 с
// проезда, остаётся разрыв 100 с (короче TraceMaxGapS), как и без этих
// точек, и C = PASS; разрыв помечен как участок зоны.
func TestShortZoneSectionFollowsGapTolerance(t *testing.T) {
	line := straightLine(t)
	pol := domain.DefaultPolicy("t", 100)
	all := drive("g", 0, 700, 10, 0)
	var kept []domain.Observation
	for _, o := range all {
		if s := o.EventTime.Sub(t0).Seconds(); s < 210 || s > 290 {
			kept = append(kept, o)
		}
	}
	gap := lineInput(kept, line, pol)
	gap.Finished = true
	if res := DetectTrace(gap); res.Trace != domain.TriPass {
		t.Fatalf("baseline 100 s gap: trace=%s reasons=%v", res.Trace, res.Reasons)
	}
	in := lineInput(all, line, pol)
	in.Finished = true
	in.Zones = []domain.InterferenceZone{{ID: "z", TenantID: "t", Center: ref.Inverse(2500, 0), RadiusM: 450, From: t0, To: t0.Add(time.Hour), Reason: "глушилка", CreatedBy: "disp"}}
	res := DetectTrace(in)
	if res.Trace != domain.TriPass || len(res.Gaps) != 1 || !strings.Contains(res.Gaps[0].Note, "зоне помех") || !hasEvent(res.QualityEvents, domain.EventGNSSInterference) {
		t.Fatalf("trace=%s reasons=%v gaps=%+v", res.Trace, res.Reasons, res.Gaps)
	}
}

// TestZoneOverGrossJumpIsNotStricterThanGate проверяет зону над точками,
// «улетевшими» на 8 км на 80 с: без зоны они грубые ошибки, остаётся разрыв
// 100 с и C = PASS; зона диспетчера в точке «прилёта» даёт тот же итог.
func TestZoneOverGrossJumpIsNotStricterThanGate(t *testing.T) {
	line := straightLine(t)
	pol := domain.DefaultPolicy("t", 100)
	var jump []domain.Observation
	for s := 210.0; s <= 290; s += 10 {
		jump = append(jump, pt(fmt.Sprintf("j%04.0f", s), s, 2500, 8000))
	}
	var on []domain.Observation
	for _, o := range drive("g", 0, 700, 10, 0) {
		if s := o.EventTime.Sub(t0).Seconds(); s < 210 || s > 290 {
			on = append(on, o)
		}
	}
	in := lineInput(sortedObs(on, jump), line, pol)
	in.Finished = true
	if res := DetectTrace(in); res.Trace != domain.TriPass {
		t.Fatalf("baseline: trace=%s reasons=%v", res.Trace, res.Reasons)
	}
	in.Zones = []domain.InterferenceZone{{ID: "z", TenantID: "t", Center: ref.Inverse(2500, 8000), RadiusM: 500, From: t0, To: t0.Add(time.Hour), Reason: "точки улетают к аэропорту", CreatedBy: "disp"}}
	if res := DetectTrace(in); res.Trace != domain.TriPass {
		t.Fatalf("zone at the jump target: trace=%s reasons=%v", res.Trace, res.Reasons)
	}
}

// TestZoneDoesNotAbsorbOutage проверяет разбиение разрыва по зоне: 25 минут
// без связи, затем 80 с точек в зоне помех - причины и зоны, и
// OBSERVATION_GAP (пропажа связи длиннее TraceMaxGapS до зоны); рейс без
// пригодных точек, у которого в зоне только 80 с из 35 минут, получает и
// причину зоны, и INSUFFICIENT_EVIDENCE.
func TestZoneDoesNotAbsorbOutage(t *testing.T) {
	line := straightLine(t)
	pol := domain.DefaultPolicy("t", 100)
	var zoned []domain.Observation
	for s := 1710.0; s <= 1790; s += 10 {
		zoned = append(zoned, pt(fmt.Sprintf("z%04.0f", s), s, 3000+(s-1700), 3000))
	}
	obs := sortedObs(drive("g", 0, 200, 10, 0), zoned, drive("h", 1800, 2100, 10, 0))
	in := lineInput(obs, line, pol)
	in.Finished = true
	in.Zones = []domain.InterferenceZone{zone("помехи", t0.Add(1700*time.Second), t0.Add(1800*time.Second))}
	res := DetectTrace(in)
	if res.Trace != domain.TriUnknown || strings.Join(res.Reasons, ",") != domain.ReasonGNSSInterference+","+domain.ReasonObservationGap {
		t.Fatalf("outage before the zone: trace=%s reasons=%v", res.Trace, res.Reasons)
	}
	silent := lineInput(zoned, line, pol)
	silent.WindowStart, silent.PlannedStart, silent.WindowEnd = t0, t0, t0.Add(2100*time.Second)
	silent.Finished = true
	silent.Zones = in.Zones
	res = DetectTrace(silent)
	if res.Trace != domain.TriUnknown || strings.Join(res.Reasons, ",") != domain.ReasonGNSSInterference+","+domain.ReasonInsufficientEvidence {
		t.Fatalf("no usable points: trace=%s reasons=%v", res.Trace, res.Reasons)
	}
}

// TestBeaconStayConnectionsStayWithTheirPass проверяет петлю, где остановка
// X встречается дважды (вхождения 2 и 4), при глушении ГЛОНАСС/GPS: маяк X
// сообщает три связи за первую стоянку (100, 105, 110 с) и связь при втором
// проезде (900 с). Второе вхождение получает 900 с, а не оставшуюся связь
// первой стоянки; первое - 100 с.
func TestBeaconStayConnectionsStayWithTheirPass(t *testing.T) {
	mk := func(seq int, id, beacon string, x float64) domain.StopOccurrence {
		d := x
		return domain.StopOccurrence{Seq: seq, StopID: id, Name: id, Pos: ref.Inverse(x, 0), DistAlongM: &d, BeaconID: beacon}
	}
	stops := []domain.StopOccurrence{mk(1, "O", "bo", 0), mk(2, "X", "bx", 1000), mk(3, "Y", "", 2000), mk(4, "X", "bx", 1000)}
	planned := []time.Time{t0, t0.Add(100 * time.Second), t0.Add(500 * time.Second), t0.Add(900 * time.Second)}
	in := StopInput{Stops: stops, Planned: planned, Policy: domain.DefaultPolicy("t", 100), WindowStart: t0.Add(-60 * time.Second), WindowEnd: t0.Add(1500 * time.Second), Finished: true,
		Beacons: []domain.StopBeaconVisit{visit("bo", 0), visit("bx", 100), visit("bx", 105), visit("bx", 110), visit("bx", 900)}}
	got := MatchStops(in)
	if got[1].ActualTime == nil || !got[1].ActualTime.Equal(t0.Add(100*time.Second)) {
		t.Fatalf("first pass of X: %+v", got[1])
	}
	if got[3].ActualTime == nil || !got[3].ActualTime.Equal(t0.Add(900*time.Second)) || got[3].Status != domain.VisitOnTime || got[3].Method != domain.VisitByBeacon {
		t.Fatalf("second pass of X: %+v", got[3])
	}
}

// TestAltEvidenceOnlyDecision7 проверяет решение заказчика 7: спутники
// вместе с работающей альтернативой - основание для автоматического
// результата (альтернатива подтверждает участки, где спутники отказали:
// Wi-Fi на 90 с из 700 с, счисление пути в тоннеле на 310 с, без которого
// критерий C был бы неизвестен по разрыву длиннее 300 с), а трасса, доказанная в основном
// точками счисления пути или Wi-Fi, автоматически не выполняется (C UNKNOWN
// с причиной ALT_EVIDENCE_ONLY), пока вид источника не разрешён
// Policy.AltAutoPassKinds. Правило по покрытию, а не по наличию точки
// (находка проверки волны 5): одна спутниковая точка у конечной среди 180
// точек счисления пути и спутники на 43 % отрезка оценки - тоже ручное
// решение. Сход, доказанный альтернативными точками в пределах точности,
// остаётся сходом.
func TestAltEvidenceOnlyDecision7(t *testing.T) {
	line := straightLine(t)
	whole := withKind(drive("d", 0, 700, 10, 0), domain.SourceKindDeadReckoning, 20)
	mixed := sortedObs(drive("g", 0, 600, 10, 0), withKind(drive("w", 610, 700, 10, 0), domain.SourceKindWiFi, 20))
	mostlyWiFi := sortedObs(drive("g", 0, 300, 10, 0), withKind(drive("w", 310, 700, 10, 0), domain.SourceKindWiFi, 20))
	oneFix := sortedObs(drive("g", 0, 0, 10, 0), withKind(drive("d", 10, 1800, 10, 0), domain.SourceKindDeadReckoning, 20))
	tunnel := sortedObs(drive("g", 0, 300, 10, 0), withKind(drive("d", 310, 610, 10, 0), domain.SourceKindDeadReckoning, 20), drive("h", 620, 1900, 10, 0))
	noTunnelData := sortedObs(drive("g", 0, 300, 10, 0), drive("h", 620, 1900, 10, 0))
	detour := sortedObs(withKind(drive("a", 0, 300, 10, 0), domain.SourceKindDeadReckoning, 20),
		withKind(drive("b", 310, 400, 10, 130), domain.SourceKindDeadReckoning, 20), withKind(drive("c", 410, 700, 10, 0), domain.SourceKindDeadReckoning, 20))
	cases := []struct {
		name   string
		obs    []domain.Observation
		kinds  []string
		trace  domain.Tri
		reason string
	}{
		{"dead reckoning only", whole, nil, domain.TriUnknown, domain.ReasonAltEvidenceOnly},
		{"dead reckoning allowed by the source setting", whole, []string{domain.SourceKindDeadReckoning}, domain.TriPass, ""},
		{"another kind allowed", whole, []string{domain.SourceKindWiFi}, domain.TriUnknown, domain.ReasonAltEvidenceOnly},
		{"satellites plus Wi-Fi", mixed, nil, domain.TriPass, ""},
		{"Wi-Fi carries most of the trip", mostlyWiFi, nil, domain.TriUnknown, domain.ReasonAltEvidenceOnly},
		{"Wi-Fi allowed by the source setting", mostlyWiFi, []string{domain.SourceKindWiFi}, domain.TriPass, ""},
		{"one satellite fix among dead reckoning", oneFix, nil, domain.TriUnknown, domain.ReasonAltEvidenceOnly},
		{"dead reckoning in a tunnel", tunnel, nil, domain.TriPass, ""},
		{"the same tunnel without data", noTunnelData, nil, domain.TriUnknown, domain.ReasonObservationGap},
		{"deviation proven by dead reckoning", detour, nil, domain.TriFail, domain.ReasonOffRoute},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			pol := domain.DefaultPolicy("t", 100)
			pol.AltAutoPassKinds = c.kinds
			res := DetectTrace(lineInput(c.obs, line, pol))
			if res.Trace != c.trace || (c.reason != "" && !slices.Contains(res.Reasons, c.reason)) || (c.reason == "" && slices.Contains(res.Reasons, domain.ReasonAltEvidenceOnly)) {
				t.Fatalf("trace=%s reasons=%v", res.Trace, res.Reasons)
			}
		})
	}
}
