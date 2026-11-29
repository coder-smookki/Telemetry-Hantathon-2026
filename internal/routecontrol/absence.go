package routecontrol

import (
	"math"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// Сопоставление остановок v2 (бэклог 15). passMarginM - запас к радиусу
// остановки, в пределах которого привязка точки вдоль трассы считается
// проходом этого вхождения, а не другого прохода линии мимо той же
// остановки (route-10, stops-08). chordNoiseM - запас на шум положения двух
// соседних точек: прямая между ними ближе радиуса плюс запас - ТС могло
// пройти радиус между точками (stops-06).
const (
	passMarginM = 100.0
	chordNoiseM = 20.0
)

// stopMatcher - доказательства сопоставления остановок одного рейса: точки,
// оставленные контролем трассы, до конца рейса endAt (в порядке времени),
// их привязка вдоль трассы по событию, альтернативные точки окна для
// проверки «могла быть в радиусе», положения вхождений на линии по порядку
// следования и признак нескольких проходов линии мимо вхождения.
type stopMatcher struct {
	in     StopInput
	radius float64
	thr    float64
	gapS   float64
	vmax   float64
	endAt  time.Time
	pts    []domain.Observation
	alts   []domain.Observation
	bind   map[string]PointDistance
	trace  *TraceResult
	alongs []float64
	multi  []bool
	proj   geo.LocalProjection
}

// newStopMatcher готовит доказательства: те же признаки качества и фильтры,
// что у контроля трассы (prepareWindow, зоны помех, точность, грубые
// ошибки), исключение точек, которые контроль трассы не оставил
// доказательством, и конец рейса - точка прибытия и следующие за ней точки
// первого пребывания в радиусе конечной остановки.
func newStopMatcher(in StopInput) *stopMatcher {
	pol := in.Policy
	m := &stopMatcher{in: in, radius: pol.StopRadiusM + distEpsM, thr: pol.TraceThresholdM, gapS: float64(pol.ObservationGapS), endAt: in.WindowEnd, trace: in.Trace, bind: map[string]PointDistance{}}
	m.vmax = pol.VehicleMaxKmh / 3.6
	if m.vmax <= 0 {
		m.vmax = defaultVehicleMaxKmh / 3.6
	}
	if m.trace == nil && in.Line != nil {
		t := DetectTrace(TraceInput{TripID: "stops", Line: in.Line, Obs: in.Obs, Policy: pol, WindowStart: in.WindowStart, WindowEnd: in.WindowEnd, Finished: in.Finished, Zones: in.Zones})
		m.trace = &t
	}
	traceEnd := in.WindowEnd
	if m.trace != nil {
		for _, d := range m.trace.Distances {
			m.bind[d.EventID] = d
		}
		if m.trace.Arrived && !m.trace.EndAt.IsZero() {
			traceEnd = m.trace.EndAt
		}
	}
	filter := newEvidenceFilter(pol, in.Zones)
	prepared := preparedWindow{}
	if m.trace != nil {
		prepared = m.trace.prepared
	}
	if prepared.obs == nil {
		prepared = prepareWindow(in.Obs, in.WindowStart, in.WindowEnd, in.Line, pol, filter, defaultGrossErrorM)
	}
	var pts []domain.Observation
	for i, o := range prepared.obs {
		if !o.UsableForGeometry() || filter.zoneReason(o) != "" || filter.imprecise(o) {
			continue
		}
		if len(prepared.locs) > 0 && prepared.locs[i].DistanceM > defaultGrossErrorM {
			continue
		}
		if o.AlternativePosition() {
			m.alts = append(m.alts, o)
		}
		if _, ok := m.bind[o.EventID]; m.trace != nil && !ok && !o.EventTime.After(traceEnd) {
			continue
		}
		pts = append(pts, o)
	}
	m.endAt = m.tripEnd(pts, traceEnd)
	for _, o := range pts {
		if !o.EventTime.After(m.endAt) {
			m.pts = append(m.pts, o)
		}
	}
	m.alongs, m.multi = stopAlongs(in.Line, in.Stops, pol.StopRadiusM)
	switch {
	case in.Line != nil:
		m.proj = in.Line.Projection()
	case len(in.Stops) > 0:
		m.proj = geo.NewLocalProjection(in.Stops[0].Pos)
	}
	return m
}

// tripEnd возвращает конец рейса для сопоставления: без прибытия - конец
// окна; при прибытии - точка прибытия traceEnd и следующие за ней подряд (без
// разрыва наблюдений) точки в радиусе конечной остановки: первое пребывание
// у конечной ещё принадлежит рейсу, а поездка после него - нет (stops-09).
func (m *stopMatcher) tripEnd(pts []domain.Observation, traceEnd time.Time) time.Time {
	if m.trace == nil || !m.trace.Arrived || len(m.in.Stops) == 0 {
		return m.in.WindowEnd
	}
	end := traceEnd
	last := m.in.Stops[len(m.in.Stops)-1]
	for _, o := range pts {
		if !o.EventTime.After(end) {
			continue
		}
		if o.EventTime.Sub(end).Seconds() > m.gapS || geo.DistanceM(*o.Pos, last.Pos)+accuracyMargin(o) > m.radius {
			break
		}
		end = o.EventTime
	}
	return end
}

// inside сообщает, засчитывается ли точка i вхождению k: весь круг
// погрешности в радиусе и, если линия проходит мимо остановки несколько
// раз, привязка точки вдоль трассы - этот проход. Возвращает и расстояние.
func (m *stopMatcher) inside(i, k int) (float64, bool) {
	o := m.pts[i]
	s := m.in.Stops[k]
	d := geo.DistanceM(*o.Pos, s.Pos)
	if d+accuracyMargin(o) > m.radius {
		return d, false
	}
	if m.multi[k] {
		if b, ok := m.bind[o.EventID]; ok && math.Abs(b.AlongM-m.alongs[k]) > m.in.Policy.StopRadiusM+passMarginM {
			return d, false
		}
	}
	return d, true
}

// stopAbsence - итог проверки непосещённого вхождения: MISSED со способом
// доказательства, PASSED_UNOBSERVED с интервалом проезда или UNKNOWN.
type stopAbsence struct {
	status domain.VisitStatus
	proof  domain.StopMissProof
	pass   domain.TimeBound
}

// absence проверяет, доказано ли, что ТС не было в радиусе вхождения k на
// интервале [from, to] (окно допуска или окно рейса, усечённые началом окна
// и концом рейса). Отсутствие не доказано, если в интервале есть точка в
// радиусе (даже засчитанная другому вхождению или другому проходу,
// stops-07), альтернативная точка, которая с учётом точности могла быть в
// радиусе, или интервал между соседними точками (включая точки сразу до и
// после окна), на котором ТС могло побывать в радиусе. При шаге не длиннее
// ObservationGapS это проезд по трассе (обе точки на трассе и их привязки
// охватывают положение вхождения, straddles: остановку проехали между
// точками, в том числе на углу и крутом повороте, где прямая между точками
// уходит от остановки, stops-06) - тогда статус PASSED_UNOBSERVED с
// интервалом проезда - или прямая между точками ближе радиуса плюс
// chordNoiseM (статус UNKNOWN); при более длинном шаге и у края окна без
// соседней точки - радиус достижим со скоростью VehicleMaxKmh (UNKNOWN).
// Доказанный пропуск - MISSED со способом: BYPASSED - в окне ТС было вне
// трассы у положения остановки (объехало её); NOT_REACHED - доказательство
// опирается на недостижимость радиуса за время разрыва или прогресс рейса
// не дошёл до положения остановки; иначе WINDOW_COVERED - окно покрыто
// наблюдениями.
func (m *stopMatcher) absence(k int, from, to time.Time) stopAbsence {
	unknown := stopAbsence{status: domain.VisitUnknown}
	if from.Before(m.in.WindowStart) {
		from = m.in.WindowStart
	}
	if to.After(m.endAt) {
		to = m.endAt
	}
	if !to.After(from) || len(m.pts) == 0 {
		return unknown
	}
	s := m.in.Stops[k]
	sx, sy := m.proj.Forward(s.Pos)
	for _, o := range m.alts {
		if !o.EventTime.Before(from) && !o.EventTime.After(to) && geo.DistanceM(*o.Pos, s.Pos)-accuracyMargin(o) <= m.radius {
			return unknown
		}
	}
	a := 0
	for a < len(m.pts) && m.pts[a].EventTime.Before(from) {
		a++
	}
	b := a - 1
	for b+1 < len(m.pts) && !m.pts[b+1].EventTime.After(to) {
		b++
	}
	for i := a; i <= b; i++ {
		if geo.DistanceM(*m.pts[i].Pos, s.Pos)+accuracyMargin(m.pts[i]) <= m.radius {
			return unknown
		}
	}
	reach := false
	possible := false
	var pass *domain.TimeBound
	try := func(i, j int) {
		var ok bool
		switch {
		case i >= 0 && j < len(m.pts):
			dt := m.pts[j].EventTime.Sub(m.pts[i].EventTime).Seconds()
			switch {
			case dt > m.gapS:
				ok, reach = m.couldPass(i, j, sx, sy), true
			case m.straddles(i, j, k):
				ok = true
				if pass == nil {
					pass = &domain.TimeBound{Earliest: m.pts[i].EventTime, Latest: m.pts[j].EventTime}
				}
			default:
				ok = m.couldPass(i, j, sx, sy)
			}
		case j < len(m.pts):
			dt := math.Max(0, m.pts[j].EventTime.Sub(from).Seconds())
			ok = m.distToDisk(j, sx, sy) <= m.vmax*dt
			reach = reach || dt > m.gapS
		default:
			dt := math.Max(0, to.Sub(m.pts[i].EventTime).Seconds())
			ok = m.distToDisk(i, sx, sy) <= m.vmax*dt
			reach = reach || dt > m.gapS
		}
		possible = possible || ok
	}
	switch {
	case a > b:
		try(a-1, a)
	default:
		if m.pts[a].EventTime.After(from) {
			try(a-1, a)
		}
		for i := a; i < b; i++ {
			try(i, i+1)
		}
		if m.pts[b].EventTime.Before(to) {
			try(b, b+1)
		}
	}
	if possible {
		if pass != nil {
			return stopAbsence{status: domain.VisitPassedUnobserved, pass: *pass}
		}
		return unknown
	}
	proof := domain.MissProofWindowCovered
	switch {
	case m.bypassed(a, b, k):
		proof = domain.MissProofBypassed
	case reach || m.notReached(k):
		proof = domain.MissProofNotReached
	}
	return stopAbsence{status: domain.VisitMissed, proof: proof}
}

// couldPass сообщает, могло ли ТС побывать в радиусе остановки (центр sx,
// sy в метрах проекции) между точками i и j. При шаге длиннее
// ObservationGapS - если сумма расстояний от точек до круга радиуса не
// больше пути со скоростью VehicleMaxKmh за время шага (нижняя оценка
// кратчайшего пути через круг, поэтому «недостижимо» доказано строго). При
// коротком шаге ТС считается наблюдённым (шаг 5-30 с - обычный режим,
// разрывом не считается): могло, если прямая между точками проходит ближе
// радиуса плюс chordNoiseM на шум положения двух точек. Проезд по трассе
// между точками (straddles) absence проверяет до этой проверки: прямая
// срезает угол линии и одна не доказывает, что ТС миновало остановку.
func (m *stopMatcher) couldPass(i, j int, sx, sy float64) bool {
	dt := m.pts[j].EventTime.Sub(m.pts[i].EventTime).Seconds()
	if dt > m.gapS {
		return m.distToDisk(i, sx, sy)+m.distToDisk(j, sx, sy) <= m.vmax*dt
	}
	ax, ay := m.proj.Forward(*m.pts[i].Pos)
	bx, by := m.proj.Forward(*m.pts[j].Pos)
	r := m.radius + accuracyMargin(m.pts[i]) + accuracyMargin(m.pts[j])
	return segmentDistance(ax, ay, bx, by, sx, sy) <= r+chordNoiseM
}

// distToDisk возвращает расстояние от точки i до круга радиуса остановки
// (0 - точка в круге) с учётом точности альтернативной точки.
func (m *stopMatcher) distToDisk(i int, sx, sy float64) float64 {
	x, y := m.proj.Forward(*m.pts[i].Pos)
	return math.Max(0, math.Hypot(x-sx, y-sy)-m.radius-accuracyMargin(m.pts[i]))
}

// straddles сообщает, что точки i и j на трассе (привязка не дальше порога
// с учётом точности) и их положения вдоль трассы охватывают положение
// вхождения k с запасом радиуса: ТС проехало остановку по трассе между ними.
func (m *stopMatcher) straddles(i, j, k int) bool {
	bi, okI := m.bind[m.pts[i].EventID]
	bj, okJ := m.bind[m.pts[j].EventID]
	if !okI || !okJ || m.in.Line == nil {
		return false
	}
	if bi.DistanceM+accuracyMargin(m.pts[i]) > m.thr+distEpsM || bj.DistanceM+accuracyMargin(m.pts[j]) > m.thr+distEpsM {
		return false
	}
	r := m.in.Policy.StopRadiusM
	return bj.AlongM >= bi.AlongM && bi.AlongM <= m.alongs[k]+r && bj.AlongM >= m.alongs[k]-r
}

// bypassed сообщает, что в окне точек a..b (с соседними точками до и после)
// ТС было вне трассы у положения вхождения k: привязка вдоль трассы точки
// вне трассы лежит в пределах радиуса и запаса прохода от положения
// остановки - автобус объехал остановку.
func (m *stopMatcher) bypassed(a, b, k int) bool {
	if m.in.Line == nil {
		return false
	}
	r := m.in.Policy.StopRadiusM + passMarginM
	for i := max(a-1, 0); i <= min(b+1, len(m.pts)-1); i++ {
		bd, ok := m.bind[m.pts[i].EventID]
		if ok && bd.DistanceM-accuracyMargin(m.pts[i]) > m.thr+distEpsM && math.Abs(bd.AlongM-m.alongs[k]) <= r {
			return true
		}
	}
	return false
}

// notReached сообщает, что прогресс рейса не дошёл до положения вхождения
// k: наибольший прогресс контроля трассы меньше положения остановки на
// линии больше чем на радиус.
func (m *stopMatcher) notReached(k int) bool {
	return m.trace != nil && m.in.Line != nil && m.trace.ProgressControlled && m.trace.ProgressM+m.in.Policy.StopRadiusM < m.alongs[k]
}

// segmentDistance возвращает расстояние от точки (px, py) до отрезка
// (ax, ay)-(bx, by) в метрах проекции.
func segmentDistance(ax, ay, bx, by, px, py float64) float64 {
	dx, dy := bx-ax, by-ay
	t := 0.0
	if d2 := dx*dx + dy*dy; d2 > 0 {
		t = math.Min(1, math.Max(0, ((px-ax)*dx+(py-ay)*dy)/d2))
	}
	return math.Hypot(px-(ax+t*dx), py-(ay+t*dy))
}

// stopAlongs возвращает положение каждого вхождения на линии по порядку
// следования и признак нескольких проходов линии мимо вхождения. Положение -
// первая ветвь линии не дальше радиуса от остановки, не раньше положения
// предыдущего вхождения минус радиус и запас прохода (без такой ветви -
// ближайшее место линии после предыдущего вхождения); несколько проходов -
// у остановки есть ветвь дальше двух радиусов с запасом от выбранной (петля,
// разворот, встречная сторона улицы). Без линии положения нулевые, проходов
// нет.
func stopAlongs(line *geo.Polyline, stops []domain.StopOccurrence, radius float64) ([]float64, []bool) {
	alongs := make([]float64, len(stops))
	multi := make([]bool, len(stops))
	if line == nil {
		return alongs, multi
	}
	tol := radius + passMarginM
	prev := 0.0
	for k, s := range stops {
		branches, nearest := line.Candidates(s.Pos, 0, line.Length(), radius, mergeAlongM)
		chosen := math.NaN()
		for _, b := range branches {
			if b.AlongM >= prev-tol {
				chosen = b.AlongM
				break
			}
		}
		if math.IsNaN(chosen) {
			if loc, ok := line.LocateWithin(s.Pos, prev, line.Length()); ok {
				chosen = loc.AlongM
			} else {
				chosen = nearest.AlongM
			}
		}
		for _, b := range branches {
			if math.Abs(b.AlongM-chosen) > 2*tol {
				multi[k] = true
			}
		}
		alongs[k] = chosen
		prev = math.Max(prev, chosen)
	}
	return alongs, multi
}
