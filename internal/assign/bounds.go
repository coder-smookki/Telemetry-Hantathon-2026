package assign

import (
	"math"
	"sort"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
	"transitlab/internal/routecontrol"
)

// Параметры наблюдённых границ рейса на общей конечной (бэклог 6).
const (
	// defaultRadiusM - радиус остановки, если в политике он не задан.
	defaultRadiusM = 200.0
	// departureZoneExtraM - зона отправления: радиус начальной остановки
	// плюс 300 м вдоль линии; уход за неё по линии - отправление.
	departureZoneExtraM = 300.0
	// aheadSlackM - на сколько дальше зоны отправления вдоль линии ищется
	// первая точка после ухода (не дальше одного шага телематики), чтобы
	// проход мимо другого участка линии не считался отправлением.
	aheadSlackM = 2000.0
	// returnWindowS - возврат в радиус начальной в течение этого времени (с)
	// без удаления дальше зоны отправления с запасом - манёвр у конечной,
	// а не отправление.
	returnWindowS = 600
)

// BoundKind - чем задана граница окна оценки рейса.
type BoundKind string

// Виды границ. BoundTolerance - плановое время с допуском (первый или
// последний рейс устройства). BoundMidpoint - середина планового перерыва
// с соседним рейсом (наблюдений границы нет или конечная не общая).
// BoundArrival - наблюдённое прибытие предыдущего рейса на общую конечную
// (начало) или этого рейса (конец, если отправление следующего не
// наблюдалось). BoundDeparture - наблюдённое отправление следующего рейса
// с общей конечной. BoundStay - начало или конец пребывания ТС у конечной.
const (
	BoundTolerance BoundKind = "TOLERANCE"
	BoundMidpoint  BoundKind = "MIDPOINT"
	BoundArrival   BoundKind = "ARRIVAL"
	BoundDeparture BoundKind = "DEPARTURE"
	BoundStay      BoundKind = "STAY"
)

// Bounds - окно оценки рейса устройства по наблюдённым границам на общей
// конечной (route-04, stops-01, stops-02). Window - окно (Start и End
// включительно, кроме конца по середине перерыва), StartBy и EndBy - чем
// заданы границы. PrevArrival - наблюдённое прибытие предыдущего рейса
// устройства на общую конечную, Departure - наблюдённое отправление рейса
// с начальной остановки, Arrival - наблюдённое прибытие рейса на конечную,
// NextDeparture - наблюдённое отправление следующего рейса с общей
// конечной (нулевое время - не наблюдалось или не искалось).
type Bounds struct {
	Window
	StartBy       BoundKind `json:"start_by"`
	EndBy         BoundKind `json:"end_by"`
	PrevArrival   time.Time `json:"prev_arrival,omitzero"`
	Departure     time.Time `json:"departure,omitzero"`
	Arrival       time.Time `json:"arrival,omitzero"`
	NextDeparture time.Time `json:"next_departure,omitzero"`
}

// sequence возвращает рейсы ТС, к которому устройство deviceID относит
// рейс tripID (vehicleKey), по плановому началу, и ключ ТС; false -
// устройство не связано с рейсом.
func (a *Assigner) sequence(tripID, deviceID string) ([]domain.TripInstance, string, bool) {
	v, ok := a.vehicleKey(tripID, deviceID)
	if !ok {
		return nil, "", false
	}
	ids := a.vehSeqs[v]
	out := make([]domain.TripInstance, len(ids))
	for i, id := range ids {
		out[i] = a.trips[id]
	}
	return out, v, true
}

// indexOf возвращает индекс рейса tripID в cand или -1.
func indexOf(cand []domain.TripInstance, tripID string) int {
	for i, t := range cand {
		if t.TripID == tripID {
			return i
		}
	}
	return -1
}

// HistorySpan возвращает интервал истории устройства deviceID, который
// нужен ObservedBounds для рейса tripID: от начала интервала кандидатов
// предыдущего рейса того же ТС (или самого рейса) до конца окна допуска
// следующего рейса ТС (или самого рейса). Второе значение false -
// устройство не связано с рейсом.
func (a *Assigner) HistorySpan(tripID, deviceID string) (time.Time, time.Time, bool) {
	cand, _, ok := a.sequence(tripID, deviceID)
	i := indexOf(cand, tripID)
	if !ok || i < 0 {
		return time.Time{}, time.Time{}, false
	}
	from, to := a.sourceSpan(cand[i]).from, a.toleranceSpan(cand[i]).to
	if i > 0 {
		if f := a.sourceSpan(cand[i-1]).from; f.Before(from) {
			from = f
		}
	}
	if i+1 < len(cand) {
		if t := a.toleranceSpan(cand[i+1]).to; t.After(to) {
			to = t
		}
	}
	return from, to, true
}

// ObservedBounds возвращает окно оценки рейса tripID для устройства
// deviceID по его точкам hist (упорядочены по времени измерения, после
// кинематического фильтра, покрывают HistorySpan) и политике pol вместо
// середины планового перерыва (бэклог 6). Общая конечная - последняя
// остановка предыдущего варианта не дальше радиуса остановки от первой
// остановки следующего. Отправление - последняя точка в радиусе начальной
// остановки перед уходом из зоны отправления вдоль линии, после которого ТС
// не вернулось в радиус в течение returnWindowS, не уехав дальше зоны
// отправления с запасом (манёвр у конечной - не отправление, stops-10);
// оно ищется не раньше PlannedStart - DepartureLookbackS, середины
// перерыва с предыдущим рейсом и наблюдённого прибытия предыдущего рейса
// на общую конечную, если оно раньше середины. Пребывание перед
// отправлением - подряд идущие точки в радиусе с шагом не больше
// ObservationGapS, заканчивающиеся отправлением. Начало (прежняя граница -
// окно допуска или середина перерыва):
//   - отправление раньше прежней границы - сама точка отправления
//     (stops-02: раннее отправление - EARLY или ON_TIME с фактическим
//     временем, а не пропуск начальной); стоянка до неё в окно не входит;
//   - пребывание перед отправлением начинается позже прежней границы -
//     его начало, но не позже планового начала: подход к конечной, манёвры
//     и подача из парка до него не достаются рейсу (route-08), а молчание
//     трекера на стоянке не становится разрывом рейса;
//   - отправление не наблюдалось, а прибытие предыдущего рейса на общую
//     конечную позже прежней границы - момент прибытия, но не позже
//     планового начала;
//   - иначе - прежняя граница. Раньше прежней границы начало сдвигается
//     только к самой точке отправления, а позже планового начала не
//     сдвигается вовсе: правило покрытия CoverageMinPct считается от
//     планового начала (или от первой точки, если она раньше), но не
//     раньше начала окна, поэтому наблюдённая стоянка в окне пополнила бы
//     покрытие, а окно после планового начала скрыло бы время без
//     наблюдений до первой точки.
//
// Конец, если следующий рейс начинается на общей конечной: при
// наблюдённом прибытии этого рейса - отправление следующего, без него -
// конец пребывания у конечной после прибытия; без наблюдённого прибытия
// конец не позже прежней границы и раньше неё только при отправлении
// следующего рейса до неё (стоянка без прибытия иначе вошла бы в покрытие
// рейса). Конец не позже конца окна допуска. Прибытие - то же, что видит
// контроль трассы (routecontrol.DetectTrace по окну допуска рейса:
// прогресс дошёл до конца линии), поэтому стоянка после прибытия в
// покрытие рейса не входит. Второе значение false - устройство не связано
// с рейсом.
func (a *Assigner) ObservedBounds(tripID, deviceID string, hist []domain.Observation, pol domain.Policy) (Bounds, bool) {
	cand, vehicle, ok := a.sequence(tripID, deviceID)
	i := indexOf(cand, tripID)
	if !ok || i < 0 {
		return Bounds{}, false
	}
	t := cand[i]
	cut := a.cutWindow(cand, i, vehicle)
	cut.DeviceID = deviceID
	tol := a.toleranceSpan(t)
	b := Bounds{Window: cut, StartBy: BoundTolerance, EndBy: BoundTolerance}
	if cut.Start.After(tol.from) {
		b.StartBy = BoundMidpoint
	}
	if cut.EndExclusive {
		b.EndBy = BoundMidpoint
	}
	radius := pol.StopRadiusM
	if radius <= 0 {
		radius = defaultRadiusM
	}
	pts := usablePoints(hist, radius)
	back := t.PlannedStart.Add(-DepartureLookbackS * time.Second)
	lower := back
	useDeparture := true
	if i > 0 {
		prev := cand[i-1]
		mid := prev.PlannedEnd.Add(t.PlannedStart.Sub(prev.PlannedEnd) / 2)
		lower = later(back, mid)
		if a.sharedTerminal(prev, t, radius) {
			if arr, ok := a.arrival(prev, hist, pol); ok {
				b.PrevArrival = arr
				lower = later(back, earlier(arr, mid))
			}
			useDeparture = !b.PrevArrival.IsZero() || !a.isLoop(prev, radius)
		}
	}
	dep, stayStart, depOK := a.departure(t, pts, lower, tol.to, radius, pol)
	if depOK && !b.PrevArrival.IsZero() && dep.Before(b.PrevArrival) {
		b.PrevArrival = time.Time{}
		useDeparture = useDeparture && !a.isLoop(cand[i-1], radius)
	}
	if depOK && useDeparture {
		b.Departure = dep
	}
	switch {
	case !b.Departure.IsZero() && b.Departure.Before(b.Start):
		b.Start, b.StartBy = b.Departure, BoundDeparture
	case !b.Departure.IsZero() && earlier(stayStart, t.PlannedStart).After(b.Start):
		b.Start, b.StartBy = earlier(stayStart, t.PlannedStart), BoundStay
	case !b.PrevArrival.IsZero() && earlier(b.PrevArrival, t.PlannedStart).After(b.Start):
		b.Start, b.StartBy = earlier(b.PrevArrival, t.PlannedStart), BoundArrival
	}
	if i+1 < len(cand) && a.sharedTerminal(t, cand[i+1], radius) {
		next := cand[i+1]
		midNext := t.PlannedEnd.Add(next.PlannedStart.Sub(t.PlannedEnd) / 2)
		backNext := next.PlannedStart.Add(-DepartureLookbackS * time.Second)
		from := later(backNext, midNext)
		if arr, ok := a.arrival(t, hist, pol); ok {
			b.Arrival = arr
			from = later(backNext, earlier(arr, midNext))
		}
		var nd time.Time
		ok := false
		if !b.Arrival.IsZero() || !a.isLoop(t, radius) {
			nd, _, ok = a.departure(next, pts, from, a.toleranceSpan(next).to, radius, pol)
		}
		if ok && !b.Arrival.IsZero() && nd.Before(b.Arrival) {
			b.Arrival = time.Time{}
			ok = ok && !a.isLoop(t, radius)
		}
		if ok {
			b.NextDeparture = nd
		}
		switch {
		case ok && !b.Arrival.IsZero():
			b.End, b.EndExclusive, b.EndBy = earlier(nd, tol.to), false, BoundDeparture
		case !b.Arrival.IsZero():
			end, kind := b.Arrival, BoundArrival
			if stay, found := a.arrivalStayEnd(t, pts, b.Arrival, tol.to, radius, pol); found && stay.After(end) {
				end, kind = stay, BoundStay
			}
			b.End, b.EndExclusive, b.EndBy = earlier(end, tol.to), false, kind
		case ok && nd.Before(b.End):
			b.End, b.EndExclusive, b.EndBy = nd, false, BoundDeparture
		}
	}
	if b.End.Before(b.Start) {
		return Bounds{Window: cut, StartBy: BoundMidpoint, EndBy: BoundMidpoint, PrevArrival: b.PrevArrival, Departure: b.Departure, Arrival: b.Arrival, NextDeparture: b.NextDeparture}, true
	}
	return b, true
}

// later возвращает более поздний из моментов.
func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// earlier возвращает более ранний из моментов.
func earlier(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// usablePoints возвращает точки hist, пригодные для границ рейса:
// координата и время пригодны (UsableForGeometry), заявленная погрешность
// (если есть) не больше половины радиуса остановки.
func usablePoints(hist []domain.Observation, radius float64) []domain.Observation {
	out := make([]domain.Observation, 0, len(hist))
	for _, o := range hist {
		if !o.UsableForGeometry() || (o.AccuracyM != nil && *o.AccuracyM > radius/2) {
			continue
		}
		out = append(out, o)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].EventTime.Before(out[j].EventTime) })
	return out
}

// terminals возвращает положение начальной и конечной точек варианта
// рейса t: первая и последняя остановки или, без остановок, начало и конец
// линии; false - вариант или линия неизвестны.
func (a *Assigner) terminals(t domain.TripInstance) (domain.LatLon, domain.LatLon, bool) {
	pat, ok := a.patterns[t.TripID]
	if !ok {
		return domain.LatLon{}, domain.LatLon{}, false
	}
	if n := len(pat.Stops); n > 0 {
		return pat.Stops[0].Pos, pat.Stops[n-1].Pos, true
	}
	line := a.lines[pat.PatternID]
	if line == nil {
		return domain.LatLon{}, domain.LatLon{}, false
	}
	return line.PointAt(0), line.PointAt(line.Length()), true
}

// isLoop сообщает, что начальная и конечная точки варианта рейса t не
// дальше radius друг от друга (кольцо): отправление с такой конечной
// похоже на отправление самого рейса, поэтому граница по отправлению
// соседнего рейса используется только после наблюдённого прибытия.
func (a *Assigner) isLoop(t domain.TripInstance, radius float64) bool {
	start, end, ok := a.terminals(t)
	return ok && geo.DistanceM(start, end) <= radius
}

// sharedTerminal сообщает, что рейс next начинается там, где кончается
// рейс prev: конечная точка варианта prev не дальше radius от начальной
// точки варианта next.
func (a *Assigner) sharedTerminal(prev, next domain.TripInstance, radius float64) bool {
	_, end, ok1 := a.terminals(prev)
	start, _, ok2 := a.terminals(next)
	return ok1 && ok2 && geo.DistanceM(end, start) <= radius
}

// arrival возвращает наблюдённое прибытие рейса t на конечную: время
// последней точки, которую контроль трассы routecontrol.DetectTrace
// учитывает до прибытия, по точкам hist в окне допуска рейса; false -
// прибытия не было, вариант или линия неизвестны.
func (a *Assigner) arrival(t domain.TripInstance, hist []domain.Observation, pol domain.Policy) (time.Time, bool) {
	pat, ok := a.patterns[t.TripID]
	if !ok {
		return time.Time{}, false
	}
	line := a.lines[pat.PatternID]
	if line == nil {
		return time.Time{}, false
	}
	tol := a.toleranceSpan(t)
	var endAlong float64
	if pat.EndAlongM != nil {
		endAlong = *pat.EndAlongM
	}
	res := routecontrol.DetectTrace(routecontrol.TraceInput{
		TripID: t.TripID, Line: line, Obs: hist, Policy: pol, WindowStart: tol.from, WindowEnd: tol.to,
		PlannedStart: t.PlannedStart, Finished: true, EndAlongM: endAlong,
	})
	if !res.Arrived || res.Coverage.LastEventTime.IsZero() {
		return time.Time{}, false
	}
	return res.Coverage.LastEventTime, true
}

// departure ищет отправление рейса t по пригодным точкам pts с временем в
// [from, to]: последнюю точку в радиусе начальной остановки перед первой
// точкой за зоной отправления вдоль линии (дальше радиуса плюс 300 м от
// положения остановки, не дальше порога схода от линии), после которой ТС
// не вернулось в радиус в течение returnWindowS, не удалившись от
// остановки дальше зоны отправления с запасом aheadSlackM (такой выход -
// манёвр у конечной, отправление ищется дальше). Возвращает время
// отправления, начало пребывания у начальной (самая ранняя точка подряд
// идущих точек в радиусе с шагом не больше ObservationGapS,
// заканчивающихся отправлением; может быть раньше from) и признак, что
// отправление наблюдалось.
func (a *Assigner) departure(t domain.TripInstance, pts []domain.Observation, from, to time.Time, radius float64, pol domain.Policy) (time.Time, time.Time, bool) {
	pat, ok := a.patterns[t.TripID]
	if !ok || len(pat.Stops) == 0 {
		return time.Time{}, time.Time{}, false
	}
	line := a.lines[pat.PatternID]
	if line == nil {
		return time.Time{}, time.Time{}, false
	}
	origin := pat.Stops[0]
	originAlong := line.Locate(origin.Pos).AlongM
	if origin.DistAlongM != nil {
		originAlong = *origin.DistAlongM
	}
	zone := originAlong + radius + departureZoneExtraM
	thr := pol.TraceThresholdM
	if thr <= 0 {
		thr = 100
	}
	in := func(i int) bool { return geo.DistanceM(*pts[i].Pos, origin.Pos) <= radius }
	start := sort.Search(len(pts), func(i int) bool { return !pts[i].EventTime.Before(from) })
	lastIn, cand := -1, -1
	farthest := 0.0
	for i := start; i < len(pts) && !pts[i].EventTime.After(to); i++ {
		if in(i) {
			if cand >= 0 && pts[i].EventTime.Sub(pts[cand].EventTime) <= returnWindowS*time.Second && farthest <= radius+departureZoneExtraM+aheadSlackM {
				cand = -1
			}
			if cand < 0 {
				lastIn = i
			}
			continue
		}
		if cand >= 0 {
			if pts[i].EventTime.Sub(pts[cand].EventTime) > returnWindowS*time.Second {
				break
			}
			farthest = math.Max(farthest, geo.DistanceM(*pts[i].Pos, origin.Pos))
			continue
		}
		if lastIn < 0 {
			continue
		}
		if loc, ok := line.LocateWithin(*pts[i].Pos, originAlong, zone+aheadSlackM); ok && loc.DistanceM <= thr && loc.AlongM > zone {
			cand, farthest = lastIn, geo.DistanceM(*pts[i].Pos, origin.Pos)
		}
	}
	if cand < 0 {
		return time.Time{}, time.Time{}, false
	}
	gap := observationGap(pol)
	stay := cand
	for stay > 0 && in(stay-1) && pts[stay].EventTime.Sub(pts[stay-1].EventTime) <= gap {
		stay--
	}
	return pts[cand].EventTime, pts[stay].EventTime, true
}

// observationGap возвращает предел шага наблюдений политики
// (ObservationGapS, 0 - 60 с).
func observationGap(pol domain.Policy) time.Duration {
	if pol.ObservationGapS <= 0 {
		return 60 * time.Second
	}
	return time.Duration(pol.ObservationGapS) * time.Second
}

// arrivalStayEnd возвращает конец пребывания у конечной остановки рейса t
// после прибытия arr: время последней точки подряд идущих точек в радиусе
// конечной с шагом не больше ObservationGapS, начиная с первой такой точки
// не раньше arr и не позже to; false - после прибытия точек в радиусе нет.
func (a *Assigner) arrivalStayEnd(t domain.TripInstance, pts []domain.Observation, arr, to time.Time, radius float64, pol domain.Policy) (time.Time, bool) {
	_, end, ok := a.terminals(t)
	if !ok {
		return time.Time{}, false
	}
	gap := observationGap(pol)
	start := sort.Search(len(pts), func(i int) bool { return !pts[i].EventTime.Before(arr) })
	var last time.Time
	entered := false
	for i := start; i < len(pts) && !pts[i].EventTime.After(to); i++ {
		in := geo.DistanceM(*pts[i].Pos, end) <= radius
		switch {
		case in && entered && pts[i].EventTime.Sub(last) > gap:
			return last, true
		case in:
			last, entered = pts[i].EventTime, true
		case entered:
			return last, true
		}
	}
	return last, entered
}
