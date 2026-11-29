//go:build integration

package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// TestZoneStoreIntegration проверяет зоны помех в PostgreSQL: сохранение
// центра точкой PostGIS, порядок по времени создания, отказ повтору
// идентификатора, снятие с автором (строка остаётся, зона не
// возвращается) и разделение арендаторов.
func TestZoneStoreIntegration(t *testing.T) {
	ctx := context.Background()
	st, pool := newTestStore(t)
	at := time.Date(2026, 11, 28, 5, 0, 0, 0, time.UTC)
	z1 := domain.InterferenceZone{ID: "zone-b", TenantID: "t1", Center: domain.LatLon{Lat: 61.0012345, Lon: 69.0123456}, RadiusM: 700,
		From: at, To: at.Add(2 * time.Hour), Reason: "глушение", CreatedBy: "disp-1", CreatedAt: at}
	z2 := z1
	z2.ID, z2.CreatedAt, z2.From, z2.To = "zone-a", at.Add(time.Minute), time.Time{}, time.Time{}
	other := z1
	other.TenantID = "t2"
	for _, z := range []domain.InterferenceZone{z1, z2, other} {
		if err := st.AddZone(ctx, z); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.AddZone(ctx, z1); !errors.Is(err, ErrDuplicateZone) {
		t.Fatalf("duplicate: %v", err)
	}
	got, err := st.Zones(ctx, "t1")
	if err != nil || len(got) != 2 || got[0].ID != "zone-b" || got[1].ID != "zone-a" {
		t.Fatalf("zones = %+v %v", got, err)
	}
	if got[0].Center != z1.Center || !got[0].From.Equal(z1.From) || !got[0].To.Equal(z1.To) || got[0].Reason != "глушение" || !got[1].From.IsZero() {
		t.Fatalf("zone round trip = %+v", got[0])
	}
	if z, ok, err := st.RemoveZone(ctx, "t1", "zone-b", "disp-2", at.Add(time.Hour)); err != nil || !ok || z.ID != "zone-b" {
		t.Fatalf("remove: %+v %t %v", z, ok, err)
	}
	if _, ok, _ := st.RemoveZone(ctx, "t1", "zone-b", "disp-2", at); ok {
		t.Fatal("second remove succeeded")
	}
	if got, _ := st.Zones(ctx, "t1"); len(got) != 1 {
		t.Fatalf("after remove: %+v", got)
	}
	if n := count(t, pool, "SELECT count(*) FROM interference_zones WHERE removed_by = 'disp-2'"); n != 1 {
		t.Fatalf("removed rows = %d", n)
	}
	if got, _ := st.Zones(ctx, "t2"); len(got) != 1 {
		t.Fatalf("tenant t2 zones = %+v", got)
	}
}

// TestAuditLogIntegration проверяет журнал аудита в PostgreSQL: номера по
// возрастанию, отбор по арендатору, действию, рейсу, времени, номеру и
// пределу, полный круговой путь записи и запрет изменения строк.
func TestAuditLogIntegration(t *testing.T) {
	ctx := context.Background()
	st, pool := newTestStore(t)
	at := time.Date(2026, 11, 28, 5, 0, 0, 0, time.UTC)
	from, to := at.Add(-time.Hour), at
	recs := []ports.AuditRecord{
		{TenantID: "t1", At: at, Actor: "disp-1", Role: "dispatcher", Action: ports.AuditDecisionSet, TripID: "T1", Result: "PASS", Reason: "авария", Revision: 3},
		{TenantID: "t2", At: at, Actor: "x", Role: "dispatcher", Action: ports.AuditDecisionSet, TripID: "T1"},
		{TenantID: "t1", At: at.Add(time.Hour), Actor: "eng-1", Role: "engineer", Action: ports.AuditRecomputeRange, From: &from, To: &to, Revised: []string{"T1", "T2"}},
	}
	var seqs []int64
	for _, r := range recs {
		saved, err := st.AppendAudit(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		seqs = append(seqs, saved.Seq)
	}
	if !(seqs[0] < seqs[1] && seqs[1] < seqs[2]) {
		t.Fatalf("seqs = %v", seqs)
	}
	all, err := st.Audit(ctx, "t1", ports.AuditQuery{})
	if err != nil || len(all) != 2 || all[0].Reason != "авария" || all[0].Revision != 3 || all[1].Revised[1] != "T2" || !all[1].From.Equal(from) {
		t.Fatalf("t1 = %+v %v", all, err)
	}
	cases := []struct {
		q    ports.AuditQuery
		want int
	}{
		{ports.AuditQuery{Action: ports.AuditRecomputeRange}, 1},
		{ports.AuditQuery{TripID: "T1"}, 1},
		{ports.AuditQuery{From: at.Add(time.Minute)}, 1},
		{ports.AuditQuery{To: at}, 1},
		{ports.AuditQuery{AfterSeq: seqs[0]}, 1},
		{ports.AuditQuery{Limit: 1}, 1},
	}
	for _, c := range cases {
		if got, err := st.Audit(ctx, "t1", c.q); err != nil || len(got) != c.want {
			t.Errorf("query %+v: %d records (%v), want %d", c.q, len(got), err, c.want)
		}
	}
	if _, err := pool.Exec(ctx, "UPDATE audit_log SET actor = 'mallory'"); err == nil {
		t.Fatal("audit_log row was updated")
	}
	if _, err := st.AppendAudit(ctx, ports.AuditRecord{TenantID: "t1", Action: "x", At: at}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("no actor: %v", err)
	}
}

// TestBeaconVisitsIntegration проверяет посещения маяков в PostgreSQL:
// повтор ключа не вставляется, диапазон по времени включает границы,
// порядок по времени и маяку, номер сохранения IngestOffset (id строки)
// растёт в порядке записи.
func TestBeaconVisitsIntegration(t *testing.T) {
	ctx := context.Background()
	st, _ := newTestStore(t)
	at := time.Date(2026, 11, 28, 5, 0, 0, 0, time.UTC)
	v := domain.StopBeaconVisit{TenantID: "t1", SourceID: "ble", DeviceID: "D1", BeaconID: "B2", StopID: "S2", EventTime: at.Add(time.Minute), ReceivedAt: at.Add(2 * time.Minute)}
	if fresh, err := st.AddVisit(ctx, v); err != nil || !fresh {
		t.Fatalf("first: %t %v", fresh, err)
	}
	if fresh, err := st.AddVisit(ctx, v); err != nil || fresh {
		t.Fatalf("duplicate: %t %v", fresh, err)
	}
	w := v
	w.BeaconID, w.EventTime = "B1", at
	if _, err := st.AddVisit(ctx, w); err != nil {
		t.Fatal(err)
	}
	got, err := st.Visits(ctx, "t1", "D1", at, at.Add(time.Minute))
	if err != nil || len(got) != 2 || got[0].BeaconID != "B1" || got[1].StopID != "S2" || !got[1].ReceivedAt.Equal(v.ReceivedAt) {
		t.Fatalf("visits = %+v %v", got, err)
	}
	if got[1].IngestOffset <= 0 || got[0].IngestOffset <= got[1].IngestOffset {
		t.Fatalf("ingest offsets follow the write order: %d %d", got[0].IngestOffset, got[1].IngestOffset)
	}
	if got, _ := st.Visits(ctx, "t2", "D1", at, at.Add(time.Hour)); len(got) != 0 {
		t.Fatalf("tenant t2 = %+v", got)
	}
}

// TestManualDecisionRevisionIntegration проверяет ручное решение в цепочке
// ревизий PostgreSQL: столбцы manual_result, auto_result и decided_by
// заполняются, решение возвращается из payload, ревизия с итогом, не
// совпадающим с решением, отклоняется до базы и ограничением схемы.
func TestManualDecisionRevisionIntegration(t *testing.T) {
	ctx := context.Background()
	st, pool := newTestStore(t)
	at := time.Date(2026, 11, 28, 5, 0, 0, 0, time.UTC)
	base := domain.Verdict{TripID: "T1", TenantID: "t1", Lifecycle: domain.LifecycleFinished, Status: domain.StatusFinal, Result: domain.TriFail, ReasonCodes: []string{"OFF_ROUTE"}, EvaluatedAt: at}
	if _, err := st.Commit(ctx, base, 0); err != nil {
		t.Fatal(err)
	}
	m := domain.ManualDecision{TripID: "T1", TenantID: "t1", Result: domain.TriPass, Reason: "объезд согласован", DecidedBy: "disp-1", DecidedAt: at}
	manual := base
	manual.Result, manual.AutoResult, manual.Manual = domain.TriPass, domain.TriFail, &m
	manual.ReasonCodes = []string{"OFF_ROUTE", domain.ReasonManualCredit}
	if _, err := st.Commit(ctx, manual, 1); err != nil {
		t.Fatal(err)
	}
	latest, ok, err := st.Latest(ctx, "t1", "T1")
	if err != nil || !ok || latest.Manual == nil || latest.Manual.DecidedBy != "disp-1" || latest.AutoResult != domain.TriFail || latest.Result != domain.TriPass {
		t.Fatalf("latest = %+v %v", latest, err)
	}
	var mr, ar, by string
	if err := pool.QueryRow(ctx, "SELECT manual_result, auto_result, decided_by FROM verdict_revisions WHERE tenant_id = 't1' AND trip_id = 'T1' AND revision = 2").Scan(&mr, &ar, &by); err != nil || mr != "PASS" || ar != "FAIL" || by != "disp-1" {
		t.Fatalf("columns = %s %s %s %v", mr, ar, by, err)
	}
	bad := manual
	bad.Result = domain.TriFail
	if _, err := st.Commit(ctx, bad, 2); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("mismatched manual result: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO verdict_revisions (tenant_id, trip_id, revision, supersedes, lifecycle, status, result, input_revision, evaluated_at, payload, manual_result, auto_result, decided_by)
		VALUES ('t1', 'T1', 3, 2, 'FINISHED', 'FINAL', 'FAIL', 0, now(), '{}', 'PASS', 'FAIL', 'x')`); err == nil {
		t.Fatal("schema accepted a result that differs from the manual decision")
	}
}

// TestObservationAlternativeFieldsIntegration проверяет, что вид источника
// координаты и пробег по одометру сохраняются и читаются, а точка без них
// читается с пустым видом и без пробега.
func TestObservationAlternativeFieldsIntegration(t *testing.T) {
	ctx := context.Background()
	st, _ := newTestStore(t)
	at := time.Date(2026, 11, 28, 5, 0, 0, 0, time.UTC)
	odo, acc := 123456.5, 25.0
	dr := domain.Observation{TenantID: "t1", SourceID: "s", DeviceID: "D1", EventID: "e1", EventIDKind: domain.EventIDSource, EventTime: at, ReceivedAt: at,
		Pos: &domain.LatLon{Lat: 61, Lon: 69}, SourceKind: domain.SourceKindDeadReckoning, AccuracyM: &acc, OdometerM: &odo}
	gnss := dr
	gnss.EventID, gnss.EventTime, gnss.SourceKind, gnss.OdometerM, gnss.AccuracyM = "e2", at.Add(time.Second), "", nil, nil
	if err := st.Append(ctx, []domain.Observation{dr, gnss}); err != nil {
		t.Fatal(err)
	}
	got, err := st.Range(ctx, "t1", "D1", at, at.Add(time.Minute))
	if err != nil || len(got) != 2 {
		t.Fatalf("range = %+v %v", got, err)
	}
	if got[0].SourceKind != domain.SourceKindDeadReckoning || got[0].OdometerM == nil || *got[0].OdometerM != odo || *got[0].AccuracyM != acc {
		t.Fatalf("dead reckoning point = %+v", got[0])
	}
	if got[1].SourceKind != "" || got[1].OdometerM != nil {
		t.Fatalf("gnss point = %+v", got[1])
	}
}

// TestZoneKindAndAuditOrderIntegration проверяет вид зоны в PostgreSQL
// (пустой вид сохраняется как помехи, групповая подмена возвращается со
// снятием, неизвестный вид отклоняется), журнал аудита от новых записей с
// продолжением по номеру и отбором по зоне, и запись отказа с NUL в пути:
// управляющий символ заменяется, запись не теряется.
func TestZoneKindAndAuditOrderIntegration(t *testing.T) {
	ctx := context.Background()
	st, _ := newTestStore(t)
	at := time.Date(2026, 11, 28, 5, 0, 0, 0, time.UTC)
	plain := domain.InterferenceZone{ID: "zone-plain", TenantID: "t1", Center: domain.LatLon{Lat: 61, Lon: 69}, RadiusM: 300, From: at, To: at.Add(time.Hour), Reason: "глушение\nу аэропорта", CreatedBy: "disp-1", CreatedAt: at}
	spoof := plain
	spoof.ID, spoof.Kind, spoof.CreatedAt = "zone-spoof", domain.ZoneKindGroupSpoof, at.Add(time.Minute)
	for _, z := range []domain.InterferenceZone{plain, spoof} {
		if err := st.AddZone(ctx, z); err != nil {
			t.Fatal(err)
		}
	}
	bad := plain
	bad.ID, bad.Kind = "zone-bad", "spoof"
	if err := st.AddZone(ctx, bad); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("unknown kind: %v", err)
	}
	got, err := st.Zones(ctx, "t1")
	if err != nil || len(got) != 2 || got[0].Kind != domain.ZoneKindInterference || got[1].Kind != domain.ZoneKindGroupSpoof || got[0].Reason != plain.Reason {
		t.Fatalf("zones = %+v %v", got, err)
	}
	if z, ok, err := st.RemoveZone(ctx, "t1", "zone-spoof", "disp-1", at.Add(2*time.Minute)); err != nil || !ok || z.Kind != domain.ZoneKindGroupSpoof {
		t.Fatalf("removed zone kind: %+v %t %v", z, ok, err)
	}
	for i, rec := range []ports.AuditRecord{
		{TenantID: "t1", At: at, Actor: "disp-1", Role: "dispatcher", Action: ports.AuditZoneAdd, ZoneID: "zone-plain"},
		{TenantID: "t1", At: at.Add(time.Minute), Actor: "disp-1", Role: "dispatcher", Action: ports.AuditZoneAdd, ZoneID: "zone-spoof"},
		{TenantID: "t1", At: at.Add(2 * time.Minute), Actor: "mgr-1", Role: "manager", Action: ports.AuditAccessDenied, Detail: "POST /api/v1/trips/\x00/decision: role manager lacks permission decide"},
	} {
		saved, err := st.AppendAudit(ctx, rec)
		if err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
		if i == 2 && saved.Detail != "POST /api/v1/trips/�/decision: role manager lacks permission decide" {
			t.Fatalf("NUL not replaced: %q", saved.Detail)
		}
	}
	newest, err := st.Audit(ctx, "t1", ports.AuditQuery{Newest: true, Limit: 2})
	if err != nil || len(newest) != 2 || newest[0].Action != ports.AuditAccessDenied || newest[0].Seq <= newest[1].Seq {
		t.Fatalf("newest first = %+v %v", newest, err)
	}
	older, err := st.Audit(ctx, "t1", ports.AuditQuery{Newest: true, BeforeSeq: newest[1].Seq})
	if err != nil || len(older) != 1 || older[0].ZoneID != "zone-plain" {
		t.Fatalf("page before %d = %+v %v", newest[1].Seq, older, err)
	}
	byZone, err := st.Audit(ctx, "t1", ports.AuditQuery{ZoneID: "zone-spoof"})
	if err != nil || len(byZone) != 1 || byZone[0].Action != ports.AuditZoneAdd {
		t.Fatalf("by zone = %+v %v", byZone, err)
	}
}
