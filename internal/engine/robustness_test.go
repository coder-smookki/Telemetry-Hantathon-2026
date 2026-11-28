package engine

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/memstore"
	"transitlab/internal/ports"
)

// flakyAudit - журнал аудита, первые fails записей в который не удаются
// (обрыв соединения с базой между записью ревизии или зоны и записью
// аудита).
type flakyAudit struct {
	log   *memstore.Audit
	fails atomic.Int32
}

func (f *flakyAudit) AppendAudit(ctx context.Context, rec ports.AuditRecord) (ports.AuditRecord, error) {
	if f.fails.Add(-1) >= 0 {
		return ports.AuditRecord{}, errors.New("connection reset")
	}
	return f.log.AppendAudit(ctx, rec)
}

func (f *flakyAudit) Audit(ctx context.Context, tenantID string, q ports.AuditQuery) ([]ports.AuditRecord, error) {
	return f.log.Audit(ctx, tenantID, q)
}

// auditOf возвращает записи журнала арендатора с действием action.
func auditOf(t *testing.T, e *Engine, action string) []ports.AuditRecord {
	t.Helper()
	recs, err := e.Audit(context.Background(), tenant, ports.AuditQuery{Action: action})
	if err != nil {
		t.Fatal(err)
	}
	return recs
}

// TestDecisionAuditSurvivesRetry проверяет повтор ручного решения после
// сбоя записи аудита: первая попытка сохранила ревизию и вернула ошибку,
// повтор того же решения не создаёт ревизию, но дописывает запись
// decision.set; третий повтор ничего не дописывает. То же для отмены.
func TestDecisionAuditSurvivesRetry(t *testing.T) {
	ctx := context.Background()
	audit := &flakyAudit{log: memstore.NewAudit()}
	h := newHarnessWith(t, func(c *Config) { c.Audit = audit })
	pts := drive(t1Start, straightFwd, randomDts(11, 64), 30*time.Second)
	h.ingest(tripMessages(pts, "T1", true), t1End)
	h.advance(afterAll())
	d := domain.ManualDecision{TripID: "T1", TenantID: tenant, Result: domain.TriPass, Reason: "рейс выполнен по путевому листу"}
	audit.fails.Store(1)
	if _, err := h.eng.Decide(ctx, d, dispatcherActor); err == nil {
		t.Fatal("first attempt: audit failure not reported")
	}
	rev := h.latest("T1").Revision
	if h.latest("T1").Manual == nil {
		t.Fatal("precondition: the decision revision is committed")
	}
	for range 2 {
		if _, err := h.eng.Decide(ctx, d, dispatcherActor); err != nil {
			t.Fatal(err)
		}
	}
	recs := auditOf(t, h.eng, ports.AuditDecisionSet)
	if len(recs) != 1 || recs[0].Revision != rev || recs[0].Actor != dispatcherActor.ID || h.latest("T1").Revision != rev {
		t.Fatalf("decision in force (revision %d) but audit %+v", rev, recs)
	}
	audit.fails.Store(1)
	if _, err := h.eng.RevokeDecision(ctx, tenant, "T1", dispatcherActor); err == nil {
		t.Fatal("revoke: audit failure not reported")
	}
	if _, err := h.eng.RevokeDecision(ctx, tenant, "T1", dispatcherActor); err != nil {
		t.Fatalf("revoke retry: %v", err)
	}
	if _, err := h.eng.RevokeDecision(ctx, tenant, "T1", dispatcherActor); !errors.Is(err, ports.ErrNoDecision) {
		t.Fatalf("revoke after the repaired audit: %v", err)
	}
	if got := auditOf(t, h.eng, ports.AuditDecisionRevoke); len(got) != 1 {
		t.Fatalf("revoke audit %+v", got)
	}
}

// cancelAfterCommit - хранилище ревизий, которое после сохранения ревизии
// отменяет контекст запроса (вкладка закрыта или срок запроса истёк сразу
// после записи).
type cancelAfterCommit struct {
	ports.RevisionStore
	cancel atomic.Pointer[context.CancelFunc]
}

func (c *cancelAfterCommit) Commit(ctx context.Context, v domain.Verdict, expected int) (domain.Verdict, error) {
	saved, err := c.RevisionStore.Commit(ctx, v, expected)
	if f := c.cancel.Load(); f != nil {
		(*f)()
	}
	return saved, err
}

// TestDecisionAuditOutlivesRequest проверяет, что запись аудита ручного
// решения не зависит от отмены контекста запроса после сохранения ревизии:
// решение в силе, ошибки нет, запись decision.set есть.
func TestDecisionAuditOutlivesRequest(t *testing.T) {
	var revs *cancelAfterCommit
	h := newHarnessWith(t, func(c *Config) {
		revs = &cancelAfterCommit{RevisionStore: c.Revisions}
		c.Revisions = revs
	})
	pts := drive(t1Start, straightFwd, randomDts(11, 64), 30*time.Second)
	h.ingest(tripMessages(pts, "T1", true), t1End)
	h.advance(afterAll())
	ctx, cancel := context.WithCancel(context.Background())
	revs.cancel.Store(&cancel)
	d := domain.ManualDecision{TripID: "T1", TenantID: tenant, Result: domain.TriFail, Reason: "жалоба подтверждена"}
	if _, err := h.eng.Decide(ctx, d, dispatcherActor); err != nil {
		t.Fatalf("decision committed but reported as failed: %v", err)
	}
	if ctx.Err() == nil {
		t.Fatal("precondition: request context cancelled after the commit")
	}
	if got := auditOf(t, h.eng, ports.AuditDecisionSet); len(got) != 1 {
		t.Fatalf("decision.set records %+v", got)
	}
}

// TestZoneRetryDoesNotDuplicate проверяет повтор создания зоны после сбоя
// записи аудита: зона одна, повтор возвращает её же и дописывает запись
// zone.add; другая причина - уже другая зона.
func TestZoneRetryDoesNotDuplicate(t *testing.T) {
	ctx := context.Background()
	audit := &flakyAudit{log: memstore.NewAudit()}
	h := newHarnessWith(t, func(c *Config) { c.Audit = audit })
	z := domain.InterferenceZone{TenantID: tenant, Center: ll(5400, 250), RadiusM: 700, From: t1Start, To: t1End, Reason: "глушение у аэропорта"}
	audit.fails.Store(1)
	first, _, err := h.eng.AddZone(ctx, z, dispatcherActor)
	if err == nil {
		t.Fatal("audit failure not reported")
	}
	again, revised, err := h.eng.AddZone(ctx, z, dispatcherActor)
	if err != nil || again.ID != first.ID || len(revised) != 0 {
		t.Fatalf("retry: %+v %v %v (first %s)", again, revised, err, first.ID)
	}
	if _, _, err := h.eng.AddZone(ctx, z, dispatcherActor); err != nil {
		t.Fatal(err)
	}
	zones, _ := h.eng.Zones(ctx, tenant)
	recs := auditOf(t, h.eng, ports.AuditZoneAdd)
	if len(zones) != 1 || len(recs) != 1 || recs[0].ZoneID != first.ID || !strings.Contains(recs[0].Detail, auditRepairNote) {
		t.Fatalf("zones %d, zone.add %+v", len(zones), recs)
	}
	other := z
	other.Reason = "другая причина"
	if saved, _, err := h.eng.AddZone(ctx, other, dispatcherActor); err != nil || saved.ID == first.ID {
		t.Fatalf("different zone: %+v %v", saved, err)
	}
}

// failingRange - хранилище наблюдений, чтение интервала которого не
// удаётся после взведения fail (истёк срок запроса или ошибка базы во
// время пересчёта после изменения зоны).
type failingRange struct {
	ports.ObservationStore
	fail atomic.Bool
}

func (f *failingRange) Range(ctx context.Context, tenantID, deviceID string, from, to time.Time) ([]domain.Observation, error) {
	if f.fail.Load() {
		return nil, context.DeadlineExceeded
	}
	return f.ObservationStore.Range(ctx, tenantID, deviceID, from, to)
}

// TestZoneChangeAuditedWhenRecomputeFails проверяет, что сбой пересчёта
// после добавления и снятия зоны не скрывает изменение: зона сохранена,
// ответ без ошибки, запись аудита с пояснением о незавершённом пересчёте;
// рейс остаётся отмеченным и пересчитывается следующим проходом Advance.
func TestZoneChangeAuditedWhenRecomputeFails(t *testing.T) {
	ctx := context.Background()
	var fs *failingRange
	h := newHarnessWith(t, func(c *Config) {
		fs = &failingRange{ObservationStore: c.Observations}
		c.Observations = fs
	})
	pts := drive(t1Start, detourFwd, randomDts(21, 64), 30*time.Second)
	h.ingest(tripMessages(pts, "T1", true), t1End)
	fs.fail.Store(true)
	z := domain.InterferenceZone{TenantID: tenant, Center: ll(5400, 250), RadiusM: 700, From: t1Start, To: t1End.Add(time.Hour), Reason: "глушение у аэропорта"}
	saved, _, err := h.eng.AddZone(ctx, z, dispatcherActor)
	if err != nil {
		t.Fatalf("zone is stored, yet AddZone failed: %v", err)
	}
	recs := auditOf(t, h.eng, ports.AuditZoneAdd)
	if len(recs) != 1 || recs[0].ZoneID != saved.ID || !strings.Contains(recs[0].Detail, "recompute not finished") {
		t.Fatalf("zone.add %+v", recs)
	}
	fs.fail.Store(false)
	h.advance(t1End.Add(time.Minute))
	if v := h.latest("T1"); hasViolation(v, domain.EventOffRoute) {
		t.Fatalf("pending recompute did not apply the zone: %v", v.ReasonCodes)
	}
	fs.fail.Store(true)
	if _, _, err := h.eng.RemoveZone(ctx, tenant, saved.ID, dispatcherActor); err != nil {
		t.Fatalf("zone is removed, yet RemoveZone failed: %v", err)
	}
	if got := auditOf(t, h.eng, ports.AuditZoneRemove); len(got) != 1 || !strings.Contains(got[0].Detail, "recompute not finished") {
		t.Fatalf("zone.remove %+v", got)
	}
}

// gateZones - хранилище зон, вызов Zones которого после взведения (и
// пропуска skip вызовов) прочитывает данные и останавливается до release:
// так воспроизводится медленное чтение зон из базы в одном пересчёте во
// время добавления зоны другим диспетчером.
type gateZones struct {
	inner   *memstore.Zones
	armed   atomic.Bool
	skip    atomic.Int32
	entered chan struct{}
	release chan struct{}
}

func (g *gateZones) AddZone(ctx context.Context, z domain.InterferenceZone) error {
	return g.inner.AddZone(ctx, z)
}

func (g *gateZones) RemoveZone(ctx context.Context, tenantID, zoneID, by string, at time.Time) (domain.InterferenceZone, bool, error) {
	return g.inner.RemoveZone(ctx, tenantID, zoneID, by, at)
}

func (g *gateZones) Zones(ctx context.Context, tenantID string) ([]domain.InterferenceZone, error) {
	zs, err := g.inner.Zones(ctx, tenantID)
	if g.armed.Load() && g.skip.Add(-1) < 0 {
		g.armed.Store(false)
		close(g.entered)
		<-g.release
	}
	return zs, err
}

// TestConcurrentZoneIsNotLostByCache проверяет кэш зон при почти
// одновременном добавлении двух зон: пересчёт после зоны 1 прочитал зоны до
// записи зоны 2 и закончил чтение после сброса кэша добавлением зоны 2.
// Старый набор не должен попасть в кэш: следующий пересчёт рейса T2 видит
// зону 2, и её сход остаётся скрытым.
func TestConcurrentZoneIsNotLostByCache(t *testing.T) {
	ctx := context.Background()
	gate := &gateZones{inner: memstore.NewZones(), entered: make(chan struct{}), release: make(chan struct{})}
	h := newHarnessWith(t, func(c *Config) { c.Zones = gate })
	detourRev := [][2]float64{{lineLenM, 0}, {5800, 0}, {5800, 250}, {5000, 250}, {5000, 0}, {0, 0}}
	h.ingest(tripMessages(drive(t1Start, straightFwd, randomDts(5, 64), 30*time.Second), "T1", true), t1End)
	h.ingest(tripMessages(drive(t2Start, detourRev, randomDts(21, 64), 30*time.Second), "T2", true), t2End)
	if !hasViolation(h.latest("T2"), domain.EventOffRoute) {
		t.Fatal("precondition: T2 has a deviation")
	}
	gate.skip.Store(1)
	gate.armed.Store(true)
	done := make(chan error, 1)
	go func() {
		_, _, err := h.eng.AddZone(ctx, domain.InterferenceZone{TenantID: tenant, Center: ll(0, 5000), RadiusM: 100, From: t1Start, To: t1End, Reason: "зона 1"}, dispatcherActor)
		done <- err
	}()
	<-gate.entered
	if _, _, err := h.eng.AddZone(ctx, domain.InterferenceZone{TenantID: tenant, Center: ll(5400, 250), RadiusM: 700, From: t2Start, To: t2End.Add(time.Hour), Reason: "зона 2"}, dispatcherActor); err != nil {
		t.Fatal(err)
	}
	if hasViolation(h.latest("T2"), domain.EventOffRoute) {
		t.Fatal("precondition: zone 2 hides the deviation of T2")
	}
	close(gate.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.eng.RecomputeTrip(ctx, tenant, "T2", engineerActor); err != nil {
		t.Fatal(err)
	}
	if v := h.latest("T2"); hasViolation(v, domain.EventOffRoute) {
		zones, _ := h.eng.Zones(ctx, tenant)
		t.Fatalf("zone 2 is stored (%d active zones) but ignored after the race: T2 %s %v, change %q", len(zones), v.Result, v.ReasonCodes, v.ChangeReason)
	}
}

// TestExpiredZonesDoNotFillTheLimit проверяет предел зон: maxActiveZones
// давно истёкших зон не мешают создать зону на сегодня и остаются в
// хранилище для истории.
func TestExpiredZonesDoNotFillTheLimit(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	old := t1Start.AddDate(0, -2, 0)
	for i := 0; i < maxActiveZones; i++ {
		from := old.Add(time.Duration(i) * time.Hour)
		if _, _, err := h.eng.AddZone(ctx, domain.InterferenceZone{TenantID: tenant, Center: ll(1000, 500), RadiusM: 300, From: from, To: from.Add(30 * time.Minute), Reason: "старая зона"}, dispatcherActor); err != nil {
			t.Fatalf("zone %d: %v", i, err)
		}
	}
	z := domain.InterferenceZone{TenantID: tenant, Center: ll(5400, 250), RadiusM: 700, From: t1Start, To: t1End, Reason: "глушение сегодня"}
	if _, _, err := h.eng.AddZone(ctx, z, dispatcherActor); err != nil {
		t.Fatalf("all %d stored zones expired two months ago, yet a zone for today is refused: %v", maxActiveZones, err)
	}
	if zones, _ := h.eng.Zones(ctx, tenant); len(zones) != maxActiveZones+1 {
		t.Fatalf("stored zones %d", len(zones))
	}
}

// TestSummaryCountsOdometerDetours проверяет сводку руководителя: объезд по
// одометру, из-за которого рейс не зачтён, считается сходом, недоезд до
// конечной - нет.
func TestSummaryCountsOdometerDetours(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	seq := 3
	for _, c := range []struct {
		trip string
		typ  domain.EventType
		code string
	}{{"T1", domain.EventOdometerDetour, domain.ReasonOdometerDetour}, {"T2", domain.EventRouteIncomplete, domain.ReasonRouteNotCompleted}} {
		v := domain.Verdict{TripID: c.trip, TenantID: tenant, PatternID: "F", Lifecycle: domain.LifecycleFinished, Status: domain.StatusFinal, Result: domain.TriFail,
			ReasonCodes: []string{c.code}, Violations: []domain.Event{{ID: c.trip + "/x", Type: c.typ, TripID: c.trip, StopSeq: &seq, Confirmed: true}}}
		if _, err := h.revs.Commit(ctx, v, 0); err != nil {
			t.Fatal(err)
		}
	}
	sum, err := h.eng.Summary(ctx, tenant, "2026-03-01")
	if err != nil {
		t.Fatal(err)
	}
	if sum.Failed != 2 || sum.Deviations != 1 {
		t.Fatalf("failed=%d deviations=%d", sum.Failed, sum.Deviations)
	}
}

// TestZoneSuggestionsCached проверяет кэш предложений зон: повторный
// запрос в пределах suggestionTTL не перечитывает историю, после срока -
// перечитывает.
func TestZoneSuggestionsCached(t *testing.T) {
	ctx := context.Background()
	var reads atomic.Int32
	h := newHarnessWith(t, func(c *Config) {
		c.Observations = &countingRange{ObservationStore: c.Observations, n: &reads}
	})
	h.clock.Set(t1Start.Add(10 * time.Minute))
	if _, err := h.eng.ZoneSuggestions(ctx, tenant); err != nil {
		t.Fatal(err)
	}
	first := reads.Load()
	if _, err := h.eng.ZoneSuggestions(ctx, tenant); err != nil || reads.Load() != first {
		t.Fatalf("cached call read history again: %d -> %d (%v)", first, reads.Load(), err)
	}
	h.clock.Set(t1Start.Add(10*time.Minute + suggestionTTL))
	if _, err := h.eng.ZoneSuggestions(ctx, tenant); err != nil || reads.Load() == first {
		t.Fatalf("expired cache not refreshed: %d reads (%v)", reads.Load(), err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := h.eng.ZoneSuggestions(cancelled, tenant); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled request: %v", err)
	}
}

// countingRange - хранилище наблюдений, считающее чтения интервалов.
type countingRange struct {
	ports.ObservationStore
	n *atomic.Int32
}

func (c *countingRange) Range(ctx context.Context, tenantID, deviceID string, from, to time.Time) ([]domain.Observation, error) {
	c.n.Add(1)
	return c.ObservationStore.Range(ctx, tenantID, deviceID, from, to)
}

// TestMultiLineReasonAccepted проверяет причины из многострочного поля:
// перевод строки и табуляция допустимы (CR LF приводится к LF), другие
// управляющие символы - нет; то же для причины зоны.
func TestMultiLineReasonAccepted(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	pts := drive(t1Start, straightFwd, randomDts(11, 64), 30*time.Second)
	h.ingest(tripMessages(pts, "T1", true), t1End)
	h.advance(afterAll())
	d := domain.ManualDecision{TripID: "T1", TenantID: tenant, Result: domain.TriPass, Reason: "Объезд согласован\r\n\tДТП на перекрёстке"}
	v, err := h.eng.Decide(ctx, d, dispatcherActor)
	if err != nil || v.Manual == nil || v.Manual.Reason != "Объезд согласован\n\tДТП на перекрёстке" {
		t.Fatalf("two-line reason: %+v %v", v.Manual, err)
	}
	d.Reason = "escape \x1b[31m"
	if _, err := h.eng.Decide(ctx, d, dispatcherActor); !errors.Is(err, ports.ErrInvalid) {
		t.Fatalf("escape sequence accepted: %v", err)
	}
	z := domain.InterferenceZone{TenantID: tenant, Center: ll(5400, 250), RadiusM: 700, From: t1Start, To: t1End, Reason: "глушение\nу аэропорта"}
	if saved, _, err := h.eng.AddZone(ctx, z, dispatcherActor); err != nil || saved.Reason != "глушение\nу аэропорта" {
		t.Fatalf("two-line zone reason: %+v %v", saved, err)
	}
}
