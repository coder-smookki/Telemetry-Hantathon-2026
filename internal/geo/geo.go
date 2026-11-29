// Package geo реализует метрические вычисления доказательной геометрии:
// локальную проекцию WGS84 с радиусами кривизны эллипсоида, линейную привязку
// точки к ломаной трассы и геодезическое расстояние по формулам Винсенти.
// Web Mercator в доказательных расчётах не используется.
package geo

import (
	"errors"
	"math"
	"sort"

	"transitlab/internal/domain"
)

const (
	wgs84A  = 6378137.0
	wgs84F  = 1 / 298.257223563
	wgs84B  = wgs84A * (1 - wgs84F)
	wgs84E2 = wgs84F * (2 - wgs84F)
	deg     = math.Pi / 180
)

// ErrShortPolyline возвращается, если ломаная содержит меньше двух различных вершин.
var ErrShortPolyline = errors.New("geo: polyline needs at least two distinct vertices")

// LocalProjection - локальная равнопромежуточная проекция вокруг опорной точки.
// Использует меридиональный радиус кривизны M и радиус первого вертикала N
// эллипсоида WGS84 в опорной широте. Для городских маршрутов (до десятков
// километров от опорной точки) погрешность расстояний на порядок меньше
// точности GPS; для проверки служит DistanceM.
type LocalProjection struct {
	lat0 float64
	lon0 float64
	m    float64
	nCos float64
}

// NewLocalProjection создаёт проекцию с опорной точкой ref (градусы WGS84).
func NewLocalProjection(ref domain.LatLon) LocalProjection {
	phi := ref.Lat * deg
	s := math.Sin(phi)
	w := 1 - wgs84E2*s*s
	n := wgs84A / math.Sqrt(w)
	m := wgs84A * (1 - wgs84E2) / (w * math.Sqrt(w))
	return LocalProjection{lat0: ref.Lat, lon0: ref.Lon, m: m, nCos: n * math.Cos(phi)}
}

// Forward переводит координату WGS84 в метры относительно опорной точки:
// x - на восток, y - на север.
func (p LocalProjection) Forward(pt domain.LatLon) (x, y float64) {
	dLon := pt.Lon - p.lon0
	if dLon > 180 {
		dLon -= 360
	} else if dLon < -180 {
		dLon += 360
	}
	return dLon * deg * p.nCos, (pt.Lat - p.lat0) * deg * p.m
}

// Inverse переводит метрические координаты проекции обратно в WGS84.
func (p LocalProjection) Inverse(x, y float64) domain.LatLon {
	return domain.LatLon{Lat: p.lat0 + y/p.m/deg, Lon: p.lon0 + x/p.nCos/deg}
}

// Location - результат привязки точки к ломаной.
// DistanceM - расстояние от точки до ломаной в метрах, AlongM - расстояние
// от начала ломаной до ближайшей точки, Segment - индекс сегмента,
// Snapped - ближайшая точка ломаной.
type Location struct {
	DistanceM float64
	AlongM    float64
	Segment   int
	Snapped   domain.LatLon
}

// Polyline - ломаная трассы в локальной метрической проекции с накопленной длиной.
// Повторные и возвратные участки сохраняются: привязка с учётом прогресса
// выполняется методом LocateWithin.
type Polyline struct {
	proj LocalProjection
	xs   []float64
	ys   []float64
	cum  []float64
}

// NewPolyline строит ломаную по вершинам WGS84 в порядке движения. Подряд
// идущие совпадающие вершины удаляются. Опорная точка проекции - центр
// охватывающего прямоугольника. Возвращает ErrShortPolyline, если различных
// вершин меньше двух.
func NewPolyline(pts []domain.LatLon) (*Polyline, error) {
	if len(pts) < 2 {
		return nil, ErrShortPolyline
	}
	minLat, maxLat, minLon, maxLon := pts[0].Lat, pts[0].Lat, pts[0].Lon, pts[0].Lon
	for _, p := range pts[1:] {
		minLat, maxLat = math.Min(minLat, p.Lat), math.Max(maxLat, p.Lat)
		minLon, maxLon = math.Min(minLon, p.Lon), math.Max(maxLon, p.Lon)
	}
	l := &Polyline{proj: NewLocalProjection(domain.LatLon{Lat: (minLat + maxLat) / 2, Lon: (minLon + maxLon) / 2})}
	for _, p := range pts {
		x, y := l.proj.Forward(p)
		if n := len(l.xs); n > 0 && x == l.xs[n-1] && y == l.ys[n-1] {
			continue
		}
		if n := len(l.xs); n > 0 {
			l.cum = append(l.cum, l.cum[n-1]+math.Hypot(x-l.xs[n-1], y-l.ys[n-1]))
		} else {
			l.cum = append(l.cum, 0)
		}
		l.xs = append(l.xs, x)
		l.ys = append(l.ys, y)
	}
	if len(l.xs) < 2 {
		return nil, ErrShortPolyline
	}
	return l, nil
}

// Projection возвращает локальную проекцию ломаной.
func (l *Polyline) Projection() LocalProjection { return l.proj }

// Length возвращает длину ломаной в метрах.
func (l *Polyline) Length() float64 { return l.cum[len(l.cum)-1] }

// NumSegments возвращает число сегментов ломаной.
func (l *Polyline) NumSegments() int { return len(l.xs) - 1 }

// Locate привязывает точку pt к ближайшему месту всей ломаной.
func (l *Polyline) Locate(pt domain.LatLon) Location {
	loc, _ := l.LocateWithin(pt, 0, l.Length())
	return loc
}

// LocateWithin привязывает точку pt к ближайшему месту участка ломаной
// [fromM, toM] (метры от начала). Используется для привязки с учётом
// прогресса на петлях и повторных участках. Второе значение равно false,
// если участок пуст после ограничения длиной ломаной.
func (l *Polyline) LocateWithin(pt domain.LatLon, fromM, toM float64) (Location, bool) {
	fromM = math.Max(0, fromM)
	toM = math.Min(l.Length(), toM)
	if toM < fromM {
		return Location{DistanceM: math.Inf(1)}, false
	}
	px, py := l.proj.Forward(pt)
	best := Location{DistanceM: math.Inf(1)}
	var bx, by float64
	for i := l.firstSegment(fromM); i < len(l.xs)-1 && l.cum[i] <= toM; i++ {
		loc, cx, cy := l.project(i, px, py, fromM, toM)
		if loc.DistanceM < best.DistanceM {
			best, bx, by = loc, cx, cy
		}
	}
	if math.IsInf(best.DistanceM, 1) {
		return best, false
	}
	best.Snapped = l.proj.Inverse(bx, by)
	return best, true
}

// Candidates возвращает места участка ломаной [fromM, toM], где расстояние
// до точки pt имеет локальный минимум не больше radiusM: по одному месту на
// каждую ветвь трассы, проходящую рядом с точкой (повторные участки, петли,
// встречные проходы по одной улице), и ближайшее к точке место участка (как
// LocateWithin; DistanceM = +Inf, если участок пуст). Места ближе mergeM друг
// к другу вдоль ломаной объединяются в ближайшее. Кандидаты упорядочены по
// AlongM.
func (l *Polyline) Candidates(pt domain.LatLon, fromM, toM, radiusM, mergeM float64) ([]Location, Location) {
	nearest := Location{DistanceM: math.Inf(1)}
	fromM = math.Max(0, fromM)
	toM = math.Min(l.Length(), toM)
	if toM < fromM {
		return nil, nearest
	}
	px, py := l.proj.Forward(pt)
	var out []Location
	var nx, ny float64
	prevD := math.Inf(1)
	var pend Location
	var pendX, pendY float64
	pending := false
	accept := func() {
		pend.Snapped = l.proj.Inverse(pendX, pendY)
		if n := len(out); n > 0 && pend.AlongM-out[n-1].AlongM < mergeM {
			if pend.DistanceM < out[n-1].DistanceM {
				out[n-1] = pend
			}
			return
		}
		out = append(out, pend)
	}
	for i := l.firstSegment(fromM); i < len(l.xs)-1 && l.cum[i] <= toM; i++ {
		loc, cx, cy := l.project(i, px, py, fromM, toM)
		d := loc.DistanceM
		if d < nearest.DistanceM {
			nearest, nx, ny = loc, cx, cy
		}
		if pending && d < pend.DistanceM {
			pending = false
		}
		if pending {
			accept()
			pending = false
		}
		if d <= radiusM && d < prevD {
			pend, pendX, pendY, pending = loc, cx, cy, true
		}
		prevD = d
	}
	if pending {
		accept()
	}
	if !math.IsInf(nearest.DistanceM, 1) {
		nearest.Snapped = l.proj.Inverse(nx, ny)
	}
	return out, nearest
}

// firstSegment возвращает индекс первого сегмента, конец которого лежит не
// ближе fromM от начала ломаной.
func (l *Polyline) firstSegment(fromM float64) int {
	return sort.Search(len(l.cum)-1, func(i int) bool { return l.cum[i+1] >= fromM })
}

// project возвращает ближайшее к точке (px, py) место сегмента i,
// ограниченного участком [fromM, toM], и его метрические координаты.
func (l *Polyline) project(i int, px, py, fromM, toM float64) (Location, float64, float64) {
	s0, s1 := l.cum[i], l.cum[i+1]
	segLen := s1 - s0
	tMin, tMax := 0.0, 1.0
	if segLen > 0 {
		tMin = math.Max(0, (fromM-s0)/segLen)
		tMax = math.Min(1, (toM-s0)/segLen)
	}
	dx, dy := l.xs[i+1]-l.xs[i], l.ys[i+1]-l.ys[i]
	t := 0.0
	if d2 := dx*dx + dy*dy; d2 > 0 {
		t = ((px-l.xs[i])*dx + (py-l.ys[i])*dy) / d2
	}
	t = math.Min(math.Max(t, tMin), tMax)
	cx, cy := l.xs[i]+t*dx, l.ys[i]+t*dy
	return Location{DistanceM: math.Hypot(px-cx, py-cy), AlongM: s0 + t*segLen, Segment: i}, cx, cy
}

// Side возвращает сторону точки pt относительно направления ломаной в месте
// привязки loc (Location этой ломаной): положительное значение - слева по
// ходу линии, отрицательное - справа, 0 - на прямой сегмента или сегмент
// привязки неизвестен; модуль - расстояние от точки до прямой сегмента
// loc.Segment в метрах.
func (l *Polyline) Side(pt domain.LatLon, loc Location) float64 {
	i := loc.Segment
	if i < 0 || i >= len(l.xs)-1 {
		return 0
	}
	dx, dy := l.xs[i+1]-l.xs[i], l.ys[i+1]-l.ys[i]
	n := math.Hypot(dx, dy)
	if n == 0 {
		return 0
	}
	px, py := l.proj.Forward(pt)
	return (dx*(py-l.ys[i]) - dy*(px-l.xs[i])) / n
}

// PointAt возвращает точку ломаной на расстоянии alongM метров от начала.
// Значение ограничивается диапазоном [0, Length].
func (l *Polyline) PointAt(alongM float64) domain.LatLon {
	alongM = math.Min(math.Max(alongM, 0), l.Length())
	i := 0
	for i < len(l.cum)-2 && l.cum[i+1] < alongM {
		i++
	}
	segLen := l.cum[i+1] - l.cum[i]
	t := 0.0
	if segLen > 0 {
		t = (alongM - l.cum[i]) / segLen
	}
	return l.proj.Inverse(l.xs[i]+t*(l.xs[i+1]-l.xs[i]), l.ys[i]+t*(l.ys[i+1]-l.ys[i]))
}

// DistanceM возвращает геодезическое расстояние в метрах между точками WGS84
// по обратной задаче Винсенти. Для почти антиподальных точек, где итерации не
// сходятся, используется формула гаверсинусов со средним радиусом Земли.
func DistanceM(a, b domain.LatLon) float64 {
	l := (b.Lon - a.Lon) * deg
	u1 := math.Atan((1 - wgs84F) * math.Tan(a.Lat*deg))
	u2 := math.Atan((1 - wgs84F) * math.Tan(b.Lat*deg))
	sinU1, cosU1 := math.Sincos(u1)
	sinU2, cosU2 := math.Sincos(u2)
	lambda := l
	var sinSigma, cosSigma, sigma, cos2Alpha, cos2SigmaM float64
	for iter := 0; iter < 200; iter++ {
		sinLambda, cosLambda := math.Sincos(lambda)
		t1 := cosU2 * sinLambda
		t2 := cosU1*sinU2 - sinU1*cosU2*cosLambda
		sinSigma = math.Sqrt(t1*t1 + t2*t2)
		if sinSigma == 0 {
			return 0
		}
		cosSigma = sinU1*sinU2 + cosU1*cosU2*cosLambda
		sigma = math.Atan2(sinSigma, cosSigma)
		sinAlpha := cosU1 * cosU2 * sinLambda / sinSigma
		cos2Alpha = 1 - sinAlpha*sinAlpha
		cos2SigmaM = 0
		if cos2Alpha != 0 {
			cos2SigmaM = cosSigma - 2*sinU1*sinU2/cos2Alpha
		}
		c := wgs84F / 16 * cos2Alpha * (4 + wgs84F*(4-3*cos2Alpha))
		prev := lambda
		lambda = l + (1-c)*wgs84F*sinAlpha*(sigma+c*sinSigma*(cos2SigmaM+c*cosSigma*(-1+2*cos2SigmaM*cos2SigmaM)))
		if math.Abs(lambda-prev) < 1e-12 {
			u2sq := cos2Alpha * (wgs84A*wgs84A - wgs84B*wgs84B) / (wgs84B * wgs84B)
			bigA := 1 + u2sq/16384*(4096+u2sq*(-768+u2sq*(320-175*u2sq)))
			bigB := u2sq / 1024 * (256 + u2sq*(-128+u2sq*(74-47*u2sq)))
			deltaSigma := bigB * sinSigma * (cos2SigmaM + bigB/4*(cosSigma*(-1+2*cos2SigmaM*cos2SigmaM)-
				bigB/6*cos2SigmaM*(-3+4*sinSigma*sinSigma)*(-3+4*cos2SigmaM*cos2SigmaM)))
			return wgs84B * bigA * (sigma - deltaSigma)
		}
	}
	return haversineM(a, b)
}

func haversineM(a, b domain.LatLon) float64 {
	const r = 6371008.8
	dLat := (b.Lat - a.Lat) * deg
	dLon := (b.Lon - a.Lon) * deg
	h := math.Sin(dLat/2)*math.Sin(dLat/2) + math.Cos(a.Lat*deg)*math.Cos(b.Lat*deg)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * r * math.Asin(math.Min(1, math.Sqrt(h)))
}
