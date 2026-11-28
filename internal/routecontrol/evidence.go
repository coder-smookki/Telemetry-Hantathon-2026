package routecontrol

import (
	"math"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// defaultAltMaxAccuracyM - наихудшая заявленная точность точки счисления
// пути или Wi-Fi, при которой точка ещё доказательство положения, если
// Policy.AltMaxAccuracyM не задан. 150 м - половина типичного расстояния
// между остановками и полтора порога схода 100 м: с худшей точностью точка
// не отличает соседнюю улицу от трассы.
const defaultAltMaxAccuracyM = 150.0

// evidenceFilter отбирает доказательства положения среди наблюдений,
// пригодных по признакам качества: спутниковые точки в действующих зонах
// помех исключаются, альтернативные точки без заявленной точности или с
// точностью хуже предела не используются.
type evidenceFilter struct {
	zones   []domain.InterferenceZone
	altMaxM float64
}

func newEvidenceFilter(pol domain.Policy, zones []domain.InterferenceZone) evidenceFilter {
	f := evidenceFilter{zones: zones, altMaxM: pol.AltMaxAccuracyM}
	if f.altMaxM <= 0 {
		f.altMaxM = defaultAltMaxAccuracyM
	}
	return f
}

// zoneReason возвращает код причины для спутниковой точки o в действующей
// зоне помех по виду зоны (InterferenceZone.ReasonCode): ReasonGNSSGroupSpoof
// для зоны групповой подмены, ReasonGNSSInterference для остальных; если
// точка лежит в зонах обоих видов, побеждают помехи. Текст причины зоны на
// код не влияет. Пустая строка - точка вне зон или координата не
// спутниковая. Альтернативные источники от глушения ГЛОНАСС/GPS не зависят и
// в зонах остаются доказательством.
func (f evidenceFilter) zoneReason(o domain.Observation) string {
	if o.Pos == nil || o.EventTime.IsZero() || o.AlternativePosition() {
		return ""
	}
	found := ""
	for _, z := range f.zones {
		if z.RadiusM <= 0 || !z.ActiveAt(o.EventTime) || geo.DistanceM(z.Center, *o.Pos) > z.RadiusM {
			continue
		}
		if code := z.ReasonCode(); code != domain.ReasonGNSSGroupSpoof {
			return code
		}
		found = domain.ReasonGNSSGroupSpoof
	}
	return found
}

// imprecise сообщает, что точка альтернативного источника не является
// доказательством: точность не передана или хуже предела.
func (f evidenceFilter) imprecise(o domain.Observation) bool {
	return o.AlternativePosition() && (o.AccuracyM == nil || *o.AccuracyM > f.altMaxM)
}

// accuracyMargin возвращает погрешность положения точки при проверке
// трассы и остановок: заявленная точность для альтернативного источника и
// ноль для ГЛОНАСС/GPS (правило заказчика d > порога; семантика точности
// трекера не подтверждена).
func accuracyMargin(o domain.Observation) float64 {
	if o.AlternativePosition() && o.AccuracyM != nil {
		return *o.AccuracyM
	}
	return 0
}

// ambiguous сообщает, что точка с расстоянием d до допустимого участка
// трассы и погрешностью acc не доказывает ни сход, ни движение по трассе:
// круг погрешности пересекает порог thr (d - acc <= thr < d + acc). Для
// точки ГЛОНАСС/GPS (acc = 0) это невозможно.
func ambiguous(d, acc, thr float64) bool {
	return acc > 0 && d-acc <= thr+distEpsM && d+acc > thr+distEpsM
}

// zoneHit - момент спутниковой точки, исключённой зоной помех, и код
// причины зоны.
type zoneHit struct {
	at     time.Time
	reason string
}

// gapSplit - разбиение интервала без доказательств положения на участки
// зон помех и обычный разрыв: zoneS - длительность участков зон в
// секундах, maxOrdinaryS - наибольший обычный участок, ordinaryGapS -
// суммарная длительность обычных участков длиннее шага без разрыва,
// reasons - коды причин зон в порядке первого появления.
type gapSplit struct {
	zoneS        float64
	maxOrdinaryS float64
	ordinaryGapS float64
	reasons      []string
}

// splitGap делит интервал [from, to] без доказательств по исключённым
// зонами точкам hits (упорядочены по времени). Точки, соседние из которых
// не дальше gapS секунд друг от друга, образуют серию; участок зоны -
// серия с запасом gapS/2 с каждой стороны (половина наибольшего шага без
// разрыва), обрезанный по [from, to]. Остальное время интервала - обычный
// разрыв: зона не поглощает пропажу связи до или после неё.
func splitGap(hits []zoneHit, from, to time.Time, gapS float64) gapSplit {
	var s gapSplit
	half := time.Duration(gapS / 2 * float64(time.Second))
	cursor := from
	ordinary := func(a, b time.Time) {
		d := b.Sub(a).Seconds()
		if d <= 0 {
			return
		}
		s.maxOrdinaryS = math.Max(s.maxOrdinaryS, d)
		if d > gapS {
			s.ordinaryGapS += d
		}
	}
	var runStart, runEnd time.Time
	open := false
	flush := func() {
		a, b := runStart.Add(-half), runEnd.Add(half)
		if a.Before(cursor) {
			a = cursor
		}
		if b.After(to) {
			b = to
		}
		ordinary(cursor, a)
		if b.After(a) {
			s.zoneS += b.Sub(a).Seconds()
			cursor = b
		}
		open = false
	}
	for _, h := range hits {
		if h.at.Before(from) || h.at.After(to) {
			continue
		}
		s.reasons = appendOnce(s.reasons, h.reason)
		if open && h.at.Sub(runEnd).Seconds() > gapS {
			flush()
		}
		if !open {
			runStart, open = h.at, true
		}
		runEnd = h.at
	}
	if open {
		flush()
	}
	ordinary(cursor, to)
	return s
}

func appendOnce(list []string, s string) []string {
	for _, x := range list {
		if x == s {
			return list
		}
	}
	return append(list, s)
}
