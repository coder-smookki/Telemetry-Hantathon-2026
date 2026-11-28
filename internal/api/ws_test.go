package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/google/go-cmp/cmp"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// wsEnv - тестовый сервер API с доступом к концентратору.
type wsEnv struct {
	eng *fakeEngine
	srv *server
	ts  *httptest.Server
}

// newWSEnv запускает тестовый HTTP-сервер API над eng; mutate изменяет
// настройки перед созданием.
func newWSEnv(t *testing.T, eng *fakeEngine, mutate func(*Options)) *wsEnv {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	opts := Options{
		Keys:                testKeys(),
		Now:                 func() time.Time { return testNow },
		BaseContext:         ctx,
		Logger:              slog.New(slog.NewTextHandler(io.Discard, nil)),
		WSPingInterval:      time.Hour,
		WSReconcileInterval: time.Hour,
	}
	if mutate != nil {
		mutate(&opts)
	}
	srv := newServer(eng, opts)
	ts := httptest.NewServer(srv.routes())
	t.Cleanup(func() {
		cancel()
		ts.Close()
	})
	return &wsEnv{eng: eng, srv: srv, ts: ts}
}

// dial подключается к /api/v1/ws с ключом key и курсором cursor.
func (e *wsEnv) dial(t *testing.T, key, cursor string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	u := "ws" + strings.TrimPrefix(e.ts.URL, "http") + "/api/v1/ws"
	if cursor != "" {
		u += "?cursor=" + url.QueryEscape(cursor)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h := http.Header{}
	if key != "" {
		h.Set(HeaderAPIKey, key)
	}
	c, resp, err := websocket.Dial(ctx, u, &websocket.DialOptions{HTTPHeader: h})
	if c != nil {
		t.Cleanup(func() { c.CloseNow() })
	}
	return c, resp, err
}

// waitSeq ждёт, пока концентратор арендатора t1 обработает n уведомлений
// текущей эпохи.
func (e *wsEnv) waitSeq(t *testing.T, n uint64) {
	t.Helper()
	th := e.srv.hub.forTenant("t1")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		th.mu.Lock()
		seq := th.seq
		th.mu.Unlock()
		if seq >= n {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("hub did not reach seq %d", n)
}

// readMsg читает следующее сообщение и возвращает его тип и сырое тело.
func readMsg(t *testing.T, c *websocket.Conn) (string, []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, data, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		t.Fatalf("message is not JSON: %s", data)
	}
	return head.Type, data
}

// expect читает следующее сообщение, проверяет тип и разбирает его в v.
func expect(t *testing.T, c *websocket.Conn, typ string, v any) {
	t.Helper()
	got, data := readMsg(t, c)
	if got != typ {
		t.Fatalf("message type = %q, want %q: %s", got, typ, data)
	}
	if err := json.Unmarshal(data, v); err != nil {
		t.Fatal(err)
	}
}

// pos возвращает live-положение устройства арендатора t1 с версией v.
func pos(device string, v int64) ports.LivePosition {
	return ports.LivePosition{TenantID: "t1", DeviceID: device, EventID: "e" + device, Version: v, EventTime: testNow.Add(time.Duration(v) * time.Second)}
}

// positionNote возвращает уведомление position.delta с полезной нагрузкой p.
func positionNote(p ports.LivePosition) ports.Notification {
	return ports.Notification{Kind: KindPositionDelta, DeviceID: p.DeviceID, Version: p.Version, Payload: p}
}

// seedStream заполняет ядро для тестов потока: D1 v3 и D2 v1 арендатора t1,
// D9 арендатора t2, рейс T1 ревизии 1.
func seedStream(eng *fakeEngine) {
	eng.setPosition(pos("D1", 3))
	eng.setPosition(pos("D2", 1))
	eng.setPosition(ports.LivePosition{TenantID: "t2", DeviceID: "D9", Version: 7})
	eng.trips = []ports.TripSummary{{TripID: "T1", TenantID: "t1", PatternID: "P1", PlannedStart: testNow, Lifecycle: domain.LifecycleInProgress, Status: domain.StatusProvisional, Result: domain.TriUnknown, Revision: 1}}
	eng.addVerdict(domain.Verdict{TripID: "T1", TenantID: "t1", PatternID: "P1", Revision: 1, Lifecycle: domain.LifecycleInProgress, Status: domain.StatusProvisional, Result: domain.TriUnknown})
}

// TestWSSnapshotThenDeltas проверяет снимок при подключении, затем дельты в
// порядке уведомлений: устаревшие версии, чужой арендатор и устаревшие
// ревизии отбрасываются; уведомление без полезной нагрузки дополняется
// состоянием ядра.
func TestWSSnapshotThenDeltas(t *testing.T) {
	eng := newFakeEngine()
	seedStream(eng)
	env := newWSEnv(t, eng, nil)
	c, _, err := env.dial(t, keyViewer, "")
	if err != nil {
		t.Fatal(err)
	}
	var snap SnapshotMessage
	expect(t, c, MessageSnapshot, &snap)
	if snap.Resync || snap.Cursor == "" || !snap.ServerTime.Equal(testNow) {
		t.Fatalf("snapshot header = %+v", snap)
	}
	var devices []string
	for _, p := range snap.Fleet {
		devices = append(devices, p.DeviceID)
	}
	if diff := cmp.Diff([]string{"D1", "D2"}, devices); diff != "" {
		t.Fatalf("snapshot fleet (-want +got):\n%s", diff)
	}
	if len(snap.Trips) != 1 || snap.Trips[0].TripID != "T1" || snap.Trips[0].Revision != 1 {
		t.Fatalf("snapshot trips = %+v", snap.Trips)
	}

	eng.notify(t, positionNote(pos("D1", 2)))
	eng.notify(t, ports.Notification{Kind: KindPositionDelta, DeviceID: "D9", Version: 8, Payload: ports.LivePosition{TenantID: "t2", DeviceID: "D9", Version: 8}})
	eng.notify(t, positionNote(pos("D1", 4)))
	eng.notify(t, ports.Notification{Kind: KindTripRevised, TripID: "T1", Version: 2, Payload: domain.Verdict{TripID: "T1", TenantID: "t1", Revision: 2, Lifecycle: domain.LifecycleFinished, Status: domain.StatusFinal, Result: domain.TriFail, ReasonCodes: []string{domain.ReasonOffRoute}, EvaluatedAt: testNow}})
	eng.notify(t, ports.Notification{Kind: KindTripRevised, TripID: "T1", Version: 1, Payload: ports.TripSummary{TripID: "T1", TenantID: "t1", Revision: 1}})
	eng.notify(t, ports.Notification{Kind: "unknown.kind"})
	eng.setPosition(pos("D2", 6))
	eng.notify(t, ports.Notification{Kind: KindPositionDelta, DeviceID: "D2", Version: 6})

	var p PositionMessage
	expect(t, c, KindPositionDelta, &p)
	if p.DeviceID != "D1" || p.Version != 4 || p.Position.Version != 4 || p.Cursor == "" || p.Cursor == snap.Cursor {
		t.Fatalf("first delta = %+v", p)
	}
	var tm TripMessage
	expect(t, c, KindTripRevised, &tm)
	if tm.TripID != "T1" || tm.Version != 2 || tm.Trip.Result != domain.TriFail || tm.Trip.Lifecycle != domain.LifecycleFinished || tm.Trip.EvaluatedAt == nil {
		t.Fatalf("trip delta = %+v", tm)
	}
	var p2 PositionMessage
	expect(t, c, KindPositionDelta, &p2)
	if p2.DeviceID != "D2" || p2.Version != 6 {
		t.Fatalf("second delta = %+v", p2)
	}
}

// TestWSReconnectResume проверяет переподключение по известному курсору:
// клиент получает текущее состояние изменённых сущностей, затем resumed, и
// версии устройства не регрессируют относительно досланных.
func TestWSReconnectResume(t *testing.T) {
	eng := newFakeEngine()
	seedStream(eng)
	env := newWSEnv(t, eng, nil)
	c, _, err := env.dial(t, keyViewer, "")
	if err != nil {
		t.Fatal(err)
	}
	var snap SnapshotMessage
	expect(t, c, MessageSnapshot, &snap)
	eng.setPosition(pos("D1", 4))
	eng.notify(t, positionNote(pos("D1", 4)))
	var p PositionMessage
	expect(t, c, KindPositionDelta, &p)
	last := p.Cursor
	c.Close(websocket.StatusNormalClosure, "")

	eng.setPosition(pos("D1", 6))
	eng.notify(t, positionNote(pos("D1", 5)))
	eng.notify(t, positionNote(pos("D1", 6)))
	eng.addVerdict(domain.Verdict{TripID: "T1", TenantID: "t1", Revision: 2, Lifecycle: domain.LifecycleFinished, Status: domain.StatusFinal, Result: domain.TriPass})
	eng.notify(t, ports.Notification{Kind: KindTripRevised, TripID: "T1", Version: 2})
	env.waitSeq(t, 4)

	c2, _, err := env.dial(t, keyViewer, last)
	if err != nil {
		t.Fatal(err)
	}
	var rp PositionMessage
	expect(t, c2, KindPositionDelta, &rp)
	if rp.DeviceID != "D1" || rp.Version != 6 || rp.Cursor != last {
		t.Fatalf("resumed position = %+v", rp)
	}
	var rt TripMessage
	expect(t, c2, KindTripRevised, &rt)
	if rt.TripID != "T1" || rt.Version != 2 || rt.Trip.Result != domain.TriPass {
		t.Fatalf("resumed trip = %+v", rt)
	}
	var done ResumedMessage
	expect(t, c2, MessageResumed, &done)
	if done.Cursor == "" || done.Cursor == last {
		t.Fatalf("resumed cursor = %q", done.Cursor)
	}

	eng.notify(t, positionNote(pos("D1", 5)))
	eng.notify(t, positionNote(pos("D1", 6)))
	eng.notify(t, positionNote(pos("D1", 7)))
	var next PositionMessage
	expect(t, c2, KindPositionDelta, &next)
	if next.Version != 7 {
		t.Fatalf("version regressed or repeated after resume: got %d, want 7", next.Version)
	}
}

// TestWSUnknownCursorResync проверяет, что неизвестный, чужой эпохи или
// опережающий курсор приводит к снимку с resync = true.
func TestWSUnknownCursorResync(t *testing.T) {
	eng := newFakeEngine()
	seedStream(eng)
	env := newWSEnv(t, eng, nil)
	c, _, err := env.dial(t, keyViewer, "")
	if err != nil {
		t.Fatal(err)
	}
	var snap SnapshotMessage
	expect(t, c, MessageSnapshot, &snap)
	epoch, _, _ := strings.Cut(snap.Cursor, ".")
	for _, cursor := range []string{"bogus", "old-epoch.0", epoch + ".999", epoch + ".x"} {
		c2, _, err := env.dial(t, keyViewer, cursor)
		if err != nil {
			t.Fatal(err)
		}
		var s2 SnapshotMessage
		expect(t, c2, MessageSnapshot, &s2)
		if !s2.Resync || len(s2.Fleet) != 2 {
			t.Fatalf("cursor %q: snapshot = %+v", cursor, s2)
		}
	}
}

// TestWSAuth проверяет 401 без ключа, 403 для роли ingest и доступ по
// параметру api_key для браузерных клиентов.
func TestWSAuth(t *testing.T) {
	env := newWSEnv(t, newFakeEngine(), nil)
	cases := []struct {
		key  string
		want int
	}{
		{"", http.StatusUnauthorized},
		{"unknown-key-0000000000", http.StatusUnauthorized},
		{keyIngestSrc, http.StatusForbidden},
	}
	for _, c := range cases {
		_, resp, err := env.dial(t, c.key, "")
		if err == nil || resp == nil || resp.StatusCode != c.want {
			t.Fatalf("key %q: err = %v resp = %v, want %d", c.key, err, resp, c.want)
		}
	}
	u := "ws" + strings.TrimPrefix(env.ts.URL, "http") + "/api/v1/ws?api_key=" + keyViewer
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, u, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	if typ, _ := readMsg(t, c); typ != MessageSnapshot {
		t.Fatalf("type = %s", typ)
	}
}

// TestWSStreamUnavailable проверяет 503 STREAM_UNAVAILABLE, если ядро не
// даёт подписку.
func TestWSStreamUnavailable(t *testing.T) {
	eng := newFakeEngine()
	eng.subErr = errors.New("bus down")
	env := newWSEnv(t, eng, nil)
	_, resp, err := env.dial(t, keyViewer, "")
	if err == nil || resp == nil || resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("err = %v resp = %v", err, resp)
	}
}

// TestWSReconcile проверяет досылку состояния, уведомление о котором ядро
// не доставило: сверка отправляет более новое положение и ревизию рейса с
// курсором последнего обработанного уведомления и не повторяет уже
// отправленное.
func TestWSReconcile(t *testing.T) {
	eng := newFakeEngine()
	seedStream(eng)
	env := newWSEnv(t, eng, func(o *Options) { o.WSReconcileInterval = 20 * time.Millisecond })
	c, _, err := env.dial(t, keyViewer, "")
	if err != nil {
		t.Fatal(err)
	}
	var snap SnapshotMessage
	expect(t, c, MessageSnapshot, &snap)
	eng.setPosition(pos("D1", 9))
	eng.mu.Lock()
	eng.trips[0].Revision = 3
	eng.trips[0].Result = domain.TriFail
	eng.mu.Unlock()
	var p PositionMessage
	expect(t, c, KindPositionDelta, &p)
	if p.DeviceID != "D1" || p.Version != 9 || p.Cursor != snap.Cursor {
		t.Fatalf("reconciled position = %+v", p)
	}
	var tm TripMessage
	expect(t, c, KindTripRevised, &tm)
	if tm.TripID != "T1" || tm.Version != 3 || tm.Trip.Result != domain.TriFail || tm.Cursor != snap.Cursor {
		t.Fatalf("reconciled trip = %+v", tm)
	}
	eng.setPosition(pos("D2", 2))
	var p2 PositionMessage
	expect(t, c, KindPositionDelta, &p2)
	if p2.DeviceID != "D2" || p2.Version != 2 {
		t.Fatalf("second reconcile must send only the new change, got %+v", p2)
	}
}

// TestHubOverflowAndJournal проверяет концентратор без сети: переполнение
// очереди помечает подписчика и будит его, resync очищает очередь; курсор
// старше журнала считается неизвестным, известный курсор даёт изменённые
// сущности в порядке первого изменения.
func TestHubOverflowAndJournal(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	eng := newFakeEngine()
	h := newHub(ctx, eng, func() time.Time { return testNow }, 4, 1, nil)
	sub, att, err := h.attach("", "t1")
	if err != nil {
		t.Fatal(err)
	}
	defer h.detach(sub)
	th := sub.owner
	start := att.cursor
	th.publish(ports.Notification{Kind: KindPositionDelta, DeviceID: "D1", Version: 1})
	th.publish(ports.Notification{Kind: KindTripRevised, TripID: "T1", Version: 1})
	if overflow, closed := h.state(sub); !overflow || closed {
		t.Fatalf("overflow = %v closed = %v", overflow, closed)
	}
	select {
	case <-sub.signal:
	default:
		t.Fatal("subscriber was not woken")
	}
	cursor, ok := h.resync(sub)
	if !ok || len(sub.queue) != 0 || cursor != formatCursor(sub.epoch, 2) {
		t.Fatalf("resync = %q %v queue = %d", cursor, ok, len(sub.queue))
	}
	th.publish(ports.Notification{Kind: KindPositionDelta, DeviceID: "D2", Version: 1})
	th.publish(ports.Notification{Kind: KindPositionDelta, DeviceID: "D1", Version: 2})
	th.mu.Lock()
	devices, trips, known := th.changesSinceLocked(start, "t1")
	th.mu.Unlock()
	if !known || !cmp.Equal(devices, []string{"D1", "D2"}) || !cmp.Equal(trips, []string{"T1"}) {
		t.Fatalf("changes = %v %v %v", devices, trips, known)
	}
	th.publish(ports.Notification{Kind: KindPositionDelta, DeviceID: "D3", Version: 1})
	th.mu.Lock()
	_, _, known = th.changesSinceLocked(start, "t1")
	th.mu.Unlock()
	if known {
		t.Fatal("cursor older than the journal must be unknown")
	}
	cancel()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, closed := h.state(sub); closed {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("subscriber was not closed after the stream stopped")
}
