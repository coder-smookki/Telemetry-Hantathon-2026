// Package mlquality - модель A качества GPS-точек на Go для будущего
// теневого режима: причинные признаки fA-v1 (точный перенос
// experiments/ml/gpsqa/features.py) и оценщик деревьев CatBoost из
// JSON-файла модели без cgo.
//
// Пакет пока не подключён ни к одной команде: ядро, API и рабочий процесс
// приёма его не вызывают, оценки модели в вердикты и карточки рейсов не
// попадают; совпадение с моделью Python проверяют только тесты пакета. Он
// даёт только рекомендательную оценку: не изменяет наблюдения, признаки
// качества, UsableForGeometry, критерии и вердикты и не импортируется
// пакетами engine, policy и routecontrol. Оценка строится в
// двух раздельных режимах: live (Scorer.Live, Stream) использует только
// наблюдения с временем измерения и временем приёма не позже момента
// решения; retrospective (Scorer.Retrospective) использует всю историю,
// включая досланные позже точки, оставаясь причинным по времени измерения.
// Метрики двух режимов считаются отдельно.
package mlquality

import (
	"errors"
	"math"
	"sort"
)

// FeatureVersion - версия набора признаков; совпадает с FEATURE_VERSION в
// gpsqa и с полем feature_version манифеста модели.
const FeatureVersion = "fA-v1"

// NumFeatures - число признаков модели A.
const NumFeatures = 37

// FeatureNames - имена признаков в порядке столбцов строки Row (как
// FEATURE_NAMES в gpsqa).
var FeatureNames = [NumFeatures]string{
	"dt_s", "dt_acc_s", "d_prev_m", "d_acc_m", "v_prev_mps", "v_acc_mps", "r1_reject",
	"accel_mps2", "heading_change_deg", "spd_meas_mps", "spd_invalid", "log_speed_ratio",
	"course_diff_deg", "d_route_m", "d_route_rate_mps", "route_heading_diff_deg",
	"course_route_diff_deg", "exc_age_s", "exc_max_rate_mps", "exc_max_course_route_deg",
	"jump_ratio",
	"n_60", "v_mean_60", "v_max_60", "hampel_60", "v_excess_60", "d_route_mean_60", "d_route_slope_60", "rej_60",
	"n_180", "v_mean_180", "v_max_180", "hampel_180", "v_excess_180", "d_route_mean_180", "d_route_slope_180", "rej_180",
}

// Константы правил признаков fA-v1 (значения gpsqa/features.py).
const (
	noiseFloorM    = 30.0
	reanchorAfterS = 180.0
	excursionM     = 50.0
	movedMinM      = 5.0
	bearingMinM    = 1.0
	jumpWindowS    = 180.0
	jumpOffsetM    = 5.0
	hampelScale    = 1.4826
	hampelFloor    = 0.5
)

// windowsS - окна скользящих статистик по прошлому, секунды.
var windowsS = [2]float64{60, 180}

// maxPlausibleMps - порог правила R1, м/с (150 км/ч).
var maxPlausibleMps = kmhToMps(150)

// invalidSpeedMps - порог недостоверной измеренной скорости, м/с (160 км/ч).
var invalidSpeedMps = kmhToMps(160)

// ErrNotIncreasing возвращается Features, если время измерения точек не
// возрастает строго.
var ErrNotIncreasing = errors.New("mlquality: event time must be strictly increasing")

// ErrShortRoute возвращается NewRoute, если у линии меньше двух различных вершин.
var ErrShortRoute = errors.New("mlquality: route needs at least two distinct vertices")

// Row - признаки одной точки в порядке FeatureNames, float32 как в
// матрице признаков gpsqa; отсутствующее значение - NaN.
type Row [NumFeatures]float32

// Point - точка трека в локальной метрической проекции: T - время
// измерения (секунды от произвольного общего начала), X и Y - метры на
// восток и север, Speed - измеренная скорость (м/с, NaN при отсутствии),
// Course - курс (градусы от севера по часовой стрелке, NaN при отсутствии).
type Point struct {
	T      float64
	X      float64
	Y      float64
	Speed  float64
	Course float64
}

// Route - плановая линия в локальных метрах для расстояния точки до
// ближайшего сегмента и направления этого сегмента.
type Route struct {
	ax, ay, sx, sy, l2, heading []float64
}

// NewRoute строит линию по вершинам xy (метры). Как Polyline в gpsqa,
// удаляет вершину, совпадающую с предыдущей исходной вершиной с точностью
// 1e-9 м. Возвращает ErrShortRoute, если остаётся меньше двух вершин.
func NewRoute(xy [][2]float64) (*Route, error) {
	kept := make([][2]float64, 0, len(xy))
	for i, p := range xy {
		if i > 0 && !(hypot(p[0]-xy[i-1][0], p[1]-xy[i-1][1]) > 1e-9) {
			continue
		}
		kept = append(kept, p)
	}
	if len(kept) < 2 {
		return nil, ErrShortRoute
	}
	n := len(kept) - 1
	r := &Route{
		ax: make([]float64, n), ay: make([]float64, n),
		sx: make([]float64, n), sy: make([]float64, n),
		l2: make([]float64, n), heading: make([]float64, n),
	}
	for j := 0; j < n; j++ {
		sx := kept[j+1][0] - kept[j][0]
		sy := kept[j+1][1] - kept[j][1]
		segLen := hypot(sx, sy)
		r.ax[j], r.ay[j] = kept[j][0], kept[j][1]
		r.sx[j], r.sy[j] = sx, sy
		r.l2[j] = float64(segLen * segLen)
		r.heading[j] = degrees(sy, sx)
	}
	return r, nil
}

// Distance возвращает расстояние (метры) от точки (x, y) до ближайшего
// сегмента линии и направление этого сегмента (градусы от востока против
// часовой стрелки) с той же последовательностью округлений, что
// Polyline.distance в gpsqa; при равных расстояниях берётся первый сегмент.
func (r *Route) Distance(x, y float64) (float64, float64) {
	best := 0
	bestD2 := math.Inf(1)
	for j := range r.ax {
		rx := x - r.ax[j]
		ry := y - r.ay[j]
		dot := float64(rx*r.sx[j]) + float64(ry*r.sy[j])
		t := dot / r.l2[j]
		if t > 1 {
			t = 1
		} else if !(t > 0) {
			t = 0
		}
		dx := rx - float64(t*r.sx[j])
		dy := ry - float64(t*r.sy[j])
		d2 := float64(dx*dx) + float64(dy*dy)
		if j == 0 || d2 < bestD2 {
			best, bestD2 = j, d2
		}
	}
	return math.Sqrt(bestD2), r.heading[best]
}

// seqPoint - точка последовательности с промежуточными величинами
// features.py: собственные (по линии) и зависящие от предыдущих точек.
type seqPoint struct {
	p             Point
	ref           int
	dRoute        float64
	routeHeading  float64
	dt            float64
	dPrev         float64
	vPrev         float64
	accel         float64
	bearing       float64
	headingChange float64
	anchor        int
	dAcc          float64
	dtAcc         float64
	vAcc          float64
	reject        bool
	anchorAfter   int
	runStartAfter float64
	spdInvalid    float64
	spdClean      float64
	logRatio      float64
	courseDiff    float64
	routeHdgDiff  float64
	dRouteRate    float64
	courseRoute   float64
	folded        float64
	excStart      float64
	excRate       float64
	excCourse     float64
	excAge        float64
}

// sequence - упорядоченная по времени измерения последовательность точек
// одного рейса с величинами признаков. Вставка точки в середину требует
// пересчёта зависимых величин с места вставки (recomputeFrom); строка
// признаков точки зависит только от точек до неё включительно.
type sequence struct {
	route   *Route
	pts     []seqPoint
	scratch []float64
}

// find возвращает индекс первой точки с временем не меньше t.
func (s *sequence) find(t float64) int {
	return sort.Search(len(s.pts), func(i int) bool { return s.pts[i].p.T >= t })
}

// insert вставляет точку p с внешним номером ref по времени измерения и
// считает её величины по линии. Возвращает индекс вставки и false, если
// точка с тем же временем уже есть (точка не вставляется).
func (s *sequence) insert(p Point, ref int) (int, bool) {
	i := s.find(p.T)
	if i < len(s.pts) && s.pts[i].p.T == p.T {
		return i, false
	}
	sp := seqPoint{p: p, ref: ref}
	sp.dRoute, sp.routeHeading = s.route.Distance(p.X, p.Y)
	s.pts = append(s.pts, seqPoint{})
	copy(s.pts[i+1:], s.pts[i:])
	s.pts[i] = sp
	return i, true
}

// recomputeFrom пересчитывает величины, зависящие от предыдущих точек, для
// точек с индекса k до конца: шаг, смещение, скорость, ускорение, курс
// смещения, цепочку R1, производные от опоры и память выхода с линии.
func (s *sequence) recomputeFrom(k int) {
	for i := k; i < len(s.pts); i++ {
		s.computeStep(i)
		s.computeChain(i)
		s.computeDerived(i)
		s.computeExcursion(i)
	}
}

// computeStep считает dt, d_prev, v_prev, accel, bearing и heading_change.
func (s *sequence) computeStep(i int) {
	c := &s.pts[i]
	nan := math.NaN()
	c.dt, c.dPrev, c.vPrev, c.accel, c.bearing, c.headingChange = nan, nan, nan, nan, nan, nan
	if i == 0 {
		return
	}
	prev := &s.pts[i-1]
	c.dt = c.p.T - prev.p.T
	dx := c.p.X - prev.p.X
	dy := c.p.Y - prev.p.Y
	c.dPrev = hypot(dx, dy)
	c.vPrev = c.dPrev / c.dt
	if c.dPrev >= bearingMinM {
		c.bearing = degrees(dy, dx)
	}
	if i >= 2 {
		c.accel = (c.vPrev - prev.vPrev) / c.dt
		c.headingChange = wrapDeg(c.bearing - prev.bearing)
	}
}

// computeChain выполняет шаг онлайн-цепочки R1 (accepted_chain).
func (s *sequence) computeChain(i int) {
	c := &s.pts[i]
	nan := math.NaN()
	c.anchor, c.dAcc, c.dtAcc, c.vAcc, c.reject = -1, nan, nan, nan, false
	if i == 0 {
		c.anchorAfter, c.runStartAfter = 0, nan
		return
	}
	prev := &s.pts[i-1]
	a := prev.anchorAfter
	runStart := prev.runStartAfter
	ap := &s.pts[a]
	d := hypot(c.p.X-ap.p.X, c.p.Y-ap.p.Y)
	dt := c.p.T - ap.p.T
	v := math.Inf(1)
	if dt > 0 {
		v = d / dt
	}
	c.anchor, c.dAcc, c.dtAcc, c.vAcc = a, d, dt, v
	ok := d <= noiseFloorM || v <= maxPlausibleMps
	if !ok && prev.reject && c.p.T-runStart >= reanchorAfterS {
		d2 := hypot(c.p.X-prev.p.X, c.p.Y-prev.p.Y)
		dt2 := c.p.T - prev.p.T
		ok = d2 <= noiseFloorM || (dt2 > 0 && d2/dt2 <= maxPlausibleMps)
	}
	if ok {
		c.anchorAfter, c.runStartAfter = i, nan
		return
	}
	c.reject = true
	c.anchorAfter = a
	c.runStartAfter = runStart
	if math.IsNaN(runStart) {
		c.runStartAfter = c.p.T
	}
}

// computeDerived считает признаки от опоры цепочки и от измеренных
// скорости и курса.
func (s *sequence) computeDerived(i int) {
	c := &s.pts[i]
	nan := math.NaN()
	hasAnchor := c.anchor >= 0
	safe := 0
	if hasAnchor {
		safe = c.anchor
	}
	ap := &s.pts[safe]
	c.spdInvalid, c.spdClean = 0, c.p.Speed
	if c.p.Speed > invalidSpeedMps {
		c.spdInvalid, c.spdClean = 1, nan
	}
	c.logRatio = math.Log((c.vAcc + 1.0) / (c.spdClean + 1.0))
	bearingAcc := degrees(c.p.Y-ap.p.Y, c.p.X-ap.p.X)
	moved := hasAnchor && c.dAcc >= movedMinM
	c.courseDiff, c.routeHdgDiff, c.dRouteRate = nan, nan, nan
	if moved {
		c.courseDiff = wrapDeg(mathToCompass(bearingAcc) - c.p.Course)
		c.routeHdgDiff = wrapDeg(bearingAcc - c.routeHeading)
	}
	if hasAnchor {
		c.dRouteRate = (c.dRoute - ap.dRoute) / c.dtAcc
	}
	c.courseRoute = nan
	if !math.IsNaN(c.spdClean) && !math.IsInf(c.spdClean, 0) && c.spdClean >= 1.0 {
		c.courseRoute = wrapDeg(mathToCompass(c.routeHeading) - c.p.Course)
	}
	c.folded = minNaN(c.courseRoute, 180.0-c.courseRoute)
}

// computeExcursion выполняет шаг памяти выхода с линии дальше excursionM.
func (s *sequence) computeExcursion(i int) {
	c := &s.pts[i]
	start, maxRate, maxCourse := math.NaN(), 0.0, 0.0
	if i > 0 {
		prev := &s.pts[i-1]
		start, maxRate, maxCourse = prev.excStart, prev.excRate, prev.excCourse
	}
	if c.dRoute <= excursionM {
		c.excStart, c.excRate, c.excCourse, c.excAge = math.NaN(), 0, 0, 0
		return
	}
	if math.IsNaN(start) {
		start = c.p.T
	}
	if i > 0 && c.dt > 0 {
		if v := (c.dRoute - s.pts[i-1].dRoute) / c.dt; v > maxRate {
			maxRate = v
		}
	}
	if !math.IsNaN(c.folded) && c.folded > maxCourse {
		maxCourse = c.folded
	}
	c.excStart, c.excRate, c.excCourse = start, maxRate, maxCourse
	c.excAge = c.p.T - start
}

// row собирает строку признаков точки i: величины точки, отношение скачка
// и скользящие статистики по окнам windowsS.
func (s *sequence) row(i int) Row {
	c := &s.pts[i]
	nan := math.NaN()
	reject := 0.0
	if c.reject {
		reject = 1
	}
	vals := [NumFeatures]float64{
		c.dt, c.dtAcc, c.dPrev, c.dAcc, c.vPrev, c.vAcc, reject, c.accel, c.headingChange,
		c.p.Speed, c.spdInvalid, c.logRatio, c.courseDiff, c.dRoute, c.dRouteRate, c.routeHdgDiff,
		c.courseRoute, c.excAge, c.excRate, c.excCourse, s.jump(i),
	}
	for w, win := range windowsS {
		base := 21 + 8*w
		lo := s.find(c.p.T - win)
		vals[base] = float64(i - lo)
		for k := 1; k < 7; k++ {
			vals[base+k] = nan
		}
		vals[base+7] = 0
		if i == 0 || lo >= i {
			continue
		}
		s.windowStats(i, lo, vals[base:base+8])
	}
	var out Row
	for k, v := range vals {
		out[k] = float32(v)
	}
	return out
}

// jump - отношение смещения от предыдущей точки к медиане смещений за
// прошлые jumpWindowS секунд плюс jumpOffsetM; NaN без прошлых смещений.
func (s *sequence) jump(i int) float64 {
	if i == 0 {
		return math.NaN()
	}
	lo := s.find(s.pts[i].p.T - jumpWindowS)
	if lo < 1 {
		lo = 1
	}
	if lo >= i {
		return math.NaN()
	}
	buf := s.scratch[:0]
	for j := lo; j < i; j++ {
		buf = append(buf, s.pts[j].dPrev)
	}
	s.scratch = buf
	return s.pts[i].dPrev / (medianInPlace(buf) + jumpOffsetM)
}

// windowStats заполняет out (n, v_mean, v_max, hampel, v_excess,
// d_route_mean, d_route_slope, rej) по точкам [lo, i).
func (s *sequence) windowStats(i, lo int, out []float64) {
	c := &s.pts[i]
	buf := s.scratch[:0]
	for j := lo; j < i; j++ {
		if v := s.pts[j].vAcc; !math.IsNaN(v) && !math.IsInf(v, 0) {
			buf = append(buf, v)
		}
	}
	if len(buf) > 0 {
		out[1] = mean(buf)
		vmax := buf[0]
		for _, v := range buf[1:] {
			if v > vmax {
				vmax = v
			}
		}
		out[2] = vmax
		med := medianInPlace(buf)
		for k, v := range buf {
			buf[k] = math.Abs(v - med)
		}
		mad := medianInPlace(buf)
		if !math.IsNaN(c.vAcc) && !math.IsInf(c.vAcc, 0) {
			out[4] = c.vAcc - med
			out[3] = math.Abs(out[4]) / (float64(hampelScale*mad) + hampelFloor)
		}
	}
	buf = buf[:0]
	rej := 0.0
	for j := lo; j < i; j++ {
		buf = append(buf, s.pts[j].dRoute)
		if s.pts[j].reject {
			rej++
		}
	}
	s.scratch = buf
	out[5] = mean(buf)
	out[6] = (c.dRoute - s.pts[lo].dRoute) / (c.p.T - s.pts[lo].p.T)
	out[7] = rej
}

// Features считает строки признаков точек одного рейса в порядке времени
// измерения, как trip_features в gpsqa: строка точки i зависит только от
// точек 0..i и плановой линии. Время приёма в признаках не участвует;
// отбор точек по времени приёма выполняют режимы Scorer. Возвращает
// ErrNotIncreasing, если время измерения не возрастает строго.
func Features(pts []Point, route *Route) ([]Row, error) {
	for i := 1; i < len(pts); i++ {
		if !(pts[i].T > pts[i-1].T) {
			return nil, ErrNotIncreasing
		}
	}
	s := sequence{route: route, pts: make([]seqPoint, 0, len(pts))}
	for i, p := range pts {
		s.insert(p, i)
	}
	s.recomputeFrom(0)
	rows := make([]Row, len(pts))
	for i := range rows {
		rows[i] = s.row(i)
	}
	return rows, nil
}
