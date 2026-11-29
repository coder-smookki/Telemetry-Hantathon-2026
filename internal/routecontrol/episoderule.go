package routecontrol

import (
	"math"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// madToSigma - отношение медианы модуля нормальной величины к её
// стандартному отклонению: расстояние точки на трассе до линии - |N(0, σ²)|,
// поэтому σ = медиана / 0,6745.
const madToSigma = 0.6745

// episodeRule - правило подтверждения эпизода точек вне трассы (политика
// рейса): порог thr, удержание holdS, наименьшее число точек за порогом
// minPts, режим длительности mode, отбраковка по скорости изменения
// расстояния до всей линии (artifactMps, artifactK; 0 - выключена), проверка
// среднего (meanZ; 0 - выключена), разрыв наблюдений gapS и оценка шума
// ГЛОНАСС/GPS рейса sigma (м).
type episodeRule struct {
	thr, holdS, gapS float64
	minPts           int
	mode             domain.TraceConfirmMode
	artifactMps      float64
	artifactK        float64
	meanZ            float64
	sigma            float64
}

// newEpisodeRule строит правило эпизодов по политике pol и точкам рейса pts
// с привязками locs (для оценки шума traceNoiseM).
func newEpisodeRule(pol domain.Policy, pts []domain.Observation, locs []geo.Location) episodeRule {
	r := episodeRule{
		thr:         pol.TraceThresholdM,
		holdS:       float64(pol.TraceHoldS),
		gapS:        float64(pol.ObservationGapS),
		minPts:      pol.TraceMinPoints,
		mode:        pol.TraceConfirmMode,
		artifactMps: pol.TraceArtifactMaxMps,
		artifactK:   pol.TraceArtifactNoiseK,
		meanZ:       pol.TraceEpisodeMeanZ,
	}
	if r.minPts <= 0 {
		r.minPts = domain.DefaultTraceMinPoints
	}
	if r.artifactMps > 0 || r.meanZ > 0 {
		r.sigma = traceNoiseM(pts, locs, r.thr)
	}
	return r
}

// traceNoiseM оценивает шум ГЛОНАСС/GPS рейса σ в метрах по спутниковым
// точкам на трассе (расстояние строго меньше половины порога thr): медиана
// расстояния / 0,6745, не меньше TraceNoiseMinM; при числе таких точек меньше
// TraceNoiseMinOnRoutePoints - TraceNoiseDefaultM.
func traceNoiseM(pts []domain.Observation, locs []geo.Location, thr float64) float64 {
	var on []float64
	for i, o := range pts {
		if !o.AlternativePosition() && locs[i].DistanceM < thr/2 {
			on = append(on, locs[i].DistanceM)
		}
	}
	if len(on) < domain.TraceNoiseMinOnRoutePoints {
		return domain.TraceNoiseDefaultM
	}
	return math.Max(domain.TraceNoiseMinM, medianOf(on)/madToSigma)
}

// offM - нижняя граница расстояния точки i до допустимого участка трассы:
// расстояние минус заявленная точность альтернативного положения (для точки
// ГЛОНАСС/GPS - само расстояние).
func offM(pts []domain.Observation, locs []geo.Location, i int) float64 {
	return locs[i].DistanceM - accuracyMargin(pts[i])
}

// exitIndex возвращает индекс первой точки после последней точки эпизода за
// порогом, которая задаёт позднюю границу его конца (точка полосы
// гистерезиса или точка возврата на трассу), и -1, если такой точки нет
// (эпизод закрыт разрывом или не закрыт к концу окна).
func (ep *episode) exitIndex() int {
	switch {
	case ep.lastAbove < ep.last:
		return ep.lastAbove + 1
	case ep.nextOn >= 0 && !ep.closedByGap:
		return ep.nextOn
	}
	return -1
}

// entryIndex возвращает индекс точки перед первой точкой эпизода, которая
// задаёт раннюю границу его начала, и -1, если эпизод начался с первой
// точки окна или после разрыва наблюдений.
func (ep *episode) entryIndex() int {
	if ep.prevOn >= 0 && !ep.afterGapStart {
		return ep.prevOn
	}
	return -1
}

// durationS возвращает длительность эпизода для подтверждения по режиму
// политики: наблюдённую obsS (OBSERVED_SPAN), середину между obsS и
// максимальной maxS (ESTIMATED_DURATION) или интерполированное время за
// порогом (INTERPOLATED_SPAN, interpolatedS).
func (r episodeRule) durationS(pts []domain.Observation, locs []geo.Location, ep *episode, obsS, maxS float64) float64 {
	switch r.mode {
	case domain.ConfirmEstimatedDuration:
		return (obsS + maxS) / 2
	case domain.ConfirmInterpolatedSpan:
		return r.interpolatedS(pts, locs, ep)
	}
	return obsS
}

// interpolatedS оценивает время за порогом эпизода: момент пересечения
// порога при входе - линейная интерполяция расстояния между точкой перед
// эпизодом и первой точкой эпизода, при выходе - между последней точкой за
// порогом и следующей точкой (exitIndex). Без соседней точки (начало окна,
// разрыв, незакрытый эпизод) граница - сама точка эпизода, поэтому время
// без наблюдений не добавляется. Точка-сосед не ближе порога даёт границу в
// своём моменте.
func (r episodeRule) interpolatedS(pts []domain.Observation, locs []geo.Location, ep *episode) float64 {
	at := func(i int) float64 { return pts[i].EventTime.Sub(pts[ep.first].EventTime).Seconds() }
	x := func(i int) float64 { return offM(pts, locs, i) }
	f, la := ep.first, ep.lastAbove
	up := at(f)
	if p := ep.entryIndex(); p >= 0 {
		switch {
		case x(p) >= r.thr:
			up = at(p)
		case x(f) > x(p):
			up = at(p) + (r.thr-x(p))/(x(f)-x(p))*(at(f)-at(p))
		}
	}
	down := at(la)
	if j := ep.exitIndex(); j >= 0 {
		switch {
		case x(j) >= r.thr:
			down = at(j)
		case x(la) > x(j):
			down = at(la) + (x(la)-r.thr)/(x(la)-x(j))*(at(j)-at(la))
		}
	}
	return down - up
}

// artifact сообщает, что эпизод - выброс положения, а не сход: на входе (от
// точки перед эпизодом), внутри или на выходе (до exitIndex) расстояние до
// всей линии glob между соседними точками без разрыва меняется быстрее
// TraceArtifactMaxMps + TraceArtifactNoiseK × √2 × σ / Δt метров в секунду.
// Расстояние до всей линии меняется не быстрее, чем движется автобус, и
// автобус не удаляется от трассы и не возвращается на неё быстрее этого
// порога; скачок, отлёт и возврат дрейфа - удаляются. Расстояние с учётом
// прогресса для этой проверки не годится: оно скачком меняется при смене
// допустимого участка линии (пропуск ответвления или петли, проезд вдоль
// другого участка), хотя точка движется плавно. Изменение расстояния
// альтернативных положений уменьшается на их заявленную точность, чтобы
// отбраковка срабатывала только при доказанной невозможной скорости.
func (r episodeRule) artifact(pts []domain.Observation, glob []geo.Location, ep *episode) bool {
	if r.artifactMps <= 0 {
		return false
	}
	lo := ep.first
	if p := ep.entryIndex(); p >= 0 {
		lo = p
	}
	hi := ep.lastAbove
	if j := ep.exitIndex(); j >= 0 {
		hi = j
	}
	for a := lo; a < hi; a++ {
		dt := pts[a+1].EventTime.Sub(pts[a].EventTime).Seconds()
		if dt <= 0 || dt > r.gapS {
			continue
		}
		dd := math.Abs(glob[a+1].DistanceM-glob[a].DistanceM) - accuracyMargin(pts[a]) - accuracyMargin(pts[a+1])
		if dd/dt > r.artifactMps+r.artifactK*math.Sqrt2*r.sigma/dt {
			return true
		}
	}
	return false
}

// meanAbove проверяет среднее эпизода: среднее нижних границ расстояния
// всех точек эпизода от первой до последней (с полосой гистерезиса) минус
// TraceEpisodeMeanZ × σ / √n строго больше порога. Эпизод, который лишь
// задевает порог шумом у параллельной улицы, не подтверждается. При
// выключенной проверке - true.
func (r episodeRule) meanAbove(pts []domain.Observation, locs []geo.Location, ep *episode) bool {
	if r.meanZ <= 0 {
		return true
	}
	n := ep.last - ep.first + 1
	sum := 0.0
	for i := ep.first; i <= ep.last; i++ {
		sum += offM(pts, locs, i)
	}
	return sum/float64(n)-r.meanZ*r.sigma/math.Sqrt(float64(n)) > r.thr+distEpsM
}
