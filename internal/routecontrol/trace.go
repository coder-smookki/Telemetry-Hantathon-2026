// Package routecontrol реализует независимый контроль трассы рейса:
// расстояние каждой точки до плановой линии, выделение каждого отдельного
// схода с интервалами неопределённости, разрывы наблюдений, критические
// стоянки и оценку критерия C.
package routecontrol

import (
	"fmt"
	"math"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// AlgorithmVersion - версия алгоритма контроля трассы, фиксируемая в решениях.
const AlgorithmVersion = "trace-1"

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
// 0 означает значение по умолчанию 5000 м.
type TraceInput struct {
	TripID       string
	Line         *geo.Polyline
	Obs          []domain.Observation
	Policy       domain.Policy
	WindowStart  time.Time
	WindowEnd    time.Time
	PlannedStart time.Time
	GrossErrorM  float64
}

// PointDistance - расстояние наблюдения до плановой линии и привязка вдоль неё.
type PointDistance struct {
	EventID   string    `json:"event_id"`
	EventTime time.Time `json:"event_time"`
	DistanceM float64   `json:"distance_m"`
	AlongM    float64   `json:"along_m"`
}

// TraceResult - результат контроля трассы: подтверждённые сходы,
// неподтверждённые кандидаты (короче удержания), разрывы наблюдений,
// критические стоянки, покрытие, оценка критерия C и расстояния точек.
type TraceResult struct {
	Deviations  []domain.Event  `json:"deviations"`
	Unconfirmed []domain.Event  `json:"unconfirmed"`
	Gaps        []domain.Event  `json:"gaps"`
	Dwells      []domain.Event  `json:"dwells"`
	Coverage    domain.Coverage `json:"coverage"`
	Trace       domain.Tri      `json:"trace"`
	Reasons     []string        `json:"reasons,omitempty"`
	Distances   []PointDistance `json:"distances"`
	GrossErrors int             `json:"gross_position_errors"`
}

type episode struct {
	first, last   int
	prevOn        int
	maxD          float64
	minAl, maxAl  float64
	evidence      []string
	closedByGap   bool
	nextOn        int
	afterGapStart bool
}

// DetectTrace выполняет контроль трассы по времени измерения с фактическим
// шагом между точками. Кандидат схода начинается с первой точки, удалённой от
// линии строго больше TraceThresholdM; выход - при расстоянии не больше
// TraceThresholdM - TraceExitHysteresisM. Сход подтверждается, если между
// первой и последней точкой схода прошло не меньше TraceHoldS секунд и точек
// не меньше двух (при TraceHoldS = 0 достаточно одной точки). Разрыв
// наблюдений длиннее ObservationGapS закрывает сход на последней точке и не
// продлевает нарушение через неизвестный интервал. Рейс считается
// завершённым при первом прибытии на конечную точку линии (в пределах
// terminalRadiusM от конца трассы, на трассе и после прохождения половины
// длины): последующие манёвры на конечной не оцениваются. Критерий C: FAIL
// при подтверждённом сходе, UNKNOWN при разрыве длиннее TraceMaxGapS или
// покрытии ниже CoverageMinPct от планового начала до прибытия (или конца
// окна), иначе PASS.
func DetectTrace(in TraceInput) TraceResult {
	pol := in.Policy
	var pts []domain.Observation
	res := TraceResult{Trace: domain.TriPass}
	for _, o := range in.Obs {
		if o.EventTime.Before(in.WindowStart) || o.EventTime.After(in.WindowEnd) {
			continue
		}
		res.Coverage.TotalPoints++
		if o.UsableForGeometry() {
			pts = append(pts, o)
		}
		if o.ReceivedAt.After(res.Coverage.LastReceivedAt) {
			res.Coverage.LastReceivedAt = o.ReceivedAt
		}
	}
	res.Coverage.UsablePoints = len(pts)
	if len(pts) == 0 {
		res.Trace = domain.TriUnknown
		res.Reasons = append(res.Reasons, domain.ReasonInsufficientEvidence)
		return res
	}
	gross := in.GrossErrorM
	if gross <= 0 {
		gross = defaultGrossErrorM
	}
	var kept []domain.Observation
	var locs []geo.Location
	for _, o := range pts {
		loc := in.Line.Locate(*o.Pos)
		if loc.DistanceM > gross {
			res.GrossErrors++
			continue
		}
		kept = append(kept, o)
		locs = append(locs, loc)
	}
	pts = kept
	res.Coverage.UsablePoints = len(pts)
	if len(pts) == 0 {
		res.Trace = domain.TriUnknown
		res.Reasons = append(res.Reasons, domain.ReasonInsufficientEvidence)
		return res
	}
	length := in.Line.Length()
	end, seenHalf, arrived := len(pts), false, false
	for i := range pts {
		if locs[i].DistanceM <= pol.TraceThresholdM {
			if locs[i].AlongM >= length/2 {
				seenHalf = true
			}
			if seenHalf && locs[i].AlongM >= length-terminalRadiusM {
				end, arrived = i+1, true
				break
			}
		}
	}
	pts, locs = pts[:end], locs[:end]
	for i, o := range pts {
		res.Distances = append(res.Distances, PointDistance{EventID: o.EventID, EventTime: o.EventTime, DistanceM: locs[i].DistanceM, AlongM: locs[i].AlongM})
	}
	res.Coverage.FirstEventTime = pts[0].EventTime
	res.Coverage.LastEventTime = pts[len(pts)-1].EventTime
	gapS := float64(pol.ObservationGapS)
	maxGap := 0.0
	for i := 1; i < len(pts); i++ {
		dt := pts[i].EventTime.Sub(pts[i-1].EventTime).Seconds()
		if dt > gapS {
			res.Coverage.UnknownS += dt
			res.Coverage.GapCount++
			maxGap = math.Max(maxGap, dt)
			res.Gaps = append(res.Gaps, domain.Event{
				ID:                fmt.Sprintf("%s/gap/%d", in.TripID, len(res.Gaps)+1),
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
	lead := pts[0].EventTime.Sub(spanStart).Seconds()
	trail := spanEnd.Sub(pts[len(pts)-1].EventTime).Seconds()
	for _, edge := range []float64{lead, trail} {
		if edge > gapS {
			res.Coverage.UnknownS += edge
			maxGap = math.Max(maxGap, edge)
		}
	}
	res.collectEpisodes(in, pts, locs)
	res.collectDwells(in, pts, locs)
	window := spanEnd.Sub(spanStart).Seconds()
	switch {
	case len(res.Deviations) > 0:
		res.Trace = domain.TriFail
		res.Reasons = append(res.Reasons, domain.ReasonOffRoute)
	case maxGap > float64(pol.TraceMaxGapS) || (window > 0 && 100*res.Coverage.ObservedS/window < pol.CoverageMinPct):
		res.Trace = domain.TriUnknown
		res.Reasons = append(res.Reasons, domain.ReasonObservationGap)
	}
	return res
}

func (res *TraceResult) collectEpisodes(in TraceInput, pts []domain.Observation, locs []geo.Location) {
	pol := in.Policy
	thr := pol.TraceThresholdM
	exit := thr - pol.TraceExitHysteresisM
	gapS := float64(pol.ObservationGapS)
	var ep *episode
	closeEp := func(nextOn int) {
		ep.nextOn = nextOn
		res.addEpisode(in, pts, ep)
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
				prev := i - 1
				ep = &episode{first: i, last: i, prevOn: prev, maxD: d, minAl: locs[i].AlongM, maxAl: locs[i].AlongM, afterGapStart: gapBefore || i == 0}
				ep.evidence = append(ep.evidence, pts[i].EventID)
			}
			continue
		}
		if d <= exit+distEpsM {
			closeEp(i)
			continue
		}
		ep.last = i
		ep.maxD = math.Max(ep.maxD, d)
		ep.minAl = math.Min(ep.minAl, locs[i].AlongM)
		ep.maxAl = math.Max(ep.maxAl, locs[i].AlongM)
		ep.evidence = append(ep.evidence, pts[i].EventID)
	}
	if ep != nil {
		closeEp(-1)
	}
}

func (res *TraceResult) addEpisode(in TraceInput, pts []domain.Observation, ep *episode) {
	first, last := pts[ep.first].EventTime, pts[ep.last].EventTime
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
	if ep.nextOn >= 0 && !ep.closedByGap {
		ev.End.Latest = pts[ep.nextOn].EventTime
	}
	ev.MaxDurationS = ev.End.Latest.Sub(ev.Start.Earliest).Seconds()
	from, to := ep.minAl, ep.maxAl
	ev.RouteFromM, ev.RouteToM = &from, &to
	hold := float64(in.Policy.TraceHoldS)
	ev.Confirmed = (hold == 0 || (ev.ObservedDurationS >= hold && len(ep.evidence) >= 2))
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
	for i, n := range notes {
		if i > 0 {
			ev.Note += "; "
		}
		ev.Note += n
	}
	if ev.Confirmed {
		ev.ID = fmt.Sprintf("%s/off/%d", in.TripID, len(res.Deviations)+1)
		res.Deviations = append(res.Deviations, ev)
		return
	}
	ev.ID = fmt.Sprintf("%s/cand/%d", in.TripID, len(res.Unconfirmed)+1)
	res.Unconfirmed = append(res.Unconfirmed, ev)
}

func (res *TraceResult) collectDwells(in TraceInput, pts []domain.Observation, locs []geo.Location) {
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
		atTerminal := al <= terminalRadiusM || al >= length-terminalRadiusM
		if dur >= limit && !atTerminal {
			res.Dwells = append(res.Dwells, domain.Event{
				ID:                fmt.Sprintf("%s/dwell/%d", in.TripID, len(res.Dwells)+1),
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
