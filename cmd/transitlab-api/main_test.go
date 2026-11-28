package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"transitlab/internal/api"
	"transitlab/internal/domain"
	"transitlab/internal/ports"
	"transitlab/internal/sim"
)

const (
	testDispatcherKey = "dispatcher-key-0123456789"
	testViewerKey     = "viewer-key-0123456789abc"
	testEngineerKey   = "engineer-key-0123456789ab"
)

func testPlan(t *testing.T) (domain.Plan, string) {
	t.Helper()
	cfg := sim.DefaultScenario().Builtin
	cfg.Vehicles, cfg.RoundTrips = 1, 1
	p, err := sim.NewBuiltinPlan(cfg)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return p, path
}

func writeKeys(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "keys.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestReadKeys проверяет чтение файла ключей: корректный ключ принимается,
// короткий ключ, неизвестная роль и пустой арендатор отклоняются.
func TestReadKeys(t *testing.T) {
	cases := []struct {
		name string
		body string
		ok   bool
	}{
		{"valid", `{"` + testDispatcherKey + `": {"role": "dispatcher", "tenant_id": "default"}}`, true},
		{"short key", `{"short": {"role": "viewer", "tenant_id": "default"}}`, false},
		{"unknown role", `{"` + testDispatcherKey + `": {"role": "root", "tenant_id": "default"}}`, false},
		{"empty tenant", `{"` + testDispatcherKey + `": {"role": "viewer"}}`, false},
		{"empty object", `{}`, false},
		{"not an object", `["x"]`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := readKeys(writeKeys(t, tc.body))
			if tc.ok != (err == nil) {
				t.Fatalf("err = %v, want ok=%v", err, tc.ok)
			}
			if err != nil && !errors.Is(err, errConfig) {
				t.Fatalf("err = %v, want errConfig", err)
			}
			if err != nil && strings.Contains(err.Error(), testDispatcherKey) {
				t.Fatal("error message leaks the key value")
			}
		})
	}
	if _, err := readKeys(""); !errors.Is(err, errConfig) {
		t.Fatalf("missing path: err = %v", err)
	}
}

// TestParseSourcesAndDevices проверяет разбор флагов -source-tz и
// -device-patterns и отказ на некорректных значениях.
func TestParseSourcesAndDevices(t *testing.T) {
	p, _ := testPlan(t)
	src, err := parseSources([]string{"ctrl-rzv=UTC", "local=+05:00", "named=Asia/Yekaterinburg"}, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if src["ctrl-rzv"].Location != time.UTC || src["local"].TenantID != "t1" {
		t.Fatalf("sources = %+v", src)
	}
	if _, off := time.Date(2026, 1, 1, 0, 0, 0, 0, src["local"].Location).Zone(); off != 5*3600 {
		t.Fatalf("offset = %d", off)
	}
	for _, bad := range []string{"ctrl-rzv", "=UTC", "x=Mars/Base", "x=+5"} {
		if _, err := parseSources([]string{bad}, "t1"); !errors.Is(err, errConfig) {
			t.Errorf("parseSources(%q) err = %v, want errConfig", bad, err)
		}
	}
	dev, err := parseDevicePatterns([]string{"BUS-1=*", "BUS-2=SYN-1-R"}, p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(dev["BUS-1"], ",") != "SYN-1-F,SYN-1-R" || strings.Join(dev["BUS-2"], ",") != "SYN-1-R" {
		t.Fatalf("devices = %v", dev)
	}
	for _, bad := range []string{"BUS-1", "BUS-1=", "=SYN-1-F", "BUS-1=NOPE"} {
		if _, err := parseDevicePatterns([]string{bad}, p); !errors.Is(err, errConfig) {
			t.Errorf("parseDevicePatterns(%q) err = %v, want errConfig", bad, err)
		}
	}
}

// TestBuildPolicy проверяет политику из флагов: порог, удержание, допуск
// завершения и отказ на неположительном пороге.
func TestBuildPolicy(t *testing.T) {
	pol, err := buildPolicy("p", 150, 20, 60)
	if err != nil {
		t.Fatal(err)
	}
	if pol.TraceThresholdM != 150 || pol.TraceHoldS != 20 || pol.FinalizeGraceS != 60 || pol.StopRadiusM != 200 {
		t.Fatalf("policy = %+v", pol)
	}
	if def, _ := buildPolicy("p", 100, 15, -1); def.FinalizeGraceS != domain.DefaultPolicy("p", 100).FinalizeGraceS {
		t.Fatalf("grace = %d", def.FinalizeGraceS)
	}
	if _, err := buildPolicy("p", 0, 15, -1); !errors.Is(err, errConfig) {
		t.Fatalf("zero threshold: err = %v", err)
	}
}

// TestRunServesAndStops проверяет запуск сервиса: проверка здоровья, отказ
// без ключа, матрица ролей при приёме и чтении, корректное завершение.
func TestRunServesAndStops(t *testing.T) {
	p, planPath := testPlan(t)
	keys := writeKeys(t, `{"`+testDispatcherKey+`": {"role": "dispatcher", "tenant_id": "default"}, "`+testViewerKey+`": {"role": "viewer", "tenant_id": "default"}, "`+testEngineerKey+`": {"role": "engineer", "tenant_id": "default", "name": "eng"}}`)
	cfg := config{Listen: "127.0.0.1:0", PlanPath: planPath, KeysPath: keys, TenantID: "default", PolicyID: "test",
		ThresholdM: 100, HoldS: 15, FinalizeGraceS: -1, AdvanceEvery: time.Hour, ShutdownTimeout: 5 * time.Second}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan string, 1)
	done := make(chan error, 1)
	go func() { done <- run(ctx, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), ready) }()
	var addr string
	select {
	case addr = <-ready:
	case err := <-done:
		t.Fatalf("run exited early: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("server did not start")
	}
	base := "http://" + addr
	trip := p.Trips[0]
	pat, _ := p.Pattern(trip.PatternID)
	point := map[string]any{"vehicle_id": trip.VehicleID, "timestamp": trip.PlannedStart.Format(time.RFC3339),
		"latitude": pat.Shape[0].Lat, "longitude": pat.Shape[0].Lon, "speed_kmh": 0, "course": 0, "event_id": "e1"}
	body, _ := json.Marshal([]any{point})
	cases := []struct {
		name, method, path, key, ctype string
		body                           []byte
		want                           int
	}{
		{"health", http.MethodGet, "/healthz", "", "", nil, http.StatusOK},
		{"no key", http.MethodGet, "/api/v1/trips", "", "", nil, http.StatusUnauthorized},
		{"viewer cannot ingest", http.MethodPost, "/api/v1/telemetry?source_id=sim", testViewerKey, api.MediaJSON, body, http.StatusForbidden},
		{"dispatcher cannot ingest", http.MethodPost, "/api/v1/telemetry?source_id=sim", testDispatcherKey, api.MediaJSON, body, http.StatusForbidden},
		{"engineer ingests", http.MethodPost, "/api/v1/telemetry?source_id=sim", testEngineerKey, api.MediaJSON, body, http.StatusAccepted},
		{"viewer reads trips", http.MethodGet, "/api/v1/trips", testViewerKey, "", nil, http.StatusOK},
		{"viewer reads summary", http.MethodGet, "/api/v1/summary", testViewerKey, "", nil, http.StatusOK},
		{"engineer reads audit", http.MethodGet, "/api/v1/audit?action=history.reload", testEngineerKey, "", nil, http.StatusOK},
		{"engineer recomputes", http.MethodPost, "/api/v1/trips/" + trip.TripID + "/recompute", testEngineerKey, "", nil, http.StatusOK},
		{"dispatcher decides", http.MethodPost, "/api/v1/trips/" + trip.TripID + "/decision", testDispatcherKey, api.MediaJSON, []byte(`{"result":"PASS","reason":"проверено"}`), http.StatusOK},
		{"viewer cannot decide", http.MethodPost, "/api/v1/trips/" + trip.TripID + "/decision", testViewerKey, api.MediaJSON, []byte(`{"result":"PASS","reason":"x"}`), http.StatusForbidden},
	}
	for _, tc := range cases {
		req, err := http.NewRequest(tc.method, base+tc.path, bytes.NewReader(tc.body))
		if err != nil {
			t.Fatal(err)
		}
		if tc.key != "" {
			req.Header.Set(api.HeaderAPIKey, tc.key)
		}
		if tc.ctype != "" {
			req.Header.Set("Content-Type", tc.ctype)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Fatalf("%s: status %d, want %d: %s", tc.name, resp.StatusCode, tc.want, raw)
		}
		if tc.name == "engineer reads audit" && !bytes.Contains(raw, []byte(`"actor":"eng"`)) {
			t.Fatalf("history reload not audited: %s", raw)
		}
		if tc.name == "engineer ingests" {
			var res ports.IngestResult
			if err := json.Unmarshal(raw, &res); err != nil || res.Accepted != 1 {
				t.Fatalf("ingest result %s (%v)", raw, err)
			}
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run returned %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("server did not stop")
	}
}

// TestRunRejectsBadConfig проверяет отказ запуска при недопустимой
// конфигурации.
func TestRunRejectsBadConfig(t *testing.T) {
	_, planPath := testPlan(t)
	keys := writeKeys(t, `{"`+testDispatcherKey+`": {"role": "dispatcher", "tenant_id": "default"}}`)
	base := config{Listen: "127.0.0.1:0", PlanPath: planPath, KeysPath: keys, TenantID: "default", ThresholdM: 100, HoldS: 15, FinalizeGraceS: -1}
	cases := []struct {
		name   string
		mutate func(*config)
	}{
		{"no plan", func(c *config) { c.PlanPath = "" }},
		{"no keys", func(c *config) { c.KeysPath = "" }},
		{"bad threshold", func(c *config) { c.ThresholdM = -1 }},
		{"bad source tz", func(c *config) { c.SourceTZ = listFlag{"x"} }},
		{"bad device", func(c *config) { c.DevicePatterns = listFlag{"BUS=NOPE"} }},
		{"migrate without database", func(c *config) { c.Migrate = true }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			tc.mutate(&cfg)
			err := run(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
			if !errors.Is(err, errConfig) {
				t.Fatalf("err = %v, want errConfig", err)
			}
		})
	}
}
