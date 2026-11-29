package e2e

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// TestClientRetriesRateLimited проверяет поведение клиента при пределе
// частоты: ответ 429 с Retry-After повторяется после паузы, и запрос
// завершается успешным ответом; другой неуспешный статус не повторяется
// (запрос к отсутствующему рейсу приходит на сервер ровно один раз).
func TestClientRetriesRateLimited(t *testing.T) {
	var calls, missing atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/trips/missing" {
			missing.Add(1)
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"code":"INVALID_PARAMETER","message":"x"}`))
			return
		}
		if calls.Add(1) < 3 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"code":"RATE_LIMITED","message":"too many requests, retry later"}`))
			return
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"accepted":1,"duplicates":0,"conflicts":0,"rejected":0,"live_advanced":[],"revised":[]}`))
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "e2e-ingest-key-00000001")
	start := time.Now()
	res, err := c.Ingest(context.Background(), "sim", "application/json", []byte(`[{"vehicle_id":"SYN-V1"}]`))
	if err != nil || res.Accepted != 1 || calls.Load() != 3 {
		t.Fatalf("result %+v err %v calls %d", res, err, calls.Load())
	}
	if elapsed := time.Since(start); elapsed < 2*time.Second {
		t.Fatalf("retried without waiting Retry-After: %s", elapsed)
	}
	_, err = c.Trip(context.Background(), "missing")
	var se *StatusError
	if !errors.As(err, &se) || se.Status != http.StatusBadRequest || missing.Load() != 1 {
		t.Fatalf("non-429 error retried or lost: %v, requests %d", err, missing.Load())
	}
}

// TestAdvanceOrSettleBusMode проверяет остаток волны 4 (e2e в режиме
// брокера): ответ 409 на перевод рейсов в FINISHED означает, что рейсы
// завершает рабочий процесс приёма; клиент ждёт, пока все рейсы станут
// FINISHED с окончательной ревизией и состояние перестанет меняться;
// без завершения в срок - ErrNotSettled; в режиме ядра ответ Advance
// возвращается как есть.
func TestAdvanceOrSettleBusMode(t *testing.T) {
	var polls atomic.Int32
	finishAfter := int32(3)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/lifecycle/advance":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"code":"NOT_SUPPORTED","message":"рейсы завершает рабочий процесс приёма"}`))
		case "/api/v1/trips":
			n := polls.Add(1)
			state, status, revision := "IN_PROGRESS", "PROVISIONAL", 1
			if n >= finishAfter {
				state, status, revision = "FINISHED", "FINAL", 2
			}
			_, _ = w.Write([]byte(`{"items":[{"trip_id":"T1","tenant_id":"t1","lifecycle":"` + state + `","status":"` + status +
				`","result":"PASS","revision":` + string(rune('0'+revision)) + `,"reason_codes":[]}],"next_cursor":""}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL, "e2e-dispatcher-key-0001")
	out, err := c.AdvanceOrSettle(context.Background(), time.Time{}, Settle{Poll: 20 * time.Millisecond, Quiet: 100 * time.Millisecond, Timeout: 5 * time.Second})
	if err != nil || !out.BusMode || polls.Load() < finishAfter+2 {
		t.Fatalf("AdvanceOrSettle = %+v, %v after %d polls", out, err, polls.Load())
	}
	polls.Store(0)
	finishAfter = 1 << 20
	_, err = c.AdvanceOrSettle(context.Background(), time.Time{}, Settle{Poll: 10 * time.Millisecond, Quiet: 50 * time.Millisecond, Timeout: 200 * time.Millisecond})
	if !errors.Is(err, ErrNotSettled) {
		t.Fatalf("trips never finished: %v, want ErrNotSettled", err)
	}
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"as_of":"2026-11-28T10:00:00Z","revised":["T1"]}`))
	}))
	defer engine.Close()
	out, err = NewClient(engine.URL, "e2e-dispatcher-key-0001").AdvanceOrSettle(context.Background(), time.Time{}, Settle{})
	if err != nil || out.BusMode || len(out.Result.Revised) != 1 {
		t.Fatalf("engine mode = %+v, %v", out, err)
	}
}
