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
	"transitlab/internal/engine"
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
// завершения, версия реестра и горизонт исправлений (0 - значения по
// умолчанию: версия 1 и 7 суток, решение заказчика 2) и отказ на
// неположительном пороге, отрицательной версии и горизонте вне 1-31.
func TestBuildPolicy(t *testing.T) {
	pol, err := buildPolicy(config{PolicyID: "p", ThresholdM: 150, HoldS: 20, FinalizeGraceS: 60, PolicyVersion: 4, CorrectionHorizonDays: 1})
	if err != nil {
		t.Fatal(err)
	}
	if pol.TraceThresholdM != 150 || pol.TraceHoldS != 20 || pol.FinalizeGraceS != 60 || pol.StopRadiusM != 200 || pol.Version != 4 || pol.CorrectionHorizonDays != 1 {
		t.Fatalf("policy = %+v", pol)
	}
	def, err := buildPolicy(config{PolicyID: "p", ThresholdM: 100, HoldS: 15, FinalizeGraceS: -1})
	if err != nil || def.FinalizeGraceS != domain.DefaultPolicy("p", 100).FinalizeGraceS || def.Version != 1 || def.CorrectionHorizonDays != domain.DefaultCorrectionHorizonDays {
		t.Fatalf("default policy = grace %d v%d horizon %d, %v", def.FinalizeGraceS, def.Version, def.CorrectionHorizonDays, err)
	}
	for name, cfg := range map[string]config{
		"zero threshold":   {PolicyID: "p", ThresholdM: 0, HoldS: 15, FinalizeGraceS: -1},
		"negative version": {PolicyID: "p", ThresholdM: 100, HoldS: 15, FinalizeGraceS: -1, PolicyVersion: -1},
		"horizon 32":       {PolicyID: "p", ThresholdM: 100, HoldS: 15, FinalizeGraceS: -1, CorrectionHorizonDays: 32},
		"negative horizon": {PolicyID: "p", ThresholdM: 100, HoldS: 15, FinalizeGraceS: -1, CorrectionHorizonDays: -1},
	} {
		if _, err := buildPolicy(cfg); !errors.Is(err, errConfig) {
			t.Errorf("%s: err = %v, want errConfig", name, err)
		}
	}
}

// TestRegisterPolicyRefusesChangedSettingsStream05 проверяет stream-05 в
// процессе без базы: повторный запуск с теми же настройками проходит, с
// другим порогом под той же версией - отказ errConfig, с новой версией -
// проходит; run отказывает в запуске на конфликте.
func TestRegisterPolicyRefusesChangedSettingsStream05(t *testing.T) {
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	stores := memoryStores()
	base := config{PolicyID: "p", ThresholdM: 100, HoldS: 15, FinalizeGraceS: -1}
	pol, err := buildPolicy(base)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := registerPolicy(ctx, stores.Policies, pol, logger); err != nil {
			t.Fatalf("registration %d: %v", i+1, err)
		}
	}
	changed := base
	changed.ThresholdM = 150
	other, _ := buildPolicy(changed)
	if err := registerPolicy(ctx, stores.Policies, other, logger); !errors.Is(err, errConfig) || !errors.Is(err, ports.ErrPolicyConflict) {
		t.Fatalf("changed threshold under version 1 = %v, want errConfig and ErrPolicyConflict", err)
	}
	changed.PolicyVersion = 2
	next, _ := buildPolicy(changed)
	if err := registerPolicy(ctx, stores.Policies, next, logger); err != nil {
		t.Fatalf("new version: %v", err)
	}
}

// TestAPIOptionsLimits проверяет флаги пределов приёма и потоков
// WebSocket: значения передаются в api.Options, отрицательные отклоняются.
func TestAPIOptionsLimits(t *testing.T) {
	keys := map[string]api.Key{testDispatcherKey: {Role: "dispatcher", TenantID: "default"}}
	cfg := config{RateLimit: 10, Limits: limits{MaxBodyBytes: 1 << 20, MaxRecords: 500, MaxIngestPerKey: 2, MaxIngest: 8, WSMaxPerKey: 3, WSMaxPerTenant: 30, WSMax: 300}}
	o, err := apiOptions(cfg, keys)
	if err != nil {
		t.Fatal(err)
	}
	if o.MaxBodyBytes != 1<<20 || o.MaxRecords != 500 || o.MaxIngestPerKey != 2 || o.MaxIngest != 8 || o.WSMaxPerKey != 3 || o.WSMaxPerTenant != 30 || o.WSMax != 300 {
		t.Fatalf("options = %+v", o)
	}
	for name, mutate := range map[string]func(*limits){
		"body":    func(l *limits) { l.MaxBodyBytes = -1 },
		"records": func(l *limits) { l.MaxRecords = -1 },
		"ingest":  func(l *limits) { l.MaxIngest = -1 },
		"ws key":  func(l *limits) { l.WSMaxPerKey = -1 },
		"ws all":  func(l *limits) { l.WSMax = -1 },
	} {
		bad := cfg
		mutate(&bad.Limits)
		if _, err := apiOptions(bad, keys); !errors.Is(err, errConfig) {
			t.Errorf("%s: err = %v, want errConfig", name, err)
		}
	}
	var parsed config
	fs := newFlags(&parsed)
	if err := fs.Parse([]string{"-max-ingest-per-key", "1", "-ws-max-per-tenant", "9", "-policy-version", "3", "-correction-horizon-days", "2"}); err != nil {
		t.Fatal(err)
	}
	if parsed.Limits.MaxIngestPerKey != 1 || parsed.Limits.WSMaxPerTenant != 9 || parsed.Limits.WSMax != api.DefaultWSMax || parsed.PolicyVersion != 3 || parsed.CorrectionHorizonDays != 2 {
		t.Fatalf("parsed flags = %+v", parsed)
	}
}

// TestMaterializeServiceDatesStops15 проверяет флаг -service-date
// (stops-15): рейсы плана с календарём и расписанием материализуются на
// заданные даты (будний день - рейс, выходной - нет), даты объединяются по
// плановому началу, дата без рейсов и неверная дата отклоняются.
func TestMaterializeServiceDatesStops15(t *testing.T) {
	p, _ := testPlan(t)
	cal := p
	cal.Trips = nil
	cal.Timezone = "UTC"
	cal.Calendar = &domain.ServiceCalendar{CalendarID: "c1", DayTypes: []domain.DayType{{ID: "weekday", Weekdays: "1111100"}}}
	cal.Schedule = []domain.ScheduleTrip{{ScheduleID: "s1", PatternID: p.Patterns[0].PatternID, DayType: "weekday", StartS: 8 * 3600, EndS: 9 * 3600}}
	got, err := materializeDates(cal, []string{"2026-11-25", "2026-11-24", "2026-11-28", "2026-11-24"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Trips) != 2 || got.Trips[0].ServiceDate != "2026-11-24" || got.Trips[1].ServiceDate != "2026-11-25" || got.ServiceDate != "" {
		t.Fatalf("materialized trips = %+v", got.Trips)
	}
	if one, err := materializeDates(cal, []string{"2026-11-24"}); err != nil || one.ServiceDate != "2026-11-24" || len(one.Trips) != 1 {
		t.Fatalf("one date = %+v, %v", one.Trips, err)
	}
	for _, dates := range [][]string{{"2026-11-28"}, {"24.11.2026"}} {
		if _, err := materializeDates(cal, dates); !errors.Is(err, errConfig) {
			t.Errorf("materializeDates(%v) = %v, want errConfig", dates, err)
		}
	}
}

// TestRecoveryReadiness проверяет готовность при восстановлении после
// запуска (stream-06): без постоянных хранилищ сервис готов сразу, с ними
// /readyz сообщает о восстановлении до его окончания.
func TestRecoveryReadiness(t *testing.T) {
	ctx := context.Background()
	if err := newRecovery(false).ready(ctx); err != nil {
		t.Fatalf("memory stores: ready = %v", err)
	}
	r := newRecovery(true)
	if err := r.ready(ctx); !errors.Is(err, errRecovering) {
		t.Fatalf("before recovery: ready = %v, want errRecovering", err)
	}
	p, _ := testPlan(t)
	eng, err := engine.New(engine.Config{Plan: p, Policy: domain.DefaultPolicy("p", 100)})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.run(ctx, eng, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatal(err)
	}
	if err := r.ready(ctx); err != nil {
		t.Fatalf("after recovery: ready = %v", err)
	}
}

// TestLoadOrderBacklog3 проверяет загрузку суточного наряда (бэклог 3,
// решение заказчика 4): назначение ТС рейсу и привязка устройства идут
// через ядро от имени order-file (запись аудита assignment.set), повторная
// загрузка того же наряда ничего не записывает, файл без записей и
// неизвестные поля отклоняются.
func TestLoadOrderBacklog3(t *testing.T) {
	ctx := context.Background()
	p, _ := testPlan(t)
	stores := memoryStores()
	eng, err := engine.New(engine.Config{Plan: p, Policy: domain.DefaultPolicy("p", 100), Assignments: stores.Assignments})
	if err != nil {
		t.Fatal(err)
	}
	trip := p.Trips[0]
	order := orderFile{ServiceDate: trip.ServiceDate,
		Assignments: []domain.VehicleAssignment{{TripID: trip.TripID, VehicleID: "SYN-V-SUB"}},
		Bindings:    []domain.DeviceBinding{{DeviceID: "SYN-DEV-9", VehicleID: "SYN-V-SUB", ValidFrom: trip.PlannedStart.Add(-time.Hour)}}}
	res, err := loadOrder(ctx, eng, stores.Assignments, engine.DefaultTenant, order)
	if err != nil || res.Assigned != 1 || res.Bound != 1 {
		t.Fatalf("first load = %+v, %v", res, err)
	}
	again, err := loadOrder(ctx, eng, stores.Assignments, engine.DefaultTenant, order)
	if err != nil || again.Assigned != 0 || again.Bound != 0 || again.SkippedAssignments != 1 || again.SkippedBindings != 1 {
		t.Fatalf("repeat load = %+v, %v", again, err)
	}
	list, err := stores.Assignments.Assignments(ctx, engine.DefaultTenant, ports.AssignmentQuery{TripID: trip.TripID})
	if err != nil || len(list) != 1 || list[0].Source != domain.AssignmentOrder || list[0].CreatedBy != orderActor.ID || list[0].Reason != orderReason {
		t.Fatalf("stored assignments = %+v, %v", list, err)
	}
	audit, err := eng.Audit(ctx, engine.DefaultTenant, ports.AuditQuery{Action: ports.AuditAssignmentSet})
	if err != nil || len(audit) != 1 || audit[0].Actor != orderActor.ID {
		t.Fatalf("audit = %+v, %v", audit, err)
	}
	dir := t.TempDir()
	for name, body := range map[string]string{"empty.json": `{"service_date":"2026-11-24"}`, "unknown.json": `{"assignments":[],"vehicles":[]}`} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := readOrder(path); !errors.Is(err, errConfig) {
			t.Errorf("readOrder(%s) = %v, want errConfig", name, err)
		}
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
