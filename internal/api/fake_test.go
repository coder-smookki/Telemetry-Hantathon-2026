package api

import (
	"context"
	"fmt"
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

// Ключи доступа тестов. keyViewer - ключ с прежним именем роли viewer
// (руководитель), keyManager - с основным именем manager; keyIngestA и
// keyIngestB - ключи живого потока источников src-a и src-b арендаторов t1 и
// t2 (приём ключом инженера - загрузка истории, которая live-положения не
// двигает).
const (
	keyViewer     = "viewer-key-0000000001"
	keyViewerB    = "viewer-key-tenant-b-01"
	keyManager    = "manager-key-000000001"
	keyDispatcher = "dispatcher-key-000001"
	keyDispatchB  = "dispatcher-key-tenant-b"
	keyEngineer   = "engineer-key-00000001"
	keyEngineerB  = "engineer-key-tenant-b-1"
	keyIngestSrc  = "ingest-key-bound-src1"
	keyIngestA    = "ingest-key-tenant-a-src-a"
	keyIngestB    = "ingest-key-tenant-b-src-b"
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
	subs       []*fakeSub
	subCalls   int

	opErr       error
	actors      []ports.Actor
	ranges      [][2]time.Time
	dates       []string
	zones       []domain.InterferenceZone
	suggestions []ports.ZoneSuggestion
	audit       []ports.AuditRecord

	w5 *fake5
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

// fakeSub - подписка фальшивого ядра: арендатор, канал и признак
// закрытия канала.
type fakeSub struct {
	tenant string
	ch     chan ports.Notification
	closed bool
}

// Subscribe возвращает канал уведомлений арендатора tenantID, закрываемый
// при отмене ctx.
func (f *fakeEngine) Subscribe(ctx context.Context, tenantID string) (<-chan ports.Notification, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.subCalls++
	if f.subErr != nil {
		return nil, f.subErr
	}
	sub := &fakeSub{tenant: tenantID, ch: make(chan ports.Notification, 64)}
	f.subs = append(f.subs, sub)
	go func() {
		<-ctx.Done()
		f.mu.Lock()
		defer f.mu.Unlock()
		sub.closed = true
		close(sub.ch)
	}()
	return sub.ch, nil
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

// notify отправляет уведомление последнему открытому подписчику каждого
// арендатора, которому оно адресовано, как ядро: уведомление арендатора -
// только подписчику этого арендатора, уведомление без арендатора -
// подписчикам всех арендаторов (так проверяется, что соединение само
// узнаёт арендатора у ядра).
func (f *fakeEngine) notify(t *testing.T, n ports.Notification) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.subs) == 0 {
		t.Fatal("no subscribers")
	}
	seen := map[string]bool{}
	for i := len(f.subs) - 1; i >= 0; i-- {
		sub := f.subs[i]
		if sub.closed || seen[sub.tenant] || (n.TenantID != "" && n.TenantID != sub.tenant) {
			continue
		}
		seen[sub.tenant] = true
		select {
		case sub.ch <- n:
		case <-time.After(2 * time.Second):
			t.Fatal("notification not consumed")
		}
	}
}

// testKeys возвращает ключи доступа тестов.
func testKeys() map[string]Key {
	return map[string]Key{
		keyViewer:     {Role: RoleViewer, TenantID: "t1"},
		keyViewerB:    {Role: RoleViewer, TenantID: "t2"},
		keyManager:    {Role: RoleManager, TenantID: "t1"},
		keyDispatcher: {Role: RoleDispatcher, TenantID: "t1", Name: "disp-1"},
		keyDispatchB:  {Role: RoleDispatcher, TenantID: "t2", Name: "disp-b"},
		keyEngineer:   {Role: RoleEngineer, TenantID: "t1", Name: "eng-1"},
		keyEngineerB:  {Role: RoleEngineer, TenantID: "t2"},
		keyIngestSrc:  {Role: RoleIngest, TenantID: "t1", SourceID: "src-1", Devices: []string{"D1", "D2"}},
		keyIngestA:    {Role: RoleIngest, TenantID: "t1", SourceID: "src-a", Devices: []string{"BUS1"}},
		keyIngestB:    {Role: RoleIngest, TenantID: "t2", SourceID: "src-b", Devices: []string{"BUS1"}},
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

// latestOf возвращает последнюю ревизию рейса арендатора tenantID или
// ports.ErrNotFound. Вызывается под f.mu.
func (f *fakeEngine) latestOf(tenantID, tripID string) (domain.Verdict, error) {
	vs := f.verdicts[tripID]
	if len(vs) == 0 || vs[len(vs)-1].TenantID != tenantID {
		return domain.Verdict{}, ports.ErrNotFound
	}
	return vs[len(vs)-1], nil
}

// Decide добавляет ревизию с ручным решением поверх последней ревизии по
// контракту волны 5: сначала ключ идемпотентности (тот же ключ и то же
// содержание - прежняя ревизия без новой, другое содержание -
// ErrIdempotencyConflict), затем ожидаемая ревизия (другая последняя -
// ErrRevisionChanged) и вид решения (снятие - только с итогом FAIL).
func (f *fakeEngine) Decide(_ context.Context, d domain.ManualDecision, a ports.Actor) (domain.Verdict, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actors = append(f.actors, a)
	st := f.state5()
	st.decideCalls++
	if f.opErr != nil {
		return domain.Verdict{}, f.opErr
	}
	v, err := f.latestOf(d.TenantID, d.TripID)
	if err != nil {
		return v, err
	}
	if d.IdempotencyKey != "" {
		if prev, ok := st.decisions[d.TenantID+"/"+d.IdempotencyKey]; ok {
			if prev.content != decisionKey(d) {
				return domain.Verdict{}, ports.ErrIdempotencyConflict
			}
			for _, old := range f.verdicts[d.TripID] {
				if old.Revision == prev.revision {
					return old, nil
				}
			}
		}
	}
	if d.BaseRevision > 0 && d.BaseRevision != v.Revision {
		return domain.Verdict{}, ports.ErrRevisionChanged
	}
	if d.Kind == domain.DecisionCancel && d.Result != domain.TriFail {
		return domain.Verdict{}, fmt.Errorf("%w: cancellation needs FAIL", ports.ErrInvalid)
	}
	d.DecidedBy = a.ID
	d.BaseAutoResult = v.Result
	v.AutoResult, v.Result, v.Manual = v.Result, d.Result, &d
	v.Revision++
	f.verdicts[d.TripID] = append(f.verdicts[d.TripID], v)
	if d.IdempotencyKey != "" {
		st.decisions[d.TenantID+"/"+d.IdempotencyKey] = decided{content: decisionKey(d), revision: v.Revision}
	}
	return v, nil
}

// RevokeDecision добавляет ревизию без ручного решения.
func (f *fakeEngine) RevokeDecision(_ context.Context, tenantID, tripID string, a ports.Actor) (domain.Verdict, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actors = append(f.actors, a)
	v, err := f.latestOf(tenantID, tripID)
	if err != nil {
		return v, err
	}
	if v.Manual == nil {
		return domain.Verdict{}, ports.ErrNoDecision
	}
	v.Result, v.AutoResult, v.Manual = v.AutoResult, "", nil
	v.Revision++
	f.verdicts[tripID] = append(f.verdicts[tripID], v)
	return v, nil
}

// RecomputeTrip возвращает последнюю ревизию рейса без изменений.
func (f *fakeEngine) RecomputeTrip(_ context.Context, tenantID, tripID string, a ports.Actor) (domain.Verdict, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actors = append(f.actors, a)
	v, err := f.latestOf(tenantID, tripID)
	return v, false, err
}

// RecomputeRange запоминает интервал и возвращает рейсы арендатора.
func (f *fakeEngine) RecomputeRange(_ context.Context, tenantID string, from, to time.Time, a ports.Actor) (ports.RecomputeResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actors = append(f.actors, a)
	if !from.Before(to) {
		return ports.RecomputeResult{}, fmt.Errorf("%w: need from < to", ports.ErrInvalid)
	}
	f.ranges = append(f.ranges, [2]time.Time{from, to})
	res := ports.RecomputeResult{Trips: []string{}, Revised: []string{}}
	for _, t := range f.trips {
		if t.TenantID == tenantID {
			res.Trips = append(res.Trips, t.TripID)
		}
	}
	return res, nil
}

// Summary запоминает дату и возвращает число рейсов арендатора.
func (f *fakeEngine) Summary(_ context.Context, tenantID, date string) (ports.DaySummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dates = append(f.dates, date)
	out := ports.DaySummary{TenantID: tenantID, Date: date, Routes: []ports.RouteSummary{}}
	for _, t := range f.trips {
		if t.TenantID == tenantID {
			out.Trips++
		}
	}
	return out, nil
}

// Zones возвращает зоны арендатора.
func (f *fakeEngine) Zones(_ context.Context, tenantID string) ([]domain.InterferenceZone, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []domain.InterferenceZone{}
	for _, z := range f.zones {
		if z.TenantID == tenantID {
			out = append(out, z)
		}
	}
	return out, nil
}

// AddZone сохраняет зону с очередным идентификатором.
func (f *fakeEngine) AddZone(_ context.Context, z domain.InterferenceZone, a ports.Actor) (domain.InterferenceZone, []string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actors = append(f.actors, a)
	if f.opErr != nil {
		return domain.InterferenceZone{}, nil, f.opErr
	}
	z.ID, z.CreatedBy = fmt.Sprintf("zone-%d", len(f.zones)+1), a.ID
	f.zones = append(f.zones, z)
	return z, []string{}, nil
}

// RemoveZone удаляет зону арендатора.
func (f *fakeEngine) RemoveZone(_ context.Context, tenantID, zoneID string, a ports.Actor) (domain.InterferenceZone, []string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actors = append(f.actors, a)
	for i, z := range f.zones {
		if z.TenantID == tenantID && z.ID == zoneID {
			f.zones = append(f.zones[:i], f.zones[i+1:]...)
			return z, []string{}, nil
		}
	}
	return domain.InterferenceZone{}, nil, ports.ErrNotFound
}

// ZoneSuggestions возвращает заданные предложения зон.
func (f *fakeEngine) ZoneSuggestions(context.Context, string) ([]ports.ZoneSuggestion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ports.ZoneSuggestion(nil), f.suggestions...), nil
}

// Audit возвращает записи арендатора по условиям q.
func (f *fakeEngine) Audit(_ context.Context, tenantID string, q ports.AuditQuery) ([]ports.AuditRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []ports.AuditRecord{}
	for i := range f.audit {
		r := f.audit[i]
		if q.Newest {
			r = f.audit[len(f.audit)-1-i]
		}
		if r.TenantID == tenantID && q.Match(r) {
			out = append(out, r)
			if q.Limit > 0 && len(out) >= q.Limit {
				break
			}
		}
	}
	return out, nil
}

// RecordAudit добавляет запись с очередным номером.
func (f *fakeEngine) RecordAudit(_ context.Context, rec ports.AuditRecord) (ports.AuditRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rec.Seq = int64(len(f.audit)) + 1
	f.audit = append(f.audit, rec)
	return rec, nil
}
