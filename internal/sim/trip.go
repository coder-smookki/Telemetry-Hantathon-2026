package sim

import (
	"fmt"
	"math"
	"sort"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// Состояния ТС в истинной траектории.
const (
	StateLayover   = "LAYOVER"
	StateDriving   = "DRIVING"
	StateDwell     = "DWELL"
	StateBreakdown = "BREAKDOWN"
)

// lateralSpeedMps - скорость бокового смещения при сходе, м/с; задаёт
// длительность съезда с трассы и возврата.
const lateralSpeedMps = 3.0

// mergeStopM - расстояние в метрах, в пределах которого вынужденная
// остановка совмещается с плановой остановкой.
const mergeStopM = 3.0

// lateralBaseM - половина базы в метрах, по которой определяется
// направление бокового смещения: сглаженная нормаль поворачивает плавно на
// углах трассы, поэтому смещённая траектория не пересекает трассу на
// поворотах до 90 градусов при смещении до 300 м.
const lateralBaseM = 300.0

// lateral - внедрённый боковой сход: начало и длительность (с от
// отправления), смещение (м), длительность съезда и возврата (с), сторона
// (+1 влево, -1 вправо) и индекс события сценария.
type lateral struct {
	inj                     int
	atS, durS, distM, rampS float64
	side                    float64
}

// offset возвращает боковое смещение в метрах в момент rel секунд от
// отправления: трапеция с линейным съездом и возвратом.
func (l lateral) offset(rel float64) float64 {
	tau := rel - l.atS
	switch {
	case tau <= 0 || tau >= l.durS:
		return 0
	case tau < l.rampS:
		return l.distM * tau / l.rampS
	case tau > l.durS-l.rampS:
		return l.distM * (l.durS - tau) / l.rampS
	}
	return l.distM
}

// minChordM - наименьшая длина хорды срезки в метрах; более короткая хорда
// (трасса возвращается почти в ту же точку) срезку не создаёт.
const minChordM = 1.0

// shortcut - внедрённая срезка: участок трассы [fromM, toM] заменён хордой
// длиной chordM между точками (ax, ay) и (bx, by) в метрах проекции трассы;
// pathFrom - положение начала хорды вдоль фактического пути ТС (м);
// skipped - пропущенные вхождения остановок.
type shortcut struct {
	inj            int
	fromM, toM     float64
	chordM         float64
	pathFrom       float64
	ax, ay, bx, by float64
	skipped        []int
}

// savedM возвращает сокращение пути срезкой в метрах.
func (sh shortcut) savedM() float64 { return sh.toM - sh.fromM - sh.chordM }

// tripPlan - фактическое выполнение одного рейса ТС.
type tripPlan struct {
	index     int
	trip      domain.TripInstance
	pattern   domain.RoutePattern
	line      *geo.Polyline
	departure time.Time
	delayS    int
	prof      profile
	occAlong  []float64
	laterals  []lateral
	shortcuts []shortcut
	notes     []string
}

// appliesTo сообщает, относится ли событие сценария к рейсу tripID.
func (in Injection) appliesTo(tripID string) bool { return in.TripID == "" || in.TripID == tripID }

// toPath переводит положение s вдоль трассы (м) в положение вдоль
// фактического пути ТС: после срезки путь короче трассы на её сокращение,
// внутри срезанного участка положение пропорционально переносится на хорду.
func (tp *tripPlan) toPath(s float64) float64 {
	u := s
	for _, sh := range tp.shortcuts {
		switch {
		case s >= sh.toM:
			u -= sh.savedM()
		case s > sh.fromM:
			return sh.pathFrom + (s-sh.fromM)*sh.chordM/(sh.toM-sh.fromM)
		}
	}
	return u
}

// fromPath переводит положение u вдоль фактического пути ТС (м) в
// положение вдоль трассы и возвращает индекс срезки, на хорде которой
// находится ТС (-1 - ТС на трассе). На хорде положение вдоль трассы
// пропорционально пройденной доле хорды.
func (tp *tripPlan) fromPath(u float64) (float64, int) {
	shift := 0.0
	for k, sh := range tp.shortcuts {
		if u < sh.pathFrom {
			break
		}
		if u <= sh.pathFrom+sh.chordM {
			return sh.fromM + (u-sh.pathFrom)*(sh.toM-sh.fromM)/sh.chordM, k
		}
		shift += sh.savedM()
	}
	return u + shift, -1
}

// planTrip строит выполнение рейса trip по варианту pat: задержку
// отправления (не раньше earliest), времена стоянок, крейсерские скорости
// перегонов, случайные замедления, вынужденные остановки, срезки и боковые
// сходы из событий сценария. Профиль скорости строится вдоль фактического
// пути: срезка заменяет участок трассы хордой, по которой ТС едет с
// крейсерской скоростью перегона начала срезки без замедлений, поэтому
// срезка сокращает путь и время рейса. Случайные величины берутся из
// потока r в фиксированном порядке, поэтому выполнение воспроизводимо.
func planTrip(sc *Scenario, r *rng, index int, trip domain.TripInstance, pat domain.RoutePattern, line *geo.Polyline, earliest time.Time) *tripPlan {
	ph := sc.Physics
	tp := &tripPlan{index: index, trip: trip, pattern: pat, line: line}
	tp.delayS = r.intRange(sc.StartDelay.MinS, sc.StartDelay.MaxS)
	for _, in := range sc.Injections {
		if in.Type == InjectStartDelay && in.appliesTo(trip.TripID) {
			tp.delayS = in.DelayS
		}
	}
	tp.departure = trip.PlannedStart.UTC().Truncate(time.Second).Add(time.Duration(tp.delayS) * time.Second)
	if tp.departure.Before(earliest) {
		tp.notes = append(tp.notes, fmt.Sprintf("departure postponed by previous trip: %s", earliest.Format(time.RFC3339)))
		tp.departure = earliest
	}
	length := line.Length()
	prev := 0.0
	for _, st := range pat.Stops {
		along := prev
		if st.DistAlongM != nil {
			along = math.Min(math.Max(*st.DistAlongM, 0), length)
		} else if loc, ok := line.LocateWithin(st.Pos, prev, length); ok {
			along = loc.AlongM
		}
		tp.occAlong = append(tp.occAlong, along)
		prev = along
	}
	var base []stopPoint
	bounds := []float64{0}
	for i, along := range tp.occAlong {
		dwell := float64(r.intRange(ph.DwellMinS, ph.DwellMaxS))
		if along > 1 && along < length-1 {
			base = append(base, stopPoint{alongM: along, routeM: along, dwellS: dwell, occ: i, inj: -1})
			bounds = append(bounds, along)
		}
	}
	bounds = append(bounds, length)
	cruise := make([]float64, len(bounds))
	for i := range cruise {
		cruise[i] = math.Min(r.uniform(ph.CruiseMinKmh, ph.CruiseMaxKmh), ph.LimitKmh) / 3.6
	}
	type zone struct{ from, to float64 }
	var slow []zone
	for i := 0; i < ph.SlowdownsPerTrip; i++ {
		from := r.uniform(0, math.Max(length-ph.SlowdownLenM, 0))
		slow = append(slow, zone{from, from + ph.SlowdownLenM})
	}
	cruiseAt := func(s float64) float64 {
		k := sort.SearchFloat64s(bounds, s)
		if k > 0 {
			k--
		}
		return math.Min(cruise[k], ph.LimitKmh/3.6)
	}
	limit := func(s float64) float64 {
		v := cruiseAt(s)
		for _, z := range slow {
			if s >= z.from && s <= z.to {
				v = math.Min(v, ph.SlowdownKmh/3.6)
			}
		}
		return v
	}
	first := buildProfile(base, length, limit, ph)
	proj := line.Projection()
	var forced []stopPoint
	for j, in := range sc.Injections {
		if !in.appliesTo(trip.TripID) {
			continue
		}
		at := float64(in.AtS)
		switch in.Type {
		case InjectLateral:
			side := float64(in.Side)
			if side == 0 {
				side = 1
				if r.chance(0.5) {
					side = -1
				}
			}
			dur := float64(in.DurationS)
			ramp := math.Min(math.Max(in.DistanceM/lateralSpeedMps, 5), dur/3)
			tp.laterals = append(tp.laterals, lateral{inj: j, atS: at, durS: dur, distM: in.DistanceM, rampS: ramp, side: side})
		case InjectShortcut:
			from, _, _ := first.state(at)
			to := math.Min(from+in.LengthM, length-1)
			if to-from < 10 {
				tp.notes = append(tp.notes, fmt.Sprintf("injection %d: shortcut skipped, no route left", j))
				continue
			}
			overlap := false
			for _, o := range tp.shortcuts {
				overlap = overlap || (from < o.toM && to > o.fromM)
			}
			ax, ay := proj.Forward(line.PointAt(from))
			bx, by := proj.Forward(line.PointAt(to))
			chord := math.Hypot(bx-ax, by-ay)
			if overlap || chord < minChordM {
				tp.notes = append(tp.notes, fmt.Sprintf("injection %d: shortcut skipped, overlaps another shortcut or degenerate chord", j))
				continue
			}
			sh := shortcut{inj: j, fromM: from, toM: to, chordM: chord, ax: ax, ay: ay, bx: bx, by: by}
			for _, p := range base {
				if p.alongM > from && p.alongM < to {
					sh.skipped = append(sh.skipped, p.occ)
				}
			}
			tp.shortcuts = append(tp.shortcuts, sh)
		case InjectLongDwell, InjectBreakdown:
			s, _, _ := first.state(at)
			if s >= length-minLegM {
				tp.notes = append(tp.notes, fmt.Sprintf("injection %d: forced stop after arrival ignored", j))
				continue
			}
			dwell := float64(in.DurationS)
			if in.Type == InjectBreakdown {
				dwell = math.Inf(1)
			}
			forced = append(forced, stopPoint{alongM: s, routeM: s, dwellS: dwell, occ: -1, inj: j})
		}
	}
	sort.SliceStable(tp.shortcuts, func(a, b int) bool { return tp.shortcuts[a].fromM < tp.shortcuts[b].fromM })
	saved := 0.0
	for k := range tp.shortcuts {
		tp.shortcuts[k].pathFrom = tp.shortcuts[k].fromM - saved
		saved += tp.shortcuts[k].savedM()
	}
	var points []stopPoint
	for _, p := range base {
		skip := false
		for _, sh := range tp.shortcuts {
			if p.alongM > sh.fromM && p.alongM < sh.toM {
				skip = true
			}
		}
		if !skip {
			points = append(points, p)
		}
	}
	for _, f := range forced {
		merged := false
		for i := range points {
			if math.Abs(points[i].alongM-f.alongM) < mergeStopM {
				points[i].dwellS = math.Max(points[i].dwellS, f.dwellS)
				points[i].inj = f.inj
				merged = true
				break
			}
		}
		if !merged {
			points = append(points, f)
		}
	}
	sort.SliceStable(points, func(i, j int) bool { return points[i].alongM < points[j].alongM })
	for i := range points {
		points[i].alongM = tp.toPath(points[i].routeM)
	}
	limitPath := func(u float64) float64 {
		s, k := tp.fromPath(u)
		if k >= 0 {
			return cruiseAt(tp.shortcuts[k].fromM)
		}
		return limit(s)
	}
	tp.prof = buildProfile(points, length-saved, limitPath, ph)
	return tp
}

// arrival возвращает момент прибытия на конечную или начала поломки.
func (tp *tripPlan) arrival() time.Time {
	return tp.departure.Add(time.Duration(tp.prof.total * float64(time.Second)))
}

// frame возвращает метрические координаты точки трассы на расстоянии s
// метров от начала и единичный вектор направления движения в проекции трассы.
func (tp *tripPlan) frame(s float64) (x, y, hx, hy float64) {
	proj := tp.line.Projection()
	length := tp.line.Length()
	x, y = proj.Forward(tp.line.PointAt(s))
	ax, ay := proj.Forward(tp.line.PointAt(math.Max(s-2, 0)))
	bx, by := proj.Forward(tp.line.PointAt(math.Min(s+2, length)))
	hx, hy = unit(bx-ax, by-ay)
	return x, y, hx, hy
}

// unit нормирует вектор (dx, dy); нулевой вектор заменяется направлением на север.
func unit(dx, dy float64) (float64, float64) {
	n := math.Hypot(dx, dy)
	if n == 0 {
		return 0, 1
	}
	return dx / n, dy / n
}

// bearing возвращает курс в градусах [0, 360) от севера по часовой стрелке
// для направления (hx, hy) в метрической проекции.
func bearing(hx, hy float64) float64 {
	c := math.Atan2(hx, hy) * 180 / math.Pi
	if c < 0 {
		c += 360
	}
	return c
}

// sampleAt возвращает истинное состояние ТС в момент rel секунд от
// отправления рейса (0 <= rel): координату, скорость (км/ч), курс (градусы),
// положение вдоль трассы (м), расстояние до трассы (м) и состояние. Боковой
// сход смещает точку по сглаженной нормали к трассе; на хорде срезки ТС
// движется по прямой со скоростью профиля, а положение вдоль трассы
// пропорционально пройденной доле хорды.
func (tp *tripPlan) sampleAt(rel float64) (pos domain.LatLon, speedKmh, course, along, dist float64, state string) {
	u, v, stop := tp.prof.state(rel)
	s, k := tp.fromPath(u)
	x, y, hx, hy := tp.frame(s)
	off := false
	if k >= 0 {
		sh := tp.shortcuts[k]
		f := (u - sh.pathFrom) / sh.chordM
		x, y = sh.ax+f*(sh.bx-sh.ax), sh.ay+f*(sh.by-sh.ay)
		hx, hy = unit(sh.bx-sh.ax, sh.by-sh.ay)
		off = true
	}
	lat := 0.0
	for _, l := range tp.laterals {
		lat += l.side * l.offset(rel)
	}
	if lat != 0 {
		proj, length := tp.line.Projection(), tp.line.Length()
		ax, ay := proj.Forward(tp.line.PointAt(math.Max(s-lateralBaseM, 0)))
		bx, by := proj.Forward(tp.line.PointAt(math.Min(s+lateralBaseM, length)))
		nx, ny := unit(bx-ax, by-ay)
		x, y = x-ny*lat, y+nx*lat
		off = true
	}
	pos = tp.line.Projection().Inverse(x, y)
	if off {
		dist = tp.line.Locate(pos).DistanceM
	}
	state = StateDriving
	switch {
	case stop >= 0 && math.IsInf(tp.prof.stops[stop].dwellS, 1):
		state = StateBreakdown
	case stop >= 0 || v == 0:
		state = StateDwell
	}
	return pos, v * 3.6, bearing(hx, hy), s, dist, state
}
