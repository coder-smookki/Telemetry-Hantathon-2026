package assign

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// TestStoreValidation проверяет отказ хранилища на неполных записях
// (ErrInvalid) и что записи не меняются при отказе.
func TestStoreValidation(t *testing.T) {
	ctx := context.Background()
	s := NewStore(nil)
	badBindings := []domain.DeviceBinding{
		{DeviceID: "d", VehicleID: "v", Role: domain.DevicePrimary, ValidFrom: clock(1, 0, 0)},
		{TenantID: "t1", VehicleID: "v", Role: domain.DevicePrimary, ValidFrom: clock(1, 0, 0)},
		{TenantID: "t1", DeviceID: " ", VehicleID: "v", Role: domain.DevicePrimary, ValidFrom: clock(1, 0, 0)},
		{TenantID: "t1", DeviceID: "d", VehicleID: "v", Role: "backup", ValidFrom: clock(1, 0, 0)},
		{TenantID: "t1", DeviceID: "d", VehicleID: "v", Role: "", ValidFrom: clock(1, 0, 0)},
		{TenantID: "t1", DeviceID: "d", VehicleID: "v", Role: domain.DevicePrimary},
		{TenantID: "t1", DeviceID: "d", VehicleID: "v", Role: domain.DevicePrimary, ValidFrom: clock(2, 0, 0), ValidTo: clock(2, 0, 0)},
	}
	for i, b := range badBindings {
		if _, err := s.AddBinding(ctx, b); !errors.Is(err, ports.ErrInvalid) {
			t.Errorf("binding %d: %v", i, err)
		}
	}
	ok := domain.VehicleAssignment{TenantID: "t1", ServiceDate: "2026-11-24", TripID: "T1", VehicleID: "V1", Source: domain.AssignmentDispatcher, Reason: "подмена"}
	mutate := []func(*domain.VehicleAssignment){
		func(a *domain.VehicleAssignment) { a.TenantID = "" },
		func(a *domain.VehicleAssignment) { a.VehicleID = "" },
		func(a *domain.VehicleAssignment) { a.BlockID = "7" },
		func(a *domain.VehicleAssignment) { a.TripID = "" },
		func(a *domain.VehicleAssignment) { a.Reason = "  " },
		func(a *domain.VehicleAssignment) { a.ServiceDate = "24.11.2026" },
		func(a *domain.VehicleAssignment) { a.Source = "" },
	}
	for i, m := range mutate {
		a := ok
		m(&a)
		if _, err := s.AddAssignment(ctx, a); !errors.Is(err, ports.ErrInvalid) {
			t.Errorf("assignment %d: %v", i, err)
		}
	}
	if got, _ := s.Assignments(ctx, "t1", ports.AssignmentQuery{}); len(got) != 0 {
		t.Fatalf("rejected records stored: %v", got)
	}
}

// TestStoreAppendOnlyChain проверяет цепочку записей наряда: последняя
// запись того же рейса или выхода на ту же дату указывает на предыдущую
// (Supersedes), CreatedAt не убывает даже при одинаковых часах, отбор по
// дате, рейсу, выходу и ТС, привязки по устройству и моменту.
func TestStoreAppendOnlyChain(t *testing.T) {
	ctx := context.Background()
	now := clock(8, 0, 0)
	s := NewStore(func() time.Time { return now })
	add := func(trip, block, vehicle, date string) domain.VehicleAssignment {
		a, err := s.AddAssignment(ctx, domain.VehicleAssignment{TenantID: "t1", ServiceDate: date, TripID: trip, BlockID: block, VehicleID: vehicle, Source: domain.AssignmentOrder, Reason: "наряд", CreatedBy: "order"})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	a1 := add("", "7", "V1", "2026-11-24")
	a2 := add("", "7", "V2", "2026-11-24")
	a3 := add("T1", "", "V3", "2026-11-24")
	a4 := add("", "7", "V4", "2026-11-25")
	if a1.Supersedes != "" || a2.Supersedes != a1.ID || a3.Supersedes != "" || a4.Supersedes != "" {
		t.Fatalf("supersedes: %q %q %q %q", a1.Supersedes, a2.Supersedes, a3.Supersedes, a4.Supersedes)
	}
	if !a2.CreatedAt.After(a1.CreatedAt) || !a3.CreatedAt.After(a2.CreatedAt) {
		t.Fatalf("created at not increasing: %v %v %v", a1.CreatedAt, a2.CreatedAt, a3.CreatedAt)
	}
	queries := map[string]ports.AssignmentQuery{
		"[V1 V2 V3]": {ServiceDate: "2026-11-24"}, "[V1 V2 V4]": {BlockID: "7"}, "[V3]": {TripID: "T1"}, "[V4]": {VehicleID: "V4"}, "[V1 V2 V3 V4]": {},
	}
	for want, q := range queries {
		got, _ := s.Assignments(ctx, "t1", q)
		var vs []string
		for _, a := range got {
			vs = append(vs, a.VehicleID)
		}
		if fmt.Sprint(vs) != want {
			t.Errorf("query %+v = %v, want %s", q, vs, want)
		}
	}
	if got, _ := s.Assignments(ctx, "t2", ports.AssignmentQuery{}); len(got) != 0 {
		t.Fatalf("other tenant sees records: %v", got)
	}
	b1, _ := s.AddBinding(ctx, domain.DeviceBinding{TenantID: "t1", DeviceID: "dev1", VehicleID: "V1", Role: domain.DevicePrimary, ValidFrom: clock(0, 0, 0), ValidTo: clock(12, 0, 0)})
	b2, _ := s.AddBinding(ctx, domain.DeviceBinding{TenantID: "t1", DeviceID: "dev1", VehicleID: "V2", Role: domain.DevicePrimary, ValidFrom: clock(12, 0, 0)})
	if b1.ID == "" || b1.CreatedAt.IsZero() || !b2.ValidTo.IsZero() {
		t.Fatalf("bindings %+v %+v", b1, b2)
	}
	at := func(tm time.Time) string {
		got, _ := s.Bindings(ctx, "t1", ports.AssignmentQuery{DeviceID: "dev1", At: tm})
		var vs []string
		for _, b := range got {
			vs = append(vs, b.VehicleID)
		}
		return fmt.Sprint(vs)
	}
	if at(clock(11, 0, 0)) != "[V1]" || at(clock(12, 0, 0)) != "[V2]" || at(time.Time{}) != "[V1 V2]" {
		t.Fatalf("bindings at 11:00 %s, 12:00 %s, all %s", at(clock(11, 0, 0)), at(clock(12, 0, 0)), at(time.Time{}))
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.AddBinding(cctx, b1); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled context: %v", err)
	}
}

// TestStoreConcurrent проверяет конкурентное добавление записей: все
// записи сохраняются с различными идентификаторами.
func TestStoreConcurrent(t *testing.T) {
	ctx := context.Background()
	s := NewStore(nil)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, _ = s.AddAssignment(ctx, domain.VehicleAssignment{TenantID: "t1", ServiceDate: "2026-11-24", BlockID: fmt.Sprint(i % 3), VehicleID: "V", Source: domain.AssignmentOrder, Reason: "наряд"})
			_, _ = s.AddBinding(ctx, domain.DeviceBinding{TenantID: "t1", DeviceID: fmt.Sprintf("d%d", i), VehicleID: "V", Role: domain.DeviceSecondary, ValidFrom: clock(0, 0, 0)})
		}(i)
	}
	wg.Wait()
	as, _ := s.Assignments(ctx, "t1", ports.AssignmentQuery{})
	bs, _ := s.Bindings(ctx, "t1", ports.AssignmentQuery{})
	ids := map[string]bool{}
	for _, a := range as {
		ids[a.ID] = true
	}
	for _, b := range bs {
		ids[b.ID] = true
	}
	if len(as) != 20 || len(bs) != 20 || len(ids) != 40 {
		t.Fatalf("assignments %d bindings %d ids %d", len(as), len(bs), len(ids))
	}
}
