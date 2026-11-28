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
