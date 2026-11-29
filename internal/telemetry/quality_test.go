package telemetry

import (
	"fmt"
	"math"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// Синтетическая проекция и момент проверок качества волны 5.
var (
	qref = geo.NewLocalProjection(domain.LatLon{Lat: 55.0, Lon: 37.0})
	qt0  = time.Date(2026, 3, 2, 6, 0, 0, 0, time.UTC)
)

// moving строит n спутниковых точек устройства dev: шаг stepS секунд,
// скорость speed м/с вдоль оси x от x0, время приёма равно времени
// измерения плюс lag.
func moving(dev string, n int, stepS, speed, x0 float64, start time.Time, lag time.Duration) []domain.Observation {
	out := make([]domain.Observation, n)
	for i := range out {
		at := start.Add(time.Duration(float64(i) * stepS * float64(time.Second)))
		p := qref.Inverse(x0+speed*stepS*float64(i), 0)
		v := speed
		out[i] = domain.Observation{DeviceID: dev, SourceID: "s", EventID: fmt.Sprintf("%s-%03d", dev, i), EventTime: at, ReceivedAt: at.Add(lag), Pos: &p, SpeedMps: &v}
	}
	return out
}

func countFlag(obs []domain.Observation, f domain.QualityFlag) int {
	n := 0
	for _, o := range obs {
		if o.HasFlag(f) {
			n++
		}
	}
	return n
}

// TestFlagFrozenTelemetry09 проверяет telemetry-09: приёмник повторяет
// последнюю позицию 5 минут, пока автобус едет (скорость 30 км/ч в точках);
// все точки серии, кроме первой, получают FROZEN_POSITION. Стоящий автобус
// с нулевой скоростью и без скачка на выходе не помечается; серия с нулевой
// скоростью, но со скачком на 3 км на выходе помечается; точки Wi-Fi с
// одинаковыми координатами не проверяются; повторный вызов ничего не
// добавляет.
func TestFlagFrozenTelemetry09(t *testing.T) {
	build := func(speed float64, exitX float64, kind string) []domain.Observation {
		obs := moving("BUS", 10, 10, 8, 0, qt0, time.Second)
		frozen := *obs[len(obs)-1].Pos
		for i := 1; i <= 30; i++ {
			o := obs[len(obs)-1]
			p, v := frozen, speed
			o.EventID, o.EventTime, o.Pos, o.SpeedMps, o.SourceKind = fmt.Sprintf("f%02d", i), o.EventTime.Add(time.Duration(i*10)*time.Second), &p, &v, kind
			obs = append(obs, o)
		}
		last := obs[len(obs)-1]
		p := qref.Inverse(exitX, 0)
		obs = append(obs, domain.Observation{DeviceID: "BUS", EventID: "exit", EventTime: last.EventTime.Add(10 * time.Second), Pos: &p})
		return obs
	}
	cases := []struct {
		name  string
		speed float64
		exitX float64
		kind  string
		want  int
	}{
		{"moving speed", 30 / 3.6, 800, "", 30},
		{"stationary", 0, 730, "", 0},
		{"jump on exit", 0, 3000, "", 30},
		{"wifi repeats", 30 / 3.6, 800, domain.SourceKindWiFi, 0},
	}
	for _, tc := range cases {
		obs := build(tc.speed, tc.exitX, tc.kind)
		if got := FlagFrozen(obs, 150); got != tc.want || countFlag(obs, domain.FlagFrozenPosition) != tc.want {
			t.Fatalf("%s: flagged %d, want %d", tc.name, got, tc.want)
		}
		if tc.want > 0 && (obs[9].HasFlag(domain.FlagFrozenPosition) || obs[9].UsableForGeometry() == false || obs[10].UsableForGeometry()) {
			t.Fatalf("%s: the first point of the run stays evidence, the rest do not", tc.name)
		}
		if again := FlagFrozen(obs, 150); again != 0 || countFlag(obs, domain.FlagFrozenPosition) != tc.want {
			t.Fatalf("%s: repeated call changed flags: %d", tc.name, again)
		}
	}
}

// TestFlagReplayTelemetry15 проверяет telemetry-15: через 10 минут после
// проезда устройство повторно присылает 20 точек того же участка с новыми
// метками времени; они получают BUFFER_REPLAY, исходные точки - нет.
// Повторный проезд той же улицы с другим шагом и стоящий автобус не
// помечаются.
func TestFlagReplayTelemetry15(t *testing.T) {
	obs := moving("BUS", 60, 10, 8, 0, qt0, time.Second)
	replayed := moving("BUS", 20, 10, 8, 0, qt0.Add(10*time.Minute), time.Second)
	for i := range replayed {
		replayed[i].EventID = fmt.Sprintf("r%02d", i)
	}
	all := append(append([]domain.Observation{}, obs...), replayed...)
	SortByEventTime(all)
	if got := FlagReplay(all); got != 20 {
		t.Fatalf("replayed points flagged %d, want 20", got)
	}
	for _, o := range all {
		if o.HasFlag(domain.FlagBufferReplay) != (o.EventID[0] == 'r') {
			t.Fatalf("point %s: replay flag %v", o.EventID, o.HasFlag(domain.FlagBufferReplay))
		}
	}
	if again := FlagReplay(all); again != 0 {
		t.Fatalf("repeated call flagged %d more points", again)
	}
	redrive := append(moving("BUS", 30, 10, 8, 0, qt0, time.Second), moving("BUS", 30, 7, 11, 3, qt0.Add(20*time.Minute), time.Second)...)
	for i := 30; i < len(redrive); i++ {
		redrive[i].EventID = fmt.Sprintf("d%02d", i)
	}
	if got := FlagReplay(redrive); got != 0 {
		t.Fatalf("a second drive along the same street flagged %d points", got)
	}
	parked := moving("BUS", 40, 10, 0, 100, qt0, time.Second)
	if got := FlagReplay(parked); got != 0 {
		t.Fatalf("a parked bus flagged %d points", got)
	}
}

// TestClockSkewTelemetry01 проверяет telemetry-01: часы трекера спешат на
// 88 с весь рейс; при разборе точки получают TIME_FUTURE, оценка даёт
// устойчивое смещение около 88 с (CLOCK_SKEW), а её применение снимает
// TIME_FUTURE и оставляет точки доказательством с признаком CLOCK_SKEW.
// Смещение +5 ч - TZ_SUSPECT с поправкой -5 ч; 10 точек - оценка
// неустойчива и ничего не меняет.
func TestClockSkewTelemetry01(t *testing.T) {
	pol := domain.DefaultPolicy("p", 100)
	var obs []domain.Observation
	for i := 0; i < 40; i++ {
		received := qt0.Add(time.Duration(i*15) * time.Second)
		payload := fmt.Sprintf(`{"vehicle_id":"BUS","timestamp":%q,"latitude":55.01,"longitude":37.0%d,"speed_kmh":30}`, received.Add(88*time.Second).Format(time.RFC3339), i%10)
		p, err := ParsePointJSON([]byte(payload), PointOptions{TenantID: "t", SourceID: "s", ReceivedAt: received.Add(time.Duration(i%3) * time.Second), Policy: pol})
		if err != nil {
			t.Fatal(err)
		}
		obs = append(obs, p.Observation)
	}
	if countFlag(obs, domain.FlagTimeFuture) != len(obs) {
		t.Fatalf("points ahead by 88 s must be TIME_FUTURE at parse time")
	}
	est := EstimateClockOffset("t", "", "BUS", obs, pol, qt0.Add(time.Hour))
	if est.State != domain.ClockSkewed || math.Abs(est.OffsetS-87) > 1.5 || est.Samples != 40 || est.MADS > 1 {
		t.Fatalf("estimate %+v", est)
	}
	if n := ApplyClockEstimate(obs, est, pol); n != len(obs) {
		t.Fatalf("changed %d points, want %d", n, len(obs))
	}
	for _, o := range obs {
		if o.HasFlag(domain.FlagTimeFuture) || !o.HasFlag(domain.FlagClockSkew) || !o.UsableForGeometry() {
			t.Fatalf("skewed point must stay evidence: %+v", o.Flags)
		}
	}
	tz := moving("BUS", 30, 10, 8, 0, qt0, -5*time.Hour)
	if est := EstimateClockOffset("t", "", "BUS", tz, pol, qt0); est.State != domain.ClockTZSuspect || est.SuggestedShiftS != -5*3600 {
		t.Fatalf("five hours ahead: %+v", est)
	}
	few := moving("BUS", 10, 10, 8, 0, qt0, -88*time.Second)
	if est := EstimateClockOffset("t", "", "BUS", few, pol, qt0); est.State != domain.ClockOK || ApplyClockEstimate(few, est, pol) != 0 {
		t.Fatalf("ten points must not give a conclusion: %+v", est)
	}
}

// TestGPSWeekRolloverTelemetry03 проверяет telemetry-03: точка с временем,
// отстающим от приёма ровно на 1024 недели GPS, получает GPS_WEEK_ROLLOVER
// при разборе, время 2005 года без такой кратности - TIME_IMPLAUSIBLE,
// обычная точка - ничего. Оценка по 25 таким точкам предлагает поправку
// +1024 недели; без подтверждения точки остаются с неподтверждённым
// временем, после подтверждения инженером время исправлено, признак снят,
// исходная метка сохранена.
func TestGPSWeekRolloverTelemetry03(t *testing.T) {
	pol := domain.DefaultPolicy("p", 100)
	week := time.Duration(domain.GPSWeekRolloverS) * time.Second
	parse := func(ts string, received time.Time) domain.Observation {
		p, err := ParsePointJSON([]byte(fmt.Sprintf(`{"vehicle_id":"BUS","timestamp":%q,"latitude":55.01,"longitude":37.01}`, ts)), PointOptions{TenantID: "t", SourceID: "s", ReceivedAt: received, Policy: pol})
		if err != nil {
			t.Fatal(err)
		}
		return p.Observation
	}
	if o := parse(qt0.Add(-week).Format(time.RFC3339), qt0.Add(3*time.Second)); !o.HasFlag(domain.FlagGPSWeekRollover) || o.TimeTrusted() {
		t.Fatalf("rollover not detected: %+v", o.Flags)
	}
	if o := parse("2005-06-01T10:00:00Z", qt0); !o.HasFlag(domain.FlagTimeImplausible) || o.HasFlag(domain.FlagGPSWeekRollover) {
		t.Fatalf("implausible time not detected: %+v", o.Flags)
	}
	if o := parse(qt0.Format(time.RFC3339), qt0.Add(2*time.Second)); o.HasFlag(domain.FlagGPSWeekRollover) || o.HasFlag(domain.FlagTimeImplausible) || !o.TimeTrusted() {
		t.Fatalf("normal point got flags %+v", o.Flags)
	}
	var obs []domain.Observation
	for i := 0; i < 25; i++ {
		received := qt0.Add(time.Duration(i*20) * time.Second)
		obs = append(obs, parse(received.Add(-week).Format(time.RFC3339), received))
	}
	est := EstimateClockOffset("t", "", "BUS", obs, pol, qt0)
	if est.State != domain.ClockGPSWeekRollover || est.SuggestedShiftS != domain.GPSWeekRolloverS {
		t.Fatalf("estimate %+v", est)
	}
	ApplyClockEstimate(obs, est, pol)
	if obs[0].TimeTrusted() || !obs[0].EventTime.Before(qt0.Add(-week).Add(time.Second)) {
		t.Fatalf("shift must wait for the engineer: %+v", obs[0])
	}
	est.ConfirmedBy, est.ConfirmedAt = "engineer", qt0
	if n := ApplyClockEstimate(obs, est, pol); n != len(obs) {
		t.Fatalf("confirmed shift changed %d points", n)
	}
	if o := obs[0]; !o.TimeTrusted() || !o.EventTime.Equal(qt0) || o.DeviceTimeRaw != qt0.Add(-week).Format(time.RFC3339) {
		t.Fatalf("corrected point %+v", o)
	}
}

// TestCheckAxesTelemetry16 проверяет telemetry-16: точки источника с
// переставленными широтой и долготой лежат в сотнях километров от линии, а
// после перестановки - на линии: AXIS_SWAPPED. Точки, записанные как
// градусы и минуты в дробной части (55.0030 вместо 55°00,30'), в километрах
// от линии, а при чтении минут - на ней: COORD_FORMAT_SUSPECT. Точки на
// линии заключения не дают.
func TestCheckAxesTelemetry16(t *testing.T) {
	from, to := domain.LatLon{Lat: 55.005, Lon: 37.4187}, domain.LatLon{Lat: 55.005, Lon: 37.5}
	line, err := geo.NewPolyline([]domain.LatLon{from, to})
	if err != nil {
		t.Fatal(err)
	}
	lines := []*geo.Polyline{line}
	var good, swapped, ddmm []domain.Observation
	for i := 0; i < 20; i++ {
		lon := from.Lon + 0.004*float64(i)
		g, s := domain.LatLon{Lat: from.Lat, Lon: lon}, domain.LatLon{Lat: lon, Lon: from.Lat}
		deg := math.Floor(lon)
		d := domain.LatLon{Lat: 55.0030, Lon: deg + (lon-deg)*60/100}
		good = append(good, domain.Observation{EventTime: qt0, Pos: &g})
		swapped = append(swapped, domain.Observation{EventTime: qt0, Pos: &s})
		ddmm = append(ddmm, domain.Observation{EventTime: qt0, Pos: &d})
	}
	if f := CheckAxes(good, lines); f.Flag != "" || f.MedianM > 1 {
		t.Fatalf("points on the line: %+v", f)
	}
	f := CheckAxes(swapped, lines)
	if f.Flag != domain.FlagAxisSwapped || f.SwappedM > 1 || f.MedianM < axisFarM {
		t.Fatalf("swapped axes: %+v", f)
	}
	if n := ApplyAxisFinding(swapped, f); n != len(swapped) || swapped[0].UsableForGeometry() {
		t.Fatalf("swapped points must not be evidence: %d", n)
	}
	if f := CheckAxes(ddmm, lines); f.Flag != domain.FlagCoordFormatSuspect || f.DDMMM > ddmmNearM {
		t.Fatalf("ddmm format: %+v", f)
	}
}

// TestCheckSpeedUnitsTelemetry21 проверяет telemetry-21: скорость,
// присланная в м/с и прочитанная как км/ч, в 3,6 раза меньше скорости по
// хорде: SPEED_UNITS_SUSPECT с множителем около 0,28, точки остаются
// доказательством; верные единицы и стоящий автобус заключения не дают.
func TestCheckSpeedUnitsTelemetry21(t *testing.T) {
	obs := moving("BUS", 40, 10, 9, 0, qt0, time.Second)
	if f := CheckSpeedUnits(obs); f.Suspect || f.Pairs != 39 || math.Abs(f.Ratio-1) > 0.01 {
		t.Fatalf("right units: %+v", f)
	}
	for i := range obs {
		v := *obs[i].SpeedMps / 3.6
		obs[i].SpeedMps = &v
	}
	f := CheckSpeedUnits(obs)
	if !f.Suspect || math.Abs(f.Factor-1/3.6) > 1e-9 {
		t.Fatalf("m/s read as km/h: %+v", f)
	}
	if n := ApplySpeedUnits(obs, f); n != len(obs) || !obs[0].UsableForGeometry() || !obs[0].HasFlag(domain.FlagSpeedUnitsSuspect) {
		t.Fatalf("flagged %d points", n)
	}
	if f := CheckSpeedUnits(moving("BUS", 40, 10, 0, 0, qt0, time.Second)); f.Suspect || f.Pairs != 0 {
		t.Fatalf("parked bus: %+v", f)
	}
}
