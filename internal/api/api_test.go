package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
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
// маршрута (L15 role deny): без ключа и с неизвестным или коротким ключом -
// 401, роль без разрешения - 403, разрешённая роль проходит проверку.
func TestRoleMatrix(t *testing.T) {
	eng := newFakeEngine()
	eng.addVerdict(domain.Verdict{TripID: "T1", TenantID: "t1", Revision: 1})
	eng.setPosition(ports.LivePosition{TenantID: "t1", DeviceID: "D1", Version: 1})
	h := newTestAPI(t, eng, nil)
	type route struct {
		method, path, contentType, body string
	}
	routes := map[string]route{
		"ingest":    {http.MethodPost, "/api/v1/telemetry?source_id=s1", MediaJSON, `[{"vehicle_id":"D1"}]`},
		"trips":     {http.MethodGet, "/api/v1/trips", "", ""},
		"trip":      {http.MethodGet, "/api/v1/trips/T1", "", ""},
		"revisions": {http.MethodGet, "/api/v1/trips/T1/revisions", "", ""},
		"advance":   {http.MethodPost, "/api/v1/lifecycle/advance", MediaJSON, `{}`},
		"vehicles":  {http.MethodGet, "/api/v1/vehicles", "", ""},
		"live":      {http.MethodGet, "/api/v1/vehicles/D1/live", "", ""},
		"outages":   {http.MethodGet, "/api/v1/vehicles/D1/outages", "", ""},
		"review":    {http.MethodGet, "/api/v1/review", "", ""},
	}
	allowed := map[string]int{"ingest": http.StatusAccepted, "advance": http.StatusOK}
	cases := []struct {
		key   string
		allow map[string]bool
	}{
		{keyViewer, map[string]bool{"trips": true, "trip": true, "revisions": true, "vehicles": true, "live": true, "outages": true}},
		{keyDispatcher, map[string]bool{"ingest": true, "trips": true, "trip": true, "revisions": true, "advance": true, "vehicles": true, "live": true, "outages": true, "review": true}},
		{keyIngest, map[string]bool{"ingest": true}},
	}
	for _, c := range cases {
		for name, rt := range routes {
			t.Run(c.key+"/"+name, func(t *testing.T) {
				rec := do(t, h, rt.method, rt.path, c.key, rt.contentType, rt.body)
				want := http.StatusForbidden
				if c.allow[name] {
					want = http.StatusOK
					if s, ok := allowed[name]; ok {
						want = s
					}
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
	for name, rt := range routes {
		for _, key := range []string{"", "unknown-key-0000000000", keyShort} {
			rec := do(t, h, rt.method, rt.path, key, rt.contentType, rt.body)
			if rec.Code != http.StatusUnauthorized || decodeError(t, rec.Body.Bytes()).Code != CodeUnauthenticated {
				t.Fatalf("%s with key %q: status = %d: %s", name, key, rec.Code, rec.Body)
			}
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
