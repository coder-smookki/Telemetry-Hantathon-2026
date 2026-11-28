package domain

import (
	"testing"
	"time"
)

// TestZoneActiveAt проверяет интервал действия зоны помех: границы
// включительно, нулевая граница не ограничивает интервал.
func TestZoneActiveAt(t *testing.T) {
	from := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	z := InterferenceZone{From: from, To: to}
	for at, want := range map[time.Time]bool{from: true, to: true, from.Add(-time.Second): false, to.Add(time.Second): false} {
		if z.ActiveAt(at) != want {
			t.Fatalf("%v: want %v", at, want)
		}
	}
	open := InterferenceZone{From: from}
	if !open.ActiveAt(to.Add(24*time.Hour)) || open.ActiveAt(from.Add(-time.Second)) || !(InterferenceZone{}).ActiveAt(from) {
		t.Fatal("open bounds")
	}
}

// TestZoneKindReason проверяет код причины зоны по её виду: групповая
// подмена - GNSS_GROUP_SPOOF, остальные (в том числе пустой вид и текст
// причины, совпадающий с кодом) - GNSS_INTERFERENCE; неизвестный вид
// недопустим.
func TestZoneKindReason(t *testing.T) {
	if (InterferenceZone{Kind: ZoneKindGroupSpoof}).ReasonCode() != ReasonGNSSGroupSpoof {
		t.Fatal("group spoof kind")
	}
	for _, z := range []InterferenceZone{{}, {Kind: ZoneKindInterference}, {Reason: ReasonGNSSGroupSpoof}} {
		if z.ReasonCode() != ReasonGNSSInterference {
			t.Fatalf("zone %+v: %s", z, z.ReasonCode())
		}
	}
	if !ValidZoneKind("") || !ValidZoneKind(ZoneKindGroupSpoof) || ValidZoneKind("spoof") {
		t.Fatal("kind validation")
	}
}

// TestObservationSourceAndTime проверяет вид источника координаты по
// умолчанию, признак альтернативного источника, доверие ко времени и
// исключение кинематического выброса из доказательств положения.
func TestObservationSourceAndTime(t *testing.T) {
	p := LatLon{Lat: 61, Lon: 69}
	o := Observation{EventTime: time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC), Pos: &p}
	if o.PositionKind() != SourceKindGNSS || o.AlternativePosition() || !o.TimeTrusted() || !o.UsableForGeometry() {
		t.Fatalf("gnss %+v", o)
	}
	o.SourceKind = SourceKindDeadReckoning
	if !o.AlternativePosition() || o.PositionKind() != SourceKindDeadReckoning {
		t.Fatal("dead reckoning")
	}
	o.AddFlag(FlagPositionSpike)
	if o.UsableForGeometry() {
		t.Fatal("spike flag keeps the point usable")
	}
	for _, f := range []QualityFlag{FlagTimeInvalid, FlagTimeUnconfirmedTZ, FlagTimeFuture} {
		x := Observation{EventTime: o.EventTime, Flags: []QualityFlag{f}}
		if x.TimeTrusted() {
			t.Fatalf("%s trusted", f)
		}
	}
	if (Observation{}).TimeTrusted() {
		t.Fatal("zero time trusted")
	}
}
