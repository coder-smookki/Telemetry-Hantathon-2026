package mlquality

import (
	"errors"
	"math"
	"testing"
)

func TestFeaturesMatchPythonOnFixture(t *testing.T) {
	var diff featureDiff
	for _, trip := range loadFixture(t) {
		rows, err := Features(trip.points(), trip.route(t))
		if err != nil {
			t.Fatal(err)
		}
		for i, row := range rows {
			diff.add(row, trip.pythonRow(i))
		}
	}
	for k, name := range FeatureNames {
		if diff.unequal[k] != 0 {
			diff.report(t)
			t.Fatalf("feature %s differs from Python in %d of %d points", name, diff.unequal[k], diff.values)
		}
	}
	if diff.values < 150 {
		t.Fatalf("fixture too small: %d points", diff.values)
	}
}

func TestFeaturesAreCausal(t *testing.T) {
	for _, trip := range loadFixture(t) {
		pts := trip.points()
		route := trip.route(t)
		base, err := Features(pts, route)
		if err != nil {
			t.Fatal(err)
		}
		cut := len(pts) / 2
		changed := append([]Point(nil), pts...)
		for i := cut; i < len(changed); i++ {
			changed[i].X += 5000 * math.Sin(float64(i))
			changed[i].Y -= 3000
			changed[i].Speed = 140
			changed[i].Course = math.NaN()
		}
		other, err := Features(changed, route)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < cut; i++ {
			if !sameRow(base[i], other[i]) {
				t.Fatalf("trip %d: row %d changed after editing points from %d", trip.Trip, i, cut)
			}
		}
		prefix, err := Features(pts[:cut], route)
		if err != nil {
			t.Fatal(err)
		}
		for i := range prefix {
			if !sameRow(base[i], prefix[i]) {
				t.Fatalf("trip %d: row %d of the prefix differs from the full trip", trip.Trip, i)
			}
		}
	}
}

func TestFeaturesRejectNonIncreasingTime(t *testing.T) {
	route, err := NewRoute([][2]float64{{0, 0}, {100, 0}})
	if err != nil {
		t.Fatal(err)
	}
	pts := []Point{{T: 0}, {T: 10}, {T: 10}}
	if _, err := Features(pts, route); !errors.Is(err, ErrNotIncreasing) {
		t.Fatalf("err = %v, want ErrNotIncreasing", err)
	}
}

func TestR1ChainRejectsSpikeOnly(t *testing.T) {
	route, err := NewRoute([][2]float64{{0, 0}, {2000, 0}})
	if err != nil {
		t.Fatal(err)
	}
	var pts []Point
	for k := 0; k < 20; k++ {
		ts := float64(10 * k)
		pts = append(pts, Point{T: ts, X: 10 * ts, Speed: 10, Course: 90})
	}
	pts[8].Y += 5000
	rows, err := Features(pts, route)
	if err != nil {
		t.Fatal(err)
	}
	for i, row := range rows {
		if got, want := row[6] == 1, i == 8; got != want {
			t.Errorf("point %d: r1_reject=%v, want %v", i, row[6], want)
		}
	}
}

func TestRouteDistanceAndDedup(t *testing.T) {
	r, err := NewRoute([][2]float64{{0, 0}, {0, 0}, {100, 0}, {100, 1e-12}, {100, 100}})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.ax) != 2 {
		t.Fatalf("segments %d, want 2 after removing repeated vertices", len(r.ax))
	}
	d, h := r.Distance(50, 30)
	if d != 30 || h != 0 {
		t.Errorf("Distance(50, 30) = %v, %v; want 30, 0", d, h)
	}
	d, h = r.Distance(130, 50)
	if d != 30 || h != 90 {
		t.Errorf("Distance(130, 50) = %v, %v; want 30, 90", d, h)
	}
	if _, err := NewRoute([][2]float64{{1, 1}, {1, 1}}); !errors.Is(err, ErrShortRoute) {
		t.Errorf("err = %v, want ErrShortRoute", err)
	}
}

func sameRow(a, b Row) bool {
	for k := range a {
		if math.Float32bits(a[k]) != math.Float32bits(b[k]) && !(a[k] != a[k] && b[k] != b[k]) {
			return false
		}
	}
	return true
}
