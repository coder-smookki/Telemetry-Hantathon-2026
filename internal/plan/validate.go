package plan

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// Коды замечаний проверки плана (domain.PlanIssue.Code, бэклог 7). Ошибка
// блокирует публикацию плана и запуск ядра, предупреждение записывается в
// план.
const (
	// IssuePlanInvalid - неверные поля плана: пояс, дата обслуживания,
	// начало суток, повтор идентификатора варианта (ошибка).
	IssuePlanInvalid = "PLAN_INVALID"
	// IssueShapeInvalid - линия варианта не строится: меньше двух различных
	// вершин или координаты вне диапазона (ошибка).
	IssueShapeInvalid = "SHAPE_INVALID"
	// IssueShapeLongSegment - отрезок между соседними вершинами линии длиннее
	// 1 км: возможна ошибочная вершина (предупреждение; длинный прямой
	// участок дороги геометрией не отличить от ошибки).
	IssueShapeLongSegment = "SHAPE_LONG_SEGMENT"
	// IssueEndAlongInvalid - явный конец рейса (EndAlongM) вне линии
	// (ошибка).
	IssueEndAlongInvalid = "END_ALONG_INVALID"
	// IssueStopsNotOnRoute - медиана расстояний остановок до линии больше
	// 100 м: файл остановок не от этого маршрута (ошибка).
	IssueStopsNotOnRoute = "STOPS_NOT_ON_ROUTE"
	// IssueStopFarFromLine - остановка дальше радиуса посещения минус 20 м
	// от линии: посещение невозможно без схода (ошибка); дальше 50 м -
	// предупреждение.
	IssueStopFarFromLine = "STOP_FAR_FROM_LINE"
	// IssueStopAxesSwapped - остановка далеко от линии, а с переставленными
	// широтой и долготой лежит у линии: оси переставлены в этой строке
	// (ошибка).
	IssueStopAxesSwapped = "STOP_AXES_SWAPPED"
	// IssueStopDuplicate - соседние вхождения остановок с одним StopID или
	// в одной точке (ошибка).
	IssueStopDuplicate = "STOP_DUPLICATE"
	// IssueStopOutOfOrder - остановка лежит на линии раньше предыдущей
	// остановки, номера вхождений не возрастают (ошибка).
	IssueStopOutOfOrder = "STOP_OUT_OF_ORDER"
	// IssueStopAlongMismatch - сохранённое DistAlongM расходится с
	// положением по порядку следования больше чем на 100 м
	// (предупреждение: план собран прежней версией импорта).
	IssueStopAlongMismatch = "STOP_ALONG_MISMATCH"
	// IssueLineReversed - первая остановка у конца линии, последняя - у
	// начала: линия задана против направления (ошибка).
	IssueLineReversed = "LINE_REVERSED"
	// IssueLineBeforeFirstStop - линия начинается дальше зоны отправления
	// до первой остановки (предупреждение).
	IssueLineBeforeFirstStop = "LINE_BEFORE_FIRST_STOP"
	// IssueLinePastLastStop - линия продолжается после последней остановки
	// дольше радиуса посещения; в пояснении сказано, возвращается ли она к
	// остановке (обратная линия CTRL-RZV, вопрос заказчику открыт).
	// Только предупреждение: обрезка конца рейса (TrimPastLastStop)
	// выключена по умолчанию.
	IssueLinePastLastStop = "LINE_PAST_LAST_STOP"
	// IssuePrematureArrival - после половины линии есть участок ближе
	// радиуса конечной к концу рейса: прибытие может быть засчитано раньше
	// конца (предупреждение).
	IssuePrematureArrival = "PREMATURE_ARRIVAL_ZONE"
	// IssueLineSelfOverlap - участки линии длиннее 300 м совпадают с другим
	// участком той же линии (повторный проход или тупик; предупреждение).
	IssueLineSelfOverlap = "LINE_SELF_OVERLAP"
	// IssueSegmentSpeed - плановая скорость между соседними остановками
	// выше предела (60 км/ч по умолчанию; предупреждение).
	IssueSegmentSpeed = "SEGMENT_SPEED_HIGH"
	// IssueNoCheckpoints - критерий A включён, а у варианта с рейсами нет
	// КП (B06, stops-18; ошибка).
	IssueNoCheckpoints = "NO_CHECKPOINTS"
	// IssueCheckpointNoTime - у КП нет планового времени хотя бы в одном
	// рейсе при включённом критерии A (ошибка).
	IssueCheckpointNoTime = "CHECKPOINT_NO_TIME"
	// IssueTripInvalid - рейс без идентификатора, с неизвестным вариантом,
	// неверной датой или неверными плановыми временами (ошибка).
	IssueTripInvalid = "TRIP_INVALID"
	// IssueTripDuplicate - повтор идентификатора рейса (ошибка).
	IssueTripDuplicate = "TRIP_DUPLICATE"
	// IssueTripOverlap - рейсы одного ТС или одного выхода пересекаются по
	// плановому времени или совпадают (stops-05; ошибка). Рейсы встык
	// допустимы.
	IssueTripOverlap = "TRIP_OVERLAP"
	// IssueSchemeInvalid - временная схема без исходного варианта, причины,
	// с пустым или пересекающимся с другой схемой интервалом (ошибка).
	IssueSchemeInvalid = "SCHEME_INVALID"
	// IssueCalendarInvalid - неверный календарь обслуживания (ошибка).
	IssueCalendarInvalid = "CALENDAR_INVALID"
	// IssueScheduleInvalid - неверная строка расписания (ошибка).
	IssueScheduleInvalid = "SCHEDULE_INVALID"
)

// Пороги проверки плана по умолчанию.
const (
	// DefaultStopRadiusM - радиус посещения остановки, если в настройках
	// проверки он не задан (решение заказчика, 200 м).
	DefaultStopRadiusM = 200.0
	// DefaultMaxSegmentKmh - предел плановой скорости между остановками.
	DefaultMaxSegmentKmh = 60.0
	// stopNearLineM - остановка дальше этого от линии даёт предупреждение.
	stopNearLineM = 50.0
	// stopReachMarginM - запас до радиуса посещения: остановка дальше
	// радиуса минус запас от линии недостижима без схода.
	stopReachMarginM = 20.0
	// medianStopFarM - медиана расстояний остановок до линии, после
	// которой файл остановок считается не от этого маршрута.
	medianStopFarM = 100.0
	// longSegmentM - отрезок линии длиннее этого даёт предупреждение.
	longSegmentM = 1000.0
	// duplicateStopM - соседние вхождения ближе этого - одна остановка.
	duplicateStopM = 5.0
	// alongMismatchM - расхождение сохранённого DistAlongM с положением по
	// порядку следования, после которого выдаётся предупреждение.
	alongMismatchM = 100.0
	// departureZoneExtraM - зона отправления: радиус остановки плюс 300 м.
	departureZoneExtraM = 300.0
	// sampleStepM - шаг выборки точек линии для геометрических проверок.
	sampleStepM = 10.0
	// overlapNearM - точка линии ближе этого к другому участку линии -
	// совпадающий участок.
	overlapNearM = 30.0
	// overlapExcludeM - окрестность точки вдоль линии, которая не считается
	// другим участком.
	overlapExcludeM = 150.0
	// overlapMinM - наименьшая длина совпадающего участка в замечании.
	overlapMinM = 300.0
	// minPlannedStepS - плановые времена с точностью до минуты: шаг меньше
	// минуты считается минутой при расчёте скорости.
	minPlannedStepS = 60.0
	// listLimit - сколько рейсов перечисляется в одном замечании.
	listLimit = 5
)

// ValidateOptions - настройки проверки плана. StopRadiusM - радиус
// посещения остановки (0 - DefaultStopRadiusM); CheckpointsRequired -
// включён критерий A (тогда у каждого варианта с рейсами должен быть КП, а
// у каждого КП - плановое время в каждом рейсе, B06); MaxSegmentKmh -
// предел плановой скорости между остановками (0 - DefaultMaxSegmentKmh).
type ValidateOptions struct {
	StopRadiusM         float64
	CheckpointsRequired bool
	MaxSegmentKmh       float64
}

// HasErrors сообщает, есть ли среди замечаний ошибки (IssueError).
func HasErrors(issues []domain.PlanIssue) bool {
	for _, is := range issues {
		if is.Severity == domain.IssueError {
			return true
		}
	}
	return false
}

// Errors возвращает только ошибки из замечаний issues в исходном порядке.
func Errors(issues []domain.PlanIssue) []domain.PlanIssue {
	var out []domain.PlanIssue
	for _, is := range issues {
		if is.Severity == domain.IssueError {
			out = append(out, is)
		}
	}
	return out
}

// Validate проверяет план p (бэклог 7: route-02, stops-19, route-05,
// route-09, stops-05, stops-18) и возвращает замечания в порядке проверки:
// поля плана, каждый вариант (линия, остановки, конец рейса, временные
// схемы), рейсы, календарь и строки расписания. Проверка не меняет план и
// ничего не исправляет: обрезка линии после последней остановки -
// отдельное действие TrimPastLastStop. Ошибки блокируют публикацию плана и
// запуск ядра; предупреждения записываются в Plan.Issues.
func Validate(p domain.Plan, opt ValidateOptions) []domain.PlanIssue {
	if opt.StopRadiusM <= 0 {
		opt.StopRadiusM = DefaultStopRadiusM
	}
	if opt.MaxSegmentKmh <= 0 {
		opt.MaxSegmentKmh = DefaultMaxSegmentKmh
	}
	v := &validator{opt: opt, lines: map[string]*geo.Polyline{}, alongs: map[string][]float64{}}
	v.planFields(p)
	seen := map[string]bool{}
	for _, pat := range p.Patterns {
		if seen[pat.PatternID] || pat.PatternID == "" {
			v.add(domain.PlanIssue{Code: IssuePlanInvalid, Severity: domain.IssueError, PatternID: pat.PatternID,
				Message: fmt.Sprintf("идентификатор варианта %q пуст или повторяется", pat.PatternID)})
			continue
		}
		seen[pat.PatternID] = true
		v.pattern(pat)
	}
	v.schemes(p)
	v.trips(p)
	v.calendar(p)
	v.schedule(p)
	return v.out
}

// validator накапливает замечания проверки одного плана и линии вариантов
// с положениями остановок по порядку следования.
type validator struct {
	opt    ValidateOptions
	out    []domain.PlanIssue
	lines  map[string]*geo.Polyline
	alongs map[string][]float64
}

// add добавляет замечание.
func (v *validator) add(is domain.PlanIssue) {
	v.out = append(v.out, is)
}

// seqPtr возвращает указатель на копию номера вхождения.
func seqPtr(seq int) *int {
	return &seq
}

// planFields проверяет поля плана: пояс, дату обслуживания и начало суток.
func (v *validator) planFields(p domain.Plan) {
	if p.Timezone != "" || p.ServiceDate != "" || len(p.Schedule) > 0 {
		if _, err := LoadLocation(p.Timezone); err != nil {
			v.add(domain.PlanIssue{Code: IssuePlanInvalid, Severity: domain.IssueError,
				Message: fmt.Sprintf("пояс плана %q не распознан: нужно IANA-имя, UTC или смещение вида +05:00", p.Timezone)})
		}
	}
	if p.ServiceDate != "" {
		if _, err := time.Parse(time.DateOnly, p.ServiceDate); err != nil {
			v.add(domain.PlanIssue{Code: IssuePlanInvalid, Severity: domain.IssueError,
				Message: fmt.Sprintf("дата обслуживания %q не в формате ГГГГ-ММ-ДД", p.ServiceDate)})
		}
	}
	if p.ServiceDayStartS < 0 || p.ServiceDayStartS >= 86400 {
		v.add(domain.PlanIssue{Code: IssuePlanInvalid, Severity: domain.IssueError,
			Message: fmt.Sprintf("начало суток обслуживания %d с вне диапазона 0-86399 с", p.ServiceDayStartS)})
	}
}

// pattern проверяет линию, остановки и конец рейса варианта pat.
func (v *validator) pattern(pat domain.RoutePattern) {
	for i, pt := range pat.Shape {
		if math.IsNaN(pt.Lat) || math.IsNaN(pt.Lon) || pt.Lat < -90 || pt.Lat > 90 || pt.Lon < -180 || pt.Lon > 180 {
			v.add(domain.PlanIssue{Code: IssueShapeInvalid, Severity: domain.IssueError, PatternID: pat.PatternID,
				Message: fmt.Sprintf("вершина %d линии вне допустимых координат", i)})
			return
		}
	}
	line, err := geo.NewPolyline(pat.Shape)
	if err != nil {
		v.add(domain.PlanIssue{Code: IssueShapeInvalid, Severity: domain.IssueError, PatternID: pat.PatternID,
			Message: "у линии варианта меньше двух различных вершин"})
		return
	}
	v.lines[pat.PatternID] = line
	for i := 1; i < len(pat.Shape); i++ {
		if d := geo.DistanceM(pat.Shape[i-1], pat.Shape[i]); d > longSegmentM {
			v.add(domain.PlanIssue{Code: IssueShapeLongSegment, Severity: domain.IssueWarning, PatternID: pat.PatternID,
				Message: fmt.Sprintf("отрезок линии между вершинами %d и %d длиной %.0f м: проверьте вершину", i-1, i, d)})
		}
	}
	endM := line.Length()
	if pat.EndAlongM != nil {
		if _, err := CheckEndAlong(pat.EndAlongM, line.Length()); err != nil {
			v.add(domain.PlanIssue{Code: IssueEndAlongInvalid, Severity: domain.IssueError, PatternID: pat.PatternID,
				Message: fmt.Sprintf("конец рейса %.0f м вне линии длиной %.0f м", *pat.EndAlongM, line.Length())})
			return
		}
		endM = math.Min(*pat.EndAlongM, line.Length())
	}
	if len(pat.Stops) == 0 {
		return
	}
	v.stops(pat, line, endM)
}

// stops проверяет вхождения остановок варианта pat по линии line с концом
// рейса endM: расстояние до линии и порядок осей, медиану расстояний,
// повторы, порядок следования, направление линии, начало линии до первой
// остановки, продолжение после последней, зону преждевременного прибытия,
// совпадающие участки линии.
func (v *validator) stops(pat domain.RoutePattern, line *geo.Polyline, endM float64) {
	radius := v.opt.StopRadiusM
	reach := radius - stopReachMarginM
	pos := make([]domain.LatLon, len(pat.Stops))
	dists := make([]float64, len(pat.Stops))
	for i, s := range pat.Stops {
		pos[i] = s.Pos
		d := line.Locate(s.Pos).DistanceM
		dists[i] = d
		switch {
		case d > reach:
			swapped := domain.LatLon{Lat: s.Pos.Lon, Lon: s.Pos.Lat}
			if swapped.Lat >= -90 && swapped.Lat <= 90 {
				if sd := line.Locate(swapped).DistanceM; sd <= reach {
					v.add(domain.PlanIssue{Code: IssueStopAxesSwapped, Severity: domain.IssueError, PatternID: pat.PatternID, StopSeq: seqPtr(s.Seq),
						Message: fmt.Sprintf("остановка %d %q: %s от линии, с переставленными широтой и долготой - %.0f м: оси переставлены в этой строке", s.Seq, s.Name, formatDistance(d), sd)})
					continue
				}
			}
			v.add(domain.PlanIssue{Code: IssueStopFarFromLine, Severity: domain.IssueError, PatternID: pat.PatternID, StopSeq: seqPtr(s.Seq),
				Message: fmt.Sprintf("остановка %d %q: %s от линии, посещение в радиусе %.0f м невозможно без схода", s.Seq, s.Name, formatDistance(d), radius)})
		case d > stopNearLineM:
			v.add(domain.PlanIssue{Code: IssueStopFarFromLine, Severity: domain.IssueWarning, PatternID: pat.PatternID, StopSeq: seqPtr(s.Seq),
				Message: fmt.Sprintf("остановка %d %q: %.0f м от линии", s.Seq, s.Name, d)})
		}
	}
	sorted := append([]float64(nil), dists...)
	sort.Float64s(sorted)
	if med := sorted[len(sorted)/2]; med > medianStopFarM {
		v.add(domain.PlanIssue{Code: IssueStopsNotOnRoute, Severity: domain.IssueError, PatternID: pat.PatternID,
			Message: fmt.Sprintf("медиана расстояний остановок до линии %s: файл остановок не от этого маршрута", formatDistance(med))})
	}
	for i := 1; i < len(pat.Stops); i++ {
		a, b := pat.Stops[i-1], pat.Stops[i]
		if b.Seq <= a.Seq {
			v.add(domain.PlanIssue{Code: IssueStopOutOfOrder, Severity: domain.IssueError, PatternID: pat.PatternID, StopSeq: seqPtr(b.Seq),
				Message: fmt.Sprintf("номер вхождения %d не больше предыдущего %d", b.Seq, a.Seq)})
		}
		if (a.StopID != "" && a.StopID == b.StopID) || geo.DistanceM(a.Pos, b.Pos) < duplicateStopM {
			v.add(domain.PlanIssue{Code: IssueStopDuplicate, Severity: domain.IssueError, PatternID: pat.PatternID, StopSeq: seqPtr(b.Seq),
				Message: fmt.Sprintf("остановки %d %q и %d %q совпадают: одно посещение не засчитывается двум вхождениям", a.Seq, a.Name, b.Seq, b.Name)})
		}
	}
	if v.reversed(pat, line, radius) {
		return
	}
	alongs, outOfOrder := AlongInOrder(line, pos)
	v.alongs[pat.PatternID] = alongs
	for _, i := range outOfOrder {
		s := pat.Stops[i]
		v.add(domain.PlanIssue{Code: IssueStopOutOfOrder, Severity: domain.IssueError, PatternID: pat.PatternID, StopSeq: seqPtr(s.Seq),
			Message: fmt.Sprintf("остановка %d %q лежит на линии (%.0f м) раньше предыдущих остановок: порядок остановок не совпадает с линией", s.Seq, s.Name, alongs[i])})
	}
	for i, s := range pat.Stops {
		if s.DistAlongM != nil && math.Abs(*s.DistAlongM-alongs[i]) > alongMismatchM {
			v.add(domain.PlanIssue{Code: IssueStopAlongMismatch, Severity: domain.IssueWarning, PatternID: pat.PatternID, StopSeq: seqPtr(s.Seq),
				Message: fmt.Sprintf("остановка %d %q: положение вдоль линии %.0f м, по порядку следования - %.0f м; пересоберите план", s.Seq, s.Name, *s.DistAlongM, alongs[i])})
		}
	}
	first, last := pat.Stops[0], pat.Stops[len(pat.Stops)-1]
	if a := alongs[0]; a > radius+departureZoneExtraM {
		v.add(domain.PlanIssue{Code: IssueLineBeforeFirstStop, Severity: domain.IssueWarning, PatternID: pat.PatternID, StopSeq: seqPtr(first.Seq),
			Message: fmt.Sprintf("линия начинается за %.0f м до первой остановки %q: отправление вне зоны отправления", a, first.Name)})
	}
	v.pastLastStop(pat, line, last, alongs[len(alongs)-1], endM)
	if pat.EndAlongM == nil {
		v.prematureArrival(pat, line, endM)
	}
	v.selfOverlap(pat, line)
}

// reversed сообщает об ошибке LINE_REVERSED и возвращает true, если первая
// остановка лежит у конца линии, последняя - у начала, а начало и конец
// линии дальше двух радиусов друг от друга (не кольцо).
func (v *validator) reversed(pat domain.RoutePattern, line *geo.Polyline, radius float64) bool {
	if len(pat.Stops) < 2 {
		return false
	}
	start, end := line.PointAt(0), line.PointAt(line.Length())
	if geo.DistanceM(start, end) <= 2*radius {
		return false
	}
	first, last := pat.Stops[0].Pos, pat.Stops[len(pat.Stops)-1].Pos
	if geo.DistanceM(first, end) <= radius && geo.DistanceM(last, start) <= radius {
		v.add(domain.PlanIssue{Code: IssueLineReversed, Severity: domain.IssueError, PatternID: pat.PatternID,
			Message: "первая остановка у конца линии, последняя - у начала: линия задана против направления движения"})
		return true
	}
	return false
}

// pastLastStop сообщает предупреждение LINE_PAST_LAST_STOP, если линия
// продолжается после последней остановки last (положение lastAlong по
// порядку следования) дальше радиуса посещения: длина продолжения, как
// далеко линия уходит от остановки и возвращается ли к ней.
func (v *validator) pastLastStop(pat domain.RoutePattern, line *geo.Polyline, last domain.StopOccurrence, lastAlong, endM float64) {
	radius := v.opt.StopRadiusM
	rest := endM - lastAlong
	if rest <= radius {
		return
	}
	farthest, back := 0.0, -1.0
	left := false
	for s := lastAlong; s <= endM; s += sampleStepM {
		d := geo.DistanceM(line.PointAt(s), last.Pos)
		farthest = math.Max(farthest, d)
		switch {
		case d > radius:
			left, back = true, -1
		case left && back < 0:
			back = s
		}
	}
	if d := geo.DistanceM(line.PointAt(endM), last.Pos); d > radius {
		back = -1
	}
	msg := fmt.Sprintf("линия продолжается после последней остановки %d %q на %.0f м (до %.0f м от неё)", last.Seq, last.Name, rest, farthest)
	if back >= 0 {
		msg = fmt.Sprintf("линия продолжается после последней остановки %d %q на %.0f м, уходит до %.0f м от неё и к концу линии (с %.0f м) возвращается к ней; конец рейса по первому подходу к остановке - %.0f м (обрезка выключена)", last.Seq, last.Name, rest, farthest, back, lastAlong)
	}
	v.add(domain.PlanIssue{Code: IssueLinePastLastStop, Severity: domain.IssueWarning, PatternID: pat.PatternID, StopSeq: seqPtr(last.Seq), Message: msg})
}

// prematureArrival сообщает предупреждение PREMATURE_ARRIVAL_ZONE для
// участков второй половины линии, точки которых лежат не дальше радиуса
// конечной от точки конца рейса endM, кроме последнего такого участка,
// который доходит до конца (это сам подход к конечной): прибытие можно
// засчитать раньше, если линия уходит от конца и возвращается к нему.
func (v *validator) prematureArrival(pat domain.RoutePattern, line *geo.Polyline, endM float64) {
	radius := v.opt.StopRadiusM
	end := line.PointAt(endM)
	var runs [][2]float64
	inRun := false
	for s := endM / 2; s <= endM; s += sampleStepM {
		near := geo.DistanceM(line.PointAt(s), end) <= radius
		switch {
		case near && !inRun:
			runs = append(runs, [2]float64{s, s})
			inRun = true
		case near:
			runs[len(runs)-1][1] = s
		default:
			inRun = false
		}
	}
	if inRun {
		runs = runs[:len(runs)-1]
	}
	for _, r := range runs {
		v.add(domain.PlanIssue{Code: IssuePrematureArrival, Severity: domain.IssueWarning, PatternID: pat.PatternID,
			Message: fmt.Sprintf("участок линии %.0f-%.0f м проходит не дальше %.0f м от конца рейса (%.0f м): прибытие может быть засчитано раньше конца", r[0], r[1], radius, endM)})
	}
}

// selfOverlap сообщает предупреждение LINE_SELF_OVERLAP для каждой пары
// участков линии длиннее overlapMinM, точки которых лежат ближе
// overlapNearM к другому участку той же линии; участок сообщается один раз
// (раньше по линии, чем совпадающий с ним).
func (v *validator) selfOverlap(pat domain.RoutePattern, line *geo.Polyline) {
	length := line.Length()
	type run struct{ from, to, otherFrom, otherTo float64 }
	var runs []run
	inRun := false
	for s := 0.0; s <= length; s += sampleStepM {
		pt := line.PointAt(s)
		best := math.Inf(1)
		bestAlong := 0.0
		if loc, ok := line.LocateWithin(pt, 0, s-overlapExcludeM); ok && loc.DistanceM < best {
			best, bestAlong = loc.DistanceM, loc.AlongM
		}
		if loc, ok := line.LocateWithin(pt, s+overlapExcludeM, length); ok && loc.DistanceM < best {
			best, bestAlong = loc.DistanceM, loc.AlongM
		}
		if best > overlapNearM {
			inRun = false
			continue
		}
		if !inRun {
			runs = append(runs, run{from: s, to: s, otherFrom: bestAlong, otherTo: bestAlong})
			inRun = true
			continue
		}
		r := &runs[len(runs)-1]
		r.to = s
		r.otherFrom, r.otherTo = math.Min(r.otherFrom, bestAlong), math.Max(r.otherTo, bestAlong)
	}
	for _, r := range runs {
		if r.to-r.from < overlapMinM || r.otherFrom < r.from {
			continue
		}
		v.add(domain.PlanIssue{Code: IssueLineSelfOverlap, Severity: domain.IssueWarning, PatternID: pat.PatternID,
			Message: fmt.Sprintf("участок линии %.0f-%.0f м совпадает с участком %.0f-%.0f м той же линии (повторный проход)", r.from, r.to, r.otherFrom, r.otherTo)})
	}
}

// schemes проверяет временные схемы плана (route-06): исходный вариант
// существует и сам не схема, есть причина, интервал не пуст и не
// пересекается с другой схемой того же варианта.
func (v *validator) schemes(p domain.Plan) {
	byID := map[string]domain.RoutePattern{}
	for _, pat := range p.Patterns {
		byID[pat.PatternID] = pat
	}
	byBase := map[string][]domain.RoutePattern{}
	for _, pat := range p.Patterns {
		if pat.ReplacesPatternID == "" {
			continue
		}
		bad := func(msg string) {
			v.add(domain.PlanIssue{Code: IssueSchemeInvalid, Severity: domain.IssueError, PatternID: pat.PatternID, Message: msg})
		}
		base, ok := byID[pat.ReplacesPatternID]
		switch {
		case !ok:
			bad(fmt.Sprintf("временная схема заменяет неизвестный вариант %q", pat.ReplacesPatternID))
			continue
		case base.ReplacesPatternID != "":
			bad(fmt.Sprintf("временная схема заменяет другую временную схему %q", base.PatternID))
			continue
		case !pat.ValidFrom.IsZero() && !pat.ValidTo.IsZero() && !pat.ValidTo.After(pat.ValidFrom):
			bad("интервал действия временной схемы пуст: конец не позже начала")
			continue
		case strings.TrimSpace(pat.Reason) == "":
			bad("у временной схемы нет причины")
		}
		for _, other := range byBase[pat.ReplacesPatternID] {
			if intervalsOverlap(pat.ValidFrom, pat.ValidTo, other.ValidFrom, other.ValidTo) {
				bad(fmt.Sprintf("интервал временной схемы пересекается со схемой %q того же варианта", other.PatternID))
			}
		}
		byBase[pat.ReplacesPatternID] = append(byBase[pat.ReplacesPatternID], pat)
	}
}

// intervalsOverlap сообщает, пересекаются ли полуоткрытые интервалы [a1,
// a2) и [b1, b2); нулевая граница не ограничивает интервал.
func intervalsOverlap(a1, a2, b1, b2 time.Time) bool {
	startsBeforeEnd := func(s, e time.Time) bool { return s.IsZero() || e.IsZero() || s.Before(e) }
	return startsBeforeEnd(a1, b2) && startsBeforeEnd(b1, a2)
}

// trips проверяет рейсы плана: идентификаторы, варианты, даты, плановые
// времена, КП при включённом критерии A, плановую скорость между
// остановками и пересечения рейсов одного ТС и одного выхода.
func (v *validator) trips(p domain.Plan) {
	patterns := map[string]domain.RoutePattern{}
	for _, pat := range p.Patterns {
		patterns[pat.PatternID] = pat
	}
	ids := map[string]bool{}
	byPattern := map[string][]domain.TripInstance{}
	var valid []domain.TripInstance
	for _, t := range p.Trips {
		bad := func(msg string) {
			v.add(domain.PlanIssue{Code: IssueTripInvalid, Severity: domain.IssueError, PatternID: t.PatternID, TripID: t.TripID, Message: msg})
		}
		if t.TripID == "" {
			bad("рейс без идентификатора")
			continue
		}
		if ids[t.TripID] {
			v.add(domain.PlanIssue{Code: IssueTripDuplicate, Severity: domain.IssueError, PatternID: t.PatternID, TripID: t.TripID,
				Message: fmt.Sprintf("идентификатор рейса %q повторяется", t.TripID)})
			continue
		}
		ids[t.TripID] = true
		pat, ok := patterns[t.PatternID]
		if !ok {
			bad(fmt.Sprintf("рейс ссылается на неизвестный вариант %q", t.PatternID))
			continue
		}
		if t.ServiceDate != "" {
			if _, err := time.Parse(time.DateOnly, t.ServiceDate); err != nil {
				bad(fmt.Sprintf("дата обслуживания рейса %q не в формате ГГГГ-ММ-ДД", t.ServiceDate))
				continue
			}
		}
		if t.PlannedStart.IsZero() || t.PlannedEnd.IsZero() || t.PlannedEnd.Before(t.PlannedStart) {
			bad("плановое окончание рейса раньше начала или время не задано")
			continue
		}
		if len(t.StopTimes) > 0 && len(t.StopTimes) != len(pat.Stops) {
			bad(fmt.Sprintf("плановых времён остановок %d, а вхождений остановок в варианте %d", len(t.StopTimes), len(pat.Stops)))
			continue
		}
		if k, ok := decreasingAt(t.StopTimes); ok {
			bad(fmt.Sprintf("плановое время остановки %d раньше времени предыдущей остановки", pat.Stops[k].Seq))
			continue
		}
		byPattern[t.PatternID] = append(byPattern[t.PatternID], t)
		valid = append(valid, t)
	}
	for _, pat := range p.Patterns {
		trips := byPattern[pat.PatternID]
		if len(trips) == 0 {
			continue
		}
		if v.opt.CheckpointsRequired {
			v.checkpoints(pat, trips)
		}
		v.segmentSpeed(pat, trips)
	}
	v.overlaps(valid)
}

// decreasingAt возвращает индекс первого заданного времени, которое раньше
// предыдущего заданного времени ts; нулевые времена пропускаются.
func decreasingAt(ts []time.Time) (int, bool) {
	var prev time.Time
	for i, t := range ts {
		if t.IsZero() {
			continue
		}
		if !prev.IsZero() && t.Before(prev) {
			return i, true
		}
		prev = t
	}
	return 0, false
}

// PlannedStopTimes возвращает плановое время каждого вхождения остановки
// варианта pattern для рейса trip так же, как ядро: StopTimes рейса, если их
// столько же, сколько вхождений, иначе PlannedStart + PlannedOffsetS
// вхождения (нулевое время - нет планового времени).
func PlannedStopTimes(trip domain.TripInstance, pattern domain.RoutePattern) []time.Time {
	if len(trip.StopTimes) == len(pattern.Stops) {
		return append([]time.Time(nil), trip.StopTimes...)
	}
	out := make([]time.Time, len(pattern.Stops))
	for i, s := range pattern.Stops {
		if s.PlannedOffsetS != nil {
			out[i] = trip.PlannedStart.Add(time.Duration(*s.PlannedOffsetS) * time.Second)
		}
	}
	return out
}

// checkpoints проверяет КП варианта pat при включённом критерии A: у
// варианта есть КП, и у каждого КП есть плановое время в каждом рейсе
// trips.
func (v *validator) checkpoints(pat domain.RoutePattern, trips []domain.TripInstance) {
	has := false
	for k, s := range pat.Stops {
		if !s.IsCheckpoint {
			continue
		}
		has = true
		var missing []string
		for _, t := range trips {
			if PlannedStopTimes(t, pat)[k].IsZero() {
				missing = append(missing, t.TripID)
			}
		}
		if len(missing) > 0 {
			v.add(domain.PlanIssue{Code: IssueCheckpointNoTime, Severity: domain.IssueError, PatternID: pat.PatternID, StopSeq: seqPtr(s.Seq),
				Message: fmt.Sprintf("у КП %d %q нет планового времени в рейсах: %s", s.Seq, s.Name, listTrips(missing))})
		}
	}
	if !has {
		v.add(domain.PlanIssue{Code: IssueNoCheckpoints, Severity: domain.IssueError, PatternID: pat.PatternID,
			Message: "критерий A включён, а у варианта нет КП: задайте КП или выключите критерий"})
	}
}

// listTrips перечисляет не больше listLimit рейсов и число остальных.
func listTrips(ids []string) string {
	if len(ids) <= listLimit {
		return strings.Join(ids, ", ")
	}
	return fmt.Sprintf("%s и ещё %d", strings.Join(ids[:listLimit], ", "), len(ids)-listLimit)
}

// segmentSpeed сообщает предупреждение SEGMENT_SPEED_HIGH для участка между
// соседними остановками с наибольшей плановой скоростью выше предела среди
// рейсов trips варианта pat (расстояние - по положениям остановок по
// порядку следования, шаг времени не меньше минуты).
func (v *validator) segmentSpeed(pat domain.RoutePattern, trips []domain.TripInstance) {
	alongs, ok := v.alongs[pat.PatternID]
	if !ok {
		return
	}
	worst, worstK := 0.0, -1
	var worstTrip string
	var worstDist, worstDt float64
	for _, t := range trips {
		times := PlannedStopTimes(t, pat)
		for k := 1; k < len(times); k++ {
			if times[k].IsZero() || times[k-1].IsZero() {
				continue
			}
			dist := alongs[k] - alongs[k-1]
			dt := math.Max(times[k].Sub(times[k-1]).Seconds(), minPlannedStepS)
			if kmh := dist / dt * 3.6; kmh > v.opt.MaxSegmentKmh && kmh > worst {
				worst, worstK, worstTrip, worstDist, worstDt = kmh, k, t.TripID, dist, dt
			}
		}
	}
	if worstK < 0 {
		return
	}
	a, b := pat.Stops[worstK-1], pat.Stops[worstK]
	v.add(domain.PlanIssue{Code: IssueSegmentSpeed, Severity: domain.IssueWarning, PatternID: pat.PatternID, TripID: worstTrip, StopSeq: seqPtr(b.Seq),
		Message: fmt.Sprintf("участок между остановками %d и %d: %.0f м за %.0f мин, плановая скорость %.0f км/ч выше %.0f км/ч", a.Seq, b.Seq, worstDist, worstDt/60, worst, v.opt.MaxSegmentKmh)})
}

// overlaps сообщает ошибку TRIP_OVERLAP для каждой пары рейсов одного ТС
// (VehicleID) или одного выхода (BlockID), которые совпадают по варианту и
// началу или пересекаются по плановому времени (stops-05); рейсы встык
// допустимы. Пара сообщается один раз.
func (v *validator) overlaps(trips []domain.TripInstance) {
	groups := map[string][]domain.TripInstance{}
	var keys []string
	add := func(key string, t domain.TripInstance) {
		if _, ok := groups[key]; !ok {
			keys = append(keys, key)
		}
		groups[key] = append(groups[key], t)
	}
	for _, t := range trips {
		if t.VehicleID != "" {
			add("ТС "+t.VehicleID, t)
		}
		if t.BlockID != "" {
			add("выхода "+t.BlockID, t)
		}
	}
	reported := map[[2]string]bool{}
	for _, key := range keys {
		g := groups[key]
		sort.SliceStable(g, func(i, j int) bool {
			if !g[i].PlannedStart.Equal(g[j].PlannedStart) {
				return g[i].PlannedStart.Before(g[j].PlannedStart)
			}
			return g[i].TripID < g[j].TripID
		})
		for i := range g {
			for j := i + 1; j < len(g); j++ {
				a, b := g[i], g[j]
				if !b.PlannedStart.Before(a.PlannedEnd) && !b.PlannedStart.Equal(a.PlannedStart) {
					break
				}
				pair := [2]string{a.TripID, b.TripID}
				if reported[pair] {
					continue
				}
				reported[pair] = true
				msg := fmt.Sprintf("рейсы %s и %s %s пересекаются по плановому времени", a.TripID, b.TripID, key)
				if a.PatternID == b.PatternID && a.PlannedStart.Equal(b.PlannedStart) {
					msg = fmt.Sprintf("рейсы %s и %s %s совпадают: тот же вариант и плановое начало", a.TripID, b.TripID, key)
				}
				v.add(domain.PlanIssue{Code: IssueTripOverlap, Severity: domain.IssueError, PatternID: b.PatternID, TripID: b.TripID, Message: msg})
			}
		}
	}
}

// calendar проверяет календарь обслуживания: типы дней с непустыми
// уникальными идентификаторами и масками из семи символов 0 и 1, даты в
// формате ГГГГ-ММ-ДД, известные типы дня у праздников и исключений.
func (v *validator) calendar(p domain.Plan) {
	c := p.Calendar
	if c == nil {
		return
	}
	bad := func(msg string) {
		v.add(domain.PlanIssue{Code: IssueCalendarInvalid, Severity: domain.IssueError, Message: msg})
	}
	types := map[string]bool{}
	for _, dt := range c.DayTypes {
		if dt.ID == "" || types[dt.ID] {
			bad(fmt.Sprintf("тип дня %q пуст или повторяется", dt.ID))
		}
		types[dt.ID] = true
		if len(dt.Weekdays) != 7 || strings.Trim(dt.Weekdays, "01") != "" {
			bad(fmt.Sprintf("маска дней недели типа %q должна состоять из 7 символов 0 и 1 с понедельника", dt.ID))
		}
	}
	date := func(label, s string) {
		if _, err := time.Parse(time.DateOnly, s); err != nil {
			bad(fmt.Sprintf("%s %q не в формате ГГГГ-ММ-ДД", label, s))
		}
	}
	if c.ValidFrom != "" {
		date("начало действия календаря", c.ValidFrom)
	}
	if c.ValidTo != "" {
		date("конец действия календаря", c.ValidTo)
	}
	if c.ValidFrom != "" && c.ValidTo != "" && c.ValidTo < c.ValidFrom {
		bad("конец действия календаря раньше начала")
	}
	if c.HolidayDayType != "" && !types[c.HolidayDayType] {
		bad(fmt.Sprintf("тип дня праздников %q не описан", c.HolidayDayType))
	}
	for _, h := range c.Holidays {
		date("праздник", h.Date)
	}
	for _, x := range c.Exceptions {
		date("исключение", x.Date)
		if x.DayType != "" && !types[x.DayType] {
			bad(fmt.Sprintf("исключение %s ссылается на неизвестный тип дня %q", x.Date, x.DayType))
		}
	}
}

// schedule проверяет строки расписания: известный вариант и тип дня,
// времена в секундах суток обслуживания (окончание не раньше начала,
// меньше MaxServiceTimeS), число и порядок времён остановок, уникальность
// ScheduleID и идентификаторов рейсов, которые получатся из строк.
func (v *validator) schedule(p domain.Plan) {
	if len(p.Schedule) == 0 {
		return
	}
	patterns := map[string]domain.RoutePattern{}
	for _, pat := range p.Patterns {
		patterns[pat.PatternID] = pat
	}
	types := map[string]bool{}
	if p.Calendar != nil {
		for _, dt := range p.Calendar.DayTypes {
			types[dt.ID] = true
		}
	}
	scheduleIDs := map[string]bool{}
	tripIDs := map[string]string{}
	for _, row := range p.Schedule {
		bad := func(msg string) {
			v.add(domain.PlanIssue{Code: IssueScheduleInvalid, Severity: domain.IssueError, PatternID: row.PatternID,
				Message: fmt.Sprintf("строка расписания %q: %s", row.ScheduleID, msg)})
		}
		if row.ScheduleID == "" || scheduleIDs[row.ScheduleID] {
			bad("идентификатор строки пуст или повторяется")
			continue
		}
		scheduleIDs[row.ScheduleID] = true
		pat, ok := patterns[row.PatternID]
		if !ok {
			bad(fmt.Sprintf("неизвестный вариант %q", row.PatternID))
			continue
		}
		if p.Calendar != nil && !types[row.DayType] {
			bad(fmt.Sprintf("тип дня %q не описан в календаре", row.DayType))
			continue
		}
		if row.StartS < 0 || row.EndS < row.StartS || row.EndS >= MaxServiceTimeS {
			bad(fmt.Sprintf("время %s-%s: окончание раньше начала или вне суток обслуживания", FormatServiceTime(row.StartS), FormatServiceTime(row.EndS)))
			continue
		}
		if len(row.StopTimesS) > 0 && len(row.StopTimesS) != len(pat.Stops) {
			bad(fmt.Sprintf("времён остановок %d, а вхождений остановок в варианте %d", len(row.StopTimesS), len(pat.Stops)))
			continue
		}
		prev := -1
		for k, s := range row.StopTimesS {
			if s < 0 {
				continue
			}
			if s >= MaxServiceTimeS || s < prev {
				bad(fmt.Sprintf("время остановки %d %s раньше предыдущей или вне суток обслуживания", pat.Stops[k].Seq, FormatServiceTime(s)))
				break
			}
			prev = s
		}
		id := row.DayType + "|" + TripID(pat.RouteNumber, "", pat.Direction, row.StartS, row.BlockID)
		if other, dup := tripIDs[id]; dup {
			bad(fmt.Sprintf("строки %q и %q дают один идентификатор рейса (тот же маршрут, направление, начало и выход)", other, row.ScheduleID))
			continue
		}
		tripIDs[id] = row.ScheduleID
	}
}

// formatDistance возвращает расстояние в метрах до 10 км и в километрах
// дальше.
func formatDistance(m float64) string {
	if m >= 10000 {
		return fmt.Sprintf("%.0f км", m/1000)
	}
	return fmt.Sprintf("%.0f м", m)
}
