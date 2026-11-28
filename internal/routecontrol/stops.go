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
// считаются наблюдением положения. Line может быть nil. Beacons - посещения
// остановок по Bluetooth-маякам устройства рейса; Zones - зоны помех
// ГЛОНАСС/GPS, спутниковые точки в которых не являются наблюдением
// положения.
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
	Beacons       []domain.StopBeaconVisit
	Zones         []domain.InterferenceZone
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
// месте) и в нём нет точки альтернативного источника, которая с учётом
// точности могла быть в радиусе; иначе UNKNOWN. На незавершённом рейсе -
// PENDING.
//
// Альтернативные доказательства: точка счисления пути или Wi-Fi засчитывает
// посещение, только если весь круг её погрешности лежит в радиусе
// (расстояние плюс точность не больше StopRadiusM); точка без точности или с
// точностью хуже AltMaxAccuracyM не используется; спутниковые точки в
// действующей зоне помех не используются. Посещение по Bluetooth-маяку
// остановки (StopOccurrence.BeaconID или StopID посещения) имеет приоритет
// над радиусом: время посещения - момент связи с маяком (Method "beacon"),
// для начальной остановки - последняя связь первого пребывания у неё (до
// паузы длиннее TraceMaxGapS или связи с маяком другой остановки варианта),
// для остальных - первая связь пребывания; остальные связи того же
// пребывания (паузы не длиннее ObservationGapS) засчитываются этому же
// вхождению и не достаются следующему проходу той же остановки.
// Маяки сопоставляются в порядке следования, каждое посещение по маяку
// засчитывается одному вхождению; посещение по маяку позже входа в радиус
// больше чем на TraceMaxGapS относится к более позднему проходу (петля) и
// оставляется следующим вхождениям. О сходах между остановками маяк ничего
// не доказывает.
func MatchStops(in StopInput) []domain.StopVisit {
	filter := newEvidenceFilter(in.Policy, in.Zones)
	var pts []domain.Observation
	for _, o := range in.Obs {
		if !o.UsableForGeometry() || o.EventTime.Before(in.WindowStart) || o.EventTime.After(in.WindowEnd) {
			continue
		}
		if filter.zoneReason(o) != "" || filter.imprecise(o) {
			continue
		}
		if in.Line != nil && in.Line.Locate(*o.Pos).DistanceM > defaultGrossErrorM {
			continue
		}
		pts = append(pts, o)
	}
	radius := in.Policy.StopRadiusM + distEpsM
	inside := func(o domain.Observation, s domain.StopOccurrence) (float64, bool) {
		d := geo.DistanceM(*o.Pos, s.Pos)
		return d, d+accuracyMargin(o) <= radius
	}
	beacons := newBeaconMatcher(in)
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
			if d, ok := inside(pts[i], s); ok {
				hit, minD = i, d
				break
			}
		}
		if bi, bt, ok := beacons.peek(k); ok && (hit < 0 || !bt.After(pts[hit].EventTime.Add(beacons.slack))) {
			at, ref := beacons.take(k, bi)
			v.ActualTime, v.Evidence, v.Method = &at, []string{ref}, domain.VisitByBeacon
			setVisitStatus(&v, at, in.Policy)
			for next < len(pts) && !pts[next].EventTime.After(at) {
				next++
			}
			out = append(out, v)
			continue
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
				if to.After(from) && covered(pts, from, to, gapS) && !maybeInside(pts, s, from, to, radius) {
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
			d, ok := inside(pts[i], s)
			if !ok {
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
		v.Method = domain.VisitByRadius
		next = hit + 1
		if k == 0 {
			next = at + 1
		}
		beacons.advance(t)
		setVisitStatus(&v, t, in.Policy)
		out = append(out, v)
	}
	return out
}

// setVisitStatus задаёт отклонение DeltaS и статус посещения в момент t по
// плановому времени: ON_TIME в окне [-EarlyToleranceS, +LateToleranceS]
// включительно по точной разности, иначе EARLY или LATE; без планового
// времени - VISITED_NO_SCHEDULE.
func setVisitStatus(v *domain.StopVisit, t time.Time, pol domain.Policy) {
	if v.PlannedTime == nil {
		v.Status = domain.VisitNoSchedule
		return
	}
	delta := t.Sub(*v.PlannedTime)
	whole := roundAwayFromZero(delta)
	v.DeltaS = &whole
	switch {
	case delta < -time.Duration(pol.EarlyToleranceS)*time.Second:
		v.Status = domain.VisitEarly
	case delta > time.Duration(pol.LateToleranceS)*time.Second:
		v.Status = domain.VisitLate
	default:
		v.Status = domain.VisitOnTime
	}
}

// maybeInside сообщает, что в интервале [from, to] есть точка
// альтернативного источника, которая с учётом точности могла быть в радиусе
// остановки: тогда пропуск не доказан.
func maybeInside(pts []domain.Observation, s domain.StopOccurrence, from, to time.Time, radius float64) bool {
	for _, p := range pts {
		if !p.AlternativePosition() || p.EventTime.Before(from) || p.EventTime.After(to) {
			continue
		}
		if geo.DistanceM(*p.Pos, s.Pos)-accuracyMargin(p) <= radius {
			return true
		}
	}
	return false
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
