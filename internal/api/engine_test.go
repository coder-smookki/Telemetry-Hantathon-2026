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
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"transitlab/internal/domain"
	"transitlab/internal/engine"
)

// stepClock - ручные часы теста, общие для ядра и API.
type stepClock struct {
	mu sync.Mutex
	t  time.Time
}

// Now возвращает текущее время часов.
func (c *stepClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

// Add сдвигает часы на d.
func (c *stepClock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// lineStart и degPerKm - начало прямой трассы плана теста на широте 61° и
// долгота одного километра на этой широте.
var (
	lineStart = domain.LatLon{Lat: 61.0, Lon: 69.0}
	degPerKm  = 1 / 53.97
)

// integrationPlan возвращает план арендатора t1: прямая трасса 3 км на
// восток, две остановки-КП и рейс T1 автобуса BUS1 с 10:00 до 10:10 UTC.
func integrationPlan() domain.Plan {
	end := domain.LatLon{Lat: lineStart.Lat, Lon: lineStart.Lon + 3*degPerKm}
	start := testNow.Add(time.Hour)
	return domain.Plan{
		PlanVersion: "it-1", SourceProfile: "SYN", Timezone: "+05:00",
		Patterns: []domain.RoutePattern{{
			PatternID: "P1", RouteNumber: "1", Direction: domain.DirectionForward, SourceProfile: "SYN", PlanVersion: "it-1",
			Shape: []domain.LatLon{lineStart, end},
			Stops: []domain.StopOccurrence{
				{Seq: 1, StopID: "S1", Name: "start", Pos: lineStart, PosSource: domain.PositionProvided, IsCheckpoint: true},
				{Seq: 2, StopID: "S2", Name: "end", Pos: end, PosSource: domain.PositionProvided, IsCheckpoint: true},
			},
		}},
		Trips: []domain.TripInstance{{TripID: "T1", PatternID: "P1", VehicleID: "BUS1", ServiceDate: "2026-11-28",
			PlannedStart: start, PlannedEnd: start.Add(10 * time.Minute), StopTimes: []time.Time{start, start.Add(5 * time.Minute)}}},
	}
}

// pointsJSON возвращает JSON-массив n точек BUS1 через 10 с от at вдоль
// трассы со скоростью 10 м/с.
func pointsJSON(at time.Time, n int, prefix string) string {
	var parts []string
	for i := range n {
		lon := lineStart.Lon + float64(i)*0.1*degPerKm
		parts = append(parts, fmt.Sprintf(`{"vehicle_id":"BUS1","timestamp":%q,"latitude":%f,"longitude":%f,"speed_kmh":36,"course":90,"event_id":"%s-%d"}`,
			at.Add(time.Duration(i)*10*time.Second).Format(time.RFC3339), lineStart.Lat, lon, prefix, i))
	}
	return "[" + strings.Join(parts, ",") + "]"
}

// streamMsg - разобранное сообщение потока для проверок интеграции.
type streamMsg struct {
	Type     string          `json:"type"`
	Seq      uint64          `json:"seq"`
	TripID   string          `json:"trip_id"`
	DeviceID string          `json:"device_id"`
	Position json.RawMessage `json:"position"`
	Trips    []struct {
		TripID string `json:"trip_id"`
	} `json:"trips"`
}

// readStream читает сообщения соединения c, пока stop не вернёт true.
func readStream(t *testing.T, c *websocket.Conn, stop func(streamMsg, []byte) bool) []streamMsg {
	t.Helper()
	var out []streamMsg
	for range 200 {
		_, data := readMsg(t, c)
		var m streamMsg
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		out = append(out, m)
		if stop(m, data) {
			return out
		}
	}
	t.Fatal("stop message not received")
	return nil
}

// TestEngineTenantIsolationEndToEnd проверяет связку API и настоящего ядра:
// два арендатора передают точки одного device_id ключами живого потока
// своих источников; ключ арендатора без плана
// не видит рейс плана ни в REST, ни в потоке, получает только свои
// position.delta и свои записи разбора; карточка рейса несёт арендатора,
// ТС и доказательные списки; переход в Stale по шагу ядра доходит до
// каждого соединения только для своего ТС и с номером уведомления ядра.
func TestEngineTenantIsolationEndToEnd(t *testing.T) {
	clock := &stepClock{t: testNow.Add(time.Hour + 45*time.Second)}
	eng, err := engine.New(engine.Config{
		TenantID: "t1", Plan: integrationPlan(), Policy: domain.DefaultPolicy("it", 100), Clock: clock.Now,
		Sources: map[string]engine.SourceConfig{"src-a": {TenantID: "t1"}, "src-b": {TenantID: "t2"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv := newServer(eng, Options{Keys: testKeys(), Now: clock.Now, BaseContext: ctx, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), WSPingInterval: time.Hour, WSReconcileInterval: time.Hour})
	ts := httptest.NewServer(srv.routes())
	defer ts.Close()
	env := &wsEnv{srv: srv, ts: ts}
	c1, _, err := env.dial(t, keyViewer, "")
	if err != nil {
		t.Fatal(err)
	}
	c2, _, err := env.dial(t, keyViewerB, "")
	if err != nil {
		t.Fatal(err)
	}
	s1 := readStream(t, c1, func(m streamMsg, _ []byte) bool { return m.Type == MessageSnapshot })
	s2 := readStream(t, c2, func(m streamMsg, _ []byte) bool { return m.Type == MessageSnapshot })
	if len(s1[0].Trips) != 1 || s1[0].Trips[0].TripID != "T1" || len(s2[0].Trips) != 0 {
		t.Fatalf("snapshot trips: t1 %+v t2 %+v", s1[0].Trips, s2[0].Trips)
	}
	h := srv.routes()
	start := testNow.Add(time.Hour)
	if rec := do(t, h, http.MethodPost, "/api/v1/telemetry?source_id=src-a", keyIngestA, MediaJSON, pointsJSON(start, 5, "a")); rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), `"revised":["T1"]`) {
		t.Fatalf("t1 ingest %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, h, http.MethodPost, "/api/v1/telemetry?source_id=src-b", keyIngestB, MediaJSON, pointsJSON(start, 5, "b")); rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), `"accepted":5`) || !strings.Contains(rec.Body.String(), `"revised":[]`) {
		t.Fatalf("t2 ingest %d %s", rec.Code, rec.Body)
	}
	got1 := readStream(t, c1, func(m streamMsg, _ []byte) bool { return m.Type == KindTripRevised })
	for _, m := range got1 {
		if m.Seq == 0 || (m.Type == KindPositionDelta && !strings.Contains(string(m.Position), `"tenant_id":"t1"`)) {
			t.Fatalf("t1 stream message %+v %s", m, m.Position)
		}
	}
	clock.Add(time.Minute)
	if rec := do(t, h, http.MethodPost, "/api/v1/lifecycle/advance", keyDispatchB, MediaJSON, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"revised":[]`) {
		t.Fatalf("advance by t2 %d %s", rec.Code, rec.Body)
	}
	stale := func(m streamMsg, _ []byte) bool {
		return m.Type == KindPositionDelta && strings.Contains(string(m.Position), `"stale":true`)
	}
	after1 := readStream(t, c1, stale)
	if len(after1) != 1 || !strings.Contains(string(after1[0].Position), `"tenant_id":"t1"`) || after1[0].Seq == 0 {
		t.Fatalf("t1 after foreign ingest and advance: %+v", after1)
	}
	got2 := readStream(t, c2, stale)
	for _, m := range got2 {
		if m.Type != KindPositionDelta || m.TripID != "" || !strings.Contains(string(m.Position), `"tenant_id":"t2"`) {
			t.Fatalf("t2 stream message %+v %s", m, m.Position)
		}
	}
	if len(got2) != 6 {
		t.Fatalf("t2 got %d messages, want 5 positions and the stale transition", len(got2))
	}
	checks := []struct {
		path, key string
		status    int
		want      []string
	}{
		{"/api/v1/trips", keyViewerB, 200, []string{`"items":[]`}},
		{"/api/v1/trips/T1", keyViewerB, 404, []string{CodeTripNotFound}},
		{"/api/v1/trips/T1/revisions", keyViewerB, 404, []string{CodeTripNotFound}},
		{"/api/v1/trips/T1", keyViewer, 200, []string{`"vehicle_id":"BUS1"`, `"tenant_id":"t1"`, `"gaps":[]`, `"dwells":[]`, `"quality_events":[]`}},
		{"/api/v1/review", keyEngineerB, 200, []string{`"total":5`, "tenant without plan"}},
		{"/api/v1/review", keyEngineer, 200, []string{`"total":0`}},
		{"/api/v1/vehicles", keyViewer, 200, []string{`"tenant_id":"t1"`}},
		{"/api/v1/vehicles/BUS1/outages", keyViewerB, 200, []string{`"items":[]`}},
	}
	for _, c := range checks {
		rec := do(t, h, http.MethodGet, c.path, c.key, "", "")
		for _, w := range c.want {
			if rec.Code != c.status || !strings.Contains(rec.Body.String(), w) {
				t.Fatalf("%s with %s: %d %s, want %d with %s", c.path, testKeys()[c.key].TenantID, rec.Code, rec.Body, c.status, w)
			}
		}
		if testKeys()[c.key].TenantID == "t2" && strings.Contains(rec.Body.String(), `"t1"`) {
			t.Fatalf("%s leaks t1 data to t2: %s", c.path, rec.Body)
		}
		if testKeys()[c.key].TenantID == "t1" && strings.Contains(rec.Body.String(), `"t2"`) {
			t.Fatalf("%s leaks t2 data to t1: %s", c.path, rec.Body)
		}
	}
}
