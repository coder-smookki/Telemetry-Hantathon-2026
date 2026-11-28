package telemetry

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

const basePoint = `{"vehicle_id":"B1","timestamp":"2026-03-01T15:00:00+05:00","latitude":61.5,"longitude":69.25,"speed_kmh":36,"course":90`

// TestPointJSONAlternativeFields проверяет разбор вида источника,
// заявленной точности и показаний одометра точки.
func TestPointJSONAlternativeFields(t *testing.T) {
	p, err := ParsePointJSON([]byte(basePoint+`,"source_kind":"dead_reckoning","accuracy_m":"25.5","odometer_m":123456.7}`), pointOpt(nil))
	if err != nil {
		t.Fatal(err)
	}
	o := p.Observation
	if o.SourceKind != domain.SourceKindDeadReckoning || !o.AlternativePosition() || o.AccuracyM == nil || *o.AccuracyM != 25.5 || o.OdometerM == nil || *o.OdometerM != 123456.7 {
		t.Fatalf("%+v", o)
	}
	if o.HasFlag(domain.FlagAccuracyInvalid) || o.HasFlag(domain.FlagOdometerInvalid) || !o.UsableForGeometry() {
		t.Fatalf("flags %v", o.Flags)
	}
	w, err := ParsePointJSON([]byte(basePoint+`,"source_kind":"wifi","accuracy_m":40}`), pointOpt(nil))
	if err != nil || w.Observation.PositionKind() != domain.SourceKindWiFi {
		t.Fatalf("wifi: %v %+v", err, w.Observation)
	}
	g, err := ParsePointJSON([]byte(basePoint+`,"source_kind":"gnss","accuracy_m":4}`), pointOpt(nil))
	if err != nil || g.Observation.SourceKind != "" || g.Observation.AlternativePosition() || *g.Observation.AccuracyM != 4 {
		t.Fatalf("gnss: %v %+v", err, g.Observation)
	}
}

// TestPointJSONInvalidAlternativeValues проверяет, что отрицательная или
// нечисловая точность и пробег не сохраняются и получают признаки, а
// неизвестный вид источника не принимается.
func TestPointJSONInvalidAlternativeValues(t *testing.T) {
	p, err := ParsePointJSON([]byte(basePoint+`,"accuracy_m":-3,"odometer_m":"много"}`), pointOpt(nil))
	if err != nil {
		t.Fatal(err)
	}
	o := p.Observation
	if o.AccuracyM != nil || o.OdometerM != nil || !o.HasFlag(domain.FlagAccuracyInvalid) || !o.HasFlag(domain.FlagOdometerInvalid) || !o.UsableForGeometry() {
		t.Fatalf("%+v", o)
	}
	for _, kind := range []string{`"glonass"`, `"GNSS"`, `5`} {
		if _, err := ParsePointJSON([]byte(basePoint+`,"source_kind":`+kind+`}`), pointOpt(nil)); !errors.Is(err, ErrPointFormat) {
			t.Fatalf("source_kind %s: err %v", kind, err)
		}
	}
}

// TestPointJSONCanonicalKeepsOldDigest проверяет, что точка без новых полей
// сохраняет прежние SHA-256 и fingerprint, явный gnss равен отсутствию поля,
// а другая точность, пробег или вид источника - другое содержимое
// (конфликт, а не повтор).
func TestPointJSONCanonicalKeepsOldDigest(t *testing.T) {
	plain, _ := ParsePointJSON([]byte(basePoint+`}`), pointOpt(nil))
	old := strings.Join([]string{"B1", "2026-03-01T10:00:00Z", "61.5", "69.25", "36", "90", "", ""}, "\x1f")
	digest := sha256.Sum256([]byte(old))
	fp := sha256.Sum256([]byte(strings.Join([]string{"t", "s", old}, "\x1f")))
	if plain.PayloadSHA256 != hex.EncodeToString(digest[:]) || plain.Observation.EventID != "fp:"+hex.EncodeToString(fp[:16]) {
		t.Fatalf("digest of a point without new fields changed: %s %s", plain.PayloadSHA256, plain.Observation.EventID)
	}
	gnss, _ := ParsePointJSON([]byte(basePoint+`,"source_kind":"gnss"}`), pointOpt(nil))
	if gnss.PayloadSHA256 != plain.PayloadSHA256 || gnss.Observation.EventID != plain.Observation.EventID {
		t.Fatal("explicit gnss differs from the default")
	}
	seen := map[string]string{plain.PayloadSHA256: "plain"}
	for _, extra := range []string{`,"accuracy_m":5}`, `,"accuracy_m":6}`, `,"odometer_m":5}`, `,"source_kind":"wifi"}`, `,"source_kind":"dead_reckoning"}`} {
		p, err := ParsePointJSON([]byte(basePoint+extra), pointOpt(nil))
		if err != nil {
			t.Fatal(err)
		}
		if prev, dup := seen[p.PayloadSHA256]; dup {
			t.Fatalf("%s has the same digest as %s", extra, prev)
		}
		seen[p.PayloadSHA256] = extra
	}
}

// TestParseBeaconJSON проверяет разбор посещения по маяку: момент в UTC,
// устойчивый идентификатор при другой записи того же момента, отказ без
// времени, с будущей меткой и с неверными идентификаторами.
func TestParseBeaconJSON(t *testing.T) {
	a, err := ParseBeaconJSON([]byte(`{"device_id":"B1","beacon_id":"BLE-7","event_time":"2026-03-01T15:04:00+05:00"}`), pointOpt(nil))
	if err != nil {
		t.Fatal(err)
	}
	v := a.Visit
	if v.DeviceID != "B1" || v.BeaconID != "BLE-7" || v.StopID != "" || !v.EventTime.Equal(time.Date(2026, 3, 1, 10, 4, 0, 0, time.UTC)) || v.TenantID != "t" || v.SourceID != "s" || !v.ReceivedAt.Equal(recvAt) {
		t.Fatalf("%+v", v)
	}
	b, _ := ParseBeaconJSON([]byte(`{ "event_time": "2026-03-01T10:04:00Z", "beacon_id": "BLE-7", "device_id": "B1" }`), pointOpt(nil))
	if a.EventID != b.EventID || !strings.HasPrefix(a.EventID, "bv:") {
		t.Fatalf("ids differ: %s vs %s", a.EventID, b.EventID)
	}
	c, _ := ParseBeaconJSON([]byte(`{"device_id":"B1","beacon_id":"BLE-8","event_time":"2026-03-01T10:04:00Z"}`), pointOpt(nil))
	if c.EventID == a.EventID {
		t.Fatal("different beacons share an id")
	}
	for _, payload := range []string{
		`{"device_id":"B1","beacon_id":"BLE-7"}`,
		`{"device_id":"B1","beacon_id":"BLE-7","event_time":"2026-03-01 10:04:00"}`,
		`{"device_id":"B1","beacon_id":"BLE-7","event_time":"2026-03-01T10:07:00Z"}`,
		`{"device_id":"","beacon_id":"BLE-7","event_time":"2026-03-01T10:04:00Z"}`,
		`{"device_id":"B1","beacon_id":"BLE\u0000","event_time":"2026-03-01T10:04:00Z"}`,
		`{"device_id":"B1","beacon_id":"` + strings.Repeat("x", MaxIdentBytes+1) + `","event_time":"2026-03-01T10:04:00Z"}`,
		`[]`,
	} {
		if _, err := ParseBeaconJSON([]byte(payload), pointOpt(nil)); !errors.Is(err, ErrPointFormat) {
			t.Fatalf("%s: err %v", payload, err)
		}
	}
}

// TestKinematicsPerSourceKind проверяет, что точки разных источников
// фильтруются отдельно: спутниковый отлёт на 3 км среди точек счисления
// пути на трассе помечается выбросом, а точки счисления пути - нет.
func TestKinematicsPerSourceKind(t *testing.T) {
	proj := geo.NewLocalProjection(domain.LatLon{Lat: 61, Lon: 69})
	t0 := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	var obs []domain.Observation
	for i := 0; i < 40; i++ {
		at := t0.Add(time.Duration(10*i) * time.Second)
		dr := proj.Inverse(float64(100*i), 0)
		obs = append(obs, domain.Observation{EventID: fmt.Sprintf("dr%02d", i), EventTime: at, Pos: &dr, SourceKind: domain.SourceKindDeadReckoning})
		y := 0.0
		if i >= 18 && i <= 20 {
			y = 3000
		}
		g := proj.Inverse(float64(100*i), y)
		obs = append(obs, domain.Observation{EventID: fmt.Sprintf("gn%02d", i), EventTime: at.Add(5 * time.Second), Pos: &g})
	}
	SortByEventTime(obs)
	n := FlagKinematics(obs, 150, 120)
	for _, o := range obs {
		spike := o.HasFlag(domain.FlagPositionSpike)
		far := strings.HasPrefix(o.EventID, "gn") && o.EventID >= "gn18" && o.EventID <= "gn20"
		if spike != far {
			t.Fatalf("%s spike=%v far=%v", o.EventID, spike, far)
		}
	}
	if n != 3 {
		t.Fatalf("flagged %d", n)
	}
}
