package mapmatch

import (
	"context"
	"errors"
	"io"
	"log"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"transitlab/internal/domain"
)

var t0 = time.Date(2030, 1, 2, 3, 0, 0, 0, time.UTC)

func synthPoints(n int, step time.Duration) []Point {
	pts := make([]Point, n)
	for i := range pts {
		pts[i] = Point{Pos: domain.LatLon{Lat: 10 + float64(i)*0.0001, Lon: 20}, Time: t0.Add(time.Duration(i) * step)}
	}
	return pts
}

func newTestClient(t *testing.T, h http.HandlerFunc, cfg Config) (*Client, *httptest.Server) {
	t.Helper()
	srv := httptest.NewUnstartedServer(h)
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	srv.Start()
	t.Cleanup(srv.Close)
	cfg.BaseURL = srv.URL
	c, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c, srv
}

const okBody = `{"code":"Ok","matchings":[{"confidence":0.75,"distance":120.5,"duration":30.2,
"geometry":{"type":"LineString","coordinates":[[20.0,10.0],[20.0,10.0002]]}}],
"tracepoints":[{"location":[20.00001,10.0],"distance":1.5,"name":"A","matchings_index":0,"waypoint_index":0,"alternatives_count":2},
null,
{"location":[20.00001,10.0002],"distance":3.25,"name":"B","matchings_index":0,"waypoint_index":1,"alternatives_count":0}]}`

func TestMatchBuildsRequestAndParsesResponse(t *testing.T) {
	var gotPath, gotQuery string
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotQuery = r.URL.Path, r.URL.RawQuery
		w.Write([]byte(okBody))
	}, Config{})
	pts := synthPoints(3, 10*time.Second)
	pts[1].RadiusM = 10
	res, err := c.Match(context.Background(), pts)
	if err != nil {
		t.Fatalf("Match: %v", err)
	}
	wantPath := "/match/v1/driving/20.0000000,10.0000000;20.0000000,10.0001000;20.0000000,10.0002000"
	if gotPath != wantPath {
		t.Errorf("path = %q, want %q", gotPath, wantPath)
	}
	for _, part := range []string{
		"radiuses=25;10;25",
		"timestamps=" + itoa(t0.Unix()) + ";" + itoa(t0.Unix()+10) + ";" + itoa(t0.Unix()+20),
		"gaps=split", "tidy=false", "overview=full", "geometries=geojson",
	} {
		if !strings.Contains(gotQuery, part) {
			t.Errorf("query %q lacks %q", gotQuery, part)
		}
	}
	if len(res.Tracepoints) != 3 || len(res.Matchings) != 1 {
		t.Fatalf("got %d tracepoints, %d matchings", len(res.Tracepoints), len(res.Matchings))
	}
	if res.Tracepoints[1].Matched {
		t.Errorf("null tracepoint reported as matched")
	}
	tp := res.Tracepoints[2]
	if !tp.Matched || tp.DistanceM != 3.25 || tp.Name != "B" || tp.WaypointIndex != 1 || tp.Pos.Lat != 10.0002 {
		t.Errorf("tracepoint 2 = %+v", tp)
	}
	if res.Tracepoints[0].Alternatives != 2 {
		t.Errorf("alternatives = %d, want 2", res.Tracepoints[0].Alternatives)
	}
	m := res.Matchings[0]
	if m.Confidence != 0.75 || m.DistanceM != 120.5 || m.DurationS != 30.2 || len(m.Geometry) != 2 || m.Geometry[1].Lat != 10.0002 {
		t.Errorf("matching = %+v", m)
	}
}

func itoa(v int64) string { return strconv.FormatInt(v, 10) }

func TestMatchErrorKinds(t *testing.T) {
	tests := []struct {
		name     string
		status   int
		body     string
		wantKind error
		wantCode string
	}{
		{"no segment", 400, `{"code":"NoSegment","message":"Could not find a matching segment for any coordinate."}`, ErrNoMatch, "NoSegment"},
		{"no match", 400, `{"code":"NoMatch","message":"Could not match the trace."}`, ErrNoMatch, "NoMatch"},
		{"invalid value", 400, `{"code":"InvalidValue","message":"Timestamps need to be monotonically increasing."}`, ErrRejected, "InvalidValue"},
		{"too big", 400, `{"code":"TooBig","message":"Too many trace coordinates"}`, ErrRejected, "TooBig"},
		{"bad request without json", 400, `oops`, ErrRejected, ""},
		{"server error", 503, `Service Unavailable`, ErrUnavailable, ""},
		{"rate limited", 429, `{}`, ErrUnavailable, ""},
		{"malformed ok", 200, `{"code":"Ok",`, ErrUnavailable, ""},
		{"ok with error code", 200, `{"code":"InvalidUrl","message":"x"}`, ErrRejected, "InvalidUrl"},
		{"tracepoint count mismatch", 200, `{"code":"Ok","matchings":[],"tracepoints":[null]}`, ErrUnavailable, "Ok"},
		{"matching index out of range", 200, `{"code":"Ok","matchings":[],"tracepoints":[null,{"location":[1,2],"matchings_index":3},null]}`, ErrUnavailable, "Ok"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				w.Write([]byte(tc.body))
			}, Config{})
			_, err := c.Match(context.Background(), synthPoints(3, 5*time.Second))
			if !errors.Is(err, tc.wantKind) {
				t.Fatalf("err = %v, want kind %v", err, tc.wantKind)
			}
			var osrmErr *Error
			if !errors.As(err, &osrmErr) {
				t.Fatalf("err %v is not *Error", err)
			}
			if osrmErr.Code != tc.wantCode || osrmErr.Status != tc.status {
				t.Errorf("code/status = %q/%d, want %q/%d", osrmErr.Code, osrmErr.Status, tc.wantCode, tc.status)
			}
		})
	}
}

func TestMatchUnavailableWhenServerIsDown(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	c, err := New(Config{BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	srv.Close()
	_, err = c.Match(context.Background(), synthPoints(2, time.Second))
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}

func TestMatchTimeoutIsUnavailable(t *testing.T) {
	release := make(chan struct{})
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}, Config{Timeout: 50 * time.Millisecond})
	defer close(release)
	start := time.Now()
	_, err := c.Match(context.Background(), synthPoints(2, time.Second))
	if !errors.Is(err, ErrUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want ErrUnavailable wrapping DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("timeout took %v", elapsed)
	}
}

func TestMatchCallerCancellation(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(okBody))
	}, Config{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.Match(ctx, synthPoints(3, time.Second))
	if !errors.Is(err, ErrUnavailable) || !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want ErrUnavailable wrapping Canceled", err)
	}
}

func TestMatchValidatesInputBeforeRequest(t *testing.T) {
	var calls atomic.Int32
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Write([]byte(okBody))
	}, Config{MaxPoints: 5})
	mutate := func(f func([]Point) []Point) []Point { return f(synthPoints(3, 5*time.Second)) }
	tests := []struct {
		name string
		pts  []Point
	}{
		{"one point", synthPoints(1, time.Second)},
		{"over batch bound", synthPoints(6, time.Second)},
		{"nan latitude", mutate(func(p []Point) []Point { p[1].Pos.Lat = math.NaN(); return p })},
		{"latitude out of range", mutate(func(p []Point) []Point { p[0].Pos.Lat = 91; return p })},
		{"longitude infinite", mutate(func(p []Point) []Point { p[2].Pos.Lon = math.Inf(1); return p })},
		{"same second", mutate(func(p []Point) []Point { p[1].Time = p[0].Time.Add(300 * time.Millisecond); return p })},
		{"time goes back", mutate(func(p []Point) []Point { p[2].Time = p[0].Time; return p })},
		{"negative radius", mutate(func(p []Point) []Point { p[0].RadiusM = -1; return p })},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := c.Match(context.Background(), tc.pts); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("err = %v, want ErrInvalidInput", err)
			}
		})
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("server called %d times for invalid input", n)
	}
}

func TestNewValidatesConfig(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
		ok   bool
	}{
		{"defaults", Config{BaseURL: "http://127.0.0.1:5000"}, true},
		{"trailing slash", Config{BaseURL: "http://127.0.0.1:5000/"}, true},
		{"empty url", Config{}, false},
		{"no scheme", Config{BaseURL: "127.0.0.1:5000"}, false},
		{"ftp scheme", Config{BaseURL: "ftp://host"}, false},
		{"query in url", Config{BaseURL: "http://host/?a=b"}, false},
		{"bad profile", Config{BaseURL: "http://host", Profile: "car/../x"}, false},
		{"negative timeout", Config{BaseURL: "http://host", Timeout: -time.Second}, false},
		{"batch of one", Config{BaseURL: "http://host", MaxPoints: 1}, false},
		{"nan radius", Config{BaseURL: "http://host", DefaultRadiusM: math.NaN()}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, err := New(tc.cfg)
			if tc.ok != (err == nil) {
				t.Fatalf("New(%+v) err = %v, want ok=%v", tc.cfg, err, tc.ok)
			}
			if err != nil && !errors.Is(err, ErrInvalidInput) {
				t.Errorf("err = %v, want ErrInvalidInput", err)
			}
			if c != nil && (c.MaxPoints() != DefaultMaxPoints || strings.HasSuffix(c.base, "/")) {
				t.Errorf("defaults not applied: max=%d base=%q", c.MaxPoints(), c.base)
			}
		})
	}
}

func TestNearestParsesDistanceAndErrors(t *testing.T) {
	tests := []struct {
		name     string
		status   int
		body     string
		want     float64
		wantKind error
	}{
		{"ok", 200, `{"code":"Ok","waypoints":[{"location":[20,10],"distance":7.25,"name":"A"}]}`, 7.25, nil},
		{"no waypoints", 200, `{"code":"Ok","waypoints":[]}`, 0, ErrUnavailable},
		{"no segment", 400, `{"code":"NoSegment","message":"x"}`, 0, ErrNoMatch},
		{"invalid", 400, `{"code":"InvalidQuery","message":"x"}`, 0, ErrRejected},
		{"server error", 502, `bad gateway`, 0, ErrUnavailable},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var path, query string
			c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				path, query = r.URL.Path, r.URL.RawQuery
				w.WriteHeader(tc.status)
				w.Write([]byte(tc.body))
			}, Config{})
			got, err := c.Nearest(context.Background(), domain.LatLon{Lat: 10, Lon: 20})
			if tc.wantKind == nil && (err != nil || got != tc.want) {
				t.Fatalf("Nearest = %v, %v; want %v", got, err, tc.want)
			}
			if tc.wantKind != nil && !errors.Is(err, tc.wantKind) {
				t.Fatalf("err = %v, want %v", err, tc.wantKind)
			}
			if path != "/nearest/v1/driving/20.0000000,10.0000000" || query != "number=1" {
				t.Errorf("request = %s?%s", path, query)
			}
		})
	}
	c, _ := newTestClient(t, http.NotFound, Config{})
	if _, err := c.Nearest(context.Background(), domain.LatLon{Lat: 95, Lon: 20}); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("out-of-range err = %v, want ErrInvalidInput", err)
	}
}
