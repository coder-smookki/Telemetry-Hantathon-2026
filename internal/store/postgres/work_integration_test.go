//go:build integration

package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// TestDirtyRangesWrittenWithObservations проверяет, что работа пересчёта
// пишется в той же транзакции, что и новое наблюдение: Record и RecordBatch
// с WithDirtyRanges создают строки с пачкой из контекста, повтор и
// наблюдение без времени измерения работы не создают, откат пачки не
// оставляет ни наблюдений, ни работы, а CompleteBatch и CompleteDirtyRanges
// удаляют только свою работу.
func TestDirtyRangesWrittenWithObservations(t *testing.T) {
	ctx := context.Background()
	plain, pool := newTestStore(t)
	st := New(pool, WithDirtyRanges())
	base := time.Date(2026, 11, 28, 6, 0, 0, 0, time.UTC)

	if _, _, err := plain.Record(ctx, fixtureObservation("plain-1", base), "h-plain", []byte("p")); err != nil {
		t.Fatal(err)
	}
	if n := count(t, pool, "SELECT count(*) FROM dirty_ranges"); n != 0 {
		t.Fatalf("store without WithDirtyRanges wrote %d dirty ranges", n)
	}

	single := WithIngestBatch(ctx, "single-1")
	if out, _, err := st.Record(single, fixtureObservation("r-1", base.Add(time.Minute)), "h-r1", []byte("r1")); err != nil || out != ports.LedgerNew {
		t.Fatalf("Record = %v, %v", out, err)
	}
	if out, _, err := st.Record(single, fixtureObservation("r-1", base.Add(time.Minute)), "h-r1", []byte("r1")); err != nil || out != ports.LedgerDuplicate {
		t.Fatalf("Record duplicate = %v, %v", out, err)
	}
	noTime := fixtureObservation("r-2", time.Time{})
	if out, _, err := st.Record(single, noTime, "h-r2", []byte("r2")); err != nil || out != ports.LedgerNew {
		t.Fatalf("Record without event time = %v, %v", out, err)
	}
	if n := count(t, pool, "SELECT count(*) FROM dirty_ranges WHERE batch_id = 'single-1'"); n != 1 {
		t.Fatalf("dirty ranges of single-1 = %d, want 1 (duplicate and untimed point add none)", n)
	}

	other := fixtureObservation("b-3", base.Add(3*time.Minute))
	other.DeviceID = "bus-2"
	items := []LedgerItem{
		{Observation: fixtureObservation("b-1", base.Add(10*time.Minute)), PayloadSHA256: "h-b1", Raw: []byte("b1")},
		{Observation: fixtureObservation("b-2", base.Add(2*time.Minute)), PayloadSHA256: "h-b2", Raw: []byte("b2")},
		{Observation: other, PayloadSHA256: "h-b3", Raw: []byte("b3")},
		{Observation: fixtureObservation("r-1", base.Add(time.Minute)), PayloadSHA256: "h-r1", Raw: []byte("r1")},
	}
	if _, err := st.RecordBatch(WithIngestBatch(ctx, "batch-1"), items); err != nil {
		t.Fatal(err)
	}
	pending, err := st.PendingDirtyRanges(ctx, time.Time{}, 100)
	if err != nil {
		t.Fatal(err)
	}
	var batch1 []DirtyRange
	for _, d := range pending {
		if d.BatchID == "batch-1" {
			batch1 = append(batch1, d)
		}
	}
	if len(batch1) != 2 {
		t.Fatalf("batch-1 ranges = %+v, want one per device", batch1)
	}
	if d := batch1[0]; d.DeviceID != "bus-1" || !d.From.Equal(base.Add(2*time.Minute)) || !d.To.Equal(base.Add(10*time.Minute)) {
		t.Fatalf("bus-1 range = %+v, want [06:02, 06:10]", d)
	}
	if d := batch1[1]; d.DeviceID != "bus-2" || !d.From.Equal(base.Add(3*time.Minute)) || !d.To.Equal(d.From) {
		t.Fatalf("bus-2 range = %+v, want [06:03, 06:03]", d)
	}

	bad := []LedgerItem{
		{Observation: fixtureObservation("x-1", base.Add(20*time.Minute)), PayloadSHA256: "h-x1", Raw: []byte("x1")},
		{Observation: fixtureObservation("x-2\x00", base.Add(21*time.Minute)), PayloadSHA256: "h-x2", Raw: []byte("x2")},
	}
	if _, err := st.RecordBatch(WithIngestBatch(ctx, "batch-bad"), bad); err == nil {
		t.Fatal("RecordBatch with a NUL byte succeeded")
	}
	if n := count(t, pool, "SELECT count(*) FROM dirty_ranges WHERE batch_id = 'batch-bad'"); n != 0 {
		t.Fatalf("rolled back batch left %d dirty ranges", n)
	}
	if n := count(t, pool, "SELECT count(*) FROM observations WHERE event_id = 'x-1'"); n != 0 {
		t.Fatalf("rolled back batch left %d observations", n)
	}

	total, oldest, err := st.DirtyBacklog(ctx)
	if err != nil || total != 3 || oldest.IsZero() {
		t.Fatalf("DirtyBacklog = %d, %v, %v; want 3 rows", total, oldest, err)
	}
	if old, err := st.PendingDirtyRanges(ctx, oldest.Add(-time.Hour), 100); err != nil || len(old) != 0 {
		t.Fatalf("PendingDirtyRanges before the oldest row = %v, %v; want none", old, err)
	}
	if n, err := st.CompleteBatch(ctx, "batch-1"); err != nil || n != 2 {
		t.Fatalf("CompleteBatch(batch-1) = %d, %v; want 2", n, err)
	}
	rest, err := st.PendingDirtyRanges(ctx, time.Time{}, 100)
	if err != nil || len(rest) != 1 || rest[0].BatchID != "single-1" {
		t.Fatalf("pending after CompleteBatch = %+v, %v", rest, err)
	}
	if n, err := st.CompleteDirtyRanges(ctx, []int64{rest[0].ID, 1 << 40}); err != nil || n != 1 {
		t.Fatalf("CompleteDirtyRanges = %d, %v; want 1", n, err)
	}
	if total, _, err := st.DirtyBacklog(ctx); err != nil || total != 0 {
		t.Fatalf("backlog after completion = %d, %v", total, err)
	}
}

// TestRelayOutboxClaimsOnce проверяет ретрансляцию outbox: сообщения
// отдаются по порядку записи, конкурентные ретрансляторы не получают одну
// строку дважды, уведомление содержит арендатора и ключ (TripID, Version),
// пустая очередь не вызывает публикацию.
func TestRelayOutboxClaimsOnce(t *testing.T) {
	ctx := context.Background()
	st, pool := newTestStore(t)
	const trips = 30
	for i := 0; i < trips; i++ {
		v := fixtureVerdict(fmt.Sprintf("relay-%02d", i), domain.TriUnknown)
		v.TenantID, v.VehicleID = "t1", "bus-1"
		if _, err := st.Commit(ctx, v, 0); err != nil {
			t.Fatal(err)
		}
	}
	var mu sync.Mutex
	seen := map[int64]int{}
	var first ports.Notification
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			opt := RelayOptions{Owner: fmt.Sprintf("relay-%d", w)}
			for {
				res, err := st.RelayOutbox(ctx, 3, time.Now(), opt, func(_ context.Context, msgs []OutboxMessage) []error {
					mu.Lock()
					defer mu.Unlock()
					out := make([]error, len(msgs))
					for i, m := range msgs {
						if i > 0 && m.ID <= msgs[i-1].ID {
							out[i] = fmt.Errorf("claimed out of order: %d after %d", m.ID, msgs[i-1].ID)
						}
						seen[m.ID]++
						if first.TripID == "" {
							if err := json.Unmarshal(m.Payload, &first); err != nil {
								out[i] = err
							}
						}
					}
					time.Sleep(2 * time.Millisecond)
					return out
				})
				switch {
				case err != nil:
					errs <- err
					return
				case res.Retried > 0 || res.Dead > 0:
					errs <- fmt.Errorf("unexpected publish errors: %v", res.Errors)
					return
				case res.Claimed == 0:
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if len(seen) != trips {
		t.Fatalf("relayed %d distinct rows, want %d", len(seen), trips)
	}
	for id, n := range seen {
		if n != 1 {
			t.Fatalf("outbox row %d relayed %d times by concurrent relays", id, n)
		}
	}
	if n := count(t, pool, "SELECT count(*) FROM outbox WHERE published_at IS NULL"); n != 0 {
		t.Fatalf("pending after relay = %d", n)
	}
	if first.Kind != TopicTripRevised || first.TenantID != "t1" || first.Version != 1 || first.TripID == "" {
		t.Fatalf("relayed notification = %+v, want trip.revised for tenant t1, version 1", first)
	}
	called := false
	res, err := st.RelayOutbox(ctx, 10, time.Now(), RelayOptions{Owner: "relay-x"}, func(_ context.Context, msgs []OutboxMessage) []error {
		called = true
		return make([]error, len(msgs))
	})
	if err != nil || res.Claimed != 0 || called {
		t.Fatalf("RelayOutbox on an empty outbox = %+v, %v, publish called %v", res, err, called)
	}
}

// TestRelayOutboxStream20 проверяет stream-20 (бэклог 20): публикация
// идёт вне транзакции с блокировкой строк (во время publish строки можно
// заблокировать из другого соединения без ожидания) и ограничена сроком
// PublishTimeout; временная ошибка оставляет сообщение с паузой повтора и
// счётчиком попыток; «ядовитое» сообщение (ErrPoisonMessage) становится
// мёртвым письмом, а остальные сообщения страницы публикуются; строку с
// истёкшей арендой упавшего ретранслятора берёт другой.
func TestRelayOutboxStream20(t *testing.T) {
	ctx := context.Background()
	st, pool := newTestStore(t)
	for i := 0; i < 3; i++ {
		v := fixtureVerdict(fmt.Sprintf("s20-%d", i), domain.TriUnknown)
		if _, err := st.Commit(ctx, v, 0); err != nil {
			t.Fatal(err)
		}
	}
	opt := RelayOptions{Owner: "relay-a", PublishTimeout: 200 * time.Millisecond}

	started := time.Now()
	res, err := st.RelayOutbox(ctx, 10, time.Now(), opt, func(pctx context.Context, msgs []OutboxMessage) []error {
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Error(err)
			return make([]error, len(msgs))
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if _, err := tx.Exec(ctx, "SELECT id FROM outbox WHERE id = $1 FOR UPDATE NOWAIT", msgs[0].ID); err != nil {
			t.Errorf("outbox row is locked during publish: %v", err)
		}
		<-pctx.Done()
		out := make([]error, len(msgs))
		for i := range out {
			out[i] = pctx.Err()
		}
		return out
	})
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("publish waited %v, want the 200 ms publish timeout", elapsed)
	}
	if res.Claimed != 3 || res.Retried != 3 || res.Published != 0 || res.Dead != 0 {
		t.Fatalf("timed out publish = %+v, want 3 retried", res)
	}
	if n := count(t, pool, "SELECT count(*) FROM outbox WHERE attempts = 1 AND next_attempt_at > now() AND claimed_by IS NULL AND last_error <> ''"); n != 3 {
		t.Fatalf("rows scheduled for retry = %d, want 3", n)
	}
	res, err = st.RelayOutbox(ctx, 10, time.Now(), opt, func(_ context.Context, msgs []OutboxMessage) []error {
		return make([]error, len(msgs))
	})
	if err != nil || res.Claimed != 0 {
		t.Fatalf("relay during the retry pause = %+v, %v; want nothing claimed", res, err)
	}
	if _, err := pool.Exec(ctx, "UPDATE outbox SET next_attempt_at = NULL"); err != nil {
		t.Fatal(err)
	}

	var poison int64
	res, err = st.RelayOutbox(ctx, 10, time.Now(), opt, func(_ context.Context, msgs []OutboxMessage) []error {
		out := make([]error, len(msgs))
		poison = msgs[1].ID
		out[1] = fmt.Errorf("%w: message exceeds the broker limit", ErrPoisonMessage)
		return out
	})
	if err != nil || res.Published != 2 || res.Dead != 1 || res.Retried != 0 {
		t.Fatalf("relay with a poison message = %+v, %v; want 2 published and 1 dead", res, err)
	}
	dead, err := st.DeadOutbox(ctx, 10)
	if err != nil || len(dead) != 1 || dead[0].ID != poison || dead[0].Attempts != 2 || dead[0].LastError == "" || dead[0].DeadAt.IsZero() {
		t.Fatalf("dead letters = %+v, %v", dead, err)
	}
	pending, _, deadCount, err := st.OutboxBacklog(ctx)
	if err != nil || pending != 0 || deadCount != 1 {
		t.Fatalf("OutboxBacklog = %d pending, %d dead, %v", pending, deadCount, err)
	}

	v := fixtureVerdict("s20-lease", domain.TriUnknown)
	if _, err := st.Commit(ctx, v, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE outbox SET claimed_by = 'crashed', claimed_until = clock_timestamp() + interval '1 hour' WHERE published_at IS NULL AND dead_at IS NULL"); err != nil {
		t.Fatal(err)
	}
	res, err = st.RelayOutbox(ctx, 10, time.Now(), opt, func(_ context.Context, msgs []OutboxMessage) []error { return make([]error, len(msgs)) })
	if err != nil || res.Claimed != 0 {
		t.Fatalf("relay while another relay holds the lease = %+v, %v", res, err)
	}
	if _, err := pool.Exec(ctx, "UPDATE outbox SET claimed_until = clock_timestamp() - interval '1 second' WHERE claimed_by = 'crashed'"); err != nil {
		t.Fatal(err)
	}
	res, err = st.RelayOutbox(ctx, 10, time.Now(), opt, func(_ context.Context, msgs []OutboxMessage) []error { return make([]error, len(msgs)) })
	if err != nil || res.Claimed != 1 || res.Published != 1 {
		t.Fatalf("relay after the lease expired = %+v, %v; want the row taken over", res, err)
	}
	if _, err := st.RelayOutbox(ctx, 10, time.Now(), opt, func(context.Context, []OutboxMessage) []error { return nil }); err != nil {
		t.Fatalf("relay of an empty outbox with a nil result = %v", err)
	}
	if err := commitOne(ctx, st, "s20-mismatch"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.RelayOutbox(ctx, 10, time.Now(), opt, func(context.Context, []OutboxMessage) []error { return nil }); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("publish with a wrong number of results = %v, want ErrInvalidInput", err)
	}
}

// commitOne записывает первую ревизию рейса tripID с образцом вердикта.
func commitOne(ctx context.Context, st *Store, tripID string) error {
	_, err := st.Commit(ctx, fixtureVerdict(tripID, domain.TriUnknown), 0)
	return err
}
