package memstore

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// TestRevisionChainProduct19 проверяет хеш-цепочку ревизий (бэклог 22,
// сценарий product-19): Commit ставит CommittedAt по часам хранилища,
// PrevSHA256 - хеш предыдущей ревизии, ContentSHA256 - domain.RevisionDigest;
// цепочка проходит VerifyChain, хеш переживает JSON, а изменение любого
// байта содержания ревизии обнаруживается на её номере.
func TestRevisionChainProduct19(t *testing.T) {
	ctx := context.Background()
	at := t0.Add(time.Hour)
	s := NewRevisionsClock(func() time.Time { return at })
	v := domain.Verdict{TripID: "T1", TenantID: "t", Status: domain.StatusProvisional, Result: domain.TriUnknown, InputMaxOffset: 5}
	r1, err := s.Commit(ctx, v, 0)
	if err != nil || r1.PrevSHA256 != "" || r1.ContentSHA256 == "" || !r1.CommittedAt.Equal(at) {
		t.Fatalf("first revision %+v %v", r1, err)
	}
	v.Status, v.Result, v.InputMaxOffset = domain.StatusFinal, domain.TriPass, 9
	r2, err := s.Commit(ctx, v, 1)
	if err != nil || r2.PrevSHA256 != r1.ContentSHA256 {
		t.Fatalf("second revision %+v %v", r2, err)
	}
	if sum, _ := domain.RevisionDigest(r2); sum != r2.ContentSHA256 {
		t.Fatalf("content hash %s, recomputed %s", r2.ContentSHA256, sum)
	}
	hist, _ := s.History(ctx, "t", "T1")
	if n, why := VerifyChain(hist); n != 0 {
		t.Fatalf("intact chain broken at %d: %s", n, why)
	}
	raw, err := json.Marshal(hist)
	if err != nil {
		t.Fatal(err)
	}
	var back []domain.Verdict
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if n, why := VerifyChain(back); n != 0 {
		t.Fatalf("chain after a JSON round trip broken at %d: %s", n, why)
	}
	back[0].Result = domain.TriFail
	if n, _ := VerifyChain(back); n != 1 {
		t.Fatalf("tampered revision 1 reported at %d", n)
	}
}

// TestCommitGuardsStream08Stream09 проверяет отказы записи ревизии:
// ревизия по более старому набору наблюдений (InputMaxOffset меньше, чем у
// последней) - ErrStaleInput (stream-09), предварительная ревизия после
// окончательной - ErrLifecycleRegression (stream-08); после отказа цепочка
// не меняется, а окончательная ревизия после окончательной принимается.
func TestCommitGuardsStream08Stream09(t *testing.T) {
	ctx := context.Background()
	s := NewRevisions()
	final := domain.Verdict{TripID: "T1", TenantID: "t", Status: domain.StatusFinal, Result: domain.TriPass, InputMaxOffset: 119}
	if _, err := s.Commit(ctx, final, 0); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		v    domain.Verdict
		want error
	}{
		{"stale input", domain.Verdict{TripID: "T1", TenantID: "t", Status: domain.StatusFinal, InputMaxOffset: 44}, ports.ErrStaleInput},
		{"provisional after final", domain.Verdict{TripID: "T1", TenantID: "t", Status: domain.StatusProvisional, InputMaxOffset: 120}, ports.ErrLifecycleRegression},
	}
	for _, c := range cases {
		if _, err := s.Commit(ctx, c.v, 1); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
	}
	if hist, _ := s.History(ctx, "t", "T1"); len(hist) != 1 {
		t.Fatalf("refused commits changed the chain: %d revisions", len(hist))
	}
	next := domain.Verdict{TripID: "T1", TenantID: "t", Status: domain.StatusFinal, Result: domain.TriFail, InputMaxOffset: 119}
	if r, err := s.Commit(ctx, next, 1); err != nil || r.Revision != 2 {
		t.Fatalf("final after final: %+v %v", r, err)
	}
}

// TestPolicyRegistryStream05 проверяет реестр политик (бэклог 1, сценарий
// stream-05): первая регистрация пары (id, версия) новая, повтор того же
// содержания возвращает прежнюю запись, а то же id и версия с другим
// порогом схода - ErrPolicyConflict (запуск отклоняется); другая версия с
// новым порогом регистрируется.
func TestPolicyRegistryStream05(t *testing.T) {
	ctx := context.Background()
	reg := NewPolicies(func() time.Time { return t0 })
	p := domain.DefaultPolicy("ctrl", 100)
	rec, fresh, err := reg.RegisterPolicy(ctx, p)
	if err != nil || !fresh || rec.SHA256 == "" || rec.Version != 1 || !rec.RegisteredAt.Equal(t0) {
		t.Fatalf("first registration %+v %v %v", rec, fresh, err)
	}
	again, fresh, err := reg.RegisterPolicy(ctx, p)
	if err != nil || fresh || again.SHA256 != rec.SHA256 {
		t.Fatalf("same content: %+v %v %v", again, fresh, err)
	}
	changed := domain.DefaultPolicy("ctrl", 150)
	if _, _, err := reg.RegisterPolicy(ctx, changed); !errors.Is(err, ports.ErrPolicyConflict) {
		t.Fatalf("same id and version with another threshold: %v", err)
	}
	changed.Version = 2
	if r2, fresh, err := reg.RegisterPolicy(ctx, changed); err != nil || !fresh || r2.SHA256 == rec.SHA256 {
		t.Fatalf("new version: %+v %v %v", r2, fresh, err)
	}
	if got, ok, _ := reg.Policy(ctx, "ctrl", 1); !ok || got.Policy.TraceThresholdM != 100 {
		t.Fatalf("lookup v1: %+v %v", got, ok)
	}
}

// TestAssignmentStoreStops03 проверяет наряд в памяти (бэклог 3, сценарии
// stops-03 и telemetry-17): назначение без причины, без ТС, с рейсом и
// выходом сразу или с неверной датой отклоняется; повторное назначение
// того же рейса заменяет прежнее (Supersedes), отбор по дате и рейсу
// работает; привязка с неверной ролью или пустым интервалом отклоняется, а
// действующая в момент привязка находится по отбору At.
func TestAssignmentStoreStops03(t *testing.T) {
	ctx := context.Background()
	s := NewAssignments(func() time.Time { return t0 })
	base := domain.VehicleAssignment{TenantID: "t", ServiceDate: "2026-03-01", TripID: "T1", VehicleID: "BUS2", Source: domain.AssignmentOrder, Reason: "наряд"}
	bad := []domain.VehicleAssignment{
		{TenantID: "t", ServiceDate: "2026-03-01", TripID: "T1", VehicleID: "BUS2"},
		{TenantID: "t", ServiceDate: "2026-03-01", TripID: "T1", Reason: "r"},
		{TenantID: "t", ServiceDate: "2026-03-01", TripID: "T1", BlockID: "B1", VehicleID: "BUS2", Reason: "r"},
		{TenantID: "t", ServiceDate: "01.03.2026", TripID: "T1", VehicleID: "BUS2", Reason: "r"},
	}
	for i, a := range bad {
		if _, err := s.AddAssignment(ctx, a); !errors.Is(err, ports.ErrInvalid) {
			t.Errorf("bad assignment %d: %v", i, err)
		}
	}
	first, err := s.AddAssignment(ctx, base)
	if err != nil || first.ID == "" || first.Supersedes != "" || !first.CreatedAt.Equal(t0) {
		t.Fatalf("first assignment %+v %v", first, err)
	}
	base.VehicleID = "BUS3"
	second, err := s.AddAssignment(ctx, base)
	if err != nil || second.Supersedes != first.ID {
		t.Fatalf("replacement %+v %v", second, err)
	}
	got, _ := s.Assignments(ctx, "t", ports.AssignmentQuery{ServiceDate: "2026-03-01", TripID: "T1"})
	if len(got) != 2 || got[1].VehicleID != "BUS3" {
		t.Fatalf("assignments %+v", got)
	}
	if other, _ := s.Assignments(ctx, "t2", ports.AssignmentQuery{}); len(other) != 0 {
		t.Fatalf("foreign tenant sees %d assignments", len(other))
	}
	if _, err := s.AddBinding(ctx, domain.DeviceBinding{TenantID: "t", DeviceID: "D1", VehicleID: "BUS2", Role: "spare", ValidFrom: t0}); !errors.Is(err, ports.ErrInvalid) {
		t.Fatalf("unknown role: %v", err)
	}
	if _, err := s.AddBinding(ctx, domain.DeviceBinding{TenantID: "t", DeviceID: "D1", VehicleID: "BUS2", ValidFrom: t0, ValidTo: t0}); !errors.Is(err, ports.ErrInvalid) {
		t.Fatalf("empty interval: %v", err)
	}
	b, err := s.AddBinding(ctx, domain.DeviceBinding{TenantID: "t", DeviceID: "D1", VehicleID: "BUS2", ValidFrom: t0, ValidTo: t0.Add(time.Hour)})
	if err != nil || b.Role != domain.DevicePrimary {
		t.Fatalf("binding %+v %v", b, err)
	}
	if in, _ := s.Bindings(ctx, "t", ports.AssignmentQuery{At: t0.Add(30 * time.Minute)}); len(in) != 1 {
		t.Fatalf("bindings in force: %+v", in)
	}
	if out, _ := s.Bindings(ctx, "t", ports.AssignmentQuery{At: t0.Add(time.Hour)}); len(out) != 0 {
		t.Fatalf("binding after its end: %+v", out)
	}
}

// TestLedgerCrossSourceTelemetry08 проверяет сценарий telemetry-08 в
// журнале памяти по тому же правилу, что у PostgreSQL: то же измерение
// (устройство, секунда, координаты до 1e-5 градуса) от второго источника -
// DUPLICATE_CROSS_SOURCE, его повторная доставка - DUPLICATE; новое
// измерение того же устройства и новый event_id первого источника с тем
// же измерением - новые точки; точка без координат не сравнивается.
func TestLedgerCrossSourceTelemetry08(t *testing.T) {
	ctx := context.Background()
	l := NewLedger()
	at := time.Date(2026, 11, 28, 9, 0, 0, 400_000_000, time.UTC)
	point := func(source, event string, lat float64, ts time.Time) domain.Observation {
		return domain.Observation{TenantID: "t", SourceID: source, EventID: event, DeviceID: "D1", EventTime: ts, ReceivedAt: ts,
			Pos: &domain.LatLon{Lat: lat, Lon: 69.0}}
	}
	cases := []struct {
		name string
		obs  domain.Observation
		sha  string
		want ports.LedgerOutcome
	}{
		{"first source", point("live", "e1", 61.000001, at), "h1", ports.LedgerNew},
		{"same measurement, other source", point("export", "x1", 61.000004, at.Add(500*time.Millisecond)), "h2", ports.LedgerCrossSource},
		{"redelivery of the cross-source point", point("export", "x1", 61.000004, at.Add(500*time.Millisecond)), "h2", ports.LedgerDuplicate},
		{"same source, new event id", point("live", "e2", 61.000001, at), "h3", ports.LedgerNew},
		{"other measurement, other source", point("export", "x2", 61.00002, at), "h4", ports.LedgerNew},
		{"next second, other source", point("export", "x3", 61.000001, at.Add(time.Second)), "h5", ports.LedgerNew},
		{"no coordinates", domain.Observation{TenantID: "t", SourceID: "export", EventID: "x4", DeviceID: "D1", EventTime: at, ReceivedAt: at}, "h6", ports.LedgerNew},
	}
	for _, c := range cases {
		got, _, err := l.Record(ctx, c.obs, c.sha, []byte(c.sha))
		if err != nil || got != c.want {
			t.Errorf("%s: %s %v, want %s", c.name, got, err, c.want)
		}
	}
}
