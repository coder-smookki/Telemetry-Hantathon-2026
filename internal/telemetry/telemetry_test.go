package telemetry

import (
	"errors"
	"strings"
	"testing"
	"time"

	"transitlab/internal/domain"
)

const sample = `"DeviceCode","Longitude","Latitude","Speed","Course","DeviceTime"
"BUS1",69.000000,61.000000,20,90,2026-01-01 10:00:00
"BUS1",69.000400,61.000000,500,90,2026-01-01 10:00:07
"BUS1",NaN,61.000000,20,90,2026-01-01 10:00:20
"BUS1",69.000800,61.000000,20,400,2026-01-01 10:00:20
"BUS1",69.000000,61.000000,20,90,2026-01-01 10:00:00
`

func parse(t *testing.T, loc *time.Location) []domain.Observation {
	t.Helper()
	obs, err := ParseCtrlCSV(strings.NewReader(sample), CSVOptions{TenantID: "t", SourceID: "s", Location: loc, Policy: domain.DefaultPolicy("p", 100)})
	if err != nil {
		t.Fatal(err)
	}
	return obs
}

// TestParseFieldValidity проверяет L10/U07: скорость 500 км/ч невалидна, но
// координаты точки используются; NaN в координатах отклоняет геополе;
// курс вне диапазона помечается; высота отсутствует; время в UTC.
func TestParseFieldValidity(t *testing.T) {
	obs := parse(t, time.UTC)
	if len(obs) != 5 {
		t.Fatalf("rows = %d", len(obs))
	}
	if !obs[1].HasFlag(domain.FlagSpeedInvalid) || obs[1].SpeedMps != nil || !obs[1].UsableForGeometry() {
		t.Fatalf("speed 500 row: %+v", obs[1])
	}
	if !obs[2].HasFlag(domain.FlagCoordInvalid) || obs[2].Pos != nil || obs[2].UsableForGeometry() {
		t.Fatalf("NaN row: %+v", obs[2])
	}
	if !obs[3].HasFlag(domain.FlagCourseInvalid) || obs[3].BearingDeg != nil {
		t.Fatalf("course 400 row: %+v", obs[3])
	}
	if !obs[0].HasFlag(domain.FlagAltitudeUnavailable) || obs[0].EventTime != time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC) {
		t.Fatalf("first row: %+v", obs[0])
	}
	if v := *obs[0].SpeedMps; v < 5.55 || v > 5.56 {
		t.Fatalf("speed m/s = %v", v)
	}
}

// TestFingerprintDedup проверяет U05: точный повтор строки без ID получает
// тот же fingerprint, иная точка - другой.
func TestFingerprintDedup(t *testing.T) {
	obs := parse(t, time.UTC)
	if obs[0].EventID != obs[4].EventID || obs[0].EventIDKind != domain.EventIDFingerprint {
		t.Fatalf("duplicate rows must share fingerprint: %s vs %s", obs[0].EventID, obs[4].EventID)
	}
	if obs[0].EventID == obs[1].EventID {
		t.Fatal("different rows share fingerprint")
	}
}

// TestUnconfirmedTimezone проверяет, что при неподтверждённом поясе время
// измерения не назначается и точка не используется как доказательство.
func TestUnconfirmedTimezone(t *testing.T) {
	obs := parse(t, nil)
	if !obs[0].EventTime.IsZero() || !obs[0].HasFlag(domain.FlagTimeUnconfirmedTZ) || obs[0].UsableForGeometry() {
		t.Fatalf("tz unconfirmed row: %+v", obs[0])
	}
}

// TestNullIslandIsCoordInvalid проверяет, что координаты (0, 0) получают
// COORD_INVALID при приёме CSV и point-json и не используются как
// доказательство положения.
func TestNullIslandIsCoordInvalid(t *testing.T) {
	src := "\"DeviceCode\",\"Longitude\",\"Latitude\",\"Speed\",\"Course\",\"DeviceTime\"\n\"BUS1\",0,0,20,90,2026-01-01 10:00:00\n\"BUS1\",0.000000,0.000000,20,90,2026-01-01 10:00:05\n\"BUS1\",0,61.0,20,90,2026-01-01 10:00:10\n"
	obs, err := ParseCtrlCSV(strings.NewReader(src), CSVOptions{TenantID: "t", SourceID: "s", Location: time.UTC, Policy: domain.DefaultPolicy("p", 100)})
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range obs[:2] {
		if !o.HasFlag(domain.FlagCoordInvalid) || o.Pos != nil || o.UsableForGeometry() {
			t.Fatalf("null island row accepted: %+v", o)
		}
	}
	if obs[2].HasFlag(domain.FlagCoordInvalid) || obs[2].Pos == nil {
		t.Fatalf("zero longitude alone is a valid coordinate: %+v", obs[2])
	}
	opt := PointOptions{TenantID: "t", SourceID: "s", Policy: domain.DefaultPolicy("p", 100)}
	p, err := ParsePointJSON([]byte(`{"vehicle_id":"V1","timestamp":"2026-01-01T10:00:00Z","latitude":0,"longitude":"0.0","speed_kmh":20,"course":90}`), opt)
	if err != nil || !p.Observation.HasFlag(domain.FlagCoordInvalid) || p.Observation.Pos != nil {
		t.Fatalf("point-json null island: %+v %v", p.Observation, err)
	}
	row, err := ParseCtrlRow([]byte(`"BUS1",0,0,20,90,2026-01-01 10:00:00`), PointOptions{TenantID: "t", SourceID: "s", Location: time.UTC, Policy: domain.DefaultPolicy("p", 100)})
	if err != nil || !row.Observation.HasFlag(domain.FlagCoordInvalid) {
		t.Fatalf("ctrl row null island: %+v %v", row.Observation, err)
	}
}

// TestSpeedSuspectAboveVehicleMax проверяет признак SPEED_SUSPECT: скорость
// выше VehicleMaxKmh, но не выше SpeedHardMaxKmh сохраняется с признаком;
// выше жёсткого предела - SPEED_INVALID без значения.
func TestSpeedSuspectAboveVehicleMax(t *testing.T) {
	pol := domain.DefaultPolicy("p", 100)
	norm := func(v string) domain.Observation {
		return Normalize(RawPoint{DeviceID: "B", Lat: "61", Lon: "69", SpeedKmh: v, Course: "90", TimeRaw: "2026-01-01T10:00:00Z", TimeIsUTC: true}, "t", "s", nil, time.Time{}, pol)
	}
	if o := norm("95"); o.HasFlag(domain.FlagSpeedSuspect) || o.SpeedMps == nil {
		t.Fatalf("95 km/h: %+v", o)
	}
	if o := norm("120"); !o.HasFlag(domain.FlagSpeedSuspect) || o.SpeedMps == nil || !o.UsableForGeometry() {
		t.Fatalf("120 km/h: %+v", o)
	}
	if o := norm("500"); !o.HasFlag(domain.FlagSpeedInvalid) || o.HasFlag(domain.FlagSpeedSuspect) || o.SpeedMps != nil {
		t.Fatalf("500 km/h: %+v", o)
	}
	pol.VehicleMaxKmh = 0
	if o := Normalize(RawPoint{DeviceID: "B", Lat: "61", Lon: "69", SpeedKmh: "150", TimeRaw: "2026-01-01T10:00:00Z", TimeIsUTC: true}, "t", "s", nil, time.Time{}, pol); o.HasFlag(domain.FlagSpeedSuspect) {
		t.Fatal("no suspect flag without a vehicle limit")
	}
}

// TestQualityVersionNamesRuleSet проверяет, что наблюдения, разобранные по
// правилам с COORD_INVALID для (0, 0), SPEED_SUSPECT, признаками точности и
// пробега альтернативных источников и проверкой времени измерения
// (GPS_WEEK_ROLLOVER, TIME_IMPLAUSIBLE), несут версию правил q4, а не q3
// прежних правил: по сохранённой истории видно, какими правилами получены
// признаки.
func TestQualityVersionNamesRuleSet(t *testing.T) {
	pol := domain.DefaultPolicy("p", 100)
	null := Normalize(RawPoint{DeviceID: "B", Lat: "0", Lon: "0", SpeedKmh: "120", TimeRaw: "2026-01-01T10:00:00Z", TimeIsUTC: true}, "t", "s", nil, time.Time{}, pol)
	if !null.HasFlag(domain.FlagCoordInvalid) || !null.HasFlag(domain.FlagSpeedSuspect) {
		t.Fatalf("q2 rules not applied in q4: %+v", null)
	}
	old := Normalize(RawPoint{DeviceID: "B", Lat: "61", Lon: "69", TimeRaw: "2008-01-01T10:00:00Z", TimeIsUTC: true}, "t", "s", nil, time.Time{}, pol)
	if !old.HasFlag(domain.FlagTimeImplausible) {
		t.Fatalf("q4 time rule not applied: %+v", old.Flags)
	}
	if null.QualityVersion != "q4" || QualityVersion != "q4" {
		t.Fatalf("quality version %q, want q4", null.QualityVersion)
	}
}

// TestIdentifiersValidatedAtParse проверяет, что идентификатор устройства и
// события с управляющим символом (нулевой байт PostgreSQL не принимает) или
// длиннее MaxIdentBytes отклоняется при разборе как ошибка формата записи,
// а не превращается в ошибку хранилища для всей пачки.
func TestIdentifiersValidatedAtParse(t *testing.T) {
	opt := PointOptions{TenantID: "t", SourceID: "s", Policy: domain.DefaultPolicy("p", 100)}
	long := strings.Repeat("a", MaxIdentBytes+1)
	bad := []string{
		`{"vehicle_id":"BUS\u00001","timestamp":"2026-01-01T10:00:00Z","latitude":61,"longitude":69}`,
		`{"vehicle_id":"` + long + `","timestamp":"2026-01-01T10:00:00Z","latitude":61,"longitude":69}`,
		`{"vehicle_id":"BUS1","event_id":"` + long + `","timestamp":"2026-01-01T10:00:00Z","latitude":61,"longitude":69}`,
		`{"vehicle_id":"BUS1","event_id":"e\u00071","timestamp":"2026-01-01T10:00:00Z","latitude":61,"longitude":69}`,
	}
	for i, payload := range bad {
		if _, err := ParsePointJSON([]byte(payload), opt); !errors.Is(err, ErrPointFormat) {
			t.Fatalf("payload %d accepted: %v", i, err)
		}
	}
	if _, err := ParseCtrlRow([]byte("\"BUS\x00\",61,69,20,90,2026-01-01 10:00:00"), PointOptions{TenantID: "t", SourceID: "s", Location: time.UTC, Policy: domain.DefaultPolicy("p", 100)}); !errors.Is(err, ErrPointFormat) {
		t.Fatalf("ctrl row with a control character accepted: %v", err)
	}
	ok := `{"vehicle_id":"Автобус-1","event_id":"` + strings.Repeat("e", MaxIdentBytes) + `","timestamp":"2026-01-01T10:00:00Z","latitude":61,"longitude":69}`
	if _, err := ParsePointJSON([]byte(ok), opt); err != nil {
		t.Fatalf("valid identifiers rejected: %v", err)
	}
}

// TestSortByEventTimeTotalOrder проверяет полный порядок SortByEventTime:
// при равном времени наблюдение без номера источника раньше наблюдения с
// номером, далее номер, идентификатор и источник; результат не зависит от
// порядка входа.
func TestSortByEventTimeTotalOrder(t *testing.T) {
	at := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	seq := func(v int64) *int64 { return &v }
	want := []domain.Observation{
		{EventID: "a", SourceID: "s1", EventTime: at.Add(-time.Second), SourceSeq: seq(9)},
		{EventID: "b", SourceID: "s1", EventTime: at},
		{EventID: "b", SourceID: "s2", EventTime: at},
		{EventID: "z", SourceID: "s1", EventTime: at, SourceSeq: seq(1)},
		{EventID: "c", SourceID: "s1", EventTime: at, SourceSeq: seq(2)},
		{EventID: "d", SourceID: "s1", EventTime: at, SourceSeq: seq(2)},
	}
	orders := [][]int{{5, 4, 3, 2, 1, 0}, {2, 0, 4, 1, 5, 3}, {3, 5, 1, 0, 2, 4}}
	for _, ord := range orders {
		var in []domain.Observation
		for _, k := range ord {
			in = append(in, want[k])
		}
		SortByEventTime(in)
		for i := range want {
			if in[i].EventID != want[i].EventID || in[i].SourceID != want[i].SourceID {
				t.Fatalf("order %v: position %d = %s/%s, want %s/%s", ord, i, in[i].EventID, in[i].SourceID, want[i].EventID, want[i].SourceID)
			}
		}
	}
}
