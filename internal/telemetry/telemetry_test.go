package telemetry

import (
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
