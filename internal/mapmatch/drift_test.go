package mapmatch

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"pgregory.net/rapid"

	"transitlab/internal/domain"
)

const farLat = 10.05

type fakeOSRM struct {
	mu      sync.Mutex
	sizes   []int
	nearest int
	failAt  int
	request int
}

func (f *fakeOSRM) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if loc, ok := strings.CutPrefix(r.URL.Path, "/nearest/v1/driving/"); ok {
		f.mu.Lock()
		f.nearest++
		f.mu.Unlock()
		lat, _ := strconv.ParseFloat(strings.Split(loc, ",")[1], 64)
		d := 3.0
		if lat >= farLat {
			d = 800
		}
		fmt.Fprintf(w, `{"code":"Ok","waypoints":[{"location":[20,10],"distance":%g,"name":""}]}`, d)
		return
	}
	f.mu.Lock()
	f.request++
	n := f.request
	f.mu.Unlock()
	if f.failAt > 0 && n >= f.failAt {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	coords := strings.Split(strings.TrimPrefix(r.URL.Path, "/match/v1/driving/"), ";")
	f.mu.Lock()
	f.sizes = append(f.sizes, len(coords))
	f.mu.Unlock()
	var tps []string
	far := 0
	for i, c := range coords {
		parts := strings.Split(c, ",")
		lat, _ := strconv.ParseFloat(parts[1], 64)
		if lat >= farLat {
			far++
			tps = append(tps, "null")
			continue
		}
		tps = append(tps, fmt.Sprintf(`{"location":[%s,%s],"distance":2.0,"name":"","matchings_index":0,"waypoint_index":%d,"alternatives_count":0}`, parts[0], parts[1], i))
	}
	if far == len(coords) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"code":"NoSegment","message":"Could not find a matching segment for any coordinate."}`))
		return
	}
	fmt.Fprintf(w, `{"code":"Ok","matchings":[{"confidence":0.9,"distance":10,"duration":2,"geometry":{"type":"LineString","coordinates":[]}}],"tracepoints":[%s]}`, strings.Join(tps, ","))
}

func windowTrack() []Point {
	var pts []Point
	at := t0
	add := func(lat float64, dt time.Duration) {
		at = at.Add(dt)
		pts = append(pts, Point{Pos: domain.LatLon{Lat: lat, Lon: 20}, Time: at})
	}
	for i := range 5 {
		add(10+float64(i)*0.0001, 5*time.Second)
	}
	add(10.001, 120*time.Second)
	add(10.002, 120*time.Second)
	add(10.0021, 5*time.Second)
	add(10.0022, 5*time.Second)
	add(farLat+0.001, 5*time.Second)
	add(farLat+0.002, 5*time.Second)
	add(farLat+0.003, 5*time.Second)
	return pts
}

func TestMatchWindowsSegmentsAndEvidence(t *testing.T) {
	fake := &fakeOSRM{}
	c, _ := newTestClient(t, fake.ServeHTTP, Config{})
	pts := windowTrack()
	got, err := c.MatchWindows(context.Background(), pts, WindowOptions{Half: 1, Nearest: true})
	if err != nil {
		t.Fatalf("MatchWindows: %v", err)
	}
	on := PointEvidence{Requested: true, Code: "Ok", Matched: true, SnapM: 2, Confidence: 0.9, NearestChecked: true, NearestM: 3}
	null := PointEvidence{Requested: true, Code: "Ok", NearestChecked: true, NearestM: 800}
	noSeg := PointEvidence{Requested: true, Code: "NoSegment", NearestChecked: true, NearestM: 800}
	alone := PointEvidence{NearestChecked: true, NearestM: 3}
	want := []PointEvidence{on, on, on, on, on, alone, on, on, on, null, noSeg, noSeg}
	if len(got) != len(want) {
		t.Fatalf("got %d evidences, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("point %d: got %+v, want %+v", i, got[i], want[i])
		}
	}
	wantSizes := []int{2, 3, 3, 3, 2, 2, 3, 3, 3, 3, 2}
	if fmt.Sprint(fake.sizes) != fmt.Sprint(wantSizes) {
		t.Errorf("window sizes = %v, want %v", fake.sizes, wantSizes)
	}
	if fake.nearest != len(pts) {
		t.Errorf("nearest requests = %d, want %d", fake.nearest, len(pts))
	}
	e := Summarize(pts[6:], got[6:], 15)
	if e.Points != 6 || e.Requested != 6 || e.Matched != 3 || e.OnRoad != 3 || e.MedianConfidence != 0.9 ||
		e.NearChecked != 6 || e.NearRoad != 3 || e.NearRoadFrac() != 0.5 {
		t.Errorf("evidence = %+v", e)
	}
	if e.NullFrac() != 0.5 || e.OnRoadFrac() != 0.5 {
		t.Errorf("fractions = %v / %v, want 0.5 / 0.5", e.NullFrac(), e.OnRoadFrac())
	}
	if e.PathM < 5500 || e.PathM > 5700 {
		t.Errorf("path = %.1f m, want about 5.6 km", e.PathM)
	}
}

func TestMatchWindowsStopsWhenOSRMFails(t *testing.T) {
	fake := &fakeOSRM{failAt: 3}
	c, _ := newTestClient(t, fake.ServeHTTP, Config{})
	_, err := c.MatchWindows(context.Background(), windowTrack(), WindowOptions{Half: 1})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}

func TestMatchWindowsRejectsBadInput(t *testing.T) {
	c, _ := newTestClient(t, (&fakeOSRM{}).ServeHTTP, Config{MaxPoints: 9})
	dup := windowTrack()
	dup[3].Time = dup[2].Time
	tests := []struct {
		name string
		pts  []Point
		opt  WindowOptions
	}{
		{"duplicate second", dup, WindowOptions{Half: 1}},
		{"window over batch bound", windowTrack(), WindowOptions{Half: 5}},
		{"negative half", windowTrack(), WindowOptions{Half: -1}},
		{"negative gap", windowTrack(), WindowOptions{Half: 1, MaxGap: -time.Second}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := c.MatchWindows(context.Background(), tc.pts, tc.opt); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("err = %v, want ErrInvalidInput", err)
			}
		})
	}
}

func TestDefaultRuleClassify(t *testing.T) {
	rule := DefaultRule()
	tests := []struct {
		name string
		e    Evidence
		want Class
	}{
		{"detour on roads", Evidence{Requested: 90, Matched: 90, OnRoad: 90, MedianConfidence: 0.979, PathM: 2000}, ClassRoadConsistent},
		{"detour with some far snaps", Evidence{Requested: 73, Matched: 73, OnRoad: 64, MedianConfidence: 0.956, PathM: 1500}, ClassRoadConsistent},
		{"parallel drift", Evidence{Requested: 194, Matched: 130, OnRoad: 36, MedianConfidence: 0.006, PathM: 5000}, ClassDriftSuspected},
		{"short drift", Evidence{Requested: 18, Matched: 10, OnRoad: 7, MedianConfidence: 0, PathM: 400}, ClassDriftSuspected},
		{"far run without roads", Evidence{Requested: 120, Matched: 0, PathM: 3000}, ClassDriftSuspected},
		{"drift with matched points off road", Evidence{Requested: 40, Matched: 40, OnRoad: 10, MedianConfidence: 0.9, PathM: 600}, ClassDriftSuspected},
		{"too few windows", Evidence{Requested: 3, Matched: 3, OnRoad: 3, MedianConfidence: 1, PathM: 100}, ClassUndetermined},
		{"parked off the graph", Evidence{Requested: 50, Matched: 50, OnRoad: 0, PathM: 0}, ClassUndetermined},
		{"parked on a road", Evidence{Requested: 50, Matched: 50, OnRoad: 50, PathM: 0}, ClassRoadConsistent},
		{"mixed on-road share", Evidence{Requested: 40, Matched: 40, OnRoad: 26, MedianConfidence: 0.9, PathM: 800}, ClassUndetermined},
		{"on roads but low confidence", Evidence{Requested: 40, Matched: 40, OnRoad: 40, MedianConfidence: 0.1, PathM: 800}, ClassUndetermined},
		{"few dropped points", Evidence{Requested: 40, Matched: 37, OnRoad: 37, MedianConfidence: 0.9, PathM: 800}, ClassUndetermined},
		{"detour near roads", Evidence{Requested: 90, Matched: 90, OnRoad: 90, MedianConfidence: 0.979, PathM: 2000, NearChecked: 90, NearRoad: 90}, ClassRoadConsistent},
		{"matched but few points near roads", Evidence{Requested: 90, Matched: 90, OnRoad: 90, MedianConfidence: 0.979, PathM: 2000, NearChecked: 90, NearRoad: 70}, ClassUndetermined},
		{"drift far from roads", Evidence{Requested: 194, Matched: 130, OnRoad: 36, MedianConfidence: 0.006, PathM: 5000, NearChecked: 194, NearRoad: 70}, ClassDriftSuspected},
		{"short drift partly near roads", Evidence{Requested: 18, Matched: 10, OnRoad: 7, PathM: 400, NearChecked: 18, NearRoad: 11}, ClassDriftSuspected},
		{"near roads but not routable", Evidence{Requested: 24, Matched: 21, OnRoad: 0, MedianConfidence: 0.95, PathM: 800, NearChecked: 24, NearRoad: 22}, ClassUndetermined},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := rule.Classify(tc.e); got != tc.want {
				t.Errorf("Classify(%+v) = %s, want %s", tc.e, got, tc.want)
			}
		})
	}
}

func genEvidence(t *rapid.T) Evidence {
	req := rapid.IntRange(0, 300).Draw(t, "requested")
	matched := rapid.IntRange(0, req).Draw(t, "matched")
	onRoad := rapid.IntRange(0, matched).Draw(t, "onRoad")
	nearChecked := rapid.IntRange(0, req).Draw(t, "nearChecked")
	return Evidence{
		Points:           req,
		Requested:        req,
		Matched:          matched,
		OnRoad:           onRoad,
		MedianConfidence: rapid.Float64Range(0, 1).Draw(t, "conf"),
		PathM:            rapid.Float64Range(0, 5000).Draw(t, "path"),
		NearChecked:      nearChecked,
		NearRoad:         rapid.IntRange(0, nearChecked).Draw(t, "nearRoad"),
	}
}

func TestRuleProperties(t *testing.T) {
	rule := DefaultRule()
	rapid.Check(t, func(t *rapid.T) {
		e := genEvidence(t)
		switch rule.Classify(e) {
		case ClassRoadConsistent:
			if e.Requested < rule.MinRequested || e.OnRoadFrac() < rule.RoadMinOnRoadFrac || e.NullFrac() > rule.RoadMaxNullFrac ||
				(e.NearChecked > 0 && e.NearRoadFrac() < rule.RoadMinNearRoadFrac) {
				t.Fatalf("road-consistent without road evidence: %+v", e)
			}
			better := e
			better.OnRoad = better.Matched
			if rule.Classify(better) != ClassRoadConsistent {
				t.Fatalf("more on-road points changed the class: %+v", better)
			}
		case ClassDriftSuspected:
			if e.PathM < rule.StationaryPathM {
				t.Fatalf("stationary episode declared drift: %+v", e)
			}
			if e.OnRoadFrac() >= rule.DriftMaxOnRoadFrac && e.NullFrac() < rule.DriftMinNullFrac {
				t.Fatalf("drift without drift evidence: %+v", e)
			}
			if e.NearChecked > 0 && e.NearRoadFrac() >= rule.DriftMaxNearRoadFrac {
				t.Fatalf("drift declared although most points are near roads: %+v", e)
			}
			worse := e
			worse.OnRoad = 0
			if rule.Classify(worse) != ClassDriftSuspected {
				t.Fatalf("fewer on-road points cleared the drift: %+v", worse)
			}
		}
	})
}

func TestSummarizeHandlesEmptyAndUnequalInput(t *testing.T) {
	if e := Summarize(nil, nil, 15); e != (Evidence{}) {
		t.Errorf("empty evidence = %+v", e)
	}
	pts := synthPoints(3, time.Second)
	e := Summarize(pts, []PointEvidence{{Requested: true, Code: "Ok", Matched: true, SnapM: 20, Confidence: 0.4}}, 15)
	if e.Points != 1 || e.Requested != 1 || e.Matched != 1 || e.OnRoad != 0 || e.MedianConfidence != 0.4 || e.PathM != 0 {
		t.Errorf("evidence = %+v", e)
	}
	if got := median([]float64{0.9, 0.1, 0.5, 0.3}); got != 0.4 {
		t.Errorf("median = %v, want 0.4", got)
	}
}
