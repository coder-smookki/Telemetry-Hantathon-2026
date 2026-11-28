package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"transitlab/internal/ports"
)

// hashedEntry возвращает хешированную запись файла ключей для значения value.
func hashedEntry(value string) string {
	sum := sha256.Sum256([]byte(value))
	return HashedKeyPrefix + hex.EncodeToString(sum[:])
}

// TestHashedKeys проверяет записи ключей вида sha256:<hex>: клиент
// предъявляет само значение и получает ту же роль и то же имя, что и с
// обычной записью; запись с неверным отпечатком и повтор одного ключа
// обычной и хешированной записью отклоняются проверкой настроек.
func TestHashedKeys(t *testing.T) {
	const plain = "hashed-dispatcher-key-0001"
	keys := map[string]Key{hashedEntry(plain): {Role: RoleDispatcher, TenantID: "t1"}}
	if err := (Options{Keys: keys}).Validate(); err != nil {
		t.Fatalf("hashed key rejected: %v", err)
	}
	h := newTestAPI(t, newFakeEngine(), func(o *Options) { o.Keys = keys })
	rec := do(t, h, http.MethodGet, "/api/v1/me", plain, "", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"role":"dispatcher"`) {
		t.Fatalf("plain value against hashed entry: %d %s", rec.Code, rec.Body)
	}
	sum := sha256.Sum256([]byte(plain))
	if want := `"name":"dispatcher-` + hex.EncodeToString(sum[:4]) + `"`; !strings.Contains(rec.Body.String(), want) {
		t.Fatalf("name %s, want %s", rec.Body, want)
	}
	if rec := do(t, h, http.MethodGet, "/api/v1/me", hashedEntry(plain), "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("the stored digest itself must not authenticate: %d", rec.Code)
	}
	for name, bad := range map[string]map[string]Key{
		"short digest": {HashedKeyPrefix + "abcd": {Role: RoleManager, TenantID: "t1"}},
		"not hex":      {HashedKeyPrefix + strings.Repeat("z", 64): {Role: RoleManager, TenantID: "t1"}},
		"duplicate":    {plain: {Role: RoleManager, TenantID: "t1"}, hashedEntry(plain): {Role: RoleDispatcher, TenantID: "t1"}},
	} {
		err := (Options{Keys: bad}).Validate()
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		if strings.Contains(err.Error(), plain) {
			t.Errorf("%s: error reveals the key: %v", name, err)
		}
	}
}

// TestLookupScansAllKeys проверяет поиск ключа сравнением постоянного
// времени: находится каждый ключ набора, а неизвестное значение и значение
// с общим началом не находятся.
func TestLookupScansAllKeys(t *testing.T) {
	keys := map[string]Key{}
	for i := range 20 {
		keys[fmt.Sprintf("lookup-key-%04d-abcdef", i)] = Key{Role: RoleManager, TenantID: "t1", Name: "k" + strconv.Itoa(i)}
	}
	s := newServer(newFakeEngine(), Options{Keys: keys, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	for value, want := range keys {
		k, _, ok := s.lookup(value)
		if !ok || k.Name != want.Name {
			t.Fatalf("%q: found %v name %q", want.Name, ok, k.Name)
		}
	}
	for _, v := range []string{"lookup-key-0001-abcdeX", "lookup-key-0001", ""} {
		if _, _, ok := s.lookup(v); ok {
			t.Fatalf("%q must not authenticate", v)
		}
	}
}

// TestDeviceBinding проверяет закрепление устройств за источником ключа
// (security-04): запись устройства вне списка devices отклоняет всю пачку
// до вызова ядра с 403 DEVICE_FORBIDDEN и записью аудита; устройство из
// списка, по началу идентификатора и с пробелами по краям принимается так,
// как его прочитает ядро; поле с другим регистром имени читается так же,
// как ядром, и не обходит проверку; ключ инженера без списка не
// ограничен.
func TestDeviceBinding(t *testing.T) {
	const ingestKey = "ingest-key-devices-0001"
	eng := newFakeEngine()
	h := newTestAPI(t, eng, func(o *Options) {
		o.Keys = map[string]Key{
			ingestKey:   {Role: RoleIngest, TenantID: "t1", SourceID: "sim", Devices: []string{"SYN-V*", "BUS-7"}, Name: "sim-feed"},
			keyEngineer: {Role: RoleEngineer, TenantID: "t1", Name: "eng-1"},
		}
	})
	csvHead := "DeviceCode,Longitude,Latitude,Speed,Course,DeviceTime\n"
	cases := []struct {
		name, contentType, query, body string
		want                           int
	}{
		{"prefix and exact", MediaNDJSON, "", "{\"vehicle_id\":\"SYN-V1\"}\n{\"vehicle_id\":\" BUS-7 \"}\n", http.StatusAccepted},
		{"foreign point", MediaJSON, "", `[{"vehicle_id":"SYN-V2"},{"vehicle_id":"CITY-1"}]`, http.StatusForbidden},
		{"field case", MediaJSON, "", `[{"vehicle_id":"SYN-V2","VEHICLE_ID":"CITY-1"}]`, http.StatusForbidden},
		{"foreign beacon", MediaNDJSON, "?format=beacon-json", `{"device_id":"CITY-1","beacon_id":"B1","event_time":"2026-11-28T05:00:00Z"}`, http.StatusForbidden},
		{"beacon by detection", MediaJSON, "", `[{"device_id":"CITY-1","beacon_id":"B1","event_time":"2026-11-28T05:00:00Z"}]`, http.StatusForbidden},
		{"foreign csv", MediaCSV, "", csvHead + "SYN-V1,1,2,3,4,5\nCITY-1,1,2,3,4,5\n", http.StatusForbidden},
		{"own csv", MediaCSV, "", csvHead + "SYN-V3,1,2,3,4,5\n", http.StatusAccepted},
		{"unreadable device left to the engine", MediaJSON, "", `[{"vehicle_id":7}]`, http.StatusAccepted},
	}
	for _, c := range cases {
		before := len(eng.ingested)
		rec := do(t, h, http.MethodPost, "/api/v1/telemetry"+c.query, ingestKey, c.contentType, c.body)
		if rec.Code != c.want {
			t.Fatalf("%s: status %d, want %d: %s", c.name, rec.Code, c.want, rec.Body)
		}
		if c.want == http.StatusForbidden {
			if decodeError(t, rec.Body.Bytes()).Code != CodeDeviceForbidden || len(eng.ingested) != before {
				t.Fatalf("%s: %s, engine called %d times", c.name, rec.Body, len(eng.ingested)-before)
			}
			if strings.Contains(rec.Body.String(), "CITY-1") {
				t.Fatalf("%s: response echoes the device: %s", c.name, rec.Body)
			}
		}
	}
	if rec := do(t, h, http.MethodPost, "/api/v1/telemetry?source_id=sim", keyEngineer, MediaJSON, `[{"vehicle_id":"CITY-1"}]`); rec.Code != http.StatusAccepted {
		t.Fatalf("engineer reload: %d %s", rec.Code, rec.Body)
	}
	denials := 0
	for _, r := range eng.audit {
		if r.Action == ports.AuditAccessDenied {
			denials++
			if r.Actor != "sim-feed" || r.Role != "ingest" || r.TenantID != "t1" || !strings.Contains(r.Detail, "not registered to source sim") || strings.Contains(r.Detail, ingestKey) {
				t.Fatalf("denial record %+v", r)
			}
		}
	}
	if denials != 1 {
		t.Fatalf("denials recorded %d, want 1 (repeats within %s are not written)", denials, denialEvery)
	}
}

// TestRateLimit проверяет ограничение частоты по ключу: сверх всплеска
// ключ получает 429 RATE_LIMITED с Retry-After в секундах, другой ключ не
// затронут, а отрицательная частота выключает ограничение.
func TestRateLimit(t *testing.T) {
	h := newTestAPI(t, newFakeEngine(), func(o *Options) { o.RateLimit, o.RateBurst = 0.5, 2 })
	for i := range 2 {
		if rec := do(t, h, http.MethodGet, "/api/v1/me", keyViewer, "", ""); rec.Code != http.StatusOK {
			t.Fatalf("request %d: %d", i, rec.Code)
		}
	}
	rec := do(t, h, http.MethodGet, "/api/v1/me", keyViewer, "", "")
	if rec.Code != http.StatusTooManyRequests || decodeError(t, rec.Body.Bytes()).Code != CodeRateLimited {
		t.Fatalf("over the burst: %d %s", rec.Code, rec.Body)
	}
	if after, err := strconv.Atoi(rec.Header().Get("Retry-After")); err != nil || after < 1 || after > 2 {
		t.Fatalf("Retry-After %q", rec.Header().Get("Retry-After"))
	}
	if rec := do(t, h, http.MethodGet, "/api/v1/me", keyDispatcher, "", ""); rec.Code != http.StatusOK {
		t.Fatalf("other key limited: %d", rec.Code)
	}
	off := newTestAPI(t, newFakeEngine(), func(o *Options) { o.RateLimit, o.RateBurst = -1, 1 })
	for i := range 50 {
		if rec := do(t, off, http.MethodGet, "/api/v1/me", keyViewer, "", ""); rec.Code != http.StatusOK {
			t.Fatalf("unlimited request %d: %d", i, rec.Code)
		}
	}
	l := newRateLimiter(2, 1, func() time.Time { return testNow })
	id := sha256.Sum256([]byte("x"))
	if l.allow(id) != 0 || l.allow(id) == 0 {
		t.Fatal("bucket of one token")
	}
	l.now = func() time.Time { return testNow.Add(600 * time.Millisecond) }
	if l.allow(id) != 0 {
		t.Fatal("token not refilled after 0.6 s at 2 per second")
	}
}

// TestAuthFailureLogging проверяет отказы аутентификации: 401 пишется в
// журнал сервиса с причиной, путём без строки запроса и отпечатком, но без
// значения ключа; сверх общего предела отказов сервис отвечает 429 и в
// журнал не пишет.
func TestAuthFailureLogging(t *testing.T) {
	var buf bytes.Buffer
	const secret = "wrong-secret-key-value-0001"
	s := newServer(newFakeEngine(), Options{Keys: testKeys(), Logger: slog.New(slog.NewTextHandler(&buf, nil))})
	s.failures = newRateLimiter(0.001, 2, time.Now)
	h := s.routes()
	for i := range 2 {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/ws?api_key="+secret, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("failure %d: %d", i, rec.Code)
		}
	}
	rec := do(t, h, http.MethodGet, "/api/v1/trips", secret, "", "")
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("over the failure limit: %d", rec.Code)
	}
	out := buf.String()
	sum := sha256.Sum256([]byte(secret))
	if strings.Contains(out, secret) || strings.Count(out, "authentication failed") != 2 || !strings.Contains(out, "key_fp="+hex.EncodeToString(sum[:4])) || !strings.Contains(out, "path=/api/v1/ws") {
		t.Fatalf("log:\n%s", out)
	}
}

// TestAccessDeniedAudit проверяет запись отказа роли в журнал аудита
// арендатора: имя ключа и роль без значения ключа, метод и путь; повтор в
// пределах denialEvery не записывается.
func TestAccessDeniedAudit(t *testing.T) {
	eng := newFakeEngine()
	h := newTestAPI(t, eng, nil)
	for range 3 {
		if rec := do(t, h, http.MethodPost, "/api/v1/trips/T1/decision", keyManager, MediaJSON, `{"result":"PASS","reason":"x"}`); rec.Code != http.StatusForbidden {
			t.Fatalf("manager decision: %d", rec.Code)
		}
	}
	var got []ports.AuditRecord
	for _, r := range eng.audit {
		if r.Action == ports.AuditAccessDenied {
			got = append(got, r)
		}
	}
	if len(got) != 1 || got[0].TenantID != "t1" || got[0].Role != "manager" || got[0].Actor == "" ||
		got[0].Detail != "POST /api/v1/trips/T1/decision: role manager lacks permission decide" || strings.Contains(got[0].Actor, keyManager) {
		t.Fatalf("denials %+v", got)
	}
}

// TestSecurityHeaders проверяет заголовки безопасности на ответах API, в
// том числе на ответах об ошибке и проверках здоровья.
func TestSecurityHeaders(t *testing.T) {
	h := newTestAPI(t, newFakeEngine(), nil)
	for _, target := range []string{"/healthz", "/api/v1/trips", "/api/v1/nope"} {
		rec := do(t, h, http.MethodGet, target, keyViewer, "", "")
		for name, want := range map[string]string{
			"X-Content-Type-Options":       "nosniff",
			"X-Frame-Options":              "DENY",
			"Content-Security-Policy":      apiCSP,
			"Referrer-Policy":              "no-referrer",
			"Cross-Origin-Resource-Policy": "same-origin",
			"Cache-Control":                "no-store",
		} {
			if got := rec.Header().Get(name); got != want {
				t.Errorf("%s: %s = %q, want %q", target, name, got, want)
			}
		}
		if rec.Header().Get("Strict-Transport-Security") != "" {
			t.Errorf("%s: HSTS on plain HTTP", target)
		}
	}
	req := httptest.NewRequest(http.MethodGet, "https://api.example/healthz", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Header().Get("Strict-Transport-Security") == "" {
		t.Error("HSTS missing on TLS")
	}
}

// TestCORS проверяет проверку Origin: запрос с собственного адреса и без
// Origin проходит без заголовков CORS; разрешённый адрес получает
// Access-Control-Allow-Origin и ответ 204 на предварительный запрос; чужой
// адрес и Origin: null получают 403 ORIGIN_FORBIDDEN до аутентификации.
func TestCORS(t *testing.T) {
	h := newTestAPI(t, newFakeEngine(), func(o *Options) { o.AllowedOrigins = []string{"*.dispatch.example"} })
	send := func(method, origin string, hdr map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://api.local/api/v1/trips", nil)
		req.Header.Set(HeaderAPIKey, keyViewer)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := send(http.MethodGet, "", nil); rec.Code != http.StatusOK || rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("no origin: %d %v", rec.Code, rec.Header())
	}
	if rec := send(http.MethodGet, "http://API.local", nil); rec.Code != http.StatusOK || rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("same origin: %d %v", rec.Code, rec.Header())
	}
	rec := send(http.MethodGet, "https://ops.dispatch.example", nil)
	if rec.Code != http.StatusOK || rec.Header().Get("Access-Control-Allow-Origin") != "https://ops.dispatch.example" || !strings.Contains(rec.Header().Get("Vary"), "Origin") {
		t.Fatalf("allowed origin: %d %v", rec.Code, rec.Header())
	}
	pre := send(http.MethodOptions, "https://ops.dispatch.example", map[string]string{"Access-Control-Request-Method": "POST", "Access-Control-Request-Headers": "x-api-key"})
	if pre.Code != http.StatusNoContent || !strings.Contains(pre.Header().Get("Access-Control-Allow-Headers"), HeaderAPIKey) || pre.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Fatalf("preflight: %d %v", pre.Code, pre.Header())
	}
	for _, origin := range []string{"https://evil.example", "null", "https://dispatch.example.evil", "file://"} {
		rec := send(http.MethodGet, origin, nil)
		if rec.Code != http.StatusForbidden || decodeError(t, rec.Body.Bytes()).Code != CodeOriginForbidden || rec.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("origin %q: %d %s", origin, rec.Code, rec.Body)
		}
	}
	if err := (Options{AllowedOrigins: []string{"[bad"}}).Validate(); err == nil {
		t.Fatal("invalid origin pattern accepted")
	}
}

// TestWSOrigin проверяет проверку Origin подключения WebSocket: чужой адрес
// получает 403 до рукопожатия, адрес из AllowedOrigins подключается.
func TestWSOrigin(t *testing.T) {
	eng := newFakeEngine()
	env := newWSEnv(t, eng, func(o *Options) { o.AllowedOrigins = []string{"dispatch.example"} })
	u := "ws" + strings.TrimPrefix(env.ts.URL, "http") + "/api/v1/ws"
	dial := func(origin string) (*http.Response, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		h := http.Header{}
		h.Set(HeaderAPIKey, keyViewer)
		h.Set("Origin", origin)
		c, resp, err := websocket.Dial(ctx, u, &websocket.DialOptions{HTTPHeader: h})
		if c != nil {
			c.CloseNow()
		}
		return resp, err
	}
	if resp, err := dial("https://evil.example"); err == nil || resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign origin: resp %v err %v", resp, err)
	}
	if _, err := dial("https://dispatch.example"); err != nil {
		t.Fatalf("allowed origin: %v", err)
	}
}

// TestRecordTooLargeFromEngine проверяет ответ на запись больше предела
// транспорта: 413 RECORD_TOO_LARGE с описанием без Retry-After, а не 503
// с бесконечным повтором.
func TestRecordTooLargeFromEngine(t *testing.T) {
	eng := newFakeEngine()
	eng.ingestErr = fmt.Errorf("%w: message 3: 2000000 bytes exceed the broker limit of 1048576 bytes", ports.ErrRecordTooLarge)
	h := newTestAPI(t, eng, nil)
	rec := do(t, h, http.MethodPost, "/api/v1/telemetry", keyIngestSrc, MediaJSON, `[{"vehicle_id":"D1"}]`)
	if rec.Code != http.StatusRequestEntityTooLarge || decodeError(t, rec.Body.Bytes()).Code != CodeRecordTooLarge ||
		rec.Header().Get("Retry-After") != "" || !strings.Contains(rec.Body.String(), "message 3") {
		t.Fatalf("status %d %s %v", rec.Code, rec.Body, rec.Header())
	}
}
