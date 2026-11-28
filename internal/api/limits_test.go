package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// blockingIngest - ядро, приём в котором ждёт release: так в обработке
// держится пачка, пока проверяется предел одновременной работы.
type blockingIngest struct {
	*fakeEngine
	entered chan struct{}
	release chan struct{}
}

func (b *blockingIngest) Ingest(ctx context.Context, msgs []ports.RawMessage, at time.Time) (ports.IngestResult, error) {
	b.entered <- struct{}{}
	<-b.release
	return b.fakeEngine.Ingest(ctx, msgs, at)
}

// watchedBody - тело запроса, которое отмечает, что его начали читать.
type watchedBody struct {
	r    io.Reader
	read atomic.Bool
}

func (w *watchedBody) Read(p []byte) (int, error) {
	w.read.Store(true)
	return w.r.Read(p)
}

// TestIngestConcurrencyLimit проверяет предел пачек телематики в обработке:
// вторая пачка того же ключа при пределе 1 получает 429 RATE_LIMITED, пачка
// другого ключа при пределе сервиса 1 - 503 INGEST_UNAVAILABLE, обе с
// Retry-After и до чтения тела; после завершения первой пачки приём снова
// идёт.
func TestIngestConcurrencyLimit(t *testing.T) {
	eng := &blockingIngest{fakeEngine: newFakeEngine(), entered: make(chan struct{}, 1), release: make(chan struct{})}
	h := newTestAPI(t, eng, func(o *Options) { o.MaxIngestPerKey, o.MaxIngest = 1, 1 })
	point := `[{"vehicle_id":"D1","timestamp":"2026-03-01T10:00:00Z","latitude":61.5,"longitude":69.25}]`
	done := make(chan int, 1)
	go func() {
		done <- do(t, h, http.MethodPost, "/api/v1/telemetry", keyIngestSrc, MediaJSON, point).Code
	}()
	<-eng.entered
	for _, c := range []struct {
		key    string
		status int
		code   string
	}{{keyIngestSrc, http.StatusTooManyRequests, CodeRateLimited}, {keyEngineer, http.StatusServiceUnavailable, CodeIngestUnavailable}} {
		body := &watchedBody{r: strings.NewReader(point)}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/telemetry?source_id=src-1", body)
		req.Header.Set(HeaderAPIKey, c.key)
		req.Header.Set("Content-Type", MediaJSON)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != c.status || decodeError(t, rec.Body.Bytes()).Code != c.code || rec.Header().Get("Retry-After") == "" || body.read.Load() {
			t.Fatalf("key %s: %d %s retry-after %q body read %v", c.key, rec.Code, rec.Body.String(), rec.Header().Get("Retry-After"), body.read.Load())
		}
	}
	close(eng.release)
	if code := <-done; code != http.StatusAccepted {
		t.Fatalf("first batch: %d", code)
	}
	go func() { <-eng.entered }()
	if rec := do(t, h, http.MethodPost, "/api/v1/telemetry", keyIngestSrc, MediaJSON, point); rec.Code != http.StatusAccepted {
		t.Fatalf("after release: %d %s", rec.Code, rec.Body.String())
	}
}

// TestIngestChargesBodySize проверяет, что крупная пачка расходует маркеры
// частоты ключа по размеру тела: после пачки в 1 МиБ при всплеске 10 и
// почти нулевой частоте следующий запрос ключа получает 429, а запрос
// другого ключа проходит.
func TestIngestChargesBodySize(t *testing.T) {
	h := newTestAPI(t, newFakeEngine(), func(o *Options) { o.RateLimit, o.RateBurst = 0.001, 10 })
	var b strings.Builder
	b.WriteString("[")
	for i := 0; b.Len() < 1<<20; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"vehicle_id":"D1","timestamp":"2026-03-01T10:%02d:%02dZ","latitude":61.5,"longitude":69.25,"pad":"%s"}`, (i/60)%60, i%60, strings.Repeat("x", 200))
	}
	b.WriteString("]")
	if rec := do(t, h, http.MethodPost, "/api/v1/telemetry", keyIngestSrc, MediaJSON, b.String()); rec.Code != http.StatusAccepted {
		t.Fatalf("large batch: %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(t, h, http.MethodGet, "/api/v1/trips", keyIngestSrc, "", ""); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("next request of the same key: %d", rec.Code)
	}
	if rec := do(t, h, http.MethodGet, "/api/v1/trips", keyViewer, "", ""); rec.Code != http.StatusOK {
		t.Fatalf("another key: %d", rec.Code)
	}
}

// TestBeaconBatchLimit проверяет предел посещений маяков в одной пачке:
// больше maxBeaconRecords - 413 TOO_MANY_RECORDS до вызова ядра.
func TestBeaconBatchLimit(t *testing.T) {
	eng := newFakeEngine()
	h := newTestAPI(t, eng, func(o *Options) { o.RateLimit = -1 })
	var b strings.Builder
	for i := 0; i <= maxBeaconRecords; i++ {
		fmt.Fprintf(&b, `{"device_id":"D1","beacon_id":"B%d","event_time":"2026-03-01T10:00:00Z"}`+"\n", i)
	}
	rec := do(t, h, http.MethodPost, "/api/v1/telemetry", keyIngestSrc, MediaNDJSON, b.String())
	if rec.Code != http.StatusRequestEntityTooLarge || decodeError(t, rec.Body.Bytes()).Code != CodeTooManyRecords || len(eng.ingested) != 0 {
		t.Fatalf("%d %s, ingested %d", rec.Code, rec.Body.String(), len(eng.ingested))
	}
}

// TestWSStreamLimit проверяет пределы открытых потоков WebSocket: при
// пределе ключа 2 третий поток того же ключа - 429, при пределе сервиса 3
// поток другого ключа сверх него - 503 STREAM_UNAVAILABLE; закрытый поток
// освобождает место.
func TestWSStreamLimit(t *testing.T) {
	eng := newFakeEngine()
	seedStream(eng)
	env := newWSEnv(t, eng, func(o *Options) { o.WSMaxPerKey, o.WSMax = 2, 3 })
	var open []func()
	for range 2 {
		c, _, err := env.dial(t, keyViewer, "")
		if err != nil {
			t.Fatal(err)
		}
		readMsg(t, c)
		open = append(open, func() { c.CloseNow() })
	}
	if _, resp, err := env.dial(t, keyViewer, ""); err == nil || resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("third stream of the key: %v %v", resp, err)
	}
	c, _, err := env.dial(t, keyDispatcher, "")
	if err != nil {
		t.Fatal(err)
	}
	readMsg(t, c)
	if _, resp, err := env.dial(t, keyEngineer, ""); err == nil || resp == nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("stream over the service limit: %v %v", resp, err)
	}
	open[0]()
	deadline := time.Now().Add(5 * time.Second)
	for {
		c2, _, err := env.dial(t, keyViewer, "")
		if err == nil {
			c2.CloseNow()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("closed stream did not free its place: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	c.CloseNow()
	open[1]()
}

// TestDeniedAuditKeepsEscapedPath проверяет, что отказ в доступе к пути с
// %00 записывается в журнал аудита с экранированным путём, без байта NUL.
func TestDeniedAuditKeepsEscapedPath(t *testing.T) {
	eng := newFakeEngine()
	h := newTestAPI(t, eng, nil)
	if rec := do(t, h, http.MethodPost, "/api/v1/trips/%00/decision", keyManager, MediaJSON, `{"result":"PASS","reason":"x"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("status %d", rec.Code)
	}
	if len(eng.audit) != 1 || !strings.Contains(eng.audit[0].Detail, "/trips/%00/decision") || strings.ContainsRune(eng.audit[0].Detail, 0) {
		t.Fatalf("audit %+v", eng.audit)
	}
}

// TestKeyNamesIdentifyPeople проверяет имена ключей: два ключа арендатора с
// одним именем и имя вида роль-8 hex отклоняются Validate, а New не
// принимает ни один из ключей с общим именем; одно имя у разных
// арендаторов допустимо.
func TestKeyNamesIdentifyPeople(t *testing.T) {
	shared := map[string]Key{
		"dispatcher-key-a-0001": {Role: RoleDispatcher, TenantID: "t1", Name: "ops"},
		"dispatcher-key-b-0002": {Role: RoleDispatcher, TenantID: "t1", Name: "ops"},
		"dispatcher-key-c-0003": {Role: RoleDispatcher, TenantID: "t2", Name: "ops"},
	}
	err := Options{Keys: shared}.Validate()
	if err == nil || !strings.Contains(err.Error(), `"ops"`) || strings.Count(err.Error(), "named") != 1 {
		t.Fatalf("duplicate names: %v", err)
	}
	reserved := Options{Keys: map[string]Key{"dispatcher-key-a-0001": {Role: RoleDispatcher, TenantID: "t1", Name: "manager-1a2b3c4d"}}}
	if err := reserved.Validate(); err == nil || !strings.Contains(err.Error(), "reserved") {
		t.Fatalf("generated-form name: %v", err)
	}
	h := New(newFakeEngine(), Options{Keys: shared, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	for value, want := range map[string]int{"dispatcher-key-a-0001": http.StatusUnauthorized, "dispatcher-key-b-0002": http.StatusUnauthorized, "dispatcher-key-c-0003": http.StatusOK} {
		if rec := do(t, h, http.MethodGet, "/api/v1/me", value, "", ""); rec.Code != want {
			t.Fatalf("key %s: %d, want %d", value, rec.Code, want)
		}
	}
}

// TestAuditNewestFirst проверяет журнал аудита от новых записей: первая
// страница order=desc - последние записи, курсор продолжает к старым, курсор
// другого порядка отклоняется, неизвестный порядок - 400.
func TestAuditNewestFirst(t *testing.T) {
	eng := newFakeEngine()
	for i := range 5 {
		_, _ = eng.RecordAudit(context.Background(), ports.AuditRecord{TenantID: "t1", Actor: "disp-1", Action: ports.AuditZoneAdd, ZoneID: fmt.Sprintf("z%d", i)})
	}
	h := newTestAPI(t, eng, nil)
	page := func(target string) AuditPage {
		t.Helper()
		rec := do(t, h, http.MethodGet, target, keyDispatcher, "", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", target, rec.Code, rec.Body.String())
		}
		var p AuditPage
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	first := page("/api/v1/audit?order=desc&limit=2")
	if len(first.Items) != 2 || first.Items[0].Seq != 5 || first.Items[1].Seq != 4 || first.NextCursor == "" {
		t.Fatalf("first page %+v", first)
	}
	second := page("/api/v1/audit?order=desc&limit=2&cursor=" + first.NextCursor)
	if len(second.Items) != 2 || second.Items[0].Seq != 3 {
		t.Fatalf("second page %+v", second)
	}
	if rec := do(t, h, http.MethodGet, "/api/v1/audit?limit=2&cursor="+first.NextCursor, keyDispatcher, "", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("cursor of another order: %d", rec.Code)
	}
	if rec := do(t, h, http.MethodGet, "/api/v1/audit?order=newest", keyDispatcher, "", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown order: %d", rec.Code)
	}
}

// TestZoneKindPassedToEngine проверяет, что вид зоны из запроса доходит до
// ядра и возвращается в ответе.
func TestZoneKindPassedToEngine(t *testing.T) {
	eng := newFakeEngine()
	h := newTestAPI(t, eng, nil)
	body := `{"kind":"group_spoof","center":{"lat":61.0,"lon":69.0},"radius_m":300,"from":"2026-03-01T10:00:00Z","to":"2026-03-01T11:00:00Z","reason":"подтверждено"}`
	rec := do(t, h, http.MethodPost, "/api/v1/zones", keyDispatcher, MediaJSON, body)
	var got ZoneChange
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &got) != nil || got.Zone.Kind != domain.ZoneKindGroupSpoof || eng.zones[0].Kind != domain.ZoneKindGroupSpoof {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}
