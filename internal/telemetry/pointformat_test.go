package telemetry

import (
	"errors"
	"strings"
	"testing"
	"time"

	"transitlab/internal/domain"
)

var recvAt = time.Date(2026, 3, 1, 10, 5, 0, 0, time.UTC)

func pointOpt(loc *time.Location) PointOptions {
	return PointOptions{TenantID: "t", SourceID: "s", Location: loc, ReceivedAt: recvAt, Policy: domain.DefaultPolicy("p", 100)}
}

// TestParsePointJSON проверяет разбор формата точки: смещение пояса,
// единицы скорости, идентификатор источника и порядковый номер, раздельные
// признаки для скорости 500 км/ч, NaN в координатах, высоты и будущей метки.
func TestParsePointJSON(t *testing.T) {
	tests := []struct {
		name    string
		payload string
		check   func(t *testing.T, p ParsedPoint)
	}{
		{"offset and source id", `{"vehicle_id":"B1","timestamp":"2026-03-01T15:00:00+05:00","latitude":61.5,"longitude":69.25,"speed_kmh":36,"course":90,"event_id":"ev-1","source_seq":7}`,
			func(t *testing.T, p ParsedPoint) {
				o := p.Observation
				if !o.EventTime.Equal(time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)) || o.EventID != "ev-1" || o.EventIDKind != domain.EventIDSource || o.SourceSeq == nil || *o.SourceSeq != 7 {
					t.Fatalf("%+v", o)
				}
				if *o.SpeedMps != 10 || *o.BearingDeg != 90 || o.Pos.Lat != 61.5 || !o.UsableForGeometry() || !o.HasFlag(domain.FlagAltitudeUnavailable) {
					t.Fatalf("%+v", o)
				}
			}},
		{"speed 500 keeps coordinates", `{"vehicle_id":"B1","timestamp":"2026-03-01T10:00:00Z","latitude":61.5,"longitude":69.25,"speed_kmh":500,"course":90}`,
			func(t *testing.T, p ParsedPoint) {
				o := p.Observation
				if !o.HasFlag(domain.FlagSpeedInvalid) || o.SpeedMps != nil || o.Pos == nil || !o.UsableForGeometry() || o.EventIDKind != domain.EventIDFingerprint {
					t.Fatalf("%+v", o)
				}
			}},
		{"NaN latitude", `{"vehicle_id":"B1","timestamp":"2026-03-01T10:00:00Z","latitude":"NaN","longitude":69.25,"speed_kmh":"20","course":null}`,
			func(t *testing.T, p ParsedPoint) {
				o := p.Observation
				if !o.HasFlag(domain.FlagCoordInvalid) || o.Pos != nil || o.SpeedMps == nil || o.BearingDeg != nil {
					t.Fatalf("%+v", o)
				}
			}},
		{"altitude without datum", `{"vehicle_id":"B1","timestamp":"2026-03-01T10:00:00Z","latitude":61.5,"longitude":69.25,"speed_kmh":20,"course":10,"altitude_m":-12.5}`,
			func(t *testing.T, p ParsedPoint) {
				o := p.Observation
				if o.AltitudeM == nil || !o.HasFlag(domain.FlagAltitudeNotEvaluated) || o.HasFlag(domain.FlagAltitudeUnavailable) || !o.UsableForGeometry() {
					t.Fatalf("%+v", o)
				}
			}},
		{"future timestamp", `{"vehicle_id":"B1","timestamp":"2026-03-01T10:06:01Z","latitude":61.5,"longitude":69.25,"speed_kmh":20,"course":10}`,
			func(t *testing.T, p ParsedPoint) {
				if !p.Observation.HasFlag(domain.FlagTimeFuture) || p.Observation.UsableForGeometry() {
					t.Fatalf("%+v", p.Observation)
				}
			}},
		{"within future tolerance", `{"vehicle_id":"B1","timestamp":"2026-03-01T10:06:00Z","latitude":61.5,"longitude":69.25,"speed_kmh":20,"course":10}`,
			func(t *testing.T, p ParsedPoint) {
				if p.Observation.HasFlag(domain.FlagTimeFuture) {
					t.Fatalf("%+v", p.Observation)
				}
			}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, err := ParsePointJSON([]byte(tc.payload), pointOpt(nil))
			if err != nil {
				t.Fatal(err)
			}
			tc.check(t, p)
		})
	}
}

// TestPointFingerprintCanonical проверяет, что fingerprint и дайджест не
// зависят от порядка полей, записи чисел и смещения пояса, но различают
// другое содержимое; явный event_id не входит в дайджест.
func TestPointFingerprintCanonical(t *testing.T) {
	a := `{"vehicle_id":"B1","timestamp":"2026-03-01T15:00:00+05:00","latitude":61.5,"longitude":69.25,"speed_kmh":36,"course":90}`
	b := `{ "course": "90.0", "speed_kmh": 36.00, "longitude": 69.250, "latitude": 61.50, "timestamp": "2026-03-01T10:00:00Z", "vehicle_id": "B1" }`
	c := `{"vehicle_id":"B1","timestamp":"2026-03-01T15:00:00+05:00","latitude":61.5,"longitude":69.26,"speed_kmh":36,"course":90}`
	pa, _ := ParsePointJSON([]byte(a), pointOpt(nil))
	pb, _ := ParsePointJSON([]byte(b), pointOpt(nil))
	pc, _ := ParsePointJSON([]byte(c), pointOpt(nil))
	if pa.Observation.EventID != pb.Observation.EventID || pa.PayloadSHA256 != pb.PayloadSHA256 {
		t.Fatalf("canonical forms differ: %s/%s vs %s/%s", pa.Observation.EventID, pa.PayloadSHA256, pb.Observation.EventID, pb.PayloadSHA256)
	}
	if pa.Observation.EventID == pc.Observation.EventID || pa.PayloadSHA256 == pc.PayloadSHA256 {
		t.Fatal("different points share fingerprint")
	}
	withID := strings.Replace(a, `"course":90`, `"course":90,"event_id":"x"`, 1)
	pi, _ := ParsePointJSON([]byte(withID), pointOpt(nil))
	if pi.PayloadSHA256 != pa.PayloadSHA256 || pi.Observation.EventID != "x" {
		t.Fatalf("event id changed digest: %+v", pi)
	}
}

// TestParsePointJSONErrors проверяет отказ на повреждённом JSON, пустом
// устройстве и неверном типе служебного поля.
func TestParsePointJSONErrors(t *testing.T) {
	for _, payload := range []string{`{"vehicle_id":`, `{"timestamp":"2026-03-01T10:00:00Z"}`, `{"vehicle_id":"B1","source_seq":"x"}`, `[]`} {
		if _, err := ParsePointJSON([]byte(payload), pointOpt(nil)); !errors.Is(err, ErrPointFormat) {
			t.Fatalf("%s: err %v", payload, err)
		}
	}
}

// TestParseCtrlRow проверяет строку CTRL-RZV без заголовка и с заголовком
// источника: время в поясе источника, тот же fingerprint, что у
// ParseCtrlCSV, неподтверждённый пояс без времени измерения и отказ на
// неполной строке.
func TestParseCtrlRow(t *testing.T) {
	row := `"BUS1",69.000400,61.000000,20,90,2026-01-01 10:00:07`
	p, err := ParseCtrlRow([]byte(row), pointOpt(time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	o := p.Observation
	if o.DeviceID != "BUS1" || !o.EventTime.Equal(time.Date(2026, 1, 1, 10, 0, 7, 0, time.UTC)) || o.Pos.Lon != 69.0004 || o.EventIDKind != domain.EventIDFingerprint {
		t.Fatalf("%+v", o)
	}
	file, err := ParseCtrlCSV(strings.NewReader("DeviceCode,Longitude,Latitude,Speed,Course,DeviceTime\n"+row+"\n"), CSVOptions{TenantID: "t", SourceID: "s", Location: time.UTC, Policy: domain.DefaultPolicy("p", 100)})
	if err != nil || file[0].EventID != o.EventID {
		t.Fatalf("fingerprint differs from file import: %v %s vs %s", err, file[0].EventID, o.EventID)
	}
	withHeader := "\"Speed\",\"DeviceCode\",\"Longitude\",\"Latitude\",\"Course\",\"DeviceTime\"\n20,\"BUS1\",69.000400,61.000000,90,2026-01-01 10:00:07"
	ph, err := ParseCtrlRow([]byte(withHeader), pointOpt(time.FixedZone("+05:00", 5*3600)))
	if err != nil || ph.Observation.EventID != o.EventID || !ph.Observation.EventTime.Equal(o.EventTime.Add(-5*time.Hour)) {
		t.Fatalf("header row: %+v %v", ph.Observation, err)
	}
	pn, _ := ParseCtrlRow([]byte(row), pointOpt(nil))
	if !pn.Observation.HasFlag(domain.FlagTimeUnconfirmedTZ) || !pn.Observation.EventTime.IsZero() {
		t.Fatalf("unconfirmed tz: %+v", pn.Observation)
	}
	for _, bad := range []string{"", "BUS1,69.0", "DeviceCode,Longitude,Latitude,Speed,Course,DeviceTime"} {
		if _, err := ParseCtrlRow([]byte(bad), pointOpt(time.UTC)); !errors.Is(err, ErrPointFormat) {
			t.Fatalf("%q: err %v", bad, err)
		}
	}
}
