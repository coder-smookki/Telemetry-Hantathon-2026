package plan

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// TestParseWKTLineString проверяет разбор WKT LINESTRING с порядком осей
// «долгота широта» и отказ на неверном формате и координатах вне диапазона.
func TestParseWKTLineString(t *testing.T) {
	pts, err := ParseWKTLineString("  linestring (69.01 61.00, 69.02 61.01,69.03 61.02)  ")
	if err != nil || len(pts) != 3 {
		t.Fatalf("pts=%v err=%v", pts, err)
	}
	if pts[0] != (domain.LatLon{Lat: 61.00, Lon: 69.01}) || pts[2] != (domain.LatLon{Lat: 61.02, Lon: 69.03}) {
		t.Fatalf("axis order: %v", pts)
	}
	for _, bad := range []string{"POINT (69 61)", "LINESTRING 69 61, 70 62", "LINESTRING (69 61)", "LINESTRING (69 61, x 62)", "LINESTRING (69 91, 70 62)", "LINESTRING (181 61, 70 62)", "LINESTRING (69, 70 62)"} {
		if _, err := ParseWKTLineString(bad); err == nil {
			t.Errorf("%q: expected an error", bad)
		}
	}
	if _, err := ParseWKTLineString("POLYGON ((0 0, 1 1))"); !errors.Is(err, ErrNotLineString) {
		t.Fatalf("polygon: %v", err)
	}
}

// TestParseStopCSV проверяет чтение файла остановок с BOM, порядок значений
// координат «как записаны» и отказ при отсутствии колонки или нечисловом
// значении.
func TestParseStopCSV(t *testing.T) {
	src := "\ufeffdirection,point_order,name,latitude,longitude,streets\nforward, 1 ,Первая,69.0,61.0,x\nreverse,0,Вторая,61.1,69.1,y\n"
	rows, err := ParseStopCSV(strings.NewReader(src))
	if err != nil || len(rows) != 2 {
		t.Fatalf("rows=%v err=%v", rows, err)
	}
	if rows[0].Direction != domain.DirectionForward || rows[0].Order != 1 || rows[0].Name != "Первая" || rows[0].First != 69.0 || rows[0].Second != 61.0 {
		t.Fatalf("row 0 = %+v", rows[0])
	}
	if _, err := ParseStopCSV(strings.NewReader("direction,point_order,name,latitude\nforward,1,a,61\n")); err == nil {
		t.Fatal("missing longitude column must fail")
	}
	if _, err := ParseStopCSV(strings.NewReader("direction,point_order,name,latitude,longitude\nforward,one,a,61,69\n")); err == nil {
		t.Fatal("non-numeric order must fail")
	}
	if _, err := ParseStopCSV(strings.NewReader("")); err == nil {
		t.Fatal("empty file must fail")
	}
}

func testLine(t *testing.T) (*geo.Polyline, geo.LocalProjection) {
	t.Helper()
	ref := geo.NewLocalProjection(domain.LatLon{Lat: 61.0, Lon: 69.0})
	l, err := geo.NewPolyline([]domain.LatLon{ref.Inverse(0, 0), ref.Inverse(3000, 0)})
	if err != nil {
		t.Fatal(err)
	}
	return l, ref
}

// TestOrientStopsDetectsSwappedAxes проверяет выбор порядка осей по
// совпадению с геометрией (как в op_coordinates.csv, где колонки широты и
// долготы переставлены), сортировку по point_order, номера Seq от 1 и
// расстояние вдоль трассы.
func TestOrientStopsDetectsSwappedAxes(t *testing.T) {
	line, ref := testLine(t)
	var rows []StopRow
	for i, x := range []float64{2500, 0, 1200} {
		p := ref.Inverse(x, 5)
		rows = append(rows, StopRow{Direction: domain.DirectionForward, Order: []int{3, 1, 2}[i], Name: fmt.Sprintf("s%v", x), First: p.Lon, Second: p.Lat})
	}
	rows = append(rows, StopRow{Direction: domain.DirectionReverse, Order: 1, Name: "other", First: 61, Second: 69})
	occ, swapped, err := OrientStops(rows, domain.DirectionForward, line)
	if err != nil || !swapped || len(occ) != 3 {
		t.Fatalf("occ=%v swapped=%v err=%v", occ, swapped, err)
	}
	wantAlong := []float64{0, 1200, 2500}
	for i, o := range occ {
		if o.Seq != i+1 || o.DistAlongM == nil || math.Abs(*o.DistAlongM-wantAlong[i]) > 1 || o.PosSource != domain.PositionProvided {
			t.Fatalf("occurrence %d = %+v", i, o)
		}
	}
	if occ[0].StopID != "forward-01" || occ[2].StopID != "forward-03" {
		t.Fatalf("stop ids = %s, %s", occ[0].StopID, occ[2].StopID)
	}
	straight := []StopRow{{Direction: domain.DirectionForward, Order: 1, First: ref.Inverse(100, 0).Lat, Second: ref.Inverse(100, 0).Lon}}
	if _, swapped, err := OrientStops(straight, domain.DirectionForward, line); err != nil || swapped {
		t.Fatalf("lat/lon order must not be swapped: %v %v", swapped, err)
	}
	if _, _, err := OrientStops(rows, "circular", line); err == nil {
		t.Fatal("direction without stops must fail")
	}
}

// TestCheckEndAlong проверяет явный конец рейса: без значения и на конце
// линии - без предупреждений, раньше конца - предупреждение о
// непроверяемом остатке, вне линии - ошибка.
func TestCheckEndAlong(t *testing.T) {
	v := func(x float64) *float64 { return &x }
	if w, err := CheckEndAlong(nil, 1000); w != "" || err != nil {
		t.Fatalf("nil: %q %v", w, err)
	}
	if w, err := CheckEndAlong(v(1000.4), 1000); w != "" || err != nil {
		t.Fatalf("line end: %q %v", w, err)
	}
	if w, err := CheckEndAlong(v(700), 1000); err != nil || !strings.Contains(w, "300 м") {
		t.Fatalf("early end: %q %v", w, err)
	}
	for _, bad := range []float64{-1, 1002} {
		if _, err := CheckEndAlong(v(bad), 1000); !errors.Is(err, ErrEndOutsideLine) {
			t.Fatalf("%v: %v", bad, err)
		}
	}
}
