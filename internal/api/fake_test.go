package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// Ключи доступа тестов.
const (
	keyViewer     = "viewer-key-0000000001"
	keyViewerB    = "viewer-key-tenant-b-01"
	keyDispatcher = "dispatcher-key-000001"
	keyDispatchB  = "dispatcher-key-tenant-b"
	keyIngest     = "ingest-key-000000001"
	keyIngestSrc  = "ingest-key-bound-src1"
	keyShort      = "short"
)

// testNow - фиксированное время сервера в тестах.
var testNow = time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)

// fakeEngine - детерминированная реализация ports.Engine в памяти.
type fakeEngine struct {
	mu         sync.Mutex
	trips      []ports.TripSummary
	verdicts   map[string][]domain.Verdict
	fleet      map[string]ports.LivePosition
	ingested   [][]ports.RawMessage
	received   []time.Time
	result     ports.IngestResult
	ingestErr  error
	advanceErr error
	advanced   []time.Time
	revised    []string
	outages    map[string][]domain.Event
	review     []ports.ReviewItem
	subErr     error
	subs       []chan ports.Notification
	subCalls   int
}

// newFakeEngine возвращает пустое ядро.
func newFakeEngine() *fakeEngine {
	return &fakeEngine{verdicts: map[string][]domain.Verdict{}, fleet: map[string]ports.LivePosition{}, outages: map[string][]domain.Event{}}
}

// Ingest сохраняет пачку и возвращает заданный результат или ошибку.
func (f *fakeEngine) Ingest(_ context.Context, msgs []ports.RawMessage, receivedAt time.Time) (ports.IngestResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ingestErr != nil {
		return ports.IngestResult{}, f.ingestErr
	}
	f.ingested = append(f.ingested, msgs)
	f.received = append(f.received, receivedAt)
	res := f.result
	if res.Accepted == 0 {
		res.Accepted = len(msgs)
	}
	return res, nil
}

// Advance запоминает момент и возвращает заданный список рейсов.
func (f *fakeEngine) Advance(_ context.Context, asOf time.Time) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.advanced = append(f.advanced, asOf)
	if f.advanceErr != nil {
		return nil, f.advanceErr
	}
	return append([]string(nil), f.revised...), nil
}

// LinkOutages возвращает интервалы потери связи устройства арендатора.
func (f *fakeEngine) LinkOutages(_ context.Context, tenantID, deviceID string) ([]domain.Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]domain.Event{}, f.outages[tenantID+"/"+deviceID]...), nil
}

// Review возвращает очередь разбора арендатора.
func (f *fakeEngine) Review(_ context.Context, tenantID string) ([]ports.ReviewItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []ports.ReviewItem{}
	for _, r := range f.review {
		if r.TenantID == tenantID {
			out = append(out, r)
		}
	}
	return out, nil
}

// Trips возвращает копию сводок рейсов.
func (f *fakeEngine) Trips(context.Context) ([]ports.TripSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ports.TripSummary(nil), f.trips...), nil
}

// Trip возвращает последнюю ревизию рейса.
func (f *fakeEngine) Trip(_ context.Context, id string) (domain.Verdict, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	vs := f.verdicts[id]
	if len(vs) == 0 {
		return domain.Verdict{}, false, nil
	}
	return vs[len(vs)-1], true, nil
}

// Revisions возвращает все ревизии рейса.
func (f *fakeEngine) Revisions(_ context.Context, id string) ([]domain.Verdict, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]domain.Verdict(nil), f.verdicts[id]...), nil
}

// Live возвращает положение устройства арендатора.
func (f *fakeEngine) Live(_ context.Context, tenantID, deviceID string) (ports.LivePosition, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.fleet[tenantID+"/"+deviceID]
	return p, ok, nil
}

// Fleet возвращает положения всех устройств.
func (f *fakeEngine) Fleet(context.Context) ([]ports.LivePosition, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]ports.LivePosition, 0, len(f.fleet))
	for _, p := range f.fleet {
		out = append(out, p)
	}
	return out, nil
}

// Subscribe возвращает канал, закрываемый при отмене ctx.
func (f *fakeEngine) Subscribe(ctx context.Context) (<-chan ports.Notification, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.subCalls++
	if f.subErr != nil {
		return nil, f.subErr
	}
	ch := make(chan ports.Notification, 64)
	f.subs = append(f.subs, ch)
	go func() {
		<-ctx.Done()
		f.mu.Lock()
		defer f.mu.Unlock()
		close(ch)
	}()
	return ch, nil
}

// setPosition обновляет live-положение устройства.
func (f *fakeEngine) setPosition(p ports.LivePosition) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fleet[p.TenantID+"/"+p.DeviceID] = p
}

// addVerdict добавляет ревизию рейса.
func (f *fakeEngine) addVerdict(v domain.Verdict) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.verdicts[v.TripID] = append(f.verdicts[v.TripID], v)
}

// setOutages задаёт интервалы потери связи устройства арендатора.
func (f *fakeEngine) setOutages(tenantID, deviceID string, evs ...domain.Event) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.outages[tenantID+"/"+deviceID] = evs
}

// notify отправляет уведомление последнему подписчику.
func (f *fakeEngine) notify(t *testing.T, n ports.Notification) {
	t.Helper()
	f.mu.Lock()
	if len(f.subs) == 0 {
		f.mu.Unlock()
		t.Fatal("no subscribers")
	}
	ch := f.subs[len(f.subs)-1]
	f.mu.Unlock()
	select {
	case ch <- n:
	case <-time.After(2 * time.Second):
		t.Fatal("notification not consumed")
	}
}

// testKeys возвращает ключи доступа тестов.
func testKeys() map[string]Key {
	return map[string]Key{
		keyViewer:     {Role: RoleViewer, TenantID: "t1"},
		keyViewerB:    {Role: RoleViewer, TenantID: "t2"},
		keyDispatcher: {Role: RoleDispatcher, TenantID: "t1"},
		keyDispatchB:  {Role: RoleDispatcher, TenantID: "t2"},
		keyIngest:     {Role: RoleIngest, TenantID: "t1"},
		keyIngestSrc:  {Role: RoleIngest, TenantID: "t1", SourceID: "src-1"},
		keyShort:      {Role: RoleDispatcher, TenantID: "t1"},
	}
}

// newTestAPI создаёт обработчик API над engine с тестовыми ключами и
// часами; mutate изменяет настройки перед созданием.
func newTestAPI(t *testing.T, engine ports.Engine, mutate func(*Options)) http.Handler {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	opts := Options{
		Keys:           testKeys(),
		Now:            func() time.Time { return testNow },
		BaseContext:    ctx,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		WSPingInterval: time.Hour,
	}
	if mutate != nil {
		mutate(&opts)
	}
	return New(engine, opts)
}

// do выполняет запрос к обработчику h с ключом key (пустой - без ключа).
func do(t *testing.T, h http.Handler, method, target, key, contentType, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if key != "" {
		req.Header.Set(HeaderAPIKey, key)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}
