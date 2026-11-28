package mapmatch

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"transitlab/internal/domain"
)

func TestLiveOSRM(t *testing.T) {
	base := os.Getenv("TRANSITLAB_OSRM_URL")
	if base == "" {
		t.Skip("TRANSITLAB_OSRM_URL is not set")
	}
	c, err := New(Config{BaseURL: base})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	city := []Point{
		{Pos: domain.LatLon{Lat: 61.0000, Lon: 69.0200}, Time: t0},
		{Pos: domain.LatLon{Lat: 61.0002, Lon: 69.0210}, Time: t0.Add(10 * time.Second)},
		{Pos: domain.LatLon{Lat: 61.0004, Lon: 69.0220}, Time: t0.Add(20 * time.Second)},
	}
	res, err := c.Match(ctx, city)
	if err != nil {
		t.Fatalf("Match: %v", err)
	}
	if len(res.Tracepoints) != len(city) || len(res.Matchings) == 0 {
		t.Fatalf("got %d tracepoints, %d matchings", len(res.Tracepoints), len(res.Matchings))
	}
	for i, tp := range res.Tracepoints {
		t.Logf("tracepoint %d matched=%v distance=%.1f m name=%q", i, tp.Matched, tp.DistanceM, tp.Name)
	}
	for i, m := range res.Matchings {
		if m.Confidence < 0 || m.Confidence > 1 || len(m.Geometry) < 2 {
			t.Errorf("matching %d = %+v", i, m)
		}
		t.Logf("matching %d confidence=%.3f distance=%.1f m", i, m.Confidence, m.DistanceM)
	}
	d, err := c.Nearest(ctx, city[0].Pos)
	if err != nil || d < 0 {
		t.Fatalf("Nearest = %v, %v", d, err)
	}
	t.Logf("nearest road %.1f m", d)
	ev, err := c.MatchWindows(ctx, city, WindowOptions{Half: 1, Nearest: true})
	if err != nil {
		t.Fatalf("MatchWindows: %v", err)
	}
	t.Logf("evidence %+v class %s", Summarize(city, ev, 15), DefaultRule().Classify(Summarize(city, ev, 15)))
	empty := []Point{
		{Pos: domain.LatLon{Lat: 61.3500, Lon: 69.4000}, Time: t0, RadiusM: 5},
		{Pos: domain.LatLon{Lat: 61.3502, Lon: 69.4010}, Time: t0.Add(10 * time.Second), RadiusM: 5},
	}
	_, err = c.Match(ctx, empty)
	var osrmErr *Error
	if !errors.Is(err, ErrNoMatch) || !errors.As(err, &osrmErr) {
		t.Fatalf("err = %v, want ErrNoMatch", err)
	}
	t.Logf("no-road trace: status %d code %s", osrmErr.Status, osrmErr.Code)
	bad := []Point{city[0], {Pos: city[1].Pos, Time: t0.Add(-10 * time.Second)}}
	if _, err := c.Match(ctx, bad); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("err = %v, want ErrInvalidInput", err)
	}
}
