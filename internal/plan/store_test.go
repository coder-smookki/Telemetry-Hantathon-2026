package plan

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

// testClock - управляемые часы реестра.
type testClock struct {
	mu sync.Mutex
	t  time.Time
}

// now возвращает текущее время часов.
func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

// set переводит часы на t.
func (c *testClock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

// datedPlan - версия плана арендатора t1 на дату date.
func datedPlan(version, date string) domain.Plan {
	p := domain.Plan{TenantID: "t1", PlanVersion: version, ServiceDate: date, Timezone: "+05:00", Patterns: []domain.RoutePattern{straightPattern()}}
	p.Trips = []domain.TripInstance{tripAt("T1", "R1-F", "BUS1", 0, 30)}
	return p
}

// TestStorePlanVersionsStops17 - строки stops-17 и stops-15: реестр версий
// плана по дате. Версия 2 с дополнительным рейсом действует с
// EffectiveFrom; до этого PlanFor возвращает версию 1; черновик не
// действует; повтор той же версии с тем же содержанием возвращает
// сохранённую, с другим - ErrInvalid; версия с ошибками проверки не
// публикуется; на дату без плана PlanFor даёт false (PLAN_MISSING).
func TestStorePlanVersionsStops17(t *testing.T) {
	ctx := context.Background()
	clock := &testClock{t: time.Date(2026, 11, 24, 1, 0, 0, 0, time.UTC)}
	s := NewStore(clock.now)
	v1, err := s.PublishPlan(ctx, datedPlan("v1", "2026-11-24"))
	if err != nil || v1.Status != domain.PlanPublished || !v1.PublishedAt.Equal(clock.now()) || !v1.EffectiveFrom.Equal(v1.PublishedAt) {
		t.Fatalf("v1 = %+v %v", v1, err)
	}
	v2 := datedPlan("v2", "2026-11-24")
	v2.Trips = append(v2.Trips, tripAt("T2", "R1-F", "BUS1", 40, 70))
	v2.EffectiveFrom = time.Date(2026, 11, 24, 6, 0, 0, 0, time.UTC)
	if _, err := s.PublishPlan(ctx, v2); err != nil {
		t.Fatal(err)
	}
	draft := datedPlan("v3", "2026-11-24")
	draft.Status = domain.PlanDraft
	if _, err := s.PublishPlan(ctx, draft); err != nil {
		t.Fatal(err)
	}
	current := func() string {
		p, ok, err := s.PlanFor(ctx, "t1", "2026-11-24")
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			return "-"
		}
		return fmt.Sprintf("%s/%d", p.PlanVersion, len(p.Trips))
	}
	if got := current(); got != "v1/1" {
		t.Fatalf("before v2 takes effect: %s", got)
	}
	clock.set(time.Date(2026, 11, 24, 6, 0, 0, 0, time.UTC))
	if got := current(); got != "v2/2" {
		t.Fatalf("after v2 takes effect: %s", got)
	}
	if _, ok, _ := s.PlanFor(ctx, "t1", "2026-11-25"); ok {
		t.Fatal("no plan for 25.11 must give false")
	}
	if _, ok, _ := s.PlanFor(ctx, "t2", "2026-11-24"); ok {
		t.Fatal("other tenant must not see the plan")
	}
	again, err := s.PublishPlan(ctx, datedPlan("v1", "2026-11-24"))
	if err != nil || !again.PublishedAt.Equal(v1.PublishedAt) {
		t.Fatalf("idempotent repeat = %+v %v", again.PublishedAt, err)
	}
	changed := datedPlan("v1", "2026-11-24")
	changed.Trips = nil
	if _, err := s.PublishPlan(ctx, changed); !errors.Is(err, ports.ErrInvalid) {
		t.Fatalf("same version, other content: %v", err)
	}
	broken := datedPlan("v9", "2026-11-24")
	broken.Issues = []domain.PlanIssue{{Code: IssueTripInvalid, Severity: domain.IssueError, Message: "x"}}
	if _, err := s.PublishPlan(ctx, broken); !errors.Is(err, ports.ErrInvalid) {
		t.Fatalf("plan with errors: %v", err)
	}
	for _, bad := range []domain.Plan{{PlanVersion: "x", ServiceDate: "2026-11-24"}, {TenantID: "t1", ServiceDate: "2026-11-24"}, {TenantID: "t1", PlanVersion: "x", ServiceDate: "24.11"}, {TenantID: "t1", PlanVersion: "x", ServiceDate: "2026-11-24", Status: "LIVE"}} {
		if _, err := s.PublishPlan(ctx, bad); !errors.Is(err, ports.ErrInvalid) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	infos, err := s.PlanVersions(ctx, "t1", "2026-11-24")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, in := range infos {
		got = append(got, fmt.Sprintf("%s:%s:%d", in.PlanVersion, in.Status, in.Trips))
	}
	if fmt.Sprint(got) != "[v1:PUBLISHED:1 v2:PUBLISHED:2 v3:DRAFT:1]" {
		t.Fatalf("versions %v", got)
	}
	if all, _ := s.PlanVersions(ctx, "t1", ""); len(all) != 3 {
		t.Fatalf("all versions %d", len(all))
	}
}

// TestStoreReturnsCopies проверяет, что изменение возвращённого плана не
// меняет сохранённую версию.
func TestStoreReturnsCopies(t *testing.T) {
	ctx := context.Background()
	s := NewStore(nil)
	p, err := s.PublishPlan(ctx, datedPlan("v1", "2026-11-24"))
	if err != nil {
		t.Fatal(err)
	}
	p.Trips[0].TripID = "changed"
	p.Patterns[0].Stops[0].Name = "changed"
	got, ok, err := s.PlanFor(ctx, "t1", "2026-11-24")
	if err != nil || !ok || got.Trips[0].TripID != "T1" || got.Patterns[0].Stops[0].Name == "changed" {
		t.Fatalf("stored plan changed: %+v %v %v", got.Trips, ok, err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := s.PlanFor(cctx, "t1", "2026-11-24"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled context: %v", err)
	}
}
