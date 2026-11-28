package mlquality

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"
)

type nullFloat float64

func (f *nullFloat) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		*f = nullFloat(math.NaN())
		return nil
	}
	v, err := strconv.ParseFloat(string(b), 64)
	*f = nullFloat(v)
	return err
}

type nullFloat32 float32

func (f *nullFloat32) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		*f = nullFloat32(float32(math.NaN()))
		return nil
	}
	v, err := strconv.ParseFloat(string(b), 32)
	*f = nullFloat32(float32(v))
	return err
}

type parityTrip struct {
	Trip     int             `json:"trip"`
	T        []nullFloat     `json:"t"`
	Recv     []nullFloat     `json:"recv"`
	X        []nullFloat     `json:"x"`
	Y        []nullFloat     `json:"y"`
	Speed    []nullFloat     `json:"speed"`
	Course   []nullFloat     `json:"course"`
	Route    []nullFloat     `json:"route"`
	Features [][]nullFloat32 `json:"features"`
	Prob     []nullFloat     `json:"prob"`
	Raw      []nullFloat     `json:"raw"`
}

func (p *parityTrip) points() []Point {
	out := make([]Point, len(p.T))
	for i := range out {
		out[i] = Point{T: float64(p.T[i]), X: float64(p.X[i]), Y: float64(p.Y[i]), Speed: float64(p.Speed[i]), Course: float64(p.Course[i])}
	}
	return out
}

func (p *parityTrip) route(t testing.TB) *Route {
	t.Helper()
	xy := make([][2]float64, len(p.Route)/2)
	for i := range xy {
		xy[i] = [2]float64{float64(p.Route[2*i]), float64(p.Route[2*i+1])}
	}
	r, err := NewRoute(xy)
	if err != nil {
		t.Fatalf("trip %d route: %v", p.Trip, err)
	}
	return r
}

func (p *parityTrip) pythonRow(i int) Row {
	var r Row
	for k := range r {
		r[k] = float32(p.Features[i][k])
	}
	return r
}

func loadFixture(t testing.TB) []parityTrip {
	t.Helper()
	data, err := os.ReadFile("testdata/fixture_trips.json")
	if err != nil {
		t.Fatal(err)
	}
	var trips []parityTrip
	if err := json.Unmarshal(data, &trips); err != nil {
		t.Fatal(err)
	}
	return trips
}

func forEachParityTrip(t testing.TB, path string, fn func(p *parityTrip)) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var r io.Reader = f
	if strings.HasSuffix(path, ".gz") {
		gz, err := gzip.NewReader(f)
		if err != nil {
			t.Fatal(err)
		}
		defer gz.Close()
		r = gz
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 1<<20), 1<<28)
	for sc.Scan() {
		var p parityTrip
		if err := json.Unmarshal(sc.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		fn(&p)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
}

type featureDiff struct {
	maxAbs   [NumFeatures]float64
	unequal  [NumFeatures]int
	nanMatch [NumFeatures]int
	values   int
}

func (d *featureDiff) add(goRow, pyRow Row) {
	d.values++
	for k := range goRow {
		g, p := goRow[k], pyRow[k]
		gn, pn := g != g, p != p
		switch {
		case gn && pn:
		case gn != pn:
			d.nanMatch[k]++
			d.unequal[k]++
		case math.Float32bits(g) != math.Float32bits(p):
			d.unequal[k]++
			if a := math.Abs(float64(g) - float64(p)); a > d.maxAbs[k] {
				d.maxAbs[k] = a
			}
		}
	}
}

func (d *featureDiff) report(t testing.TB) {
	t.Helper()
	for k, name := range FeatureNames {
		t.Logf("feature %-26s max_abs_diff=%.3g unequal=%d nan_mismatch=%d of %d", name, d.maxAbs[k], d.unequal[k], d.nanMatch[k], d.values)
	}
}
