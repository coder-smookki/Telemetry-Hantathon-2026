package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"transitlab/internal/api"
	"transitlab/internal/domain"
	"transitlab/internal/engine"
	"transitlab/internal/ports"
)

// TestCheckIngestMode проверяет режимы приёма: engine и пустое значение
// допустимы, bus требует адреса NATS и строки подключения PostgreSQL,
// неизвестный режим отклоняется.
func TestCheckIngestMode(t *testing.T) {
	cases := []struct {
		name string
		cfg  config
		ok   bool
	}{
		{"default", config{}, true},
		{"engine", config{IngestMode: ingestModeEngine}, true},
		{"bus", config{IngestMode: ingestModeBus, NatsURL: "nats://127.0.0.1:4222", DatabaseURL: "postgres://db"}, true},
		{"bus without nats", config{IngestMode: ingestModeBus, DatabaseURL: "postgres://db"}, false},
		{"bus without database", config{IngestMode: ingestModeBus, NatsURL: "nats://127.0.0.1:4222"}, false},
		{"unknown", config{IngestMode: "kafka"}, false},
	}
	for _, tc := range cases {
		err := checkIngestMode(tc.cfg)
		if tc.ok != (err == nil) {
			t.Errorf("%s: err = %v, want ok=%v", tc.name, err, tc.ok)
		}
		if err != nil && !errors.Is(err, errConfig) {
			t.Errorf("%s: err = %v, want errConfig", tc.name, err)
		}
	}
	_, planPath := testPlan(t)
	keys := writeKeys(t, `{"`+testDispatcherKey+`": {"role": "dispatcher", "tenant_id": "default"}}`)
	cfg := config{Listen: "127.0.0.1:0", PlanPath: planPath, KeysPath: keys, TenantID: "default", ThresholdM: 100, HoldS: 15,
		FinalizeGraceS: -1, IngestMode: ingestModeBus, NatsURL: "nats://127.0.0.1:1"}
	if err := run(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), nil); !errors.Is(err, errConfig) {
		t.Fatalf("run in bus mode without database: err = %v, want errConfig", err)
	}
}

// fakeBus запоминает пачки, переданные публикатору режима брокера, и отдаёт
// подписчику канал уведомлений.
type fakeBus struct {
	mu      sync.Mutex
	batches [][]ports.RawMessage
	notes   chan ports.Notification
	tenants []string
}

// publish запоминает пачку и сообщает, что брокер сохранил все сообщения.
func (f *fakeBus) publish(_ context.Context, msgs []ports.RawMessage, _ time.Time) (ports.IngestResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.batches = append(f.batches, msgs)
	return ports.IngestResult{Accepted: len(msgs), LiveAdvanced: []string{}, Revised: []string{}}, nil
}

// subscribe запоминает арендатора подписки и возвращает канал уведомлений.
func (f *fakeBus) subscribe(_ context.Context, tenantID string) (<-chan ports.Notification, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tenants = append(f.tenants, tenantID)
	return f.notes, nil
}

// TestBusEngineThroughAPI проверяет ядро режима брокера за API: приём
// уходит в публикатор, а не в ядро процесса; чтение рейсов идёт из ядра
// чтения; шаг по времени через API отклоняется, ядро чтения рейсы не
// завершает; подписка возвращает канал брокера.
func TestBusEngineThroughAPI(t *testing.T) {
	p, _ := testPlan(t)
	inner, err := engine.New(engine.Config{TenantID: "default", Plan: p, Policy: domain.DefaultPolicy("test", 100)})
	if err != nil {
		t.Fatal(err)
	}
	fb := &fakeBus{notes: make(chan ports.Notification)}
	eng := busEngine{Engine: inner, publish: fb.publish, subscribe: fb.subscribe}
	keys := map[string]api.Key{testDispatcherKey: {Role: api.RoleDispatcher, TenantID: "default"}, testEngineerKey: {Role: api.RoleEngineer, TenantID: "default"}}
	srv := httptest.NewServer(api.New(eng, api.Options{Keys: keys, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}))
	defer srv.Close()
	trip := p.Trips[0]
	pat, _ := p.Pattern(trip.PatternID)
	point := map[string]any{"vehicle_id": trip.VehicleID, "timestamp": trip.PlannedStart.Format(time.RFC3339),
		"latitude": pat.Shape[0].Lat, "longitude": pat.Shape[0].Lon, "speed_kmh": 0, "course": 0, "event_id": "e1"}
	body, _ := json.Marshal([]any{point, point})
	do := func(method, path string, body []byte) (int, []byte) {
		req, err := http.NewRequest(method, srv.URL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		key := testDispatcherKey
		if strings.Contains(path, "telemetry") || strings.Contains(path, "recompute") {
			key = testEngineerKey
		}
		req.Header.Set(api.HeaderAPIKey, key)
		if body != nil {
			req.Header.Set("Content-Type", api.MediaJSON)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, raw
	}
	if code, raw := do(http.MethodPost, "/api/v1/telemetry?source_id=sim", body); code != http.StatusAccepted {
		t.Fatalf("ingest: status %d: %s", code, raw)
	}
	fb.mu.Lock()
	if len(fb.batches) != 1 || len(fb.batches[0]) != 2 || fb.batches[0][0].TenantID != "default" || fb.batches[0][0].SourceID != "sim" {
		t.Fatalf("published batches = %+v", fb.batches)
	}
	fb.mu.Unlock()
	if fleet, err := inner.Fleet(context.Background()); err != nil || len(fleet) != 0 {
		t.Fatalf("inner engine ingested in bus mode: fleet %v, err %v", fleet, err)
	}
	if code, raw := do(http.MethodGet, "/api/v1/trips", nil); code != http.StatusOK || !bytes.Contains(raw, []byte(trip.TripID)) {
		t.Fatalf("trips: status %d: %s", code, raw)
	}
	if code, raw := do(http.MethodPost, "/api/v1/lifecycle/advance", nil); code != http.StatusConflict || !bytes.Contains(raw, []byte(`"code":"NOT_SUPPORTED"`)) {
		t.Fatalf("advance: status %d, want 409 NOT_SUPPORTED: %s", code, raw)
	}
	zone := []byte(`{"center":{"lat":61,"lon":69},"radius_m":500,"from":"2026-11-28T00:00:00Z","to":"2026-11-28T01:00:00Z","reason":"глушение"}`)
	for _, c := range []struct {
		method, path string
		body         []byte
	}{
		{http.MethodPost, "/api/v1/trips/" + trip.TripID + "/recompute", nil},
		{http.MethodPost, "/api/v1/recompute", []byte(`{"from":"2026-11-28T00:00:00Z","to":"2026-11-28T01:00:00Z"}`)},
		{http.MethodPost, "/api/v1/zones", zone},
		{http.MethodDelete, "/api/v1/zones/zone-1", nil},
	} {
		if code, raw := do(c.method, c.path, c.body); code != http.StatusConflict || !bytes.Contains(raw, []byte(`"code":"NOT_SUPPORTED"`)) {
			t.Fatalf("%s %s: status %d, want 409 NOT_SUPPORTED: %s", c.method, c.path, code, raw)
		}
	}
	if _, err := eng.Advance(context.Background(), time.Now()); !errors.Is(err, errBusAdvance) {
		t.Fatalf("Advance err = %v, want errBusAdvance", err)
	}
	ch, err := eng.Subscribe(context.Background(), "default")
	fb.mu.Lock()
	tenants := slices.Clone(fb.tenants)
	fb.mu.Unlock()
	if err != nil || ch != (<-chan ports.Notification)(fb.notes) || len(tenants) == 0 || tenants[len(tenants)-1] != "default" {
		t.Fatalf("Subscribe returned another channel or tenant (err %v, tenants %v)", err, tenants)
	}
}

// TestJoinReady проверяет объединение проверок готовности: nil
// пропускается, первая ошибка возвращается.
func TestJoinReady(t *testing.T) {
	boom := errors.New("boom")
	calls := 0
	ok := func(context.Context) error { calls++; return nil }
	fail := func(context.Context) error { return boom }
	if err := joinReady(nil, ok)(context.Background()); err != nil || calls != 1 {
		t.Fatalf("err = %v, calls = %d", err, calls)
	}
	if err := joinReady(ok, fail, ok)(context.Background()); !errors.Is(err, boom) || calls != 2 {
		t.Fatalf("err = %v, calls = %d", err, calls)
	}
}
