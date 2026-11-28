package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"transitlab/internal/domain"
)

// TestCoalesceDirty проверяет объединение новых наблюдений в интервалы по
// устройству: границы - наименьшее и наибольшее время, порядок ключей
// побайтовый, наблюдения без времени измерения работы не создают.
func TestCoalesceDirty(t *testing.T) {
	base := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	at := func(tenant, device string, s int) domain.Observation {
		return domain.Observation{TenantID: tenant, DeviceID: device, EventTime: base.Add(time.Duration(s) * time.Second)}
	}
	noTime := domain.Observation{TenantID: "t1", DeviceID: "Z"}
	got := coalesceDirty([]domain.Observation{
		at("t1", "b", 50), at("t1", "a", 30), noTime, at("t1", "b", 10), at("t0", "b", 5), at("t1", "a", 30), at("t1", "b", 70),
	})
	want := []DirtyRange{
		{TenantID: "t0", DeviceID: "b", From: base.Add(5 * time.Second), To: base.Add(5 * time.Second)},
		{TenantID: "t1", DeviceID: "a", From: base.Add(30 * time.Second), To: base.Add(30 * time.Second)},
		{TenantID: "t1", DeviceID: "b", From: base.Add(10 * time.Second), To: base.Add(70 * time.Second)},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("coalesceDirty mismatch (-want +got):\n%s", diff)
	}
	if got := coalesceDirty([]domain.Observation{noTime}); len(got) != 0 {
		t.Fatalf("observations without event time gave %v, want no work", got)
	}
}

// TestIngestBatchContext проверяет передачу идентификатора пачки через
// контекст и пустое значение без него.
func TestIngestBatchContext(t *testing.T) {
	if got := IngestBatch(context.Background()); got != "" {
		t.Fatalf("IngestBatch without value = %q, want empty", got)
	}
	ctx := WithIngestBatch(context.Background(), "live-7")
	if got := IngestBatch(ctx); got != "live-7" {
		t.Fatalf("IngestBatch = %q, want live-7", got)
	}
	if got := IngestBatch(WithIngestBatch(ctx, "late-1")); got != "late-1" {
		t.Fatalf("nested IngestBatch = %q, want late-1", got)
	}
}

// TestWorkInputValidation проверяет отказ до обращения к базе: пустая пачка
// в CompleteBatch, неположительный limit, нулевое время публикации.
func TestWorkInputValidation(t *testing.T) {
	s := New(nil, WithDirtyRanges())
	if !s.dirty {
		t.Fatal("WithDirtyRanges did not enable dirty ranges")
	}
	ctx := context.Background()
	if _, err := s.CompleteBatch(ctx, ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("CompleteBatch(\"\") = %v, want ErrInvalidInput", err)
	}
	if _, err := s.PendingDirtyRanges(ctx, time.Time{}, 0); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("PendingDirtyRanges(limit 0) = %v, want ErrInvalidInput", err)
	}
	if n, err := s.CompleteDirtyRanges(ctx, nil); n != 0 || err != nil {
		t.Fatalf("CompleteDirtyRanges(nil) = %d, %v; want 0, nil", n, err)
	}
	publish := func(context.Context, []OutboxMessage) error { return nil }
	if _, err := s.RelayOutbox(ctx, 0, time.Now(), publish); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("RelayOutbox(limit 0) = %v, want ErrInvalidInput", err)
	}
	if _, err := s.RelayOutbox(ctx, 10, time.Time{}, publish); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("RelayOutbox(zero time) = %v, want ErrInvalidInput", err)
	}
	if New(nil).dirty {
		t.Fatal("New without options enabled dirty ranges")
	}
}
