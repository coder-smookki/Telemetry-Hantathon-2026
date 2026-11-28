package engine

import (
	"bytes"
	"context"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/memstore"
	"transitlab/internal/ports"
)

// TestU03OpenGapIsEvidence проверяет доказательную часть U03: данные
// пропадают через 9 минут после начала 20-минутного рейса. Завершённый рейс
// несёт открытый разрыв до конца окна как событие OBSERVATION_GAP и в числе
// разрывов; досылка остальных точек закрывает разрыв, и причина новой
// ревизии называет снятое событие.
func TestU03OpenGapIsEvidence(t *testing.T) {
	h := newHarness(t)
	pts := drive(t1Start, straightFwd, randomDts(13, 64), 30*time.Second)
	msgs := tripMessages(pts, "T1", true)
	cut := 0
	for i, p := range pts {
		if p.t.After(t1Start.Add(9 * time.Minute)) {
			cut = i
			break
		}
		h.ingest(msgs[i:i+1], p.t.Add(time.Second))
	}
	h.advance(t1End.Add(15 * time.Minute))
	v := h.latest("T1")
	if v.Status != domain.StatusFinal || v.C.State != domain.TriUnknown {
		t.Fatalf("verdict %+v", Canonical(v))
	}
	open := 0
	for _, g := range v.Gaps {
		if g.Type == domain.EventObservationGap && strings.Contains(g.Note, "открытый разрыв") {
			open++
		}
	}
	if open == 0 || v.Coverage.GapCount < open {
		t.Fatalf("open gap missing from the evidence: gaps %+v gap_count %d", v.Gaps, v.Coverage.GapCount)
	}
	h.ingest(msgs[cut:], t1End.Add(16*time.Minute))
	v = h.latest("T1")
	if len(v.Gaps) != 0 || !strings.Contains(v.ChangeReason, "OBSERVATION_GAP removed") {
		t.Fatalf("backfill must remove the open gap: gaps %+v reason %q", v.Gaps, v.ChangeReason)
	}
}

// TestLastTripArrivalInGapNoFalseOffRoute проверяет последний рейс дня (окно
// до планового окончания + 900 с): разрыв 180 с начинается за 400 м до
// конечной и заканчивается, когда автобус уже в 1.4 км назад по линии, где
// он стоит. Все точки на линии, поэтому ложного OFF_ROUTE нет.
func TestLastTripArrivalInGapNoFalseOffRoute(t *testing.T) {
	h := newHarness(t)
	path := [][2]float64{{lineLenM, 0}, {0, 0}, {1400, 0}}
	var keep []point
	for _, p := range drive(t2Start, path, randomDts(21, 64), 10*time.Minute) {
		if s := p.t.Sub(t2Start).Seconds() * busMps; s > lineLenM-400 && s < lineLenM+1400 {
			continue
		}
		keep = append(keep, p)
	}
	msgs := tripMessages(keep, "T2", true)
	for i, p := range keep {
		h.ingest(msgs[i:i+1], p.t.Add(time.Second))
	}
	h.advance(t2End.Add(16 * time.Minute))
	v := h.latest("T2")
	if v.Status != domain.StatusFinal || hasViolation(v, domain.EventOffRoute) || v.C.State == domain.TriFail || v.Result != domain.TriPass {
		t.Fatalf("arrival in a gap gave %+v", Canonical(v))
	}
}

// TestRevisionsIsolatedByTenant проверяет ядра двух арендаторов с одним
// планом над общим хранилищем ревизий: арендатор A принимает данные T1 и
// получает PASS, арендатор B завершает свой T1 без данных. Цепочки ревизий
// не смешиваются: T1 арендатора A сохраняет свою последнюю ревизию с PASS,
// а T1 арендатора B начинает собственную цепочку с ревизии 1.
func TestRevisionsIsolatedByTenant(t *testing.T) {
	revs := memstore.NewRevisions()
	clock := &fakeClock{t: t1Start}
	mk := func(tenantID string) *Engine {
		eng, err := New(Config{TenantID: tenantID, Plan: testPlan(), Policy: domain.DefaultPolicy("test-policy", 100),
			Sources: map[string]SourceConfig{source: {TenantID: tenantID}}, Revisions: revs, Clock: clock.Now})
		if err != nil {
			t.Fatal(err)
		}
		return eng
	}
	a, b := mk(tenant), mk("t2")
	pts := drive(t1Start, straightFwd, randomDts(5, 64), 30*time.Second)
	ctx := context.Background()
	for i, m := range tripMessages(pts, "T1", true) {
		clock.Set(pts[i].t.Add(time.Second))
		if _, err := a.Ingest(ctx, []ports.RawMessage{m}, pts[i].t.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	clock.Set(t1End.Add(15 * time.Minute))
	if _, err := a.Advance(ctx, t1End.Add(15*time.Minute)); err != nil {
		t.Fatal(err)
	}
	va, ok, err := a.Trip(ctx, "T1")
	if err != nil || !ok || va.Result != domain.TriPass || va.TenantID != tenant {
		t.Fatalf("tenant A verdict before B: %+v %v", Canonical(va), err)
	}
	if _, err := b.Advance(ctx, t1End.Add(15*time.Minute)); err != nil {
		t.Fatal(err)
	}
	after, _, _ := a.Trip(ctx, "T1")
	if after.Revision != va.Revision || after.TenantID != tenant || after.Result != domain.TriPass {
		t.Fatalf("tenant B overwrote tenant A: revision %d tenant %s result %s", after.Revision, after.TenantID, after.Result)
	}
	vb, ok, _ := b.Trip(ctx, "T1")
	if !ok || vb.TenantID != "t2" || vb.Revision != 1 || vb.Result != domain.TriFail {
		t.Fatalf("tenant B verdict %+v", Canonical(vb))
	}
	if hist, _ := a.Revisions(ctx, "T1"); len(hist) != va.Revision {
		t.Fatalf("tenant A history has %d revisions, want %d", len(hist), va.Revision)
	}
}

// pausingLedger - журнал, который останавливает запись сообщения pauseID до
// сигнала resume.
type pausingLedger struct {
	*memstore.Ledger
	pauseID string
	paused  chan struct{}
	resume  chan struct{}
}

func (l *pausingLedger) Record(ctx context.Context, obs domain.Observation, sum string, raw []byte) (ports.LedgerOutcome, ports.LedgerEntry, error) {
	if obs.EventID == l.pauseID {
		close(l.paused)
		<-l.resume
	}
	return l.Ledger.Record(ctx, obs, sum, raw)
}

// blockingRevisions - хранилище ревизий, которое после armed задерживает
// запись ревизии рейса trip до сигнала release.
type blockingRevisions struct {
	*memstore.Revisions
	trip    string
	armed   atomic.Bool
	entered chan struct{}
	release chan struct{}
}

func (r *blockingRevisions) Commit(ctx context.Context, v domain.Verdict, expected int) (domain.Verdict, error) {
	if v.TripID == r.trip && r.armed.CompareAndSwap(true, false) {
		close(r.entered)
		<-r.release
	}
	return r.Revisions.Commit(ctx, v, expected)
}

// TestIngestWaitsForConcurrentRecompute проверяет L09 при нескольких
// горутинах приёма: отметку рейса T1, сделанную пачкой, забирает
// конкурентный пересчёт, запись ревизии которого задержана. Ingest этой
// пачки не возвращается, пока ревизия T1 с её данными не сохранена: иначе
// рабочий процесс удалил бы работу пачки и подтвердил её брокеру до
// сохранения решения, и сбой в этот момент потерял бы пересчёт.
func TestIngestWaitsForConcurrentRecompute(t *testing.T) {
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
	ctx := context.Background()
	done := make(chan error, 1)
	go func() {
		_, err := eng.Ingest(ctx, []ports.RawMessage{own, other}, pts[4].t.Add(time.Second))
		done <- err
	}()
	<-ledger.paused
	revs.armed.Store(true)
	go func() {
		if _, err := eng.Recompute(ctx, "T1"); err != nil {
			t.Error(err)
		}
	}()
	<-revs.entered
	close(ledger.resume)
	select {
	case err := <-done:
		t.Fatalf("Ingest returned (err %v) while the revision of its trip T1 was not saved", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(revs.release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Ingest did not return after the concurrent recompute finished")
	}
	v, ok, err := eng.Trip(ctx, "T1")
	if err != nil || !ok || v.InputRevision < 1 {
		t.Fatalf("T1 revision with the batch data: %+v %v %v", Canonical(v), ok, err)
	}
}

// TestReviewQueueBoundedPerTenant проверяет, что очередь разбора арендатора
// ограничена новейшими ReviewLimit наблюдениями и не влияет на очередь
// другого арендатора: поток точек арендатора без плана не растит память
// без предела и не вытесняет разбор арендатора плана.
func TestReviewQueueBoundedPerTenant(t *testing.T) {
	h := newHarnessWith(t, func(c *Config) {
		c.ReviewLimit = 5
		c.Sources["flood"] = SourceConfig{TenantID: "t2"}
	})
	own := pointMsg(point{t: t1Start.Add(-3 * time.Hour), x: 10}, msgOpt{id: "OWN-1"})
	h.ingest([]ports.RawMessage{own}, t1Start.Add(-3*time.Hour+time.Second))
	for i := 0; i < 20; i++ {
		m := pointMsg(point{t: t1Start.Add(time.Duration(i) * time.Second), x: float64(i)}, msgOpt{id: "F-" + strconv.Itoa(i)})
		m.TenantID, m.SourceID = "t2", "flood"
		h.ingest([]ports.RawMessage{m}, t1Start.Add(time.Duration(i)*time.Second+time.Second))
	}
	got, err := h.eng.Review(context.Background(), "t2")
	if err != nil || len(got) != 5 || got[0].EventID != "F-15" || got[4].EventID != "F-19" {
		t.Fatalf("t2 review queue must keep the newest 5 in receive order: %+v %v", got, err)
	}
	mine, _ := h.eng.Review(context.Background(), tenant)
	if len(mine) != 1 || mine[0].EventID != "OWN-1" {
		t.Fatalf("t1 review queue affected by t2: %+v", mine)
	}
}
