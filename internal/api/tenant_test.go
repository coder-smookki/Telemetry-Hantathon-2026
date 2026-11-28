package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/google/go-cmp/cmp"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// leakyEngine - ядро, которое отдаёт очередь разбора всех арендаторов: API
// обязан отфильтровать чужие записи сам.
type leakyEngine struct{ *fakeEngine }

// Review возвращает очередь разбора без фильтра по арендатору.
func (l leakyEngine) Review(context.Context, string) ([]ports.ReviewItem, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]ports.ReviewItem(nil), l.review...), nil
}

// seedTenants заполняет ядро данными двух арендаторов с одинаковым
// device_id D1: t1 - рейс A1, ТС D1 и D2; t2 - рейс B1 с секретной
// причиной, ТС D1, D7 с потерями связи; рейс N1 без арендатора; рейс M1 с
// ревизиями разных арендаторов.
func seedTenants(eng *fakeEngine) {
	eng.trips = []ports.TripSummary{
		{TripID: "A1", TenantID: "t1", PlannedStart: testNow, Lifecycle: domain.LifecycleFinished, Status: domain.StatusFinal, Result: domain.TriPass},
		{TripID: "B1", TenantID: "t2", PlannedStart: testNow, Lifecycle: domain.LifecycleFinished, Status: domain.StatusFinal, Result: domain.TriFail, ReasonCodes: []string{"SECRET_B"}},
		{TripID: "N1", PlannedStart: testNow, Lifecycle: domain.LifecycleScheduled},
	}
	eng.addVerdict(domain.Verdict{TripID: "A1", TenantID: "t1", VehicleID: "D1", Revision: 1, Result: domain.TriPass})
	eng.addVerdict(domain.Verdict{TripID: "B1", TenantID: "t2", VehicleID: "D1", Revision: 1, Result: domain.TriFail, ReasonCodes: []string{"SECRET_B"}})
	eng.addVerdict(domain.Verdict{TripID: "N1", Revision: 1})
	eng.addVerdict(domain.Verdict{TripID: "M1", TenantID: "t1", Revision: 1})
	eng.addVerdict(domain.Verdict{TripID: "M1", TenantID: "t2", Revision: 2, ReasonCodes: []string{"SECRET_B"}})
	eng.setPosition(ports.LivePosition{TenantID: "t1", DeviceID: "D1", Version: 1})
	eng.setPosition(ports.LivePosition{TenantID: "t1", DeviceID: "D2", Version: 1})
	eng.setPosition(ports.LivePosition{TenantID: "t2", DeviceID: "D1", Version: 9})
	eng.setOutages("t2", "D1", domain.Event{ID: "t2/D1/link/1", Type: domain.EventLinkOutage, Note: "SECRET_B"})
	eng.setOutages("t2", "D7", domain.Event{ID: "t2/D7/link/1", Type: domain.EventLinkOutage})
	eng.review = []ports.ReviewItem{
		{TenantID: "t1", DeviceID: "D1", EventID: "r1", Outcome: ports.ReviewUnassigned},
		{TenantID: "t2", DeviceID: "D1", EventID: "r2-SECRET_B", Outcome: ports.ReviewUnassigned},
	}
	eng.revised = []string{"A1", "B1"}
}

// TestTenantIsolationREST проверяет, что ключ арендатора не видит ни одного
// рейса, ревизии, ТС, потери связи, записи разбора и идентификатора рейса
// другого арендатора, а рейс без арендатора не видит никто.
func TestTenantIsolationREST(t *testing.T) {
	eng := newFakeEngine()
	seedTenants(eng)
	h := newTestAPI(t, leakyEngine{eng}, nil)
	type check struct {
		method, path, key string
		status            int
		want              string
	}
	checks := []check{
		{http.MethodGet, "/api/v1/trips", keyViewer, 200, `"A1"`},
		{http.MethodGet, "/api/v1/trips", keyViewerB, 200, `"B1"`},
		{http.MethodGet, "/api/v1/trips/A1", keyViewer, 200, `"A1"`},
		{http.MethodGet, "/api/v1/trips/B1", keyViewer, 404, CodeTripNotFound},
		{http.MethodGet, "/api/v1/trips/A1", keyViewerB, 404, CodeTripNotFound},
		{http.MethodGet, "/api/v1/trips/N1", keyViewer, 404, CodeTripNotFound},
		{http.MethodGet, "/api/v1/trips/N1", keyViewerB, 404, CodeTripNotFound},
		{http.MethodGet, "/api/v1/trips/B1/revisions", keyViewer, 404, CodeTripNotFound},
		{http.MethodGet, "/api/v1/trips/N1/revisions", keyViewer, 404, CodeTripNotFound},
		{http.MethodGet, "/api/v1/trips/M1/revisions", keyViewer, 200, `"revision":1`},
		{http.MethodGet, "/api/v1/trips/M1/revisions", keyViewerB, 200, `"revision":2`},
		{http.MethodGet, "/api/v1/vehicles", keyViewer, 200, `"D2"`},
		{http.MethodGet, "/api/v1/vehicles/D1/live", keyViewer, 200, `"version":1`},
		{http.MethodGet, "/api/v1/vehicles/D1/live", keyViewerB, 200, `"version":9`},
		{http.MethodGet, "/api/v1/vehicles/D1/outages", keyViewer, 200, `"items":[]`},
		{http.MethodGet, "/api/v1/vehicles/D7/outages", keyViewer, 404, CodeVehicleNotFound},
		{http.MethodGet, "/api/v1/vehicles/D7/outages", keyViewerB, 200, `"t2/D7/link/1"`},
		{http.MethodGet, "/api/v1/review", keyEngineer, 200, `"r1"`},
		{http.MethodPost, "/api/v1/lifecycle/advance", keyDispatcher, 200, `"revised":["A1"]`},
		{http.MethodPost, "/api/v1/lifecycle/advance", keyDispatchB, 200, `"revised":["B1"]`},
	}
	for _, c := range checks {
		t.Run(c.method+" "+c.path+" "+c.key, func(t *testing.T) {
			ctype := ""
			if c.method == http.MethodPost {
				ctype = MediaJSON
			}
			rec := do(t, h, c.method, c.path, c.key, ctype, "")
			body := rec.Body.String()
			if rec.Code != c.status || !strings.Contains(body, c.want) {
				t.Fatalf("status %d body %s, want %d with %s", rec.Code, body, c.status, c.want)
			}
			foreign := []string{`"B1"`, "SECRET_B", `"t2"`, `"N1"`, `"version":9`, "D7"}
			if testKeys()[c.key].TenantID == "t2" {
				foreign = []string{`"A1"`, `"t1"`, `"N1"`, `"r1"`, `"D2"`, `"version":1`}
			}
			for _, f := range foreign {
				if strings.Contains(body, f) {
					t.Fatalf("response for %s leaks %s: %s", testKeys()[c.key].TenantID, f, body)
				}
			}
		})
	}
}

// readUntil читает сообщения соединения c, пока stop не вернёт true, и
// возвращает все прочитанные сообщения (тип, тело).
func readUntil(t *testing.T, c *websocket.Conn, stop func(typ string, body []byte) bool) [][2]string {
	t.Helper()
	var out [][2]string
	for range 100 {
		typ, body := readMsg(t, c)
		out = append(out, [2]string{typ, string(body)})
		if stop(typ, body) {
			return out
		}
	}
	t.Fatal("stop message not received")
	return nil
}

// isPosition возвращает условие остановки на position.delta устройства с
// версией version.
func isPosition(device string, version int64) func(string, []byte) bool {
	return func(typ string, body []byte) bool {
		var p PositionMessage
		_ = json.Unmarshal(body, &p)
		return typ == KindPositionDelta && p.DeviceID == device && p.Version == version
	}
}

// TestTenantIsolationWS проверяет поток WebSocket двух арендаторов с
// одинаковым device_id: снимок, дельты по уведомлениям с арендатором и без
// него, ревизии рейса из полезной нагрузки и из ядра, противоречивые метки
// арендатора и продолжение по курсору доставляют каждому соединению только
// данные его арендатора.
func TestTenantIsolationWS(t *testing.T) {
	eng := newFakeEngine()
	seedTenants(eng)
	env := newWSEnv(t, eng, nil)
	c1, _, err := env.dial(t, keyViewer, "")
	if err != nil {
		t.Fatal(err)
	}
	c2, _, err := env.dial(t, keyViewerB, "")
	if err != nil {
		t.Fatal(err)
	}
	var s1, s2 SnapshotMessage
	expect(t, c1, MessageSnapshot, &s1)
	expect(t, c2, MessageSnapshot, &s2)
	ids := func(s SnapshotMessage) string {
		var out []string
		for _, p := range s.Fleet {
			out = append(out, p.TenantID+"/"+p.DeviceID)
		}
		for _, tr := range s.Trips {
			out = append(out, tr.TripID)
		}
		return strings.Join(out, ",")
	}
	if ids(s1) != "t1/D1,t1/D2,A1" || ids(s2) != "t2/D1,B1" {
		t.Fatalf("snapshots: t1 %q t2 %q", ids(s1), ids(s2))
	}
	t2pos := func(device string, v int64) ports.LivePosition {
		return ports.LivePosition{TenantID: "t2", DeviceID: device, Version: v}
	}
	eng.notify(t, ports.Notification{Kind: KindPositionDelta, TenantID: "t2", DeviceID: "D1", Version: 10, Payload: t2pos("D1", 10)})
	eng.setPosition(ports.LivePosition{TenantID: "t1", DeviceID: "D1", Version: 4})
	eng.setPosition(t2pos("D1", 11))
	eng.notify(t, ports.Notification{Kind: KindPositionDelta, TenantID: "t2", DeviceID: "D1", Version: 11})
	eng.notify(t, ports.Notification{Kind: KindTripRevised, TenantID: "t2", TripID: "B1", Version: 2, Payload: domain.Verdict{TripID: "B1", TenantID: "t2", Revision: 2}})
	eng.addVerdict(domain.Verdict{TripID: "B1", TenantID: "t2", Revision: 3})
	eng.notify(t, ports.Notification{Kind: KindTripRevised, TripID: "B1", Version: 3})
	eng.notify(t, ports.Notification{Kind: KindTripRevised, TenantID: "t1", TripID: "B1", Version: 4, Payload: domain.Verdict{TripID: "B1", TenantID: "t2", Revision: 4}})
	eng.notify(t, ports.Notification{Kind: KindTripRevised, TripID: "N1", Version: 2})
	eng.notify(t, ports.Notification{Kind: KindPositionDelta, TenantID: "t1", DeviceID: "D2", Version: 2, Payload: pos("D2", 2)})
	eng.notify(t, ports.Notification{Kind: KindPositionDelta, TenantID: "t2", DeviceID: "D9", Version: 1, Payload: t2pos("D9", 1)})

	got1 := readUntil(t, c1, isPosition("D2", 2))
	if len(got1) != 1 {
		t.Fatalf("t1 received foreign or spurious messages: %v", got1)
	}
	got2 := readUntil(t, c2, isPosition("D9", 1))
	var seen []string
	for _, m := range got2 {
		if strings.Contains(m[1], `"t1"`) || strings.Contains(m[1], "A1") || strings.Contains(m[1], "N1") {
			t.Fatalf("t2 received data of t1: %s", m[1])
		}
		var head struct {
			TripID   string `json:"trip_id"`
			DeviceID string `json:"device_id"`
			Version  int64  `json:"version"`
		}
		_ = json.Unmarshal([]byte(m[1]), &head)
		seen = append(seen, fmt.Sprintf("%s%s:%d", head.TripID, head.DeviceID, head.Version))
	}
	if diff := cmp.Diff([]string{"D1:10", "D1:11", "B1:2", "B1:3", "D9:1"}, seen); diff != "" {
		t.Fatalf("t2 messages (-want +got):\n%s", diff)
	}

	var last PositionMessage
	_ = json.Unmarshal([]byte(got1[0][1]), &last)
	c1.Close(websocket.StatusNormalClosure, "")
	eng.setPosition(ports.LivePosition{TenantID: "t1", DeviceID: "D1", Version: 5})
	eng.notify(t, ports.Notification{Kind: KindTripRevised, TenantID: "t2", TripID: "B1", Version: 5, Payload: domain.Verdict{TripID: "B1", TenantID: "t2", Revision: 5}})
	eng.notify(t, ports.Notification{Kind: KindPositionDelta, TenantID: "t2", DeviceID: "D2", Version: 3, Payload: t2pos("D2", 3)})
	eng.notify(t, ports.Notification{Kind: KindPositionDelta, TenantID: "t1", DeviceID: "D1", Version: 5, Payload: pos("D1", 5)})
	env.waitSeq(t, 5)
	r1, _, err := env.dial(t, keyViewer, last.Cursor)
	if err != nil {
		t.Fatal(err)
	}
	resumed := readUntil(t, r1, func(typ string, _ []byte) bool { return typ == MessageResumed })
	if len(resumed) != 2 || !isPosition("D1", 5)(resumed[0][0], []byte(resumed[0][1])) {
		t.Fatalf("resume for t1 sent %v", resumed)
	}
}

// TestWSReconcileTenant проверяет, что периодическая сверка досылает только
// изменения арендатора соединения.
func TestWSReconcileTenant(t *testing.T) {
	eng := newFakeEngine()
	seedTenants(eng)
	env := newWSEnv(t, eng, func(o *Options) { o.WSReconcileInterval = 20 * time.Millisecond })
	c, _, err := env.dial(t, keyViewer, "")
	if err != nil {
		t.Fatal(err)
	}
	var snap SnapshotMessage
	expect(t, c, MessageSnapshot, &snap)
	eng.mu.Lock()
	eng.trips[1].Revision = 7
	eng.mu.Unlock()
	eng.setPosition(ports.LivePosition{TenantID: "t2", DeviceID: "D9", Version: 3})
	eng.setPosition(ports.LivePosition{TenantID: "t1", DeviceID: "D2", Version: 2})
	got := readUntil(t, c, isPosition("D2", 2))
	if len(got) != 1 {
		t.Fatalf("reconcile sent foreign data: %v", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, data, err := c.Read(ctx); err == nil {
		t.Fatalf("unexpected message after reconcile: %s", data)
	}
}

// TestWSSeqGapResync проверяет обнаружение потерянных уведомлений ядра:
// дельты несут номер уведомления ядра, повтор номера отбрасывается, пропуск
// номеров приводит к снимку с resync = true с новым курсором, курсор до
// пропуска становится неизвестным, а курсор снимка - известным.
func TestWSSeqGapResync(t *testing.T) {
	eng := newFakeEngine()
	seedStream(eng)
	env := newWSEnv(t, eng, nil)
	c, _, err := env.dial(t, keyViewer, "")
	if err != nil {
		t.Fatal(err)
	}
	var snap SnapshotMessage
	expect(t, c, MessageSnapshot, &snap)
	note := func(seq uint64, v int64) ports.Notification {
		n := positionNote(pos("D1", v))
		n.TenantID, n.Seq = "t1", seq
		return n
	}
	eng.notify(t, note(1, 4))
	eng.notify(t, ports.Notification{Kind: KindTripRevised, TenantID: "t1", Seq: 2, TripID: "T1", Version: 2, Payload: domain.Verdict{TripID: "T1", TenantID: "t1", Revision: 2}})
	var p1 PositionMessage
	expect(t, c, KindPositionDelta, &p1)
	var tm TripMessage
	expect(t, c, KindTripRevised, &tm)
	if p1.Seq != 1 || p1.Version != 4 || tm.Seq != 2 || tm.Version != 2 {
		t.Fatalf("deltas: %+v %+v", p1, tm)
	}
	eng.notify(t, note(2, 5))
	eng.setPosition(pos("D1", 6))
	eng.notify(t, note(5, 6))
	var resync SnapshotMessage
	expect(t, c, MessageSnapshot, &resync)
	if !resync.Resync || resync.Cursor == tm.Cursor || len(resync.Fleet) != 2 || resync.Fleet[0].Version != 6 {
		t.Fatalf("resync snapshot %+v", resync)
	}
	if st := env.srv.hub.snapshotStats(); st.Gaps != 1 || st.Lost != 2 || st.Stale != 1 {
		t.Fatalf("hub stats %+v", st)
	}
	eng.notify(t, note(6, 7))
	var p2 PositionMessage
	expect(t, c, KindPositionDelta, &p2)
	if p2.Seq != 6 || p2.Version != 7 {
		t.Fatalf("after resync: %+v", p2)
	}
	old, _, err := env.dial(t, keyViewer, tm.Cursor)
	if err != nil {
		t.Fatal(err)
	}
	var s2 SnapshotMessage
	expect(t, old, MessageSnapshot, &s2)
	if !s2.Resync {
		t.Fatal("cursor issued before the gap must be unknown")
	}
	fresh, _, err := env.dial(t, keyViewer, p2.Cursor)
	if err != nil {
		t.Fatal(err)
	}
	var done ResumedMessage
	expect(t, fresh, MessageResumed, &done)
}

// TestHubSeqGap проверяет концентратор без сети: номера без пропуска
// доставляются, пропуск помечает подписчиков и очищает журнал, повтор
// отбрасывается, уведомления без номера не проверяются, а курсор после
// пропуска снова известен.
func TestHubSeqGap(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := newHub(ctx, newFakeEngine(), func() time.Time { return testNow }, 16, 16, nil)
	sub, _, err := h.attach("", "t1")
	if err != nil {
		t.Fatal(err)
	}
	defer h.detach(sub)
	th := sub.owner
	publish := func(seq uint64, device string) {
		th.publish(ports.Notification{Kind: KindPositionDelta, TenantID: "t1", Seq: seq, DeviceID: device})
	}
	publish(1, "D1")
	publish(2, "D2")
	th.mu.Lock()
	before := th.cursorLocked()
	th.mu.Unlock()
	if overflow, _ := h.state(sub); overflow || len(sub.queue) != 2 {
		t.Fatalf("contiguous seq: overflow %v queue %d", overflow, len(sub.queue))
	}
	publish(2, "D2")
	publish(0, "D0")
	if len(sub.queue) != 3 {
		t.Fatalf("duplicate must be dropped and seq 0 delivered: queue %d", len(sub.queue))
	}
	publish(9, "D3")
	if overflow, _ := h.state(sub); !overflow {
		t.Fatal("gap did not force a resync")
	}
	if st := h.snapshotStats(); st.Gaps != 1 || st.Lost != 6 || st.Stale != 1 {
		t.Fatalf("stats %+v", st)
	}
	th.mu.Lock()
	_, _, known := th.changesSinceLocked(before, "t1")
	th.mu.Unlock()
	if known {
		t.Fatal("cursor issued before the gap is still known")
	}
	cursor, ok := h.resync(sub)
	if !ok {
		t.Fatal("resync failed")
	}
	publish(10, "D4")
	th.mu.Lock()
	devices, _, known := th.changesSinceLocked(cursor, "t1")
	th.mu.Unlock()
	if !known || !cmp.Equal(devices, []string{"D4"}) {
		t.Fatalf("after resync: %v %v", devices, known)
	}
}

// TestReviewEndpoint проверяет очередь разбора: порядок приёма, страницы с
// курсором, фильтры device_id и outcome, курсор другого фильтра и
// некорректные параметры.
func TestReviewEndpoint(t *testing.T) {
	eng := newFakeEngine()
	for i, d := range []string{"D1", "D1", "D2", "D1", "D2"} {
		outcome := ports.ReviewUnassigned
		if d == "D2" {
			outcome = ports.ReviewAmbiguous
		}
		eng.review = append(eng.review, ports.ReviewItem{TenantID: "t1", DeviceID: d, EventID: "e" + string(rune('1'+i)), Outcome: outcome})
	}
	eng.review = append(eng.review, ports.ReviewItem{TenantID: "t2", DeviceID: "D1", EventID: "foreign", Outcome: ports.ReviewUnassigned})
	h := newTestAPI(t, leakyEngine{eng}, nil)
	page := func(query string) (ReviewPage, int) {
		rec := do(t, h, http.MethodGet, "/api/v1/review?"+query, keyEngineer, "", "")
		var p ReviewPage
		_ = json.Unmarshal(rec.Body.Bytes(), &p)
		return p, rec.Code
	}
	var ids []string
	cursor := ""
	for pages := 0; ; pages++ {
		q := "limit=2"
		if cursor != "" {
			q += "&cursor=" + url.QueryEscape(cursor)
		}
		p, code := page(q)
		if code != http.StatusOK || p.Total != 5 || pages > 3 {
			t.Fatalf("page %d: status %d total %d", pages, code, p.Total)
		}
		for _, it := range p.Items {
			ids = append(ids, it.EventID)
		}
		if p.NextCursor == "" {
			break
		}
		cursor = p.NextCursor
	}
	if strings.Join(ids, ",") != "e1,e2,e3,e4,e5" {
		t.Fatalf("pages gave %v", ids)
	}
	if p, _ := page("device_id=D2"); p.Total != 2 || len(p.Items) != 2 || p.Items[0].EventID != "e3" {
		t.Fatalf("device filter %+v", p)
	}
	if p, _ := page("outcome=UNASSIGNED&limit=1"); p.Total != 3 || len(p.Items) != 1 || p.NextCursor == "" {
		t.Fatalf("outcome filter %+v", p)
	}
	first, _ := page("limit=1")
	for query, code := range map[string]string{
		"outcome=AMBIGUOUS&cursor=" + url.QueryEscape(first.NextCursor): CodeInvalidCursor,
		"cursor=!!":          CodeInvalidCursor,
		"cursor=eyJvIjotMX0": CodeInvalidCursor,
		"outcome=LOST":       CodeInvalidParameter,
		"device_id=a%20b":    CodeInvalidParameter,
		"limit=0":            CodeInvalidParameter,
	} {
		rec := do(t, h, http.MethodGet, "/api/v1/review?"+query, keyEngineer, "", "")
		if rec.Code != http.StatusBadRequest || decodeError(t, rec.Body.Bytes()).Code != code {
			t.Fatalf("%s: %d %s, want 400 %s", query, rec.Code, rec.Body, code)
		}
	}
	if p, _ := page("limit=10"); len(p.Items) != 5 || strings.Contains(strings.Join(ids, ","), "foreign") {
		t.Fatalf("foreign items leaked: %+v", p)
	}
}

// TestOutagesEndpoint проверяет список потерь связи ТС: интервалы своего
// ТС с экранированным "/" в идентификаторе, пустой список у ТС с
// live-положением и 404 для неизвестного ТС.
func TestOutagesEndpoint(t *testing.T) {
	eng := newFakeEngine()
	ev := domain.Event{ID: "t1/BUS/link/1", Type: domain.EventLinkOutage, Start: domain.TimeBound{Earliest: testNow, Latest: testNow}, End: domain.TimeBound{Earliest: testNow.Add(2 * time.Minute), Latest: testNow.Add(2 * time.Minute)}, ObservedDurationS: 120, MaxDurationS: 120, Confirmed: true}
	eng.setOutages("t1", "BUS/1", ev)
	eng.setPosition(ports.LivePosition{TenantID: "t1", DeviceID: "D2", Version: 1})
	h := newTestAPI(t, eng, nil)
	rec := do(t, h, http.MethodGet, "/api/v1/vehicles/BUS%2F1/outages", keyViewer, "", "")
	var list OutageList
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("outages %d %s", rec.Code, rec.Body)
	}
	if list.DeviceID != "BUS/1" || len(list.Items) != 1 || list.Items[0].ObservedDurationS != 120 || !list.ServerTime.Equal(testNow) {
		t.Fatalf("list %+v", list)
	}
	if rec := do(t, h, http.MethodGet, "/api/v1/vehicles/D2/outages", keyViewer, "", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"items":[]`) {
		t.Fatalf("known vehicle without outages: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, h, http.MethodGet, "/api/v1/vehicles/NOPE/outages", keyViewer, "", ""); rec.Code != http.StatusNotFound || decodeError(t, rec.Body.Bytes()).Code != CodeVehicleNotFound {
		t.Fatalf("unknown vehicle: %d %s", rec.Code, rec.Body)
	}
}

// TestHubTenantIsolation проверяет концентраторы арендаторов без сети:
// каждый арендатор подписан на ядро отдельно, а переполнение очереди и
// пропуск номеров уведомлений одного арендатора не помечают подписчиков
// другого и не сдвигают его курсор.
func TestHubTenantIsolation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	eng := newFakeEngine()
	h := newHub(ctx, eng, func() time.Time { return testNow }, 16, 2, nil)
	subA, attA, err := h.attach("", "t1")
	if err != nil {
		t.Fatal(err)
	}
	defer h.detach(subA)
	subB, _, err := h.attach("", "t2")
	if err != nil {
		t.Fatal(err)
	}
	defer h.detach(subB)
	if subA.owner == subB.owner || h.forTenant("t1") != subA.owner {
		t.Fatal("tenants share a hub")
	}
	eng.mu.Lock()
	tenants := []string{}
	for _, s := range eng.subs {
		tenants = append(tenants, s.tenant)
	}
	eng.mu.Unlock()
	if !cmp.Equal(tenants, []string{"t1", "t2"}) {
		t.Fatalf("engine subscriptions %v", tenants)
	}
	thB := subB.owner
	for seq := uint64(1); seq <= 5; seq++ {
		thB.publish(ports.Notification{Kind: KindPositionDelta, TenantID: "t2", Seq: seq, DeviceID: "D1", Version: int64(seq)})
	}
	thB.publish(ports.Notification{Kind: KindPositionDelta, TenantID: "t2", Seq: 9, DeviceID: "D1", Version: 9})
	if overflow, _ := h.state(subB); !overflow {
		t.Fatal("t2 subscriber must be marked for resync")
	}
	if overflow, _ := h.state(subA); overflow || len(subA.queue) != 0 {
		t.Fatalf("t1 subscriber affected by t2: overflow %v queue %d", overflow, len(subA.queue))
	}
	subA.owner.mu.Lock()
	cursor := subA.owner.cursorLocked()
	subA.owner.mu.Unlock()
	if cursor != attA.cursor {
		t.Fatalf("t1 cursor moved from %q to %q", attA.cursor, cursor)
	}
	if st := h.snapshotStats(); st.Gaps != 1 || st.Lost != 3 {
		t.Fatalf("stats %+v", st)
	}
}
