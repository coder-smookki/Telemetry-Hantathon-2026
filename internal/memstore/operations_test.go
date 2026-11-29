package memstore

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// TestAuditLog проверяет журнал аудита: номера без пропусков, отбор по
// арендатору, действию, рейсу, времени и номеру, предел, копии без общих
// указателей и отказ записи без ключевых полей.
func TestAuditLog(t *testing.T) {
	ctx := context.Background()
	a := NewAudit()
	from := t0
	for i, rec := range []ports.AuditRecord{
		{TenantID: "t1", Actor: "d", Action: ports.AuditDecisionSet, TripID: "T1", At: t0},
		{TenantID: "t2", Actor: "d", Action: ports.AuditDecisionSet, TripID: "T1", At: t0},
		{TenantID: "t1", Actor: "e", Action: ports.AuditRecomputeRange, From: &from, Revised: []string{"T1"}, At: t0.Add(time.Hour)},
		{TenantID: "t1", Actor: "d", Action: ports.AuditZoneAdd, ZoneID: "z", At: t0.Add(2 * time.Hour)},
	} {
		got, err := a.AppendAudit(ctx, rec)
		if err != nil || got.Seq != int64(i+1) {
			t.Fatalf("append %d: seq %d err %v", i, got.Seq, err)
		}
	}
	all, _ := a.Audit(ctx, "t1", ports.AuditQuery{})
	if len(all) != 3 || all[0].Seq != 1 || all[2].Seq != 4 {
		t.Fatalf("t1 records = %+v", all)
	}
	all[1].Revised[0], *all[1].From = "X", t0.Add(time.Minute)
	again, _ := a.Audit(ctx, "t1", ports.AuditQuery{Action: ports.AuditRecomputeRange})
	if len(again) != 1 || again[0].Revised[0] != "T1" || !again[0].From.Equal(t0) {
		t.Fatalf("stored record changed through a copy: %+v", again)
	}
	cases := []struct {
		q    ports.AuditQuery
		want int
	}{
		{ports.AuditQuery{TripID: "T1"}, 1},
		{ports.AuditQuery{From: t0.Add(30 * time.Minute)}, 2},
		{ports.AuditQuery{To: t0.Add(30 * time.Minute)}, 1},
		{ports.AuditQuery{AfterSeq: 1}, 2},
		{ports.AuditQuery{Limit: 2}, 2},
		{ports.AuditQuery{ZoneID: "z"}, 1},
		{ports.AuditQuery{BeforeSeq: 4}, 2},
	}
	for _, c := range cases {
		if got, _ := a.Audit(ctx, "t1", c.q); len(got) != c.want {
			t.Errorf("query %+v: %d records, want %d", c.q, len(got), c.want)
		}
	}
	newest, _ := a.Audit(ctx, "t1", ports.AuditQuery{Newest: true, Limit: 2})
	if len(newest) != 2 || newest[0].Seq != 4 || newest[1].Seq != 3 {
		t.Fatalf("newest first = %+v", newest)
	}
	older, _ := a.Audit(ctx, "t1", ports.AuditQuery{Newest: true, BeforeSeq: newest[1].Seq})
	if len(older) != 1 || older[0].Seq != 1 {
		t.Fatalf("page before %d = %+v", newest[1].Seq, older)
	}
	if _, err := a.AppendAudit(ctx, ports.AuditRecord{TenantID: "t1", Action: "x"}); !errors.Is(err, ErrEmptyKey) {
		t.Fatalf("no actor: err = %v", err)
	}
}

// TestZoneStore проверяет зоны помех: порядок по времени создания, отбор по
// арендатору, отказ повтору идентификатора, снятие (зона не возвращается,
// повторное снятие - false).
func TestZoneStore(t *testing.T) {
	ctx := context.Background()
	s := NewZones()
	z1 := domain.InterferenceZone{ID: "b", TenantID: "t1", RadiusM: 100, CreatedAt: t0}
	z0 := domain.InterferenceZone{ID: "a", TenantID: "t1", RadiusM: 100, CreatedAt: t0.Add(time.Minute)}
	other := domain.InterferenceZone{ID: "a", TenantID: "t2", RadiusM: 100, CreatedAt: t0}
	for _, z := range []domain.InterferenceZone{z0, z1, other} {
		if err := s.AddZone(ctx, z); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.AddZone(ctx, z0); !errors.Is(err, ErrDuplicateZone) {
		t.Fatalf("duplicate: %v", err)
	}
	got, _ := s.Zones(ctx, "t1")
	if len(got) != 2 || got[0].ID != "b" || got[1].ID != "a" {
		t.Fatalf("zones = %+v", got)
	}
	if z, ok, err := s.RemoveZone(ctx, "t1", "a", "disp", t0); err != nil || !ok || z.ID != "a" {
		t.Fatalf("remove: %+v %t %v", z, ok, err)
	}
	if _, ok, _ := s.RemoveZone(ctx, "t1", "a", "disp", t0); ok {
		t.Fatal("second remove succeeded")
	}
	if err := s.AddZone(ctx, z0); !errors.Is(err, ErrDuplicateZone) {
		t.Fatalf("removed id reused: %v", err)
	}
	got, _ = s.Zones(ctx, "t1")
	other2, _ := s.Zones(ctx, "t2")
	if len(got) != 1 || len(other2) != 1 {
		t.Fatalf("after remove: %d, %d", len(got), len(other2))
	}
}

// TestBeaconStore проверяет посещения маяков: повтор ключа не сохраняется,
// диапазон по времени включает границы, порядок по времени и маяку,
// арендаторы и устройства разделены, номер сохранения IngestOffset растёт в
// порядке записи, а не времени посещения (решение заказчика 2).
func TestBeaconStore(t *testing.T) {
	ctx := context.Background()
	s := NewBeacons()
	v := domain.StopBeaconVisit{TenantID: "t1", SourceID: "s", DeviceID: "D1", BeaconID: "B2", EventTime: t0.Add(time.Minute)}
	if fresh, err := s.AddVisit(ctx, v); !fresh || err != nil {
		t.Fatalf("first: %t %v", fresh, err)
	}
	if fresh, _ := s.AddVisit(ctx, v); fresh {
		t.Fatal("duplicate stored")
	}
	w := v
	w.BeaconID, w.EventTime = "B1", t0
	other := v
	other.TenantID = "t2"
	for _, x := range []domain.StopBeaconVisit{w, other} {
		if _, err := s.AddVisit(ctx, x); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := s.Visits(ctx, "t1", "D1", t0, t0.Add(time.Minute))
	if len(got) != 2 || got[0].BeaconID != "B1" || got[1].BeaconID != "B2" {
		t.Fatalf("visits = %+v", got)
	}
	if got[1].IngestOffset != 1 || got[0].IngestOffset != 2 {
		t.Fatalf("offsets follow the write order: %d %d", got[0].IngestOffset, got[1].IngestOffset)
	}
	if got, _ := s.Visits(ctx, "t1", "D1", t0.Add(time.Second), t0.Add(2*time.Minute)); len(got) != 1 {
		t.Fatalf("range = %+v", got)
	}
	if _, err := s.AddVisit(ctx, domain.StopBeaconVisit{TenantID: "t1"}); !errors.Is(err, ErrEmptyKey) {
		t.Fatalf("empty key: %v", err)
	}
}

// TestBeaconInsertCost проверяет, что вставка посещений маяков одного
// устройства не пересортировывает список: 40 000 посещений в порядке
// времени и 10 000 вперемешку вставляются за доли секунды процессорного
// времени (с детектором гонок предел в десять раз больше), порядок и
// выборка интервала сохраняются.
func TestBeaconInsertCost(t *testing.T) {
	ctx := context.Background()
	limit := time.Second
	if raceDetector {
		limit *= 10
	}
	for _, shuffled := range []bool{false, true} {
		s := NewBeacons()
		n := 40_000
		if shuffled {
			n = 10_000
		}
		started := processCPU()
		for i := 0; i < n; i++ {
			k := i
			if shuffled {
				k = (i * 7919) % n
			}
			v := domain.StopBeaconVisit{TenantID: "t1", SourceID: "ble", DeviceID: "D1", BeaconID: fmt.Sprintf("B%d", k%7), EventTime: t0.Add(time.Duration(k) * time.Millisecond)}
			if _, err := s.AddVisit(ctx, v); err != nil {
				t.Fatal(err)
			}
		}
		if took := processCPU() - started; took > limit {
			t.Fatalf("shuffled=%v: %d inserts took %s, limit %s", shuffled, n, took, limit)
		}
		got, _ := s.Visits(ctx, "t1", "D1", t0.Add(100*time.Millisecond), t0.Add(199*time.Millisecond))
		if len(got) != 100 || !got[0].EventTime.Equal(t0.Add(100*time.Millisecond)) || !got[99].EventTime.Equal(t0.Add(199*time.Millisecond)) {
			t.Fatalf("shuffled=%v: range has %d visits", shuffled, len(got))
		}
	}
}

// TestCloneObservationOdometer проверяет, что копия наблюдения не разделяет
// пробег по одометру и вид источника сохраняется.
func TestCloneObservationOdometer(t *testing.T) {
	odo := 1234.5
	o := domain.Observation{EventID: "e", OdometerM: &odo, SourceKind: domain.SourceKindDeadReckoning}
	c := CloneObservation(o)
	*c.OdometerM = 1
	if *o.OdometerM != 1234.5 || c.SourceKind != domain.SourceKindDeadReckoning {
		t.Fatalf("odometer shared or kind lost: %v %s", *o.OdometerM, c.SourceKind)
	}
}
