package engine

import (
	"bytes"
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/memstore"
	"transitlab/internal/ports"
)

// TestInputDigestAndChainProduct19 проверяет бэклог 22 (сценарий
// product-19): каждая ревизия несёт отпечаток входа, хеш политики, дату
// наряда и исполнителя, InputMaxOffset не убывает по цепочке, цепочка
// хешей цела (memstore.VerifyChain), а отпечаток последней ревизии совпадает
// с domain.ObservationDigest наблюдений рейса из истории.
func TestInputDigestAndChainProduct19(t *testing.T) {
	h := newHarness(t)
	pts := drive(t1Start, detourFwd, randomDts(71, 64), 30*time.Second)
	for i, m := range tripMessages(pts, "T1", true) {
		h.ingest([]ports.RawMessage{m}, pts[i].t.Add(time.Second))
	}
	h.advance(afterAll())
	hist := h.history("T1")
	if n, why := memstore.VerifyChain(hist); n != 0 {
		t.Fatalf("revision chain broken at %d: %s", n, why)
	}
	sha, _ := domain.DefaultPolicy("test-policy", 100).ContentSHA256()
	var offset int64
	for _, v := range hist {
		if v.InputDigest == "" || v.PolicySHA256 != sha || v.ServiceDate != "2026-03-01" || v.Actor != domain.ActorEngine || v.InputMaxOffset < offset {
			t.Fatalf("revision %d: digest %q policy %q date %q actor %q offset %d after %d", v.Revision, v.InputDigest, v.PolicySHA256, v.ServiceDate, v.Actor, v.InputMaxOffset, offset)
		}
		offset = v.InputMaxOffset
	}
	win, _ := h.eng.table().Window("T1")
	stored, _ := h.store.Range(context.Background(), tenant, device, win.Start, win.End)
	var own []domain.Observation
	for _, o := range stored {
		if assignedTo(h.eng.table(), device, o.EventTime, "T1") {
			own = append(own, o)
		}
	}
	want, _ := domain.ObservationDigest(own)
	if last := hist[len(hist)-1]; last.InputDigest != want {
		t.Fatalf("input digest %s, observation digest of the trip %s", last.InputDigest, want)
	}
}

// TestStaleCommitRetriesWholeStepStream09 проверяет stream-09: запись
// ревизии ядра A задержана, пока ядро B над тем же хранилищем записывает
// ревизию по большему набору точек; после конфликта A повторяет весь шаг
// (чтение истории, оценку, сравнение), а не записывает старую оценку:
// InputMaxOffset по цепочке не убывает, и последняя ревизия построена по
// всем точкам.
func TestStaleCommitRetriesWholeStepStream09(t *testing.T) {
	inner := memstore.NewRevisions()
	revs := &blockingRevisions{Revisions: inner, trip: "T1", entered: make(chan struct{}), release: make(chan struct{})}
	ledger, store := memstore.NewLedger(), memstore.NewObservations()
	clock := &fakeClock{t: t1Start.Add(10 * time.Minute)}
	mk := func(r ports.RevisionStore) *Engine {
		e, err := New(Config{TenantID: tenant, Plan: testPlan(), Policy: domain.DefaultPolicy("test-policy", 100),
			Sources: map[string]SourceConfig{source: {TenantID: tenant}}, Ledger: ledger, Observations: store, Revisions: r, Clock: clock.Now})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	a, b := mk(revs), mk(inner)
	pts := drive(t1Start, straightFwd, []int{10}, 0)
	msgs := tripMessages(pts, "T1", true)
	ctx := context.Background()
	if _, err := a.Ingest(ctx, msgs[:5], clock.Now()); err != nil {
		t.Fatal(err)
	}
	revs.armed.Store(true)
	done := make(chan error, 1)
	go func() {
		_, err := a.Ingest(ctx, msgs[5:40], clock.Now())
		done <- err
	}()
	select {
	case <-revs.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("fixture: the delayed step of A did not reach Commit")
	}
	if _, err := b.Ingest(ctx, msgs[40:60], clock.Now()); err != nil {
		t.Fatal(err)
	}
	close(revs.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	hist, _ := inner.History(ctx, tenant, "T1")
	var offset int64
	for _, v := range hist {
		if v.InputMaxOffset < offset {
			t.Fatalf("revision %d built from older input (%d < %d)", v.Revision, v.InputMaxOffset, offset)
		}
		offset = v.InputMaxOffset
	}
	if last := hist[len(hist)-1]; last.InputRevision != 60 {
		t.Fatalf("last revision used %d points, want 60", last.InputRevision)
	}
}

// panickyRevisions - хранилище ревизий, чтение которого по рейсу trip
// паникует, пока armed.
type panickyRevisions struct {
	*memstore.Revisions
	trip  string
	armed atomic.Bool
}

// Latest паникует для рейса trip при armed, иначе читает хранилище.
func (p *panickyRevisions) Latest(ctx context.Context, tenantID, tripID string) (domain.Verdict, bool, error) {
	if tripID == p.trip && p.armed.Load() {
		panic("injected failure")
	}
	return p.Revisions.Latest(ctx, tenantID, tripID)
}

// TestRecomputePanicStream13 проверяет stream-13: паника при пересчёте
// рейса T1 не останавливает пересчёт T2 той же пачки и не оставляет рейс
// «в пересчёте»: Ingest возвращает ошибку, T1 попадает в FailedTrips, а
// следующий пересчёт после устранения сбоя проходит и снимает признак.
func TestRecomputePanicStream13(t *testing.T) {
	revs := &panickyRevisions{Revisions: memstore.NewRevisions(), trip: "T1"}
	h := newHarnessWith(t, func(c *Config) { c.Revisions = revs })
	p1 := drive(t1Start, straightFwd, []int{10}, 0)
	p2 := drive(t2Start, straightRev, []int{10}, 0)
	batch := []ports.RawMessage{pointMsg(p1[3], msgOpt{id: "T1-4"}), pointMsg(p2[3], msgOpt{id: "T2-4"})}
	revs.armed.Store(true)
	h.clock.Set(p2[3].t.Add(time.Second))
	done := make(chan error, 1)
	go func() {
		_, err := h.eng.Ingest(context.Background(), batch, p2[3].t.Add(time.Second))
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, errRecomputePanic) {
			t.Fatalf("ingest error %v, want a recompute panic", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ingest hangs after a panic in recompute")
	}
	if _, ok, _ := h.eng.Trip(context.Background(), "T2"); !ok {
		t.Fatal("T2 was not recomputed after the panic of T1")
	}
	if f := h.eng.FailedTrips(); f["T1"] == "" {
		t.Fatalf("failed trips %v", f)
	}
	h.eng.mu.Lock()
	inflight := len(h.eng.inflight)
	h.eng.mu.Unlock()
	if inflight != 0 {
		t.Fatalf("%d trips left in flight", inflight)
	}
	revs.armed.Store(false)
	if ids, err := h.eng.Recompute(context.Background(), "T1"); err != nil || len(ids) != 1 {
		t.Fatalf("recompute after the fault: %v %v", ids, err)
	}
	if f := h.eng.FailedTrips(); len(f) != 0 {
		t.Fatalf("failed trips after a successful recompute %v", f)
	}
}

// TestSettleHonoursContextStream13 проверяет stream-13: Ingest ждёт
// пересчёт своего рейса, забранный другим вызовом, но отмена контекста
// (срок запроса) прерывает ожидание, а не оставляет запрос висеть, пока
// чужая запись ревизии задержана.
func TestSettleHonoursContextStream13(t *testing.T) {
	ledger := &pausingLedger{Ledger: memstore.NewLedger(), pauseID: "OTHER-1", paused: make(chan struct{}), resume: make(chan struct{})}
	revs := &blockingRevisions{Revisions: memstore.NewRevisions(), trip: "T1", entered: make(chan struct{}), release: make(chan struct{})}
	clock := &fakeClock{t: t1Start.Add(5 * time.Minute)}
	eng, err := New(Config{TenantID: tenant, Plan: testPlan(), Policy: domain.DefaultPolicy("test-policy", 100),
		Sources: map[string]SourceConfig{source: {TenantID: tenant}}, Ledger: ledger, Revisions: revs, Clock: clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	pts := drive(t1Start, straightFwd, randomDts(3, 64), 0)
	own := pointMsg(pts[3], msgOpt{id: "T1-4"})
	other := pointMsg(pts[4], msgOpt{id: "OTHER-1"})
	other.Payload = bytes.Replace(other.Payload, []byte(`"vehicle_id":"`+device+`"`), []byte(`"vehicle_id":"BUS7"`), 1)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := eng.Ingest(ctx, []ports.RawMessage{own, other}, pts[4].t.Add(time.Second))
		done <- err
	}()
	<-ledger.paused
	revs.armed.Store(true)
	go func() { _, _ = eng.Recompute(context.Background(), "T1") }()
	<-revs.entered
	close(ledger.resume)
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("ingest error %v, want the request deadline", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("settle ignored the request deadline")
	}
	close(revs.release)
}
