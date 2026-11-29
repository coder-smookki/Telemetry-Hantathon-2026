package geo

import (
	"math"
	"math/rand/v2"
	"testing"

	"transitlab/internal/domain"
)

func dms(d, m, s float64) float64 {
	sign := 1.0
	if d < 0 {
		sign, d = -1, -d
	}
	return sign * (d + m/60 + s/3600)
}

// TestDistanceVincentyReference сверяет обратную задачу Винсенти с эталонным
// примером Flinders Peak - Buninyong (54 972,271 м).
func TestDistanceVincentyReference(t *testing.T) {
	a := domain.LatLon{Lat: dms(-37, 57, 3.72030), Lon: dms(144, 25, 29.52440)}
	b := domain.LatLon{Lat: dms(-37, 39, 10.15610), Lon: dms(143, 55, 35.38390)}
	if got := DistanceM(a, b); math.Abs(got-54972.271) > 0.01 {
		t.Fatalf("DistanceM = %.4f, want 54972.271", got)
	}
	if got := DistanceM(a, a); got != 0 {
		t.Fatalf("DistanceM(a, a) = %v, want 0", got)
	}
}

// TestLocalProjectionMatchesGeodesic проверяет, что расстояния в локальной
// проекции в районе Ханты-Мансийска отличаются от геодезических не более чем
// на 0,5 % в радиусе 15 км от опорной точки.
func TestLocalProjectionMatchesGeodesic(t *testing.T) {
	ref := domain.LatLon{Lat: 61.0, Lon: 69.0}
	p := NewLocalProjection(ref)
	r := rand.New(rand.NewPCG(1, 2))
	for i := 0; i < 2000; i++ {
		a := domain.LatLon{Lat: ref.Lat + (r.Float64()-0.5)*0.27, Lon: ref.Lon + (r.Float64()-0.5)*0.55}
		b := domain.LatLon{Lat: a.Lat + (r.Float64()-0.5)*0.01, Lon: a.Lon + (r.Float64()-0.5)*0.02}
		ax, ay := p.Forward(a)
		bx, by := p.Forward(b)
		planar := math.Hypot(ax-bx, ay-by)
		geod := DistanceM(a, b)
		if geod > 1 && math.Abs(planar-geod)/geod > 0.005 {
			t.Fatalf("pair %d: planar %.3f m vs geodesic %.3f m", i, planar, geod)
		}
		back := p.Inverse(ax, ay)
		if math.Abs(back.Lat-a.Lat) > 1e-9 || math.Abs(back.Lon-a.Lon) > 1e-9 {
			t.Fatalf("round trip mismatch: %+v vs %+v", back, a)
		}
	}
}

func lShape(t *testing.T) *Polyline {
	t.Helper()
	p := NewLocalProjection(domain.LatLon{Lat: 61.0, Lon: 69.0})
	pts := []domain.LatLon{p.Inverse(0, 0), p.Inverse(1000, 0), p.Inverse(1000, 1000)}
	l, err := NewPolyline(pts)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// TestPolylineLocate проверяет длину, привязку точки сбоку от трассы и
// координату по расстоянию вдоль трассы на Г-образной ломаной 1 км + 1 км.
func TestPolylineLocate(t *testing.T) {
	l := lShape(t)
	if math.Abs(l.Length()-2000) > 0.5 {
		t.Fatalf("Length = %.3f, want ~2000", l.Length())
	}
	proj := l.Projection()
	ref := NewLocalProjection(domain.LatLon{Lat: 61.0, Lon: 69.0})
	pt := ref.Inverse(500, 150)
	loc := l.Locate(pt)
	if math.Abs(loc.DistanceM-150) > 0.5 || math.Abs(loc.AlongM-500) > 0.5 || loc.Segment != 0 {
		t.Fatalf("Locate = %+v, want distance 150, along 500, segment 0", loc)
	}
	mid := l.PointAt(1500)
	mx, my := proj.Forward(mid)
	cx, cy := proj.Forward(ref.Inverse(1000, 500))
	if math.Hypot(mx-cx, my-cy) > 0.5 {
		t.Fatalf("PointAt(1500) off by %.3f m", math.Hypot(mx-cx, my-cy))
	}
}

// TestPolylineLocateWithin проверяет привязку с ограничением участка на
// возвратной трассе: туда и обратно по одной линии.
func TestPolylineLocateWithin(t *testing.T) {
	ref := NewLocalProjection(domain.LatLon{Lat: 61.0, Lon: 69.0})
	l, err := NewPolyline([]domain.LatLon{ref.Inverse(0, 0), ref.Inverse(1000, 0), ref.Inverse(0, 0)})
	if err != nil {
		t.Fatal(err)
	}
	pt := ref.Inverse(300, 20)
	first, ok := l.LocateWithin(pt, 0, 1000)
	if !ok || math.Abs(first.AlongM-300) > 0.5 {
		t.Fatalf("first pass = %+v", first)
	}
	second, ok := l.LocateWithin(pt, 1000, 2000)
	if !ok || math.Abs(second.AlongM-1700) > 0.5 || math.Abs(second.DistanceM-20) > 0.5 {
		t.Fatalf("second pass = %+v", second)
	}
	if _, ok := l.LocateWithin(pt, 2500, 3000); ok {
		t.Fatal("empty range must report ok=false")
	}
}

// TestNewPolylineRejectsDegenerate проверяет отказ на ломаной из совпадающих вершин.
func TestNewPolylineRejectsDegenerate(t *testing.T) {
	p := domain.LatLon{Lat: 61, Lon: 69}
	if _, err := NewPolyline([]domain.LatLon{p, p, p}); err != ErrShortPolyline {
		t.Fatalf("err = %v, want ErrShortPolyline", err)
	}
}

// TestPolylineCandidates проверяет поиск ветвей рядом с точкой: на маршруте
// туда и обратно по одной улице точка даёт два места (прямой и обратный
// проход), ограничение участка оставляет одно, радиус отсекает дальние
// места, ближайшее место совпадает с LocateWithin.
func TestPolylineCandidates(t *testing.T) {
	ref := NewLocalProjection(domain.LatLon{Lat: 61.0, Lon: 69.0})
	l, err := NewPolyline([]domain.LatLon{ref.Inverse(0, 0), ref.Inverse(1000, 0), ref.Inverse(1000, 20), ref.Inverse(0, 20)})
	if err != nil {
		t.Fatal(err)
	}
	pt := ref.Inverse(300, 5)
	cands, nearest := l.Candidates(pt, 0, l.Length(), 50, 30)
	if len(cands) != 2 || math.Abs(cands[0].AlongM-300) > 0.5 || math.Abs(cands[1].AlongM-1720) > 0.5 {
		t.Fatalf("candidates = %+v", cands)
	}
	if math.Abs(cands[0].DistanceM-5) > 0.5 || math.Abs(cands[1].DistanceM-15) > 0.5 || math.Abs(nearest.AlongM-300) > 0.5 {
		t.Fatalf("distances %+v nearest %+v", cands, nearest)
	}
	within, _ := l.LocateWithin(pt, 1000, l.Length())
	cands, nearest = l.Candidates(pt, 1000, l.Length(), 50, 30)
	if len(cands) != 1 || math.Abs(cands[0].AlongM-1720) > 0.5 || math.Abs(nearest.DistanceM-within.DistanceM) > 1e-9 {
		t.Fatalf("restricted = %+v nearest %+v want %+v", cands, nearest, within)
	}
	if cands, _ := l.Candidates(pt, 0, l.Length(), 10, 30); len(cands) != 1 {
		t.Fatalf("radius 10 m = %+v", cands)
	}
	if cands, nearest := l.Candidates(pt, 3000, 4000, 50, 30); cands != nil || !math.IsInf(nearest.DistanceM, 1) {
		t.Fatalf("empty range = %+v %+v", cands, nearest)
	}
	tip := ref.Inverse(1000, 10)
	if cands, _ := l.Candidates(tip, 0, l.Length(), 50, 30); len(cands) != 1 {
		t.Fatalf("turnaround tip must merge into one place: %+v", cands)
	}
}

// TestPolylineSide проверяет сторону точки относительно направления
// Г-образной ломаной (на восток, затем на север): к северу от первого
// сегмента - слева (+), к югу - справа (-), к западу от второго - слева, к
// востоку - справа; модуль - расстояние до прямой сегмента; неизвестный
// сегмент - 0.
func TestPolylineSide(t *testing.T) {
	l := lShape(t)
	ref := NewLocalProjection(domain.LatLon{Lat: 61.0, Lon: 69.0})
	cases := []struct {
		x, y, want float64
	}{
		{500, 150, 150}, {500, -120, -120}, {900, 600, 100}, {1200, 600, -200}, {300, 0, 0},
	}
	for _, c := range cases {
		pt := ref.Inverse(c.x, c.y)
		if got := l.Side(pt, l.Locate(pt)); math.Abs(got-c.want) > 0.5 {
			t.Errorf("Side(%v, %v) = %.2f, want %.2f", c.x, c.y, got, c.want)
		}
	}
	if got := l.Side(ref.Inverse(500, 150), Location{Segment: 7}); got != 0 {
		t.Errorf("unknown segment: %.2f", got)
	}
}
