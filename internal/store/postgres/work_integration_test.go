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
// отдаются по порядку записи и отмечаются в той же транзакции; ошибка
// публикации оставляет их неопубликованными; конкурентные ретрансляторы не
// получают одну строку дважды; уведомление содержит арендатора и ключ
// (TripID, Version).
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
	failing := func(context.Context, []OutboxMessage) error { return errors.New("broker down") }
	if n, err := st.RelayOutbox(ctx, 5, time.Now(), failing); err == nil || n != 0 {
		t.Fatalf("RelayOutbox with failing publish = %d, %v", n, err)
	}
	if n := count(t, pool, "SELECT count(*) FROM outbox WHERE published_at IS NULL"); n != trips {
		t.Fatalf("pending after failed publish = %d, want %d", n, trips)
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
			for {
				n, err := st.RelayOutbox(ctx, 3, time.Now(), func(_ context.Context, msgs []OutboxMessage) error {
					mu.Lock()
					defer mu.Unlock()
					for i, m := range msgs {
						if i > 0 && m.ID <= msgs[i-1].ID {
							return fmt.Errorf("claimed out of order: %d after %d", m.ID, msgs[i-1].ID)
						}
						seen[m.ID]++
						if first.TripID == "" {
							if err := json.Unmarshal(m.Payload, &first); err != nil {
								return err
							}
						}
					}
					time.Sleep(2 * time.Millisecond)
					return nil
				})
				if err != nil {
					errs <- err
					return
				}
				if n == 0 {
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
	if n, err := st.RelayOutbox(ctx, 10, time.Now(), failing); err != nil || n != 0 {
		t.Fatalf("RelayOutbox on an empty outbox = %d, %v; publish must not be called", n, err)
	}
}
