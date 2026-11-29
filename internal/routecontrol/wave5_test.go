package routecontrol

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
	"transitlab/internal/telemetry"
)

// leg строит точки prefix каждые stepS секунд с момента t0+fromS до t0+toS
// включительно: положение (x, y) в метрах проекции ref задаёт pos по
// секундам от t0, скорость в точке - speed м/с.
func leg(prefix string, fromS, toS, stepS float64, speed float64, pos func(sec float64) (float64, float64)) []domain.Observation {
	var out []domain.Observation
	for s := fromS; s <= toS+1e-9; s += stepS {
		x, y := pos(s)
		p := ref.Inverse(x, y)
		v := speed
		out = append(out, domain.Observation{EventID: fmt.Sprintf("%s%05.0f", prefix, s), DeviceID: "bus", EventTime: t0.Add(time.Duration(s * float64(time.Second))), Pos: &p, SpeedMps: &v})
	}
	return out
}

// finished возвращает вход контроля завершённого рейса по точкам obs на
// линии line с плановым началом через plannedS секунд после t0 и окном
// [t0, t0+endS].
func finished(obs []domain.Observation, line *geo.Polyline, plannedS, endS float64) TraceInput {
	return TraceInput{TripID: "trip", Line: line, Obs: obs, Policy: domain.DefaultPolicy("t", 100),
		WindowStart: t0, WindowEnd: t0.Add(time.Duration(endS * float64(time.Second))), PlannedStart: t0.Add(time.Duration(plannedS * float64(time.Second))), Finished: true}
}

func countType(evs []domain.Event, typ domain.EventType) int {
	n := 0
	for _, e := range evs {
		if e.Type == typ {
			n++
		}
	}
	return n
}

// TestDepotRunIsPreDepartureRoute08 проверяет route-08 и решение заказчика
// 5: девять точек подачи из парка в 600-850 м от линии до первого движения
// вдоль трассы - событие PRE_DEPARTURE, а не сход, критерий C выполняется;
// тот же уход с трассы через 3 минуты после отправления - подтверждённый
// сход.
func TestDepotRunIsPreDepartureRoute08(t *testing.T) {
	line := straightLine(t)
	depot := leg("d", 0, 80, 10, 6, func(s float64) (float64, float64) { return -300 + 3*s, 850 - 250*s/80 })
	terminal := leg("t", 110, 170, 10, 0, func(float64) (float64, float64) { return 0, 5 })
	drive := leg("r", 180, 1400, 10, 8, func(s float64) (float64, float64) { return 8 * (s - 180), 0 })
	res := DetectTrace(finished(sortedObs(depot, terminal, drive), line, 180, 1400))
	if res.Trace != domain.TriPass || len(res.Deviations)+len(res.Unconfirmed) != 0 {
		t.Fatalf("depot run must not be a deviation: trace %s reasons %v deviations %+v candidates %d", res.Trace, res.Reasons, res.Deviations, len(res.Unconfirmed))
	}
	if countType(res.QualityEvents, domain.EventPreDeparture) != 1 || res.MovementAt.IsZero() {
		t.Fatalf("pre-departure event and movement: %v movement %v", eventTypes(res.QualityEvents), res.MovementAt)
	}
	for _, e := range res.QualityEvents {
		if e.Type == domain.EventPreDeparture && (len(e.Evidence) != 9 || !e.Confirmed || !strings.Contains(e.Note, "подача")) {
			t.Fatalf("pre-departure event %+v", e)
		}
	}
	lateral := func(s float64) float64 {
		switch {
		case s <= 300 || s >= 500:
			return 0
		case s <= 360:
			return 10 * (s - 300)
		case s <= 440:
			return 600 + 250*(s-360)/80
		}
		return 850 - 850*(s-440)/60
	}
	off := leg("r", 180, 1400, 10, 8, func(s float64) (float64, float64) { return 8 * (s - 180), lateral(s) })
	res = DetectTrace(finished(sortedObs(terminal, off), line, 180, 1400))
	if res.Trace != domain.TriFail || len(res.Deviations) != 1 || countType(res.QualityEvents, domain.EventPreDeparture) != 0 {
		t.Fatalf("leaving the route after departure must be a deviation: trace %s deviations %+v quality %v", res.Trace, res.Deviations, eventTypes(res.QualityEvents))
	}
}

// TestNoRouteMovementDecision5 проверяет решение заказчика 5 (case2 2R):
// трек весь рейс идёт параллельно трассе в 250-480 м - движения вдоль
// трассы нет, это не сход: у завершённого рейса критерий C UNKNOWN с
// причиной NO_ROUTE_MOVEMENT, все точки вне трассы - PRE_DEPARTURE; у
// рейса в пути причины нет и критерий не FAIL. Автобус, стоящий весь рейс
// на трассе, тоже не двигался вдоль неё.
func TestNoRouteMovementDecision5(t *testing.T) {
	line := straightLine(t)
	drift := leg("p", 0, 1800, 10, 8, func(s float64) (float64, float64) { return 8 * s, 250 + 230*s/1800 })
	res := DetectTrace(finished(drift, line, 0, 1800))
	if res.Trace != domain.TriUnknown || strings.Join(res.Reasons, ",") != domain.ReasonNoRouteMovement || len(res.Deviations)+len(res.Unconfirmed) != 0 {
		t.Fatalf("parallel drift: trace %s reasons %v deviations %d candidates %d", res.Trace, res.Reasons, len(res.Deviations), len(res.Unconfirmed))
	}
	if countType(res.QualityEvents, domain.EventPreDeparture) != 1 || !res.MovementAt.IsZero() {
		t.Fatalf("pre-departure events %v movement %v", eventTypes(res.QualityEvents), res.MovementAt)
	}
	in := finished(drift, line, 0, 1800)
	in.Finished = false
	if res := DetectTrace(in); res.Trace == domain.TriFail || len(res.Deviations) != 0 || strings.Contains(strings.Join(res.Reasons, ","), domain.ReasonNoRouteMovement) {
		t.Fatalf("trip in progress: trace %s reasons %v deviations %d", res.Trace, res.Reasons, len(res.Deviations))
	}
	parked := leg("s", 0, 1800, 10, 0, func(float64) (float64, float64) { return 5000, 3 })
	if res := DetectTrace(finished(parked, line, 0, 1800)); res.Trace != domain.TriUnknown || strings.Join(res.Reasons, ",") != domain.ReasonNoRouteMovement {
		t.Fatalf("parked bus: trace %s reasons %v", res.Trace, res.Reasons)
	}
}

// TestLeftRouteNeverReturnedDecision5 проверяет решение заказчика 5:
// автобус ехал по трассе, затем ушёл с неё в сторону со скоростью 4 м/с (до
// 2,4 км) и не вернулся до конца окна - это сход (не закрыт к концу окна),
// критерий C FAIL.
func TestLeftRouteNeverReturnedDecision5(t *testing.T) {
	line := straightLine(t)
	on := leg("r", 0, 300, 10, 8, func(s float64) (float64, float64) { return 8 * s, 0 })
	away := leg("a", 310, 900, 10, 8, func(s float64) (float64, float64) { return 2400, 4 * (s - 300) })
	res := DetectTrace(finished(sortedObs(on, away), line, 0, 900))
	if res.Trace != domain.TriFail || len(res.Deviations) != 1 || !strings.Contains(res.Deviations[0].Note, "не закрыт") {
		t.Fatalf("trace %s deviations %+v", res.Trace, res.Deviations)
	}
}

// skipLine - прямой маршрут 13 км с тупиковым заездом 2 x 2,5 км на 3 км
// (route-03): линия уходит на север по x = 3000 и возвращается по x = 3200.
func skipLine(t *testing.T) *geo.Polyline {
	return metricLine(t, xy{0, 0}, xy{3000, 0}, xy{3000, 2500}, xy{3200, 2500}, xy{3200, 0}, xy{8000, 0})
}

// TestSectionSkippedDuringGapRoute03 проверяет route-03: автобус едет по
// прямой мимо заезда, а точки от 2 700 до 3 500 м по прямой пропали (разрыв
// 110 с). Прирост прогресса через разрыв - 5,9 км за 110 с, быстрее
// VehicleMaxKmh: участок пропущен, нарушение SECTION_SKIPPED с участком
// около 2 640-8 520 м и C FAIL. Разрыв 200 с на прямой при 16 м/с - участок не наблюдался
// (SECTION_UNOBSERVED, C UNKNOWN); разрыв 100 с при 8 м/с (800 м) - обычный,
// C PASS; стоянка 7 минут без передачи - разрыв STATIONARY_GAP
// (telemetry-22), правила критерия C для него прежние.
func TestSectionSkippedDuringGapRoute03(t *testing.T) {
	var obs []domain.Observation
	for _, o := range leg("r", 0, 1000, 10, 8, func(s float64) (float64, float64) { return 8 * s, 0 }) {
		if x, _ := ref.Forward(*o.Pos); x <= 2700 || x >= 3500 {
			obs = append(obs, o)
		}
	}
	res := DetectTrace(finished(obs, skipLine(t), 0, 1000))
	if res.Trace != domain.TriFail || strings.Join(res.Reasons, ",") != domain.ReasonSectionSkipped || len(res.Deviations) != 1 {
		t.Fatalf("skipped spur: trace %s reasons %v deviations %+v", res.Trace, res.Reasons, res.Deviations)
	}
	d := res.Deviations[0]
	if d.Type != domain.EventSectionSkipped || d.RouteFromM == nil || *d.RouteFromM < 2600 || *d.RouteFromM > 2700 || *d.RouteToM < 8500 || *d.RouteToM > 8550 || d.ObservedDurationS != 110 {
		t.Fatalf("section event %+v from %v to %v", d, *d.RouteFromM, *d.RouteToM)
	}
	line := straightLine(t)
	fast := leg("f", 0, 900, 10, 16, func(s float64) (float64, float64) { return 16 * s, 0 })
	res = DetectTrace(finished(cut(fast, 400, 600), line, 0, 900))
	if res.Trace != domain.TriUnknown || strings.Join(res.Reasons, ",") != domain.ReasonObservationGap || len(res.Gaps) != 1 || res.Gaps[0].Subtype != domain.SubtypeSectionUnobserved || res.Gaps[0].RouteFromM == nil {
		t.Fatalf("fast section: trace %s reasons %v gaps %+v", res.Trace, res.Reasons, res.Gaps)
	}
	slow := leg("s", 0, 900, 10, 8, func(s float64) (float64, float64) { return 8 * s, 0 })
	res = DetectTrace(finished(cut(slow, 400, 500), line, 0, 900))
	if res.Trace != domain.TriPass || len(res.Gaps) != 1 || res.Gaps[0].Subtype != "" {
		t.Fatalf("ordinary gap: trace %s gaps %+v", res.Trace, res.Gaps)
	}
	stop := sortedObs(leg("a", 0, 300, 10, 8, func(s float64) (float64, float64) { return 8 * s, 0 }),
		leg("b", 720, 1100, 10, 8, func(s float64) (float64, float64) { return 2400 + 8*(s-720), 0 }))
	res = DetectTrace(finished(stop, line, 0, 1100))
	if len(res.Gaps) != 1 || res.Gaps[0].Subtype != domain.SubtypeStationaryGap || res.Trace != domain.TriUnknown {
		t.Fatalf("stationary gap: trace %s gaps %+v", res.Trace, res.Gaps)
	}
}

// cut возвращает точки obs без точек строго между fromS и toS секундами
// после t0.
func cut(obs []domain.Observation, fromS, toS float64) []domain.Observation {
	var out []domain.Observation
	for _, o := range obs {
		if s := o.EventTime.Sub(t0).Seconds(); s <= fromS || s >= toS {
			out = append(out, o)
		}
	}
	return out
}

// tripStops - вхождения остановок через каждые 1500 м прямой линии с
// плановым временем проезда со скоростью 10 м/с.
func tripStops(n int) ([]domain.StopOccurrence, []time.Time) {
	var stops []domain.StopOccurrence
	var planned []time.Time
	for k := 0; k < n; k++ {
		x := 1500 * float64(k)
		stops = append(stops, domain.StopOccurrence{Seq: k + 1, StopID: fmt.Sprintf("S%d", k+1), Name: fmt.Sprintf("Остановка %d", k+1), Pos: ref.Inverse(x, 0), IsCheckpoint: k == 0 || k == n-1})
		planned = append(planned, t0.Add(time.Duration(x/10)*time.Second))
	}
	return stops, planned
}

func controlStops(t *testing.T, obs []domain.Observation, stops []domain.StopOccurrence, planned []time.Time, endS float64) TripResult {
	t.Helper()
	in := finished(obs, straightLine(t), 0, endS)
	return ControlTrip(TripInput{Trace: in, Stops: stops, Planned: planned})
}

// TestFrozenPositionTelemetry09 проверяет telemetry-09: приёмник повторяет
// позицию 6 000 м шесть минут, пока автобус едет 10 м/с, затем точка
// скачком на 3,75 км дальше. Точки заморозки, кроме первой, - не
// доказательство: событие FROZEN_POSITION, разрыв 375 с, критерий C
// UNKNOWN, остановки на 7 500 и 9 000 м, которые автобус проехал во время
// заморозки, - UNKNOWN, а не MISSED, критической стоянки нет.
func TestFrozenPositionTelemetry09(t *testing.T) {
	obs := leg("r", 0, 1500, 15, 10, func(s float64) (float64, float64) {
		if s > 600 && s <= 960 {
			return 6000, 0
		}
		return 10 * s, 0
	})
	telemetry.FlagKinematics(obs, 150, 120)
	stops, planned := tripStops(9)
	res := controlStops(t, obs, stops, planned, 1500)
	tr := res.Trace
	if countType(tr.QualityEvents, domain.EventFrozenPosition) != 1 || len(tr.Dwells) != 0 || tr.Trace != domain.TriUnknown || len(tr.Gaps) != 1 || tr.Gaps[0].ObservedDurationS != 375 {
		t.Fatalf("frozen: trace %s quality %v dwells %d gaps %+v", tr.Trace, eventTypes(tr.QualityEvents), len(tr.Dwells), tr.Gaps)
	}
	for _, k := range []int{5, 6} {
		if s := res.Stops[k]; s.Status != domain.VisitUnknown {
			t.Fatalf("stop %d passed during the freeze: %+v", s.Seq, s)
		}
	}
	if s := res.Stops[8]; s.Status != domain.VisitOnTime {
		t.Fatalf("stop after the freeze: %+v", s)
	}
}

// TestTeleportRunTelemetry10 проверяет telemetry-10: восемь минут точки
// стоят в 3 км от трассы, вход и выход - скачком за 15 с, а точки до и после
// согласованы. Это участок телепорта: события TELEPORT_RUN, ни схода, ни
// стоянки, разрыв около 510 с и C UNKNOWN; при подмене в 6 км (дальше
// предела грубой ошибки) итог тот же. Реальный объезд 8 минут в 300 м на
// 30 км/ч остаётся сходом.
func TestTeleportRunTelemetry10(t *testing.T) {
	line := straightLine(t)
	spoof := func(offset float64) []domain.Observation {
		on := leg("r", 0, 1800, 15, 10, func(s float64) (float64, float64) { return 10 * s, 0 })
		obs := cut(on, 590, 1090)
		for _, o := range leg("z", 600, 1080, 15, 0, func(float64) (float64, float64) { return 6000, offset }) {
			obs = append(obs, o)
		}
		return sortedObs(obs)
	}
	for _, offset := range []float64{3000, 6000} {
		res := DetectTrace(finished(spoof(offset), line, 0, 1800))
		if len(res.Deviations)+len(res.Unconfirmed) != 0 || len(res.Dwells) != 0 || res.Trace != domain.TriUnknown || len(res.Gaps) != 1 || res.Gaps[0].ObservedDurationS != 510 {
			t.Fatalf("spoof %.0f m: trace %s deviations %d candidates %d dwells %d gaps %+v", offset, res.Trace, len(res.Deviations), len(res.Unconfirmed), len(res.Dwells), res.Gaps)
		}
		if offset < defaultGrossErrorM && countType(res.QualityEvents, domain.EventTeleportRun) != 1 {
			t.Fatalf("spoof %.0f m: quality %v", offset, eventTypes(res.QualityEvents))
		}
	}
	detour := sortedObs(cut(leg("r", 0, 1800, 15, 8.3, func(s float64) (float64, float64) { return 8.3 * s, 0 }), 590, 1090),
		leg("d", 600, 1080, 15, 8.3, func(s float64) (float64, float64) { return 8.3 * s, 300 }))
	if res := DetectTrace(finished(detour, line, 0, 1800)); res.Trace != domain.TriFail || len(res.Deviations) != 1 || countType(res.QualityEvents, domain.EventTeleportRun) != 0 {
		t.Fatalf("real detour: trace %s deviations %d quality %v", res.Trace, len(res.Deviations), eventTypes(res.QualityEvents))
	}
}

// TestBufferReplayTelemetry15 проверяет telemetry-15: вместо живых точек
// 10:10-10:15 устройство прислало 20 точек с координатами 10:00-10:05 и
// новыми метками. Это повтор буфера (BUFFER_REPLAY), а не движение назад
// по трассе: схода нет, разрыв около 315 с, критерий C UNKNOWN.
func TestBufferReplayTelemetry15(t *testing.T) {
	live := leg("r", 0, 1800, 15, 10, func(s float64) (float64, float64) { return 10 * s, 0 })
	obs := cut(live, 600, 915)
	for _, o := range leg("b", 615, 900, 15, 10, func(s float64) (float64, float64) { return 10 * (s - 600), 0 }) {
		obs = append(obs, o)
	}
	res := DetectTrace(finished(sortedObs(obs), straightLine(t), 0, 1800))
	if len(res.Deviations)+len(res.Unconfirmed) != 0 || countType(res.QualityEvents, domain.EventBufferReplay) != 1 || res.Trace != domain.TriUnknown || len(res.Gaps) != 1 || res.Gaps[0].ObservedDurationS != 315 {
		t.Fatalf("replay: trace %s deviations %+v quality %v gaps %+v", res.Trace, res.Deviations, eventTypes(res.QualityEvents), res.Gaps)
	}
}

// TestSourceQualityEventsTelemetry16And21 проверяет telemetry-16 и
// telemetry-21 на уровне рейса: точки с переставленными широтой и долготой
// дают событие AXIS_SWAPPED вместо грубых ошибок и C UNKNOWN; скорость в
// м/с, прочитанная как км/ч, даёт событие SPEED_UNITS_SUSPECT с краткими
// доказательствами, а критерий C по координатам выполняется.
func TestSourceQualityEventsTelemetry16And21(t *testing.T) {
	line := straightLine(t)
	obs := leg("r", 0, 1200, 10, 10, func(s float64) (float64, float64) { return 10 * s, 0 })
	swapped := make([]domain.Observation, len(obs))
	for i, o := range obs {
		p := domain.LatLon{Lat: o.Pos.Lon, Lon: o.Pos.Lat}
		o.Pos = &p
		swapped[i] = o
	}
	res := DetectTrace(finished(swapped, line, 0, 1200))
	if countType(res.QualityEvents, domain.EventAxisSwapped) != 1 || countType(res.QualityEvents, domain.EventGrossPosition) != 0 || res.Trace != domain.TriUnknown {
		t.Fatalf("swapped axes: trace %s quality %v", res.Trace, eventTypes(res.QualityEvents))
	}
	slow := make([]domain.Observation, len(obs))
	for i, o := range obs {
		v := *o.SpeedMps / 3.6
		o.SpeedMps = &v
		slow[i] = o
	}
	res = DetectTrace(finished(slow, line, 0, 1200))
	if res.Trace != domain.TriPass || countType(res.QualityEvents, domain.EventSpeedUnitsSuspect) != 1 {
		t.Fatalf("speed units: trace %s quality %v", res.Trace, eventTypes(res.QualityEvents))
	}
	for _, e := range res.QualityEvents {
		if e.Type == domain.EventSpeedUnitsSuspect && len(e.Evidence) != 2 {
			t.Fatalf("speed units evidence must be first and last point: %v", e.Evidence)
		}
	}
}

// TestClockSkewKeepsTripTelemetry01 проверяет telemetry-01 на уровне рейса:
// часы трекера спешат на 88 с весь рейс, все точки при разборе получают
// TIME_FUTURE и рейс без оценки часов не доказан; после оценки смещения и
// её применения точки - доказательство с признаком CLOCK_SKEW, критерий C
// выполняется, событие CLOCK_SKEW объясняет оговорку.
func TestClockSkewKeepsTripTelemetry01(t *testing.T) {
	pol := domain.DefaultPolicy("t", 100)
	obs := leg("r", 0, 1200, 15, 10, func(s float64) (float64, float64) { return 10 * s, 0 })
	for i := range obs {
		obs[i].ReceivedAt = obs[i].EventTime.Add(-88 * time.Second)
		obs[i].AddFlag(domain.FlagTimeFuture)
	}
	in := finished(obs, straightLine(t), 0, 1200)
	if res := DetectTrace(in); res.Trace != domain.TriUnknown || res.Coverage.UsablePoints != 0 {
		t.Fatalf("future points must not be evidence: trace %s usable %d", res.Trace, res.Coverage.UsablePoints)
	}
	est := telemetry.EstimateClockOffset("t", "", "bus", obs, pol, t0)
	if est.State != domain.ClockSkewed || telemetry.ApplyClockEstimate(obs, est, pol) != len(obs) {
		t.Fatalf("estimate %+v", est)
	}
	res := DetectTrace(in)
	if res.Trace != domain.TriPass || countType(res.QualityEvents, domain.EventClockSkew) != 1 {
		t.Fatalf("skewed clock: trace %s quality %v", res.Trace, eventTypes(res.QualityEvents))
	}
}

// TestOutOfSequenceSubtypeRoute14 проверяет route-14: сход вдоль другого
// участка линии (разворот у входа в петлю, все точки ближе 40 м к линии)
// получает подтип OUT_OF_SEQUENCE, а обычный сход в стороне от линии (уход
// на 300 м и возврат со скоростью 10 м/с) - нет.
func TestOutOfSequenceSubtypeRoute14(t *testing.T) {
	res := traceOf(loopLine(t), simulate(along(xy{0, 0}, xy{2000, 0}, xy{2000, 10}, xy{0, 10}), 8, 5, 1))
	if len(res.Deviations) == 0 || res.Deviations[0].Subtype != domain.SubtypeOutOfSequence {
		t.Fatalf("shortcut along another part of the line: %+v", res.Deviations)
	}
	line := straightLine(t)
	away := sortedObs(leg("r", 0, 300, 10, 8, func(s float64) (float64, float64) { return 8 * s, 0 }),
		leg("a", 310, 400, 10, 8, func(s float64) (float64, float64) { return 8 * s, math.Min(300, 10*(s-300)) }),
		leg("b", 410, 700, 10, 8, func(s float64) (float64, float64) { return 8 * s, math.Max(0, 300-10*(s-400)) }))
	res = DetectTrace(finished(away, line, 0, 700))
	if len(res.Deviations) != 1 || res.Deviations[0].Subtype != "" {
		t.Fatalf("deviation beside the line: %+v", res.Deviations)
	}
}
