// Package routecontrol реализует независимый контроль трассы рейса:
// расстояние каждой точки до плановой линии, выделение каждого отдельного
// схода с интервалами неопределённости, разрывы наблюдений, критические
// стоянки и оценку критерия C.
package routecontrol

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// AlgorithmVersion - версия алгоритма контроля трассы, фиксируемая в решениях.
// trace-2: привязка с учётом прогресса, правило отлёта с быстрым возвратом,
// события качества GPS и идентификаторы событий по содержимому. trace-3:
// зоны помех ГЛОНАСС/GPS (участок зоны оценивается как разрыв наблюдений,
// причина - код зоны только для её части разрыва), точки счисления пути и
// Wi-Fi с заявленной точностью (двустороннее правило: точка, круг
// погрешности которой пересекает порог, не доказательство), явный конец
// рейса, объезд по одометру и требование полноты маршрута. trace-4 (волна 5):
// сход только после движения вдоль трассы, точки вне трассы до него -
// PRE_DEPARTURE, завершённый рейс без движения - C UNKNOWN с причиной
// NO_ROUTE_MOVEMENT (решение заказчика 5); пропуск участка во время разрыва
// (SECTION_SKIPPED, SECTION_UNOBSERVED); заморозка, повтор буфера, телепорт,
// переставленные оси и единицы скорости - события качества, а не
// доказательства; доказанный пропуск остановки, проезд между точками
// (PASSED_UNOBSERVED), выбор прохода по прогрессу и конец рейса на
// прибытии при сопоставлении остановок. trace-5 (исследование точности):
// подтверждение по интерполированному времени за порогом (INTERPOLATED_SPAN,
// от TraceMinPoints точек), отбраковка эпизодов с невозможной для автобуса
// скоростью изменения расстояния до трассы, проверка среднего расстояния
// эпизода и продолжение схода через разрыв до TraceBridgeGapS; при политике
// без этих настроек результаты равны trace-4.
const AlgorithmVersion = "trace-5"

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
// конце окна становятся событиями OBSERVATION_GAP. Zones - зоны помех
// ГЛОНАСС/GPS арендатора: спутниковые точки в действующей зоне не
// используются как доказательство. EndAlongM - явное положение конца рейса
// вдоль линии в метрах (RoutePattern.EndAlongM; 0 - не задано, прибытие по
// прежнему правилу; больше длины линии - конец линии): при явном конце
// прибытие засчитывается только по прогрессу до него.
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
	Zones        []domain.InterferenceZone
	EndAlongM    float64
}

// PointDistance - расстояние наблюдения до плановой линии и привязка вдоль
// неё с учётом прогресса рейса.
type PointDistance struct {
	EventID   string    `json:"event_id"`
	EventTime time.Time `json:"event_time"`
	DistanceM float64   `json:"distance_m"`
	AlongM    float64   `json:"along_m"`
}

// TraceResult - результат контроля трассы: подтверждённые нарушения (сходы
// OFF_ROUTE и пропуски участка SECTION_SKIPPED), неподтверждённые кандидаты
// (короче удержания), разрывы наблюдений, критические стоянки, события
// качества ГЛОНАСС/GPS (в том числе PRE_DEPARTURE - точки вне трассы до
// первого движения вдоль неё, которые сходом не считаются), покрытие,
// оценка критерия C, расстояния точек, наибольший подтверждённый прогресс по
// трассе, признак прибытия на конечную и момент точки прибытия EndAt
// (нулевой - прибытия не было), признак контроля с учётом прогресса
// (ProgressControlled = false: данные рейса не попали в зону отправления, и
// точки проверены только по расстоянию до всей линии) и момент MovementAt
// первой точки серии, в которой наблюдалось первое движение вдоль трассы
// (нулевой - движения не было). Подготовленные наблюдения окна (prepared)
// переиспользует сопоставление остановок того же рейса; unconfirmedAtGap -
// среди кандидатов есть односторонний кандидат у разрыва наблюдений в
// unconfirmedMarginM и дальше за порогом (route-12).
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
	EndAt              time.Time       `json:"end_at,omitzero"`
	ProgressControlled bool            `json:"progress_controlled"`
	MovementAt         time.Time       `json:"movement_at,omitzero"`

	prepared         preparedWindow
	unconfirmedAtGap bool
}

// episode - эпизод точек вне трассы: первая и последняя точки (last
// включает точки полосы гистерезиса выхода), последняя точка строго дальше
// порога lastAbove, точка на трассе до эпизода prevOn и после него nextOn
// (-1 - нет), наибольшее расстояние, участок трассы, доказательства, признаки
// закрытия разрывом и начала после разрыва, движения вдоль другого участка
// линии, а также объединённые разрывы внутри эпизода (route-12): их число
// joined и суммарная длительность joinedS.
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
	joined        int
	joinedS       float64
}

// unconfirmedMarginM - превышение порога схода, начиная с которого
// неподтверждённый кандидат у разрыва наблюдений делает критерий C
// неизвестным (UNCONFIRMED_DEVIATION, route-12): точка в 50 м и дальше за
// порогом - не шум положения у границы коридора.
const unconfirmedMarginM = 50.0

// DetectTrace выполняет контроль трассы по времени измерения с фактическим
// шагом между точками. После первой точки на трассе в зоне отправления
// каждая точка привязывается к линии с учётом прогресса рейса (см.
// trackProgress): расстояние точки - расстояние до участка линии,
// допустимого по уже пройденному пути, поэтому проезд вдоль другой части
// самопересекающейся линии вне порядка следования считается сходом; до
// этого точки проверяются по расстоянию до всей линии. Кандидат схода
// начинается с первой точки, удалённой от линии строго больше
// TraceThresholdM; выход - при расстоянии не больше TraceThresholdM -
// TraceExitHysteresisM. Сход подтверждается, если точек не меньше двух и
// длительность не меньше TraceHoldS: наблюдённая (режим OBSERVED_SPAN) или
// оценка по середине интервала неопределённости (режим
// ESTIMATED_DURATION); при TraceHoldS = 0 достаточно одной точки. Отлёт с
// возвратом быстрее VehicleMaxKmh признаётся выбросом положения (событие
// качества), а не сходом. Разрыв наблюдений длиннее ObservationGapS
// закрывает сход на последней точке и не продлевает нарушение через
// неизвестный интервал, кроме схода с разрывом внутри (route-12): точки вне
// трассы по обе стороны разрыва не длиннее TraceMaxGapS, по одну сторону
// линии и согласованные по прогрессу - один сход, подтверждённый при двух
// точках за порогом и времени между ними не меньше TraceHoldS. Кандидат,
// который стоит у разрыва только с одной стороны (односторонний) и уходит
// от линии на unconfirmedMarginM и дальше за порог, делает критерий C
// неизвестным с причиной UNCONFIRMED_DEVIATION: ТС могло оставаться вне
// трассы весь разрыв. Рейс считается завершённым при первом прибытии на
// конечную точку линии после прохождения половины длины: последующие
// манёвры на конечной не оцениваются; при явном EndAlongM прибытие - по
// прогрессу до этого положения.
//
// Движение вдоль трассы (решение заказчика 5): сход - только когда автобус
// ехал по трассе и ушёл с неё. Движение - серия точек в коридоре трассы с
// наблюдённой длительностью не меньше RouteMovementMinS и приростом
// прогресса не меньше RouteMovementMinM (firstMovement). Эпизоды точек вне
// трассы до первого движения (подача из парка, путь к начальной конечной)
// - события PRE_DEPARTURE среди событий качества, на критерий C не влияют.
// Автобус, который после движения ушёл с трассы и не вернулся, сходит. У
// завершённого рейса с точками, но без движения вдоль трассы (трек весь
// рейс рядом с линией, стоящий автобус) критерий C - UNKNOWN с причиной
// NO_ROUTE_MOVEMENT и разбор диспетчером, а не сход.
//
// Пропуск участка во время разрыва (route-03): для разрыва длиннее
// ObservationGapS между точками на трассе после начала контроля прогресса
// скорость прироста прогресса v = (прирост - TraceSkipToleranceM) /
// длительность. v выше VehicleMaxKmh - участок нельзя было проехать по
// трассе, нарушение SECTION_SKIPPED с участком (критерий C FAIL, причина
// SECTION_SKIPPED); v выше TraceGapServiceKmh - разрыв с подтипом
// SECTION_UNOBSERVED и участком, критерий C UNKNOWN (причина
// OBSERVATION_GAP) до досылки. Разрыв, концы которого на трассе ближе 50 м
// друг к другу, не длиннее 15 мин, - подтип STATIONARY_GAP (вероятная
// стоянка без передачи); правила критерия для него те же.
//
// Подозрительные точки (бэклог 16) - не доказательство ни схода, ни
// посещения: заморозка позиции, повтор буфера, участок телепорта,
// переставленные оси и формат ddmm (prepareWindow) исключаются, их интервал
// оценивается как разрыв, а событие качества объясняет исключение.
//
// Точки счисления пути и Wi-Fi - доказательство со своей точностью acc по
// двустороннему правилу: точка вне трассы, если d - acc больше порога, на
// трассе, если d + acc не больше порога (выход из схода - не больше порога
// минус гистерезис); точка, круг погрешности которой пересекает порог, не
// доказывает ни того, ни другого и исключается (событие LOW_ACCURACY), её
// интервал оценивается как разрыв наблюдений. Точка с точностью хуже
// AltMaxAccuracyM или без неё не используется (LOW_ACCURACY). Спутниковые
// точки в действующей зоне помех не используются (событие
// GNSS_INTERFERENCE), а интервал, в котором они лежат, оценивается как
// обычный разрыв: исключённые точки не делают решение строже, чем их
// отсутствие. Причина зоны (GNSS_INTERFERENCE или GNSS_GROUP_SPOOF для зоны
// групповой подмены) указывается, только когда критерий C стал неизвестным
// и в этом участвует интервал с точками зоны; часть интервала до первой и
// после последней точки зоны (с запасом половины ObservationGapS) - обычный
// разрыв и при длине больше TraceMaxGapS или нехватке покрытия даёт причину
// OBSERVATION_GAP.
//
// Критерий C: FAIL при подтверждённом сходе или пропуске участка (и, при
// RouteCompletionRequired, завершённом рейсе с движением вдоль трассы, не
// дошедшем до конечной без разрыва наблюдений в конце: событие
// ROUTE_NOT_COMPLETED); UNKNOWN при разрыве длиннее TraceMaxGapS, покрытии
// ниже CoverageMinPct от планового начала до прибытия (или конца окна),
// ненаблюдённом участке, завершённом рейсе без движения вдоль трассы,
// одностороннем кандидате у разрыва (UNCONFIRMED_DEVIATION) или трассе,
// доказанной в основном альтернативными положениями неразрешённых видов
// (ALT_EVIDENCE_ONLY, altEvidenceOnly); иначе PASS. События качества и
// стоянки не влияют на критерий C.
func DetectTrace(in TraceInput) (res TraceResult) {
	pol := in.Policy
	filter := newEvidenceFilter(pol, in.Zones)
	gapS := float64(pol.ObservationGapS)
	grossM := in.GrossErrorM
	if grossM <= 0 {
		grossM = defaultGrossErrorM
	}
	prepared := prepareWindow(in.Obs, in.WindowStart, in.WindowEnd, in.Line, pol, filter, grossM)
	window := prepared.obs
	var pts []domain.Observation
	var glob []geo.Location
	var hits []zoneHit
	zoned := map[string]string{}
	imprecise := map[string]bool{}
	unsure := map[string]bool{}
	res = TraceResult{Trace: domain.TriPass, prepared: prepared}
	for i, o := range window {
		res.Coverage.TotalPoints++
		if o.ReceivedAt.After(res.Coverage.LastReceivedAt) {
			res.Coverage.LastReceivedAt = o.ReceivedAt
		}
		if !o.UsableForGeometry() {
			continue
		}
		if r := filter.zoneReason(o); r != "" {
			zoned[o.EventID] = r
			hits = append(hits, zoneHit{at: o.EventTime, reason: r})
			continue
		}
		if filter.imprecise(o) {
			imprecise[o.EventID] = true
			continue
		}
		pts = append(pts, o)
		glob = append(glob, prepared.locs[i])
	}
	ids := eventIDs{}
	gross := map[string]bool{}
	excursion := map[string]bool{}
	var pre []domain.Event
	defer func() {
		q := qualityEvents(in.TripID, in.Line, window, qualityMarks{excursion: excursion, gross: gross, zoned: zoned, imprecise: imprecise, ambiguous: unsure}, gapS, ids)
		res.QualityEvents = sortedByLatestStart(append(q, pre...))
	}()
	spanStart := in.PlannedStart
	if spanStart.IsZero() || spanStart.Before(in.WindowStart) {
		spanStart = in.WindowStart
	}
	unknownNoEvidence := func() {
		res.Trace = domain.TriUnknown
		sp := splitGap(hits, spanStart, in.WindowEnd, gapS)
		res.Reasons = sp.reasons
		if len(res.Reasons) == 0 || sp.ordinaryGapS > 0 {
			res.Reasons = append(res.Reasons, domain.ReasonInsufficientEvidence)
		}
	}
	keep := 0
	for k, o := range pts {
		if glob[k].DistanceM > grossM {
			res.GrossErrors++
			gross[o.EventID] = true
			continue
		}
		pts[keep], glob[keep] = o, glob[k]
		keep++
	}
	pts, glob = pts[:keep], glob[:keep]
	res.Coverage.UsablePoints = len(pts)
	if len(pts) == 0 {
		unknownNoEvidence()
		return res
	}
	params := newTrackParams(pol, in.Line.Length(), in.PlannedStart, in.EndAlongM)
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
			unknownNoEvidence()
			return res
		}
	}
	res.Coverage.UsablePoints = len(pts)
	end := len(tr.locs)
	arrived := tr.arrival >= 0
	pts, glob = pts[:end], glob[:end]
	chain := chainOf(tr)
	res.ProgressM, res.Arrived, res.ProgressControlled = tr.progressM, arrived, tr.started
	if arrived {
		res.EndAt = pts[end-1].EventTime
	}
	var unsureAt []time.Time
	pts, glob, chain, unsureAt = dropAmbiguous(pts, glob, chain, pol.TraceThresholdM, unsure)
	res.Coverage.UsablePoints -= len(unsureAt)
	if len(pts) == 0 {
		unknownNoEvidence()
		return res
	}
	locs := chain.locs
	moveFrom := firstMovement(pts, locs, chain.on, chain.ctl, newMovementParams(pol))
	if moveFrom >= 0 {
		res.MovementAt = pts[moveFrom].EventTime
	}
	for i, o := range pts {
		res.Distances = append(res.Distances, PointDistance{EventID: o.EventID, EventTime: o.EventTime, DistanceM: locs[i].DistanceM, AlongM: locs[i].AlongM})
	}
	res.Coverage.FirstEventTime = pts[0].EventTime
	res.Coverage.LastEventTime = pts[len(pts)-1].EventTime
	maxGapS := float64(pol.TraceMaxGapS)
	var g gapTally
	attribute := func(from, to time.Time, dt float64) (string, gapSplit) {
		sp := g.add(hits, from, to, dt, gapS, maxGapS)
		var notes []string
		if len(sp.reasons) > 0 {
			notes = append(notes, "точки в зоне помех ГЛОНАСС/GPS исключены из доказательств")
		}
		if within(unsureAt, from, to) {
			notes = append(notes, "альтернативные точки с кругом погрешности через порог схода не доказывают положение")
		}
		return joinNotes(notes...), sp
	}
	sections := newSectionParams(pol, params)
	unobserved := false
	progress := math.Inf(-1)
	for i := 1; i < len(pts); i++ {
		if chain.onRoute(i - 1) {
			progress = math.Max(progress, locs[i-1].AlongM)
		}
		dt := pts[i].EventTime.Sub(pts[i-1].EventTime).Seconds()
		if dt <= gapS {
			res.Coverage.ObservedS += dt
			continue
		}
		res.Coverage.UnknownS += dt
		res.Coverage.GapCount++
		note, _ := attribute(pts[i-1].EventTime, pts[i].EventTime, dt)
		ev := domain.Event{
			ID:                ids.next(in.TripID, "gap", pts[i-1].EventTime),
			Type:              domain.EventObservationGap,
			TripID:            in.TripID,
			Start:             domain.TimeBound{Earliest: pts[i-1].EventTime, Latest: pts[i-1].EventTime},
			End:               domain.TimeBound{Earliest: pts[i].EventTime, Latest: pts[i].EventTime},
			ObservedDurationS: dt,
			MaxDurationS:      dt,
			Confirmed:         true,
			Evidence:          []string{pts[i-1].EventID, pts[i].EventID},
			Note:              note,
		}
		if chain.onRoute(i-1) && chain.onRoute(i) {
			switch from, to := progress, locs[i].AlongM; sections.classify(from, to, dt) {
			case transitionSkipped:
				res.Deviations = append(res.Deviations, sectionSkipped(in.TripID, pts[i-1], pts[i], from, to, ids))
			case transitionUnobserved:
				markUnobserved(&ev, from, to, dt)
				unobserved = true
			default:
				if stationaryGap(pts[i-1], pts[i]) {
					ev.Subtype = domain.SubtypeStationaryGap
				}
			}
		}
		res.Gaps = append(res.Gaps, ev)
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
	leadNote, trailNote := "", ""
	var trailSplit gapSplit
	if lead > gapS {
		res.Coverage.UnknownS += lead
		leadNote, _ = attribute(spanStart, first.EventTime, lead)
	}
	if trail > gapS {
		res.Coverage.UnknownS += trail
		trailNote, trailSplit = attribute(last.EventTime, spanEnd, trail)
	}
	if in.Finished && lead > gapS {
		ev := openGap(in.TripID, spanStart, first.EventTime, first.EventID, joinNotes("открытый разрыв: нет наблюдений от начала рейса до первой точки", leadNote), ids)
		res.Gaps = append([]domain.Event{ev}, res.Gaps...)
		res.Coverage.GapCount++
	}
	if in.Finished && trail > gapS {
		res.Gaps = append(res.Gaps, openGap(in.TripID, last.EventTime, spanEnd, last.EventID, joinNotes("открытый разрыв: нет наблюдений от последней точки до конца окна рейса", trailNote), ids))
		res.Coverage.GapCount++
	}
	pre = res.collectEpisodes(in, pts, locs, glob, moveFrom, in.Finished && trail > gapS, ids)
	res.collectDwells(in, pts, locs, glob, params, ids)
	incompleteUnknown := false
	if in.Finished && pol.RouteCompletionRequired && !arrived && moveFrom >= 0 {
		if rest := params.endM - res.ProgressM; rest > params.skipM {
			if trail > gapS {
				incompleteUnknown = true
			} else {
				res.Deviations = append(res.Deviations, routeIncomplete(in, last, res.ProgressM, params.endM, ids))
			}
		}
	}
	res.Deviations = sortedEvents(res.Deviations)
	noMovement := in.Finished && moveFrom < 0
	spanS := spanEnd.Sub(spanStart).Seconds()
	altOnly := altEvidenceOnly(pts, spanS, gapS, pol)
	gapRule := g.maxGapS > maxGapS
	coverRule := spanS > 0 && 100*res.Coverage.ObservedS/spanS < pol.CoverageMinPct
	ordinaryRule := g.maxOrdinaryS > maxGapS || (spanS-g.zoneS > 0 && 100*res.Coverage.ObservedS/(spanS-g.zoneS) < pol.CoverageMinPct)
	switch {
	case len(res.Deviations) > 0:
		res.Trace = domain.TriFail
		res.Reasons = deviationReasons(res.Deviations)
	case gapRule || coverRule || incompleteUnknown || unobserved || noMovement || altOnly || res.unconfirmedAtGap:
		res.Trace = domain.TriUnknown
		var reasons []string
		if noMovement {
			reasons = append(reasons, domain.ReasonNoRouteMovement)
		}
		if altOnly {
			reasons = append(reasons, domain.ReasonAltEvidenceOnly)
		}
		if res.unconfirmedAtGap {
			reasons = append(reasons, domain.ReasonUnconfirmedDeviation)
		}
		switch {
		case coverRule:
			reasons = append(reasons, g.zoneReasons...)
		case gapRule:
			reasons = append(reasons, g.longZoneReasons...)
		}
		if incompleteUnknown {
			for _, r := range trailSplit.reasons {
				reasons = appendOnce(reasons, r)
			}
			ordinaryRule = ordinaryRule || len(trailSplit.reasons) == 0 || trailSplit.ordinaryGapS > 0
		}
		if ordinaryRule || unobserved || len(reasons) == 0 {
			reasons = append(reasons, domain.ReasonObservationGap)
		}
		res.Reasons = reasons
	}
	return res
}

// altEvidenceOnly сообщает, что трасса рейса доказана в основном
// альтернативными положениями (счисление пути, Wi-Fi), вид которых не входит
// в Policy.AltAutoPassKinds. По решению заказчика 7 спутники вместе с
// работающей альтернативой - достаточное основание: альтернатива
// подтверждает участки, где спутники отказали (тоннель, глушение), а
// автоматический «Зачёт» только по альтернативе - настройка по источнику,
// по умолчанию выключенная. Правило по покрытию, а не по наличию точки
// (одна спутниковая точка среди сотен альтернативных не делает трассу
// спутниковой): доверенные точки - спутниковые и альтернативные разрешённых
// видов - должны сами покрывать не меньше CoverageMinPct отрезка оценки
// spanS (наблюдённое время - сумма шагов между соседними доверенными
// точками не длиннее gapS, как в правиле покрытия критерия C). Иначе, если
// среди доказательств есть альтернативные точки неразрешённых видов,
// критерий C не выполняется автоматически (UNKNOWN с причиной
// ALT_EVIDENCE_ONLY): рейс идёт на ручное решение диспетчера;
// подтверждённый сход остаётся сходом.
func altEvidenceOnly(pts []domain.Observation, spanS, gapS float64, pol domain.Policy) bool {
	blocked := func(o domain.Observation) bool {
		return o.AlternativePosition() && !slices.Contains(pol.AltAutoPassKinds, o.PositionKind())
	}
	if !slices.ContainsFunc(pts, blocked) {
		return false
	}
	trusted := 0.0
	var prev *domain.Observation
	for i := range pts {
		if blocked(pts[i]) {
			continue
		}
		if prev != nil {
			if dt := pts[i].EventTime.Sub(prev.EventTime).Seconds(); dt <= gapS {
				trusted += dt
			}
		}
		prev = &pts[i]
	}
	if spanS <= 0 {
		return trusted <= 0
	}
	return 100*trusted/spanS < pol.CoverageMinPct
}

// gapTally - накопленные по интервалам без доказательств величины решения
// по критерию C: наибольший интервал целиком (правило TraceMaxGapS
// действует одинаково, были ли точки исключены зоной или их не было),
// наибольший обычный участок и время участков зон (для выбора причины), коды
// причин зон всех интервалов и интервалов длиннее TraceMaxGapS.
type gapTally struct {
	maxGapS         float64
	maxOrdinaryS    float64
	zoneS           float64
	zoneReasons     []string
	longZoneReasons []string
}

// add учитывает интервал [from, to] длительностью dt без доказательств и
// возвращает его разбиение на участки зон и обычный разрыв (splitGap).
func (g *gapTally) add(hits []zoneHit, from, to time.Time, dt, gapS, maxGapS float64) gapSplit {
	g.maxGapS = math.Max(g.maxGapS, dt)
	sp := splitGap(hits, from, to, gapS)
	g.maxOrdinaryS = math.Max(g.maxOrdinaryS, sp.maxOrdinaryS)
	g.zoneS += sp.zoneS
	for _, r := range sp.reasons {
		g.zoneReasons = appendOnce(g.zoneReasons, r)
		if dt > maxGapS {
			g.longZoneReasons = appendOnce(g.longZoneReasons, r)
		}
	}
	return sp
}

// chainPoints - привязка точек по выбранной цепочке гипотезы: расстояние до
// допустимого по прогрессу участка и положение вдоль трассы, признак точки
// на трассе и признак начатого к точке контроля прогресса.
type chainPoints struct {
	locs []geo.Location
	on   []bool
	ctl  []bool
}

func chainOf(tr tracking) chainPoints {
	return chainPoints{locs: tr.locs, on: tr.on, ctl: tr.ctl}
}

// onRoute сообщает, что точка i - точка на трассе после начала контроля
// прогресса: её привязка вдоль трассы - прогресс рейса.
func (c chainPoints) onRoute(i int) bool { return c.on[i] && c.ctl[i] }

// dropAmbiguous исключает из доказательств точки альтернативных источников,
// круг погрешности которых пересекает порог схода thr по привязке с учётом
// прогресса: такая точка не доказывает ни сход, ни движение по трассе, и её
// интервал оценивается как разрыв наблюдений. Исключённые отмечаются в
// marks; возвращаются оставшиеся точки, их привязки ко всей линии и по
// цепочке и моменты исключённых.
func dropAmbiguous(pts []domain.Observation, glob []geo.Location, c chainPoints, thr float64, marks map[string]bool) ([]domain.Observation, []geo.Location, chainPoints, []time.Time) {
	var at []time.Time
	keep := 0
	for i, o := range pts {
		if ambiguous(c.locs[i].DistanceM, accuracyMargin(o), thr) {
			marks[o.EventID] = true
			at = append(at, o.EventTime)
			continue
		}
		pts[keep], glob[keep] = o, glob[i]
		c.locs[keep], c.on[keep], c.ctl[keep] = c.locs[i], c.on[i], c.ctl[i]
		keep++
	}
	return pts[:keep], glob[:keep], chainPoints{locs: c.locs[:keep], on: c.on[:keep], ctl: c.ctl[:keep]}, at
}

// sortedByLatestStart упорядочивает события по поздней границе начала, как
// события качества (qualityEvents).
func sortedByLatestStart(evs []domain.Event) []domain.Event {
	sort.SliceStable(evs, func(a, b int) bool { return evs[a].Start.Latest.Before(evs[b].Start.Latest) })
	return evs
}

// within сообщает, есть ли среди моментов ts (по возрастанию) момент
// строго внутри интервала (from, to).
func within(ts []time.Time, from, to time.Time) bool {
	for _, t := range ts {
		if t.After(from) && t.Before(to) {
			return true
		}
	}
	return false
}

// deviationReasons возвращает коды причин невыполнения критерия C по типам
// подтверждённых нарушений в порядке первого появления.
func deviationReasons(devs []domain.Event) []string {
	var out []string
	for _, d := range devs {
		switch d.Type {
		case domain.EventOdometerDetour:
			out = appendOnce(out, domain.ReasonOdometerDetour)
		case domain.EventRouteIncomplete:
			out = appendOnce(out, domain.ReasonRouteNotCompleted)
		case domain.EventSectionSkipped:
			out = appendOnce(out, domain.ReasonSectionSkipped)
		default:
			out = appendOnce(out, domain.ReasonOffRoute)
		}
	}
	return out
}

// routeIncomplete строит событие ROUTE_NOT_COMPLETED завершённого рейса,
// который не дошёл до конечной: непройденный участок трассы от прогресса
// progressM до конца рейса endM; начало - последняя точка-доказательство,
// конец - конец окна рейса.
func routeIncomplete(in TraceInput, last domain.Observation, progressM, endM float64, ids eventIDs) domain.Event {
	from, to := progressM, endM
	dur := in.WindowEnd.Sub(last.EventTime).Seconds()
	return domain.Event{
		ID:                ids.next(in.TripID, "incomplete", last.EventTime),
		Type:              domain.EventRouteIncomplete,
		TripID:            in.TripID,
		Start:             domain.TimeBound{Earliest: last.EventTime, Latest: last.EventTime},
		End:               domain.TimeBound{Earliest: in.WindowEnd, Latest: in.WindowEnd},
		ObservedDurationS: dur,
		MaxDurationS:      dur,
		RouteFromM:        &from,
		RouteToM:          &to,
		Confirmed:         true,
		Evidence:          []string{last.EventID},
		Note:              fmt.Sprintf("рейс не дошёл до конечной: не пройдено %.0f м трассы", endM-progressM),
	}
}

// joinNotes объединяет непустые пояснения через "; ".
func joinNotes(notes ...string) string {
	var keep []string
	for _, n := range notes {
		if n != "" {
			keep = append(keep, n)
		}
	}
	return strings.Join(keep, "; ")
}

// collectEpisodes выделяет эпизоды точек вне трассы. Эпизод, начавшийся
// после первого движения вдоль трассы (точка moveFrom), - сход или кандидат
// (addEpisode); эпизод до него (или любой эпизод рейса без движения,
// moveFrom < 0) - подача PRE_DEPARTURE, которая возвращается и на критерий
// C не влияет (решение заказчика 5). Разрыв наблюдений длиннее
// ObservationGapS закрывает эпизод, кроме случая route-12: если точка сразу
// после разрыва тоже вне трассы, разрыв не длиннее TraceMaxGapS, обе
// стороны после первого движения, по одну сторону линии и согласованы по
// прогрессу (joinable), это один сход с разрывом внутри. openTail - рейс
// завершён и после последней точки до конца окна оценки разрыв длиннее
// ObservationGapS: незакрытый к концу окна эпизод тоже стоит у разрыва.
func (res *TraceResult) collectEpisodes(in TraceInput, pts []domain.Observation, locs, glob []geo.Location, moveFrom int, openTail bool, ids eventIDs) []domain.Event {
	pol := in.Policy
	thr := pol.TraceThresholdM
	exit := thr - pol.TraceExitHysteresisM
	gapS := float64(pol.ObservationGapS)
	rule := newEpisodeRule(pol, pts, locs)
	var pre []domain.Event
	var ep *episode
	closeEp := func(nextOn int) {
		ep.nextOn = nextOn
		if moveFrom < 0 || ep.first < moveFrom {
			pre = append(pre, preDeparture(episodeEvent(in, pts, locs, ep, rule), ids))
		} else {
			res.addEpisode(in, pts, locs, glob, ep, rule, openTail, ids)
		}
		ep = nil
	}
	extend := func(i int, d float64) {
		ep.last, ep.lastAbove = i, i
		ep.maxD = math.Max(ep.maxD, d)
		ep.minAl = math.Min(ep.minAl, locs[i].AlongM)
		ep.maxAl = math.Max(ep.maxAl, locs[i].AlongM)
		ep.evidence = append(ep.evidence, pts[i].EventID)
		ep.outOfSequence = ep.outOfSequence || nearOtherPart(d, glob[i], thr)
	}
	for i := range pts {
		d := locs[i].DistanceM
		acc := accuracyMargin(pts[i])
		off := d - acc
		dt := 0.0
		if i > 0 {
			dt = pts[i].EventTime.Sub(pts[i-1].EventTime).Seconds()
		}
		gapBefore := dt > gapS
		if ep != nil && gapBefore {
			if off > thr+distEpsM && moveFrom >= 0 && ep.first >= moveFrom && joinable(in, pts, locs, ep.lastAbove, i, dt) {
				ep.joined++
				ep.joinedS += dt
				extend(i, d)
				continue
			}
			ep.closedByGap = true
			closeEp(i)
		}
		if ep == nil {
			if off > thr+distEpsM {
				ep = &episode{first: i, last: i, lastAbove: i, prevOn: i - 1, maxD: d, minAl: locs[i].AlongM, maxAl: locs[i].AlongM, afterGapStart: gapBefore || i == 0}
				ep.evidence = append(ep.evidence, pts[i].EventID)
				ep.outOfSequence = nearOtherPart(d, glob[i], thr)
			}
			continue
		}
		if d+acc <= exit+distEpsM {
			closeEp(i)
			continue
		}
		ep.last = i
		if off <= thr+distEpsM {
			continue
		}
		extend(i, d)
	}
	if ep != nil {
		closeEp(-1)
	}
	return pre
}

// joinable сообщает, что точка j вне трассы сразу после разрыва
// длительностью gapS продолжает эпизод, последняя точка которого за порогом -
// i (route-12): разрыв не длиннее TraceMaxGapS, обе точки по одну сторону
// линии, а прогресс между ними не отступает больше TraceBacktrackM и не
// растёт быстрее VehicleMaxKmh сверх TraceSkipToleranceM.
func joinable(in TraceInput, pts []domain.Observation, locs []geo.Location, i, j int, gapS float64) bool {
	p := newTrackParams(in.Policy, in.Line.Length(), in.PlannedStart, in.EndAlongM)
	if gapS > float64(in.Policy.TraceMaxGapS) {
		return false
	}
	if in.Line.Side(*pts[i].Pos, locs[i])*in.Line.Side(*pts[j].Pos, locs[j]) <= 0 {
		return false
	}
	gain := locs[j].AlongM - locs[i].AlongM
	span := pts[j].EventTime.Sub(pts[i].EventTime).Seconds()
	return gain >= -p.backM && gain <= p.skipM+p.vmaxMps*span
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

// addEpisode оценивает эпизод схода (episodeEvent) и добавляет его в
// подтверждённые сходы или в кандидаты. Эпизод, прошедший удержание, остаётся
// неподтверждённым кандидатом с пояснением и на критерий C не влияет, если
// скорость изменения расстояния до всей линии невозможна для автобуса
// (episodeRule.artifact: выброс положения) или среднее расстояние эпизода с
// учётом шума не дальше порога (episodeRule.meanAbove). Кандидат, не
// прошедший удержание, у разрыва наблюдений (закрыт разрывом, начался после
// разрыва или не закрыт к концу окна завершённого рейса при открытом разрыве
// в конце, openTail) с наибольшим расстоянием не меньше порога плюс
// unconfirmedMarginM - односторонний: ТС могло оставаться вне трассы весь
// разрыв, поэтому он отмечает unconfirmedAtGap (критерий C неизвестен,
// UNCONFIRMED_DEVIATION, route-12). Выброс и шум у порога этого не делают:
// их точки не доказывают положение вне трассы.
func (res *TraceResult) addEpisode(in TraceInput, pts []domain.Observation, locs, glob []geo.Location, ep *episode, rule episodeRule, openTail bool, ids eventIDs) {
	ev := episodeEvent(in, pts, locs, ep, rule)
	held := ev.Confirmed
	if ev.Confirmed && rule.artifact(pts, glob, ep) {
		ev.Confirmed = false
		ev.Note = joinNotes(ev.Note, "скорость удаления от трассы или возврата на неё невозможна для автобуса: выброс положения, а не сход")
	}
	if ev.Confirmed && !rule.meanAbove(pts, locs, ep) {
		ev.Confirmed = false
		ev.Note = joinNotes(ev.Note, "среднее расстояние эпизода с учётом шума ГЛОНАСС/GPS не дальше порога")
	}
	if ev.Confirmed {
		ev.ID = ids.next(in.TripID, "off", ev.Start.Latest)
		res.Deviations = append(res.Deviations, ev)
		return
	}
	ev.ID = ids.next(in.TripID, "cand", ev.Start.Latest)
	res.Unconfirmed = append(res.Unconfirmed, ev)
	atGap := ep.closedByGap || ep.afterGapStart || (ep.nextOn < 0 && openTail)
	if !held && atGap && ep.maxD >= in.Policy.TraceThresholdM+unconfirmedMarginM-distEpsM {
		res.unconfirmedAtGap = true
	}
}

// episodeEvent строит событие OFF_ROUTE эпизода без идентификатора.
// Доказательства, наблюдённая длительность и конец схода считаются только
// по точкам строго дальше порога; точки полосы гистерезиса выхода лишь
// продлевают эпизод и задают позднюю границу конца (первая точка после
// последней точки за порогом). Эпизод вдоль другого участка линии получает
// подтип OUT_OF_SEQUENCE (route-14). У схода с разрывом внутри (route-12)
// наблюдённая длительность - только наблюдённые части (без объединённых
// разрывов), наибольшая - весь интервал. Эпизод проходит удержание
// (Confirmed), если длительность по режиму политики (episodeRule.durationS;
// для схода с разрывом внутри наблюдённая длительность берётся от первой до
// последней точки за порогом вместе с разрывом) не меньше TraceHoldS и точек
// за порогом не меньше TraceMinPoints (при TraceHoldS = 0 достаточно одной);
// проверки выброса и среднего выполняет addEpisode.
func episodeEvent(in TraceInput, pts []domain.Observation, locs []geo.Location, ep *episode, rule episodeRule) domain.Event {
	first, last := pts[ep.first].EventTime, pts[ep.lastAbove].EventTime
	ev := domain.Event{
		Type:              domain.EventOffRoute,
		TripID:            in.TripID,
		Start:             domain.TimeBound{Earliest: first, Latest: first},
		End:               domain.TimeBound{Earliest: last, Latest: last},
		ObservedDurationS: math.Max(0, last.Sub(first).Seconds()-ep.joinedS),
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
	observed := ev.ObservedDurationS
	if ep.joined > 0 {
		observed = last.Sub(first).Seconds()
	}
	dur := rule.durationS(pts, locs, ep, observed, ev.MaxDurationS)
	ev.Confirmed = rule.holdS == 0 || (dur >= rule.holdS && len(ep.evidence) >= rule.minPts)
	var notes []string
	if ep.afterGapStart {
		notes = append(notes, "начало после разрыва наблюдений")
	}
	if ep.joined > 0 {
		notes = append(notes, "сход с разрывом внутри: по обе стороны разрыва ТС вне трассы")
	}
	if ep.closedByGap {
		notes = append(notes, "закрыт перед разрывом наблюдений")
	}
	if ep.nextOn < 0 && !ep.closedByGap {
		notes = append(notes, "не закрыт к концу окна рейса")
	}
	if ep.outOfSequence {
		notes = append(notes, "движение вдоль другого участка трассы вне порядка следования")
		ev.Subtype = domain.SubtypeOutOfSequence
	}
	ev.Note = strings.Join(notes, "; ")
	return ev
}

func (res *TraceResult) collectDwells(in TraceInput, pts []domain.Observation, locs, glob []geo.Location, p trackParams, ids eventIDs) {
	limit := float64(in.Policy.LongDwellS)
	if limit <= 0 {
		return
	}
	start := -1
	flush := func(end int) {
		if start < 0 || end <= start {
			start = -1
			return
		}
		dur := pts[end].EventTime.Sub(pts[start].EventTime).Seconds()
		al := locs[start].AlongM
		g := glob[start].AlongM
		atTerminal := al <= terminalRadiusM || p.nearEnd(al) || g <= terminalRadiusM || p.nearEnd(g)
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
