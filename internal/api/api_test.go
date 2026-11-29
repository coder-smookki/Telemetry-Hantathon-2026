package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// decodeError разбирает тело ответа об ошибке.
func decodeError(t *testing.T, body []byte) ErrorBody {
	t.Helper()
	var e ErrorBody
	if err := json.Unmarshal(body, &e); err != nil {
		t.Fatalf("error body is not JSON: %v: %s", err, body)
	}
	if e.Code == "" || e.Message == "" {
		t.Fatalf("error body lacks code or message: %s", body)
	}
	return e
}

// TestRoleMatrix проверяет запрет по умолчанию и матрицу ролей для каждого
// маршрута (L15 role deny, решения заказчика 28.11.2026): без ключа и с
// неизвестным или коротким ключом - 401, роль без разрешения - 403 FORBIDDEN,
// разрешённая роль проходит проверку. Роли: диспетчер (чтение, сводка,
// ручное решение, зоны, завершение рейсов, пересчёт одного рейса,
// назначение ТС и предложения, оповещения, аудит), руководитель и прежнее
// имя viewer (чтение, карта доказательств, наряд и сводка), инженер
// (чтение, загрузка истории, пересчёт рейса и интервала, переоценка,
// назначение ТС, привязка устройств, оповещения, очередь разбора, аудит),
// источник (только приём своего источника). Решения заказчика 2 и 4
// (product-17, stream-22): диспетчер пересчитывает один рейс, интервал и
// переоценка остаются у инженера.
func TestRoleMatrix(t *testing.T) {
	type route struct {
		method, path, contentType, body string
		ok                              int
	}
	routes := map[string]route{
		"ingest":          {http.MethodPost, "/api/v1/telemetry?source_id=src-1", MediaJSON, `[{"vehicle_id":"D1"}]`, http.StatusAccepted},
		"trips":           {http.MethodGet, "/api/v1/trips", "", "", http.StatusOK},
		"trip":            {http.MethodGet, "/api/v1/trips/T1", "", "", http.StatusOK},
		"revisions":       {http.MethodGet, "/api/v1/trips/T1/revisions", "", "", http.StatusOK},
		"advance":         {http.MethodPost, "/api/v1/lifecycle/advance", MediaJSON, `{}`, http.StatusOK},
		"vehicles":        {http.MethodGet, "/api/v1/vehicles", "", "", http.StatusOK},
		"live":            {http.MethodGet, "/api/v1/vehicles/D1/live", "", "", http.StatusOK},
		"outages":         {http.MethodGet, "/api/v1/vehicles/D1/outages", "", "", http.StatusOK},
		"review":          {http.MethodGet, "/api/v1/review", "", "", http.StatusOK},
		"decide":          {http.MethodPost, "/api/v1/trips/T1/decision", MediaJSON, `{"result":"PASS","reason":"авария, рейс выполнен"}`, http.StatusOK},
		"revoke":          {http.MethodDelete, "/api/v1/trips/T2/decision", "", "", http.StatusNotFound},
		"recompute":       {http.MethodPost, "/api/v1/trips/T1/recompute", "", "", http.StatusOK},
		"recompute-range": {http.MethodPost, "/api/v1/recompute", MediaJSON, `{"from":"2026-11-28T00:00:00Z","to":"2026-11-28T12:00:00Z"}`, http.StatusOK},
		"summary":         {http.MethodGet, "/api/v1/summary?date=2026-11-28", "", "", http.StatusOK},
		"zones":           {http.MethodGet, "/api/v1/zones", "", "", http.StatusOK},
		"zone-add":        {http.MethodPost, "/api/v1/zones", MediaJSON, `{"center":{"lat":61.0,"lon":69.0},"radius_m":500,"from":"2026-11-28T00:00:00Z","to":"2026-11-28T06:00:00Z","reason":"глушение"}`, http.StatusCreated},
		"zone-remove":     {http.MethodDelete, "/api/v1/zones/zone-404", "", "", http.StatusNotFound},
		"audit":           {http.MethodGet, "/api/v1/audit", "", "", http.StatusOK},
		"me":              {http.MethodGet, "/api/v1/me", "", "", http.StatusOK},
		"pattern":         {http.MethodGet, "/api/v1/patterns/P1", "", "", http.StatusOK},
		"track":           {http.MethodGet, "/api/v1/trips/T1/track", "", "", http.StatusOK},
		"assignments":     {http.MethodGet, "/api/v1/assignments?service_date=2026-11-28", "", "", http.StatusOK},
		"assign":          {http.MethodPost, "/api/v1/assignments", MediaJSON, `{"service_date":"2026-11-28","trip_id":"T1","vehicle_id":"BUS2","reason":"подмена ТС до выхода"}`, http.StatusCreated},
		"bind":            {http.MethodPost, "/api/v1/assignments/bindings", MediaJSON, `{"device_id":"D9","vehicle_id":"BUS2","role":"primary","valid_from":"2026-11-28T00:00:00Z","reason":"перенос трекера"}`, http.StatusCreated},
		"suggestions":     {http.MethodGet, "/api/v1/assignments/suggestions?service_date=2026-11-28", "", "", http.StatusOK},
		"reevaluate":      {http.MethodPost, "/api/v1/re-evaluations", MediaJSON, `{"from":"2026-11-27","to":"2026-11-27","reason":"новая версия правил"}`, http.StatusOK},
		"alerts":          {http.MethodGet, "/api/v1/alerts", "", "", http.StatusOK},
		"alert-ack":       {http.MethodPost, "/api/v1/alerts/A1/ack", "", "", http.StatusNotFound},
	}
	read := []string{"trips", "trip", "revisions", "vehicles", "live", "outages", "pattern", "track", "assignments"}
	allow := map[string][]string{
		keyViewer:     append([]string{"summary", "me"}, read...),
		keyManager:    append([]string{"summary", "me"}, read...),
		keyDispatcher: append([]string{"summary", "advance", "decide", "revoke", "zones", "zone-add", "zone-remove", "audit", "me", "recompute", "assign", "suggestions", "alerts", "alert-ack"}, read...),
		keyEngineer:   append([]string{"ingest", "review", "recompute", "recompute-range", "audit", "me", "assign", "bind", "suggestions", "reevaluate", "alerts", "alert-ack"}, read...),
		keyIngestSrc:  {"ingest", "me"},
	}
	for key, names := range allow {
		eng := newFakeEngine()
		eng.addVerdict(domain.Verdict{TripID: "T1", TenantID: "t1", Revision: 1, Result: domain.TriFail})
		eng.setPosition(ports.LivePosition{TenantID: "t1", DeviceID: "D1", Version: 1})
		eng.state5().patterns["t1/P1"] = domain.RoutePattern{PatternID: "P1"}
		eng.state5().tracks["T1"] = ports.TripTrack{TripID: "T1", TenantID: "t1"}
		h := newTestAPI(t, eng, nil)
		for name, rt := range routes {
			t.Run(key+"/"+name, func(t *testing.T) {
				rec := do(t, h, rt.method, rt.path, key, rt.contentType, rt.body)
				want := http.StatusForbidden
				if slices.Contains(names, name) {
					want = rt.ok
				}
				if rec.Code != want {
					t.Fatalf("status = %d, want %d: %s", rec.Code, want, rec.Body)
				}
				if want == http.StatusForbidden && decodeError(t, rec.Body.Bytes()).Code != CodeForbidden {
					t.Fatalf("code = %s", rec.Body)
				}
			})
		}
	}
	h := newTestAPI(t, newFakeEngine(), nil)
	for name, rt := range routes {
		for _, key := range []string{"", "unknown-key-0000000000", keyShort} {
			rec := do(t, h, rt.method, rt.path, key, rt.contentType, rt.body)
			if rec.Code != http.StatusUnauthorized || decodeError(t, rec.Body.Bytes()).Code != CodeUnauthenticated {
				t.Fatalf("%s with key %q: status = %d: %s", name, key, rec.Code, rec.Body)
			}
		}
	}
}

// TestKeyValidation проверяет правила ключей: известные роли, включая
// прежнее имя viewer; ключ источника обязан быть закреплён за source_id;
// имя ключа - допустимый идентификатор.
func TestKeyValidation(t *testing.T) {
	cases := []struct {
		name string
		key  Key
		ok   bool
	}{
		{"manager", Key{Role: RoleManager, TenantID: "t"}, true},
		{"viewer alias", Key{Role: RoleViewer, TenantID: "t"}, true},
		{"engineer unbound", Key{Role: RoleEngineer, TenantID: "t"}, true},
		{"ingest bound", Key{Role: RoleIngest, TenantID: "t", SourceID: "s1", Devices: []string{"D1"}}, true},
		{"ingest any device", Key{Role: RoleIngest, TenantID: "t", SourceID: "s1", Devices: []string{AnyDevice}}, true},
		{"ingest device prefix", Key{Role: RoleIngest, TenantID: "t", SourceID: "s1", Devices: []string{"SYN-V*", "Автобус 7"}}, true},
		{"ingest without devices", Key{Role: RoleIngest, TenantID: "t", SourceID: "s1"}, false},
		{"ingest unbound", Key{Role: RoleIngest, TenantID: "t", Devices: []string{"D1"}}, false},
		{"star inside device", Key{Role: RoleIngest, TenantID: "t", SourceID: "s1", Devices: []string{"D*1"}}, false},
		{"blank device", Key{Role: RoleIngest, TenantID: "t", SourceID: "s1", Devices: []string{" D1"}}, false},
		{"control char device", Key{Role: RoleIngest, TenantID: "t", SourceID: "s1", Devices: []string{"D\x001"}}, false},
		{"engineer with devices", Key{Role: RoleEngineer, TenantID: "t", Devices: []string{"D1"}}, true},
		{"unknown role", Key{Role: "controller", TenantID: "t"}, false},
		{"bad name", Key{Role: RoleDispatcher, TenantID: "t", Name: "a b"}, false},
		{"named", Key{Role: RoleDispatcher, TenantID: "t", Name: "ivanov"}, true},
	}
	for _, c := range cases {
		err := Options{Keys: map[string]Key{"key-value-0123456789": c.key}}.Validate()
		if (err == nil) != c.ok {
			t.Errorf("%s: err = %v, want ok %t", c.name, err, c.ok)
		}
	}
}

// TestMe проверяет сведения о ключе: основное имя роли (viewer ->
// manager), арендатор, источник, имя для аудита (заданное или отпечаток без
// значения ключа) и разрешения.
func TestMe(t *testing.T) {
	h := newTestAPI(t, newFakeEngine(), nil)
	cases := []struct {
		key, role, name string
		perms           []string
	}{
		{keyViewer, "manager", "manager-", []string{"read", "self", "summary"}},
		{keyDispatcher, "dispatcher", "disp-1", []string{"advance", "alerts", "assign", "audit", "decide", "read", "recompute", "self", "summary", "zones"}},
		{keyEngineer, "engineer", "eng-1", []string{"alerts", "assign", "audit", "bind", "ingest", "read", "recompute", "recompute_range", "reevaluate", "review", "self"}},
		{keyIngestSrc, "ingest", "ingest-", []string{"ingest", "self"}},
	}
	for _, c := range cases {
		rec := do(t, h, http.MethodGet, "/api/v1/me", c.key, "", "")
		var info KeyInfo
		if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", c.key, rec.Code, rec.Body)
		}
		if string(info.Role) != c.role || info.TenantID != "t1" || !strings.HasPrefix(info.Name, c.name) || !slices.Equal(info.Permissions, c.perms) {
			t.Errorf("%s: %+v", c.key, info)
		}
		if strings.Contains(rec.Body.String(), c.key) {
			t.Errorf("%s: response contains the key value", c.key)
		}
	}
}

// TestQueryKeyOnlyForWebSocket проверяет, что ключ в параметре api_key не
// принимается обычными маршрутами.
func TestQueryKeyOnlyForWebSocket(t *testing.T) {
	h := newTestAPI(t, newFakeEngine(), nil)
	rec := do(t, h, http.MethodGet, "/api/v1/trips?api_key="+keyViewer, "", "", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

// TestHealthAndRouting проверяет /healthz, /readyz и JSON-ошибки 404 и 405.
func TestHealthAndRouting(t *testing.T) {
	ready := errors.New("db down")
	h := newTestAPI(t, newFakeEngine(), func(o *Options) {
		o.Ready = func(context.Context) error { return ready }
	})
	if rec := do(t, h, http.MethodGet, "/healthz", "", "", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok"`) {
		t.Fatalf("healthz = %d %s", rec.Code, rec.Body)
	}
	rec := do(t, h, http.MethodGet, "/readyz", "", "", "")
	if rec.Code != http.StatusServiceUnavailable || decodeError(t, rec.Body.Bytes()).Code != CodeNotReady {
		t.Fatalf("readyz = %d %s", rec.Code, rec.Body)
	}
	ready = nil
	if rec := do(t, h, http.MethodGet, "/readyz", "", "", ""); rec.Code != http.StatusOK {
		t.Fatalf("readyz = %d %s", rec.Code, rec.Body)
	}
	rec = do(t, h, http.MethodGet, "/nope", "", "", "")
	if rec.Code != http.StatusNotFound || decodeError(t, rec.Body.Bytes()).Code != CodeNotFound {
		t.Fatalf("404 = %d %s", rec.Code, rec.Body)
	}
	rec = do(t, h, http.MethodDelete, "/healthz", "", "", "")
	if rec.Code != http.StatusMethodNotAllowed || decodeError(t, rec.Body.Bytes()).Code != CodeMethodNotAllowed {
		t.Fatalf("405 = %d %s", rec.Code, rec.Body)
	}
}

// TestValidate проверяет диагностику настроек без раскрытия значений ключей.
func TestValidate(t *testing.T) {
	cases := []struct {
		name    string
		opts    Options
		wantErr string
	}{
		{"ok", Options{Keys: map[string]Key{keyViewer: {Role: RoleViewer, TenantID: "t1"}}}, ""},
		{"short key", Options{Keys: map[string]Key{"abc": {Role: RoleViewer, TenantID: "t1"}}}, "shorter than"},
		{"unknown role", Options{Keys: map[string]Key{keyViewer: {Role: "admin", TenantID: "t1"}}}, "unknown role"},
		{"empty tenant", Options{Keys: map[string]Key{keyViewer: {Role: RoleViewer}}}, "empty tenant"},
		{"bad source", Options{Keys: map[string]Key{keyViewer: {Role: RoleIngest, TenantID: "t1", SourceID: "a b"}}}, "invalid source_id"},
		{"negative", Options{MaxBodyBytes: -1}, "MaxBodyBytes"},
		{"page sizes", Options{DefaultPageSize: 10, MaxPageSize: 5}, "DefaultPageSize"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.opts.Validate()
			if c.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("error = %v, want %q", err, c.wantErr)
			}
			for value := range c.opts.Keys {
				if strings.Contains(err.Error(), value) {
					t.Fatalf("error discloses key value: %v", err)
				}
			}
		})
	}
}

// TestPanicRecovered проверяет ответ 500 INTERNAL при панике ядра.
func TestPanicRecovered(t *testing.T) {
	h := newTestAPI(t, panicEngine{newFakeEngine()}, nil)
	rec := do(t, h, http.MethodGet, "/api/v1/trips", keyViewer, "", "")
	if rec.Code != http.StatusInternalServerError || decodeError(t, rec.Body.Bytes()).Code != CodeInternal {
		t.Fatalf("status = %d %s", rec.Code, rec.Body)
	}
}

// panicEngine - ядро, паникующее при чтении списка рейсов.
type panicEngine struct{ *fakeEngine }

// Trips паникует.
func (panicEngine) Trips(context.Context) ([]ports.TripSummary, error) { panic("boom") }
