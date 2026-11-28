package routecontrol

import (
	"math"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// StopInput - входные данные сопоставления остановок одного рейса.
// Stops - вхождения остановок варианта в порядке следования, Planned -
// плановое время прибытия (для начальной остановки - отправления) по каждому
// вхождению в UTC или nil. Obs упорядочены по времени измерения.
// CoverageKnown сообщает, что покрытие рейса наблюдениями достаточно, чтобы
// непосещённую остановку без планового времени считать пропущенной, а не
// неизвестной. Line - линия направления; точки дальше 5000 м от неё не
// считаются наблюдением положения. Line может быть nil.
type StopInput struct {
	Line          *geo.Polyline
	Stops         []domain.StopOccurrence
	Planned       []time.Time
	Obs           []domain.Observation
	Policy        domain.Policy
	WindowStart   time.Time
	WindowEnd     time.Time
	Finished      bool
	CoverageKnown bool
}

// MatchStops сопоставляет вхождения остановок с наблюдениями только по
// радиусу StopRadiusM (граница включительно), строго в порядке следования:
// каждое вхождение использует первое наблюдение в радиусе после
// наблюдения, засчитанного предыдущему вхождению, поэтому одна точка не
// засчитывается двум остановкам. Для начальной остановки фактическим
// временем считается отправление (последняя точка первого пребывания в
// радиусе), для остальных - прибытие. Отклонение от плана в окне
// [-EarlyToleranceS, +LateToleranceS] включительно даёт ON_TIME, иначе EARLY
// или LATE; сравнение выполняется по точной разности времён, включая доли
// секунды. DeltaS - отклонение в целых секундах с округлением от нуля, так
// что целое значение никогда не попадает в окно, если точное вне окна.
// Непосещённое вхождение на завершённом рейсе получает MISSED,
// только если всё допустимое окно посещения покрыто наблюдениями без
// разрывов длиннее ObservationGapS (доказано, что автобус был в другом
// месте); иначе UNKNOWN. На незавершённом рейсе - PENDING.
func MatchStops(in StopInput) []domain.StopVisit {
	var pts []domain.Observation
	for _, o := range in.Obs {
		if !o.UsableForGeometry() || o.EventTime.Before(in.WindowStart) || o.EventTime.After(in.WindowEnd) {
			continue
		}
		if in.Line != nil && in.Line.Locate(*o.Pos).DistanceM > defaultGrossErrorM {
			continue
		}
		pts = append(pts, o)
	}
	radius := in.Policy.StopRadiusM + distEpsM
	out := make([]domain.StopVisit, 0, len(in.Stops))
	next := 0
	for k, s := range in.Stops {
		v := domain.StopVisit{Seq: s.Seq, StopID: s.StopID, Name: s.Name, IsCheckpoint: s.IsCheckpoint}
		if k < len(in.Planned) && !in.Planned[k].IsZero() {
			p := in.Planned[k]
			v.PlannedTime = &p
		}
		hit := -1
		minD := 0.0
		for i := next; i < len(pts); i++ {
			if d := geo.DistanceM(*pts[i].Pos, s.Pos); d <= radius {
				hit, minD = i, d
				break
			}
		}
		if hit < 0 {
			gapS := float64(in.Policy.ObservationGapS)
			switch {
			case !in.Finished:
				v.Status = domain.VisitPending
			case v.PlannedTime != nil:
				from := v.PlannedTime.Add(-time.Duration(in.Policy.EarlyToleranceS) * time.Second)
				to := v.PlannedTime.Add(time.Duration(in.Policy.LateToleranceS) * time.Second)
				if from.Before(in.WindowStart) {
					from = in.WindowStart
				}
				if to.After(in.WindowEnd) {
					to = in.WindowEnd
				}
				v.Status = domain.VisitUnknown
				if to.After(from) && covered(pts, from, to, gapS) {
					v.Status = domain.VisitMissed
				}
			case in.CoverageKnown:
				v.Status = domain.VisitMissed
			default:
				v.Status = domain.VisitUnknown
			}
			out = append(out, v)
			continue
		}
		at := hit
		for i := hit + 1; i < len(pts); i++ {
			d := geo.DistanceM(*pts[i].Pos, s.Pos)
			if d > radius {
				break
			}
			if d < minD {
				minD = d
			}
			if k == 0 {
				at = i
			}
		}
		t := pts[at].EventTime
		v.ActualTime = &t
		v.MinDistanceM = &minD
		v.Evidence = []string{pts[at].EventID}
		next = hit + 1
		if k == 0 {
			next = at + 1
		}
		if v.PlannedTime == nil {
			v.Status = domain.VisitNoSchedule
		} else {
			delta := t.Sub(*v.PlannedTime)
			whole := roundAwayFromZero(delta)
			v.DeltaS = &whole
			switch {
			case delta < -time.Duration(in.Policy.EarlyToleranceS)*time.Second:
				v.Status = domain.VisitEarly
			case delta > time.Duration(in.Policy.LateToleranceS)*time.Second:
				v.Status = domain.VisitLate
			default:
				v.Status = domain.VisitOnTime
			}
		}
		out = append(out, v)
	}
	return out
}

// roundAwayFromZero переводит длительность в целые секунды с округлением от
// нуля: -600,2 с -> -601, 900,4 с -> 901, ровно 900 с -> 900.
func roundAwayFromZero(d time.Duration) int {
	s := d.Seconds()
	if s < 0 {
		return int(math.Floor(s))
	}
	return int(math.Ceil(s))
}

// covered сообщает, что интервал [from, to] покрыт наблюдениями pts без
// разрывов длиннее gapS секунд.
func covered(pts []domain.Observation, from, to time.Time, gapS float64) bool {
	prev := from
	for _, p := range pts {
		t := p.EventTime
		if t.Before(from) {
			continue
		}
		if t.Sub(prev).Seconds() > gapS {
			return false
		}
		if !t.Before(to) {
			return true
		}
		prev = t
	}
	return to.Sub(prev).Seconds() <= gapS
}
