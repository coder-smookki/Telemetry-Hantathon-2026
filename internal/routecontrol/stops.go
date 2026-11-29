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
// вхождению в UTC или nil. Obs упорядочены по времени измерения. Line -
// линия направления; точки дальше 5000 м от неё не считаются наблюдением
// положения. Line может быть nil. Beacons - посещения остановок по
// Bluetooth-маякам устройства рейса; Zones - зоны помех ГЛОНАСС/GPS,
// спутниковые точки в которых не являются наблюдением положения. Trace -
// результат DetectTrace того же рейса (нужен прибытием, привязкой точек
// вдоль трассы и исключёнными точками); nil - MatchStops сам выполняет
// контроль трассы по этим же данным, если Line задана. CoverageKnown с
// волны 5 не используется: пропуск остановки без планового времени
// доказывается так же, как с ним (поле оставлено для совместимости
// вызывающих).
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
	Trace         *TraceResult
}

// MatchStops сопоставляет вхождения остановок с наблюдениями только по
// радиусу StopRadiusM (граница включительно), строго в порядке следования:
// каждое вхождение использует первое наблюдение в радиусе после
// наблюдения, засчитанного предыдущему вхождению, поэтому одна точка не
// засчитывается двум остановкам. Для начальной остановки фактическим
// временем считается отправление (последняя точка первого пребывания в
// радиусе), для остальных - прибытие (решение заказчика 6: одно время на
// остановку). Отклонение от плана в окне [-EarlyToleranceS,
// +LateToleranceS] включительно даёт ON_TIME, иначе EARLY или LATE;
// сравнение выполняется по точной разности времён, включая доли секунды.
// DeltaS - отклонение в целых секундах с округлением от нуля, так что целое
// значение никогда не попадает в окно, если точное вне окна.
//
// Доказательства (бэклог 15): используются только точки, которые контроль
// трассы оставил доказательством (без выбросов отлёта, грубых ошибок,
// заморозки, повтора буфера, телепорта, точек зон помех), и только до конца
// рейса: при прибытии на конечную - до точки прибытия и следующих за ней
// точек первого пребывания в радиусе конечной остановки; поездка в парк по
// той же улице посещений не даёт. Если линия проходит мимо остановки
// несколько раз (петли, развороты, встречная сторона улицы), точка в
// радиусе засчитывается вхождению, только если её привязка вдоль трассы с
// учётом прогресса лежит не дальше StopRadiusM + 100 м от положения
// вхождения на линии по порядку следования (stopAlongs).
//
// Непосещённое вхождение на завершённом рейсе получает MISSED, только если
// отсутствие доказано на всём окне допуска (у остановки без планового
// времени - на всём окне рейса до его конца), см. stopMatcher.absence:
// ни одна точка окна не лежит в радиусе (даже занятая соседним вхождением),
// ни одна альтернативная точка с учётом точности не могла быть в радиусе, и
// на каждом интервале между соседними точками ТС не могло побывать в
// радиусе - при шаге не длиннее ObservationGapS прямая между точками
// проходит дальше радиуса с запасом на шум положения, при более длинном
// шаге радиус недостижим со скоростью VehicleMaxKmh. Способ доказательства
// записывается в MissProof. Если ТС могло пройти радиус между двумя
// соседними точками на трассе по обе стороны положения остановки, статус -
// PASSED_UNOBSERVED с интервалом PassBounds; иначе UNKNOWN. На
// незавершённом рейсе - PENDING.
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
	m := newStopMatcher(in)
	beacons := newBeaconMatcher(in)
	out := make([]domain.StopVisit, 0, len(in.Stops))
	next := 0
	pts := m.pts
	for k, s := range in.Stops {
		v := domain.StopVisit{Seq: s.Seq, StopID: s.StopID, Name: s.Name, IsCheckpoint: s.IsCheckpoint}
		if k < len(in.Planned) && !in.Planned[k].IsZero() {
			p := in.Planned[k]
			v.PlannedTime = &p
		}
		hit := -1
		minD := 0.0
		for i := next; i < len(pts); i++ {
			if d, ok := m.inside(i, k); ok {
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
			switch {
			case !in.Finished:
				v.Status = domain.VisitPending
			default:
				from, to := in.WindowStart, m.endAt
				if v.PlannedTime != nil {
					from = v.PlannedTime.Add(-time.Duration(in.Policy.EarlyToleranceS) * time.Second)
					to = v.PlannedTime.Add(time.Duration(in.Policy.LateToleranceS) * time.Second)
				}
				a := m.absence(k, from, to)
				v.Status, v.MissProof, v.PassBounds = a.status, a.proof, a.pass
			}
			out = append(out, v)
			continue
		}
		at := hit
		for i := hit + 1; i < len(pts); i++ {
			d, ok := m.inside(i, k)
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

// roundAwayFromZero переводит длительность в целые секунды с округлением от
// нуля: -600,2 с -> -601, 900,4 с -> 901, ровно 900 с -> 900.
func roundAwayFromZero(d time.Duration) int {
	s := d.Seconds()
	if s < 0 {
		return int(math.Floor(s))
	}
	return int(math.Ceil(s))
}
