package sim

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"transitlab/internal/ports"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if d > 0 {
		c.now = c.now.Add(d)
	}
	return nil
}

type request struct {
	at     time.Time
	status int
	points []map[string]any
}

type ingestServer struct {
	t      *testing.T
	clock  *fakeClock
	key    string
	source string
	status func(at time.Time) int
	mu     sync.Mutex
	reqs   []request
	seen   map[string]bool
}

func (s *ingestServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	at := s.clock.Now()
	if r.Method != http.MethodPost || r.URL.Path != TelemetryPath || r.Header.Get(HeaderAPIKey) != s.key ||
		r.URL.Query().Get("source_id") != s.source || r.Header.Get("Content-Type") != "application/json" {
		s.t.Errorf("unexpected request %s %s key %q type %q", r.Method, r.URL, r.Header.Get(HeaderAPIKey), r.Header.Get("Content-Type"))
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	body, _ := io.ReadAll(r.Body)
	var pts []map[string]any
	if err := json.Unmarshal(body, &pts); err != nil {
		s.t.Errorf("body is not a JSON array of points: %v", err)
	}
	code := http.StatusAccepted
	if s.status != nil {
		if c := s.status(at); c != 0 {
			code = c
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reqs = append(s.reqs, request{at: at, status: code, points: pts})
	if code != http.StatusAccepted {
		w.Header().Set("Retry-After", "2")
		w.WriteHeader(code)
		_, _ = w.Write([]byte(`{"code":"INGEST_UNAVAILABLE","message":"retry"}`))
		return
	}
	var res ports.IngestResult
	for _, p := range pts {
		id, _ := p["event_id"].(string)
		if s.seen[id] {
			res.Duplicates++
		} else {
			s.seen[id] = true
			res.Accepted++
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(res)
}

var streamStart = time.Date(2026, 11, 28, 3, 0, 0, 0, time.UTC)

func newIngest(t *testing.T, status func(time.Time) int) (*ingestServer, *httptest.Server, *fakeClock) {
	clk := &fakeClock{now: streamStart}
	s := &ingestServer{t: t, clock: clk, key: "stream-test-key-0123", source: "sim-test", status: status, seen: map[string]bool{}}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	return s, srv, clk
}

func streamOutput(t *testing.T) *Output {
	t.Helper()
	sc := DefaultScenario()
	sc.Builtin.Vehicles, sc.Builtin.RoundTrips = 2, 1
	sc.Transport.DuplicateProb = 0.05
	return mustRun(t, sc)
}

func uniqueIDs(ds []Delivery) map[string]bool {
	ids := map[string]bool{}
	for _, d := range ds {
		ids[d.Row.EventID] = true
	}
	return ids
}

func TestStreamSendsEveryDeliveryInReceiveOrder(t *testing.T) {
	out := streamOutput(t)
	srv, hs, clk := newIngest(t, nil)
	st, err := Stream(context.Background(), out.Deliveries, StreamConfig{BaseURL: hs.URL, APIKey: srv.key, SourceID: srv.source, Speed: 0, MaxBatch: 50, Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range srv.reqs {
		if len(r.points) > 50 {
			t.Fatalf("batch of %d points over the limit", len(r.points))
		}
		for _, p := range r.points {
			if len(p) != 8 {
				t.Fatalf("point has %d fields, want the 8 point-json fields: %v", len(p), p)
			}
			if _, ok := p["received_at"]; ok {
				t.Fatal("receive time leaked into the payload")
			}
			got = append(got, p["event_id"].(string))
		}
	}
	if len(got) != len(out.Deliveries) {
		t.Fatalf("sent %d points, want %d", len(got), len(out.Deliveries))
	}
	for i, d := range out.Deliveries {
		if got[i] != d.Row.EventID {
			t.Fatalf("point %d is %s, want %s in receive order", i, got[i], d.Row.EventID)
		}
	}
	c := out.Manifest.Counts
	if st.Sent != len(out.Deliveries) || st.Accepted != c.UniqueDelivered || st.Duplicates != c.Duplicates+c.Resent || st.Unsent != 0 || st.Lost() != 0 || st.Outages != 0 {
		t.Errorf("stats %+v, counts %+v", st, c)
	}
}

func TestStreamPacing(t *testing.T) {
	out := streamOutput(t)
	first, last := out.Deliveries[0].ReceivedAt, out.Deliveries[len(out.Deliveries)-1].ReceivedAt
	for _, mode := range []struct {
		name  string
		speed float64
		wall  bool
	}{{"accelerated x10", 10, false}, {"real time", 1, false}, {"wall clock", 1, true}} {
		t.Run(mode.name, func(t *testing.T) {
			srv, hs, clk := newIngest(t, nil)
			if mode.wall {
				clk.now = first.Add(-5 * time.Second)
			}
			start := clk.Now()
			due := func(d Delivery) time.Time {
				if mode.wall {
					return d.ReceivedAt
				}
				return start.Add(time.Duration(float64(d.ReceivedAt.Sub(first)) / mode.speed))
			}
			st, err := Stream(context.Background(), out.Deliveries, StreamConfig{BaseURL: hs.URL, APIKey: srv.key, SourceID: srv.source,
				Speed: mode.speed, WallClock: mode.wall, Clock: clk})
			if err != nil {
				t.Fatal(err)
			}
			sentAt := map[string]time.Time{}
			for _, r := range srv.reqs {
				for _, p := range r.points {
					id := p["event_id"].(string)
					if _, ok := sentAt[id]; !ok {
						sentAt[id] = r.at
					}
				}
			}
			for _, d := range out.Deliveries {
				if lag := sentAt[d.Row.EventID].Sub(due(d)); d.Kind == DeliveryLive && (lag < 0 || lag > time.Millisecond) {
					t.Fatalf("%s sent %v after its schedule", d.Row.EventID, lag)
				}
			}
			span := last.Sub(first).Seconds() / mode.speed
			if mode.wall {
				span = last.Sub(start).Seconds()
			}
			if math.Abs(st.ElapsedS-span) > 0.01 || st.LagMaxS > 0.001 {
				t.Errorf("elapsed %.3f s, want %.3f; max lag %.4f s", st.ElapsedS, span, st.LagMaxS)
			}
		})
	}
}

func TestStreamOutageBuffersCurrentFirstThenBackfills(t *testing.T) {
	out := streamOutput(t)
	from, to := streamStart.Add(600*time.Second), streamStart.Add(1500*time.Second)
	srv, hs, clk := newIngest(t, func(at time.Time) int {
		if !at.Before(from) && at.Before(to) {
			return http.StatusServiceUnavailable
		}
		return 0
	})
	st, err := Stream(context.Background(), out.Deliveries, StreamConfig{BaseURL: hs.URL, APIKey: srv.key, SourceID: srv.source, Speed: 1,
		MaxBatch: 40, Buffer: Buffer{MaxAgeS: 7200}, Clock: clk, Seed: 7})
	if err != nil {
		t.Fatal(err)
	}
	if len(srv.seen) != len(uniqueIDs(out.Deliveries)) {
		t.Fatalf("API received %d unique points, want %d", len(srv.seen), len(uniqueIDs(out.Deliveries)))
	}
	if st.Outages != 1 || st.FailedRequests < 2 || st.Buffered == 0 || st.Backfilled == 0 || st.Lost() != 0 || st.Unsent != 0 || st.Sent != st.Deliveries {
		t.Fatalf("stats %+v", st)
	}
	first := streamStart.Add(-time.Second)
	recovery := -1
	for i, r := range srv.reqs {
		if r.status != http.StatusAccepted && first.Before(streamStart) {
			first = r.at
		}
		if r.status == http.StatusAccepted && !first.Before(streamStart) && recovery < 0 {
			recovery = i
		}
	}
	if recovery < 0 || srv.reqs[recovery].at.Before(to) {
		t.Fatalf("no recovery after the outage: first failure %v", first)
	}
	start := out.Deliveries[0].ReceivedAt
	newest := map[string]float64{}
	for _, d := range out.Deliveries {
		due := streamStart.Add(d.ReceivedAt.Sub(start))
		if due.Before(first) || due.After(srv.reqs[recovery].at) {
			continue
		}
		if et := float64(d.EventTime.Unix()); et > newest[d.Row.VehicleID] {
			newest[d.Row.VehicleID] = et
		}
	}
	cur := srv.reqs[recovery].points
	if len(cur) != len(newest) {
		t.Fatalf("first request after reconnect has %d points, want one per buffered vehicle (%d)", len(cur), len(newest))
	}
	for _, p := range cur {
		ts, _ := time.Parse(time.RFC3339, p["timestamp"].(string))
		if float64(ts.Unix()) != newest[p["vehicle_id"].(string)] {
			t.Errorf("current point %v is not the newest buffered point of its vehicle", p["event_id"])
		}
	}
	for _, r := range srv.reqs[recovery+1:] {
		if r.status != http.StatusAccepted {
			t.Fatalf("request after recovery failed: %d", r.status)
		}
	}
}

func TestStreamBufferLimitsCountLosses(t *testing.T) {
	out := streamOutput(t)
	from, to := streamStart.Add(300*time.Second), streamStart.Add(1800*time.Second)
	srv, hs, clk := newIngest(t, func(at time.Time) int {
		if !at.Before(from) && at.Before(to) {
			return http.StatusBadGateway
		}
		return 0
	})
	st, err := Stream(context.Background(), out.Deliveries, StreamConfig{BaseURL: hs.URL, APIKey: srv.key, SourceID: srv.source, Speed: 1,
		Buffer: Buffer{MaxAgeS: 7200, MaxRecords: 5}, Clock: clk})
	if err != nil {
		t.Fatal(err)
	}
	if st.LostRecords == 0 || st.LostAge != 0 || st.Sent+st.Lost()+st.Unsent != st.Deliveries {
		t.Fatalf("stats %+v", st)
	}
	if len(srv.seen) >= len(uniqueIDs(out.Deliveries)) {
		t.Errorf("API received %d unique points although %d were dropped", len(srv.seen), st.Lost())
	}
}

func TestStreamStopsOnRejection(t *testing.T) {
	out := streamOutput(t)
	srv, hs, clk := newIngest(t, func(time.Time) int { return http.StatusUnauthorized })
	st, err := Stream(context.Background(), out.Deliveries, StreamConfig{BaseURL: hs.URL, APIKey: srv.key, SourceID: srv.source, Speed: 0, Clock: clk})
	if !errors.Is(err, ErrStreamRejected) {
		t.Fatalf("error %v, want ErrStreamRejected", err)
	}
	if len(srv.reqs) != 1 || st.Requests != 0 || st.Unsent != st.Deliveries {
		t.Errorf("requests %d, stats %+v", len(srv.reqs), st)
	}
}

func TestStreamGivesUpAfterDrainTimeout(t *testing.T) {
	out := streamOutput(t)
	srv, hs, clk := newIngest(t, func(time.Time) int { return http.StatusServiceUnavailable })
	cfg := StreamConfig{BaseURL: hs.URL, APIKey: srv.key, SourceID: srv.source, Speed: 0, RetryMin: time.Second, RetryMax: 8 * time.Second,
		DrainTimeout: time.Minute, Buffer: Buffer{MaxAgeS: 86400}, Clock: clk}
	st, err := Stream(context.Background(), out.Deliveries, cfg)
	if !errors.Is(err, ErrStreamIncomplete) {
		t.Fatalf("error %v, want ErrStreamIncomplete", err)
	}
	if st.Outages != 1 || st.Sent != 0 || st.Unsent != st.Deliveries || st.FailedRequests < 5 {
		t.Fatalf("stats %+v", st)
	}
	for i := 2; i < len(srv.reqs); i++ {
		gap := srv.reqs[i].at.Sub(srv.reqs[i-1].at)
		prev := srv.reqs[i-1].at.Sub(srv.reqs[i-2].at)
		if gap < prev || gap > cfg.RetryMax {
			t.Fatalf("retry gaps %v then %v: backoff must grow up to %v", prev, gap, cfg.RetryMax)
		}
	}
	if d := clk.Now().Sub(streamStart); d < time.Minute || d > time.Minute+cfg.RetryMax {
		t.Errorf("gave up after %v, want about the drain timeout", d)
	}
}

func TestStreamConfigValidation(t *testing.T) {
	bad := []StreamConfig{
		{},
		{BaseURL: "http://127.0.0.1:1", Speed: -1},
		{BaseURL: "http://127.0.0.1:1", Speed: 2, WallClock: true},
		{BaseURL: "http://127.0.0.1:1", Buffer: Buffer{MaxAgeS: 86401}},
	}
	for i, c := range bad {
		if _, err := Stream(context.Background(), nil, c); err == nil {
			t.Errorf("config %d accepted: %+v", i, c)
		}
	}
	st, err := Stream(context.Background(), nil, StreamConfig{BaseURL: "http://127.0.0.1:1"})
	if err != nil || st.Deliveries != 0 {
		t.Errorf("empty stream: %+v %v", st, err)
	}
}

func TestWaitReady(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if r.URL.Path != ReadyPath || calls < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer hs.Close()
	clk := &fakeClock{now: streamStart}
	if err := WaitReady(context.Background(), hs.URL, nil, clk, time.Minute); err != nil {
		t.Fatalf("ready service: %v", err)
	}
	if got := clk.Now().Sub(streamStart); got != 2*time.Second {
		t.Errorf("waited %v, want 2 s", got)
	}
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	defer down.Close()
	if err := WaitReady(context.Background(), down.URL, nil, clk, 5*time.Second); err == nil {
		t.Error("unready service reported ready")
	}
}
