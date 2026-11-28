// Package routecontrol реализует независимый контроль трассы рейса:
// расстояние каждой точки до плановой линии, выделение каждого отдельного
// схода с интервалами неопределённости, разрывы наблюдений, критические
// стоянки и оценку критерия C.
package routecontrol

import (
	"math"
	"strings"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// AlgorithmVersion - версия алгоритма контроля трассы, фиксируемая в решениях.
// trace-2: привязка с учётом прогресса, правило отлёта с быстрым возвратом,
// события качества GPS и идентификаторы событий по содержимому.
const AlgorithmVersion = "trace-2"

const (
	distEpsM           = 1e-6
	defaultGrossErrorM = 5000.0
	stationaryMps      = 0.3
	stationaryDriftM   = 30.0
	terminalRadiusM    = 200.0
)

// TraceInput - входные данные контроля трассы одного рейса.
// Obs должны быть упорядочены по времени измерения; используются только
// наблюдения, пригодные как доказательство положения, внутри окна
// [WindowStart, WindowEnd]. Line - плановая линия направления рейса.
// PlannedStart - плановое начало рейса: от него считается покрытие
// наблюдениями; нулевое значение заменяется на WindowStart. GrossErrorM -
// расстояние до трассы в метрах, сверх которого точка считается грубой
// ошибкой положения и исключается из доказательств без объявления схода;
// 0 означает значение по умолчанию 5000 м. Finished - рейс завершён: окно
// оценки окончательно, и открытые интервалы без наблюдений в начале и в
// конце окна становятся событиями OBSERVATION_GAP.
type TraceInput struct {
	TripID       string
	Line         *geo.Polyline
	Obs          []domain.Observation
	Policy       domain.Policy
	WindowStart  time.Time
	WindowEnd    time.Time
	PlannedStart time.Time
	GrossErrorM  float64
	Finished     bool
}

// PointDistance - расстояние наблюдения до плановой линии и привязка вдоль
// неё с учётом прогресса рейса.
type PointDistance struct {
	EventID   string    `json:"event_id"`
	EventTime time.Time `json:"event_time"`
	DistanceM float64   `json:"distance_m"`
	AlongM    float64   `json:"along_m"`
}

// TraceResult - результат контроля трассы: подтверждённые сходы,
// неподтверждённые кандидаты (короче удержания), разрывы наблюдений,
// критические стоянки, события качества GPS, покрытие, оценка критерия C,
// расстояния точек, наибольший подтверждённый прогресс по трассе, признак
// прибытия на конечную и признак контроля с учётом прогресса
// (ProgressControlled = false: данные рейса не попали в зону отправления, и
// точки проверены только по расстоянию до всей линии).
type TraceResult struct {
	Deviations         []domain.Event  `json:"deviations"`
	Unconfirmed        []domain.Event  `json:"unconfirmed"`
	Gaps               []domain.Event  `json:"gaps"`
	Dwells             []domain.Event  `json:"dwells"`
	QualityEvents      []domain.Event  `json:"quality_events"`
	Coverage           domain.Coverage `json:"coverage"`
	Trace              domain.Tri      `json:"trace"`
	Reasons            []string        `json:"reasons,omitempty"`
	Distances          []PointDistance `json:"distances"`
	GrossErrors        int             `json:"gross_position_errors"`
	ProgressM          float64         `json:"progress_m"`
	Arrived            bool            `json:"arrived"`
	ProgressControlled bool            `json:"progress_controlled"`
}

type episode struct {
	first, last   int
	lastAbove     int
	prevOn        int
	maxD          float64
	minAl, maxAl  float64
	evidence      []string
	closedByGap   bool
	nextOn        int
	afterGapStart bool
	outOfSequence bool
}

// DetectTrace выполняет контроль трассы по времени измерения с фактическим
// шагом между точками. После первой точки на трассе в зоне отправления
// каждая точка привязывается к линии с учётом прогресса рейса (см.
// trackProgress): расстояние точки - расстояние до участка линии,
// допустимого по уже пройденному пути, поэтому проезд вдоль другой части
// самопересекающейся линии вне порядка следования считается сходом; до
// этого точки проверяются по расстоянию до всей линии. Кандидат схода начинается с первой точки, удалённой от линии
// строго больше TraceThresholdM; выход - при расстоянии не больше
// TraceThresholdM - TraceExitHysteresisM. Сход подтверждается, если точек не
// меньше двух и длительность не меньше TraceHoldS: наблюдённая (режим
// OBSERVED_SPAN) или оценка по середине интервала неопределённости (режим
// ESTIMATED_DURATION); при TraceHoldS = 0 достаточно одной точки. Отлёт с
// возвратом быстрее VehicleMaxKmh признаётся выбросом положения (событие
// качества), а не сходом. Разрыв наблюдений длиннее ObservationGapS
// закрывает сход на последней точке и не продлевает нарушение через
// неизвестный интервал. Рейс считается завершённым при первом прибытии на
// конечную точку линии после прохождения половины длины: последующие
// манёвры на конечной не оцениваются. Критерий C: FAIL при подтверждённом
// сходе, UNKNOWN при разрыве длиннее TraceMaxGapS или покрытии ниже
// CoverageMinPct от планового начала до прибытия (или конца окна), иначе
// PASS. События качества GPS и стоянки не влияют на критерий C.
func DetectTrace(in TraceInput) (res TraceResult) {
	pol := in.Policy
	var window, pts []domain.Observation
	res = TraceResult{Trace: domain.TriPass}
	for _, o := range in.Obs {
		if o.EventTime.Before(in.WindowStart) || o.EventTime.After(in.WindowEnd) {
			continue
		}
		window = append(window, o)
		res.Coverage.TotalPoints++
		if o.UsableForGeometry() {
			pts = append(pts, o)
		}
		if o.ReceivedAt.After(res.Coverage.LastReceivedAt) {
			res.Coverage.LastReceivedAt = o.ReceivedAt
		}
	}
	ids := eventIDs{}
	gross := map[string]bool{}
	excursion := map[string]bool{}
	defer func() {
		res.QualityEvents = qualityEvents(in.TripID, in.Line, window, excursion, gross, float64(pol.ObservationGapS), ids)
	}()
	grossM := in.GrossErrorM
	if grossM <= 0 {
		grossM = defaultGrossErrorM
	}
	var kept []domain.Observation
	var glob []geo.Location
	for _, o := range pts {
		loc := in.Line.Locate(*o.Pos)
		if loc.DistanceM > grossM {
			res.GrossErrors++
			gross[o.EventID] = true
			continue
		}
		kept = append(kept, o)
		glob = append(glob, loc)
	}
	pts = kept
	res.Coverage.UsablePoints = len(pts)
	if len(pts) == 0 {
		res.Trace = domain.TriUnknown
		res.Reasons = append(res.Reasons, domain.ReasonInsufficientEvidence)
		return res
	}
	params := newTrackParams(pol, in.Line.Length(), in.PlannedStart)
	gapS := float64(pol.ObservationGapS)
	var tr tracking
	for pass := 0; ; pass++ {
		tr = trackProgress(in.Line, pts, glob, params)
		if pass > 0 {
			break
		}
		spikes := excursionSpikes(pts, tr, gapS, params)
		if len(spikes) == 0 {
			break
		}
		drop := map[int]bool{}
		for _, k := range spikes {
			drop[k] = true
			excursion[pts[k].EventID] = true
		}
		var p2 []domain.Observation
		var g2 []geo.Location
		for k := range pts {
			if !drop[k] {
				p2, g2 = append(p2, pts[k]), append(g2, glob[k])
			}
		}
		pts, glob = p2, g2
		if len(pts) == 0 {
			res.Trace = domain.TriUnknown
			res.Reasons = append(res.Reasons, domain.ReasonInsufficientEvidence)
			return res
		}
	}
	res.Coverage.UsablePoints = len(pts)
	end := len(tr.locs)
	arrived := tr.arrival >= 0
	pts, glob, locs := pts[:end], glob[:end], tr.locs
	res.ProgressM, res.Arrived, res.ProgressControlled = tr.progressM, arrived, tr.started
	for i, o := range pts {
		res.Distances = append(res.Distances, PointDistance{EventID: o.EventID, EventTime: o.EventTime, DistanceM: locs[i].DistanceM, AlongM: locs[i].AlongM})
	}
	res.Coverage.FirstEventTime = pts[0].EventTime
	res.Coverage.LastEventTime = pts[len(pts)-1].EventTime
	maxGap := 0.0
	for i := 1; i < len(pts); i++ {
		dt := pts[i].EventTime.Sub(pts[i-1].EventTime).Seconds()
		if dt > gapS {
			res.Coverage.UnknownS += dt
			res.Coverage.GapCount++
			maxGap = math.Max(maxGap, dt)
			res.Gaps = append(res.Gaps, domain.Event{
				ID:                ids.next(in.TripID, "gap", pts[i-1].EventTime),
				Type:              domain.EventObservationGap,
				TripID:            in.TripID,
				Start:             domain.TimeBound{Earliest: pts[i-1].EventTime, Latest: pts[i-1].EventTime},
				End:               domain.TimeBound{Earliest: pts[i].EventTime, Latest: pts[i].EventTime},
				ObservedDurationS: dt,
				MaxDurationS:      dt,
				Confirmed:         true,
				Evidence:          []string{pts[i-1].EventID, pts[i].EventID},
			})
		} else {
			res.Coverage.ObservedS += dt
		}
	}
	spanStart := in.PlannedStart
	if spanStart.IsZero() || spanStart.Before(in.WindowStart) {
		spanStart = in.WindowStart
	}
	if pts[0].EventTime.Before(spanStart) {
		spanStart = pts[0].EventTime
	}
	spanEnd := in.WindowEnd
	if arrived {
		spanEnd = pts[len(pts)-1].EventTime
	}
	first, last := pts[0], pts[len(pts)-1]
	lead := first.EventTime.Sub(spanStart).Seconds()
	trail := spanEnd.Sub(last.EventTime).Seconds()
	for _, edge := range []float64{lead, trail} {
		if edge > gapS {
			res.Coverage.UnknownS += edge
			maxGap = math.Max(maxGap, edge)
		}
	}
	if in.Finished && lead > gapS {
		ev := openGap(in.TripID, spanStart, first.EventTime, first.EventID, "открытый разрыв: нет наблюдений от начала рейса до первой точки", ids)
		res.Gaps = append([]domain.Event{ev}, res.Gaps...)
		res.Coverage.GapCount++
	}
	if in.Finished && trail > gapS {
		res.Gaps = append(res.Gaps, openGap(in.TripID, last.EventTime, spanEnd, last.EventID, "открытый разрыв: нет наблюдений от последней точки до конца окна рейса", ids))
		res.Coverage.GapCount++
	}
	res.collectEpisodes(in, pts, locs, glob, ids)
	res.collectDwells(in, pts, locs, glob, ids)
	spanS := spanEnd.Sub(spanStart).Seconds()
	switch {
	case len(res.Deviations) > 0:
		res.Trace = domain.TriFail
		res.Reasons = append(res.Reasons, domain.ReasonOffRoute)
	case maxGap > float64(pol.TraceMaxGapS) || (spanS > 0 && 100*res.Coverage.ObservedS/spanS < pol.CoverageMinPct):
		res.Trace = domain.TriUnknown
		res.Reasons = append(res.Reasons, domain.ReasonObservationGap)
	}
	return res
}

func (res *TraceResult) collectEpisodes(in TraceInput, pts []domain.Observation, locs, glob []geo.Location, ids eventIDs) {
	pol := in.Policy
	thr := pol.TraceThresholdM
	exit := thr - pol.TraceExitHysteresisM
	gapS := float64(pol.ObservationGapS)
	var ep *episode
	closeEp := func(nextOn int) {
		ep.nextOn = nextOn
		res.addEpisode(in, pts, ep, ids)
		ep = nil
	}
	for i := range pts {
		d := locs[i].DistanceM
		gapBefore := i > 0 && pts[i].EventTime.Sub(pts[i-1].EventTime).Seconds() > gapS
		if ep != nil && gapBefore {
			ep.closedByGap = true
			closeEp(i)
		}
		if ep == nil {
			if d > thr+distEpsM {
				ep = &episode{first: i, last: i, lastAbove: i, prevOn: i - 1, maxD: d, minAl: locs[i].AlongM, maxAl: locs[i].AlongM, afterGapStart: gapBefore || i == 0}
				ep.evidence = append(ep.evidence, pts[i].EventID)
				ep.outOfSequence = nearOtherPart(d, glob[i], thr)
			}
			continue
		}
		if d <= exit+distEpsM {
			closeEp(i)
			continue
		}
		ep.last = i
		if d <= thr+distEpsM {
			continue
		}
		ep.lastAbove = i
		ep.maxD = math.Max(ep.maxD, d)
		ep.minAl = math.Min(ep.minAl, locs[i].AlongM)
		ep.maxAl = math.Max(ep.maxAl, locs[i].AlongM)
		ep.evidence = append(ep.evidence, pts[i].EventID)
		ep.outOfSequence = ep.outOfSequence || nearOtherPart(d, glob[i], thr)
	}
	if ep != nil {
		closeEp(-1)
	}
}

// openGap строит событие OBSERVATION_GAP завершённого рейса для интервала
// без наблюдений у края окна оценки: от начала оценки до первой точки или
// от последней точки до конца окна. Доказательство - единственное
// наблюдение на наблюдённой стороне; другая граница - край окна, а не
// наблюдение.
func openGap(tripID string, from, to time.Time, eventID, note string, ids eventIDs) domain.Event {
	dur := to.Sub(from).Seconds()
	return domain.Event{
		ID:                ids.next(tripID, "gap", from),
		Type:              domain.EventObservationGap,
		TripID:            tripID,
		Start:             domain.TimeBound{Earliest: from, Latest: from},
		End:               domain.TimeBound{Earliest: to, Latest: to},
		ObservedDurationS: dur,
		MaxDurationS:      dur,
		Confirmed:         true,
		Evidence:          []string{eventID},
		Note:              note,
	}
}

// nearOtherPart сообщает, что точка вне допустимого по прогрессу участка
// (расстояние d больше порога) лежит в пределах порога от другой части
// линии: автобус едет вдоль трассы вне порядка следования.
func nearOtherPart(d float64, g geo.Location, thr float64) bool {
	return d > thr+distEpsM && g.DistanceM <= thr+distEpsM
}

// addEpisode оценивает эпизод схода. Доказательства, наблюдённая
// длительность и конец схода считаются только по точкам строго дальше
// порога; точки полосы гистерезиса выхода лишь продлевают эпизод и задают
// позднюю границу конца (первая точка после последней точки за порогом).
func (res *TraceResult) addEpisode(in TraceInput, pts []domain.Observation, ep *episode, ids eventIDs) {
	first, last := pts[ep.first].EventTime, pts[ep.lastAbove].EventTime
	ev := domain.Event{
		Type:              domain.EventOffRoute,
		TripID:            in.TripID,
		Start:             domain.TimeBound{Earliest: first, Latest: first},
		End:               domain.TimeBound{Earliest: last, Latest: last},
		ObservedDurationS: last.Sub(first).Seconds(),
		MaxDistanceM:      ep.maxD,
		Evidence:          ep.evidence,
	}
	if ep.prevOn >= 0 && !ep.afterGapStart {
		ev.Start.Earliest = pts[ep.prevOn].EventTime
	}
	switch {
	case ep.lastAbove < ep.last:
		ev.End.Latest = pts[ep.lastAbove+1].EventTime
	case ep.nextOn >= 0 && !ep.closedByGap:
		ev.End.Latest = pts[ep.nextOn].EventTime
	}
	ev.MaxDurationS = ev.End.Latest.Sub(ev.Start.Earliest).Seconds()
	from, to := ep.minAl, ep.maxAl
	ev.RouteFromM, ev.RouteToM = &from, &to
	hold := float64(in.Policy.TraceHoldS)
	dur := ev.ObservedDurationS
	if in.Policy.TraceConfirmMode == domain.ConfirmEstimatedDuration {
		dur = (ev.ObservedDurationS + ev.MaxDurationS) / 2
	}
	ev.Confirmed = hold == 0 || (dur >= hold && len(ep.evidence) >= 2)
	var notes []string
	if ep.afterGapStart {
		notes = append(notes, "начало после разрыва наблюдений")
	}
	if ep.closedByGap {
		notes = append(notes, "закрыт перед разрывом наблюдений")
	}
	if ep.nextOn < 0 && !ep.closedByGap {
		notes = append(notes, "не закрыт к концу окна рейса")
	}
	if ep.outOfSequence {
		notes = append(notes, "движение вдоль другого участка трассы вне порядка следования")
	}
	ev.Note = strings.Join(notes, "; ")
	if ev.Confirmed {
		ev.ID = ids.next(in.TripID, "off", first)
		res.Deviations = append(res.Deviations, ev)
		return
	}
	ev.ID = ids.next(in.TripID, "cand", first)
	res.Unconfirmed = append(res.Unconfirmed, ev)
}

func (res *TraceResult) collectDwells(in TraceInput, pts []domain.Observation, locs, glob []geo.Location, ids eventIDs) {
	limit := float64(in.Policy.LongDwellS)
	if limit <= 0 {
		return
	}
	length := in.Line.Length()
	start := -1
	flush := func(end int) {
		if start < 0 || end <= start {
			start = -1
			return
		}
		dur := pts[end].EventTime.Sub(pts[start].EventTime).Seconds()
		al := locs[start].AlongM
		g := glob[start].AlongM
		atTerminal := al <= terminalRadiusM || al >= length-terminalRadiusM || g <= terminalRadiusM || g >= length-terminalRadiusM
		if dur >= limit && !atTerminal {
			res.Dwells = append(res.Dwells, domain.Event{
				ID:                ids.next(in.TripID, "dwell", pts[start].EventTime),
				Type:              domain.EventLongDwell,
				TripID:            in.TripID,
				Start:             domain.TimeBound{Earliest: pts[start].EventTime, Latest: pts[start].EventTime},
				End:               domain.TimeBound{Earliest: pts[end].EventTime, Latest: pts[end].EventTime},
				ObservedDurationS: dur,
				MaxDurationS:      dur,
				MaxDistanceM:      locs[start].DistanceM,
				RouteFromM:        &al,
				Confirmed:         true,
				Evidence:          []string{pts[start].EventID, pts[end].EventID},
			})
		}
		start = -1
	}
	for i, o := range pts {
		still := o.SpeedMps != nil && *o.SpeedMps <= stationaryMps
		if still && start >= 0 && geo.DistanceM(*pts[start].Pos, *o.Pos) > stationaryDriftM {
			flush(i - 1)
		}
		if still && start < 0 {
			start = i
		}
		if !still && start >= 0 {
			flush(i - 1)
		}
	}
	if start >= 0 {
		flush(len(pts) - 1)
	}
}
