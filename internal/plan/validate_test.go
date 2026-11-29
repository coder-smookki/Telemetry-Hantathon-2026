package plan

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// synth - локальная проекция синтетических планов тестов: координаты
// задаются в метрах на восток и на север от условной опорной точки.
var synth = geo.NewLocalProjection(domain.LatLon{Lat: 56.0, Lon: 38.0})

// xy возвращает точку синтетического плана в метрах от опорной точки.
func xy(x, y float64) domain.LatLon { return synth.Inverse(x, y) }

// shapeOf строит линию по вершинам в метрах.
func shapeOf(pts ...[2]float64) []domain.LatLon {
	out := make([]domain.LatLon, len(pts))
	for i, p := range pts {
		out[i] = xy(p[0], p[1])
	}
	return out
}

// stopsAt строит вхождения остановок в точках pts (метры) с номерами от 1;
// первая и последняя - КП.
func stopsAt(pts ...[2]float64) []domain.StopOccurrence {
	out := make([]domain.StopOccurrence, len(pts))
	for i, p := range pts {
		out[i] = domain.StopOccurrence{Seq: i + 1, StopID: fmt.Sprintf("S%02d", i+1), Name: fmt.Sprintf("Остановка %d", i+1), Pos: xy(p[0], p[1]), PosSource: domain.PositionProvided}
	}
	out[0].IsCheckpoint, out[len(out)-1].IsCheckpoint = true, true
	return out
}

// straightPattern - прямая линия 6 км на восток с вершинами и 13
// остановками через 500 м.
func straightPattern() domain.RoutePattern {
	var pts [][2]float64
	for i := 0; i <= 12; i++ {
		pts = append(pts, [2]float64{float64(i) * 500, 0})
	}
	return domain.RoutePattern{PatternID: "R1-F", RouteNumber: "R1", Direction: domain.DirectionForward, PlanVersion: "v1",
		Shape: shapeOf(pts...), Stops: stopsAt(pts...)}
}

// densify возвращает вершины ломаной pts (метры) с промежуточными
// вершинами не реже чем через 500 м.
func densify(pts ...[2]float64) [][2]float64 {
	out := [][2]float64{pts[0]}
	for i := 1; i < len(pts); i++ {
		a, b := pts[i-1], pts[i]
		n := int(math.Ceil(math.Hypot(b[0]-a[0], b[1]-a[1]) / 500))
		for k := 1; k <= n; k++ {
			f := float64(k) / float64(n)
			out = append(out, [2]float64{a[0] + f*(b[0]-a[0]), a[1] + f*(b[1]-a[1])})
		}
	}
	return out
}

// codes возвращает коды замечаний с важностью в виде "CODE/E" или
// "CODE/W" в исходном порядке.
func codes(issues []domain.PlanIssue) []string {
	var out []string
	for _, is := range issues {
		out = append(out, is.Code+"/"+string(is.Severity)[:1])
	}
	return out
}

// find возвращает первое замечание с кодом code.
func find(issues []domain.PlanIssue, code string) (domain.PlanIssue, bool) {
	for _, is := range issues {
		if is.Code == code {
			return is, true
		}
	}
	return domain.PlanIssue{}, false
}

// tripAt строит рейс варианта pattern на 24.11.2026 с началом и окончанием
// в минутах от 10:00 UTC.
func tripAt(id, pattern, vehicle string, startMin, endMin int) domain.TripInstance {
	base := time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC)
	return domain.TripInstance{TripID: id, PatternID: pattern, VehicleID: vehicle, ServiceDate: "2026-11-24",
		PlannedStart: base.Add(time.Duration(startMin) * time.Minute), PlannedEnd: base.Add(time.Duration(endMin) * time.Minute)}
}

// TestValidateCleanPlan проверяет, что синтетический план без ошибок не
// даёт замечаний, в том числе с включённым критерием A.
func TestValidateCleanPlan(t *testing.T) {
	pat := straightPattern()
	p := domain.Plan{PlanVersion: "v1", Timezone: "+05:00", Patterns: []domain.RoutePattern{pat},
		Trips: []domain.TripInstance{tripAt("T1", "R1-F", "BUS1", 0, 30), tripAt("T2", "R1-F", "BUS1", 30, 60)}}
	off := 0
	end := 1800
	p.Patterns[0].Stops[0].PlannedOffsetS = &off
	p.Patterns[0].Stops[12].PlannedOffsetS = &end
	if got := Validate(p, ValidateOptions{CheckpointsRequired: true}); len(got) != 0 {
		t.Fatalf("issues = %v", got)
	}
}

// TestValidateStopGeometryRoute02 - строки route-02 и stops-19: строка с
// переставленными осями (остановка в тысяче километров), остановка в 300 м
// от линии, остановка в 80 м (предупреждение), переставленные остановки 5
// и 6, повтор остановки и файл остановок от другого маршрута.
func TestValidateStopGeometryRoute02(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*domain.RoutePattern)
		code   string
		sev    domain.IssueSeverity
		seq    int
		text   string
	}{
		{"swapped axes in one row", func(p *domain.RoutePattern) {
			s := &p.Stops[6]
			s.Pos = domain.LatLon{Lat: s.Pos.Lon, Lon: s.Pos.Lat}
		}, IssueStopAxesSwapped, domain.IssueError, 7, "км от линии"},
		{"stop 300 m off the line", func(p *domain.RoutePattern) { p.Stops[3].Pos = xy(1500, 300) }, IssueStopFarFromLine, domain.IssueError, 4, "невозможно без схода"},
		{"stop 80 m off the line", func(p *domain.RoutePattern) { p.Stops[3].Pos = xy(1500, 80) }, IssueStopFarFromLine, domain.IssueWarning, 4, "80 м"},
		{"stops 5 and 6 swapped", func(p *domain.RoutePattern) { p.Stops[4].Pos, p.Stops[5].Pos = p.Stops[5].Pos, p.Stops[4].Pos }, IssueStopOutOfOrder, domain.IssueError, 6, "раньше предыдущих"},
		{"duplicate stop", func(p *domain.RoutePattern) { p.Stops[8].Pos = p.Stops[7].Pos }, IssueStopDuplicate, domain.IssueError, 9, "совпадают"},
		{"stops of another route", func(p *domain.RoutePattern) {
			for i := range p.Stops {
				p.Stops[i].Pos = xy(float64(i)*500, 2000)
			}
		}, IssueStopsNotOnRoute, domain.IssueError, 0, "не от этого маршрута"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pat := straightPattern()
			tc.mutate(&pat)
			issues := Validate(domain.Plan{PlanVersion: "v1", Patterns: []domain.RoutePattern{pat}}, ValidateOptions{})
			is, ok := find(issues, tc.code)
			if !ok {
				t.Fatalf("no %s in %v", tc.code, codes(issues))
			}
			if is.Severity != tc.sev || !strings.Contains(is.Message, tc.text) {
				t.Fatalf("issue %+v, want severity %s and text %q", is, tc.sev, tc.text)
			}
			if tc.seq > 0 && (is.StopSeq == nil || *is.StopSeq != tc.seq) {
				t.Fatalf("stop seq %v, want %d", is.StopSeq, tc.seq)
			}
			if tc.sev == domain.IssueError && !HasErrors(issues) {
				t.Fatal("HasErrors = false")
			}
		})
	}
}

// TestValidateReversedLineRoute02 - строка route-02: линия, записанная в
// обратном порядке, даёт одну ошибку направления, а не ошибку порядка на
// каждой остановке.
func TestValidateReversedLineRoute02(t *testing.T) {
	pat := straightPattern()
	pat.Shape = shapeOf(densify([2]float64{6000, 0}, [2]float64{0, 0})...)
	issues := Validate(domain.Plan{PlanVersion: "v1", Patterns: []domain.RoutePattern{pat}}, ValidateOptions{})
	if got := codes(issues); len(got) != 1 || got[0] != IssueLineReversed+"/E" {
		t.Fatalf("issues = %v, want one LINE_REVERSED", got)
	}
}

// lassoPattern - синтетическая обратная линия вида route-05: после
// последней остановки (на 3 000 м) линия уходит на 1 500 м дальше,
// возвращается и проходит последние 1 000 м повторно до той же остановки.
func lassoPattern() domain.RoutePattern {
	shape := shapeOf(densify([2]float64{0, 0}, [2]float64{3000, 0}, [2]float64{4500, 0}, [2]float64{4500, 40}, [2]float64{2000, 40}, [2]float64{2000, 0}, [2]float64{3000, 0})...)
	return domain.RoutePattern{PatternID: "R1-R", RouteNumber: "R1", Direction: domain.DirectionReverse, PlanVersion: "v1",
		Shape: shape, Stops: stopsAt([2]float64{0, 0}, [2]float64{1000, 0}, [2]float64{2000, 0}, [2]float64{2500, 0}, [2]float64{3000, 0})}
}

// TestValidateLinePastLastStopRoute05 - строка route-05 (открытый вопрос
// заказчику об обратной линии CTRL-RZV): линия, которая продолжается после
// последней остановки и возвращается к ней, даёт только предупреждения
// (продолжение после остановки, зона преждевременного прибытия,
// совпадающий участок), а остановки привязаны к первому проходу.
// Обрезка - отдельное действие и выключена по умолчанию.
func TestValidateLinePastLastStopRoute05(t *testing.T) {
	pat := lassoPattern()
	issues := Validate(domain.Plan{PlanVersion: "v1", Patterns: []domain.RoutePattern{pat}}, ValidateOptions{})
	if HasErrors(issues) {
		t.Fatalf("errors: %v", issues)
	}
	past, ok := find(issues, IssueLinePastLastStop)
	if !ok || !strings.Contains(past.Message, "возвращается") || !strings.Contains(past.Message, "3000 м (обрезка выключена)") || !strings.Contains(past.Message, "к концу линии") {
		t.Fatalf("past last stop = %+v (all %v)", past, codes(issues))
	}
	for _, code := range []string{IssuePrematureArrival, IssueLineSelfOverlap} {
		if _, ok := find(issues, code); !ok {
			t.Errorf("no %s in %v", code, codes(issues))
		}
	}
	line, _ := geo.NewPolyline(pat.Shape)
	var pos []domain.LatLon
	for _, s := range pat.Stops {
		pos = append(pos, s.Pos)
	}
	alongs, bad := AlongInOrder(line, pos)
	if len(bad) != 0 || math.Abs(alongs[4]-3000) > 1 || math.Abs(alongs[3]-2500) > 1 {
		t.Fatalf("alongs %v out of order %v: want the first pass", alongs, bad)
	}
	trimmed, changed, err := TrimPastLastStop(pat, 0)
	if err != nil || !changed || trimmed.EndAlongM == nil || math.Abs(*trimmed.EndAlongM-3000) > 1 || pat.EndAlongM != nil {
		t.Fatalf("trim = %v %v %v (original end %v)", trimmed.EndAlongM, changed, err, pat.EndAlongM)
	}
	after := Validate(domain.Plan{PlanVersion: "v1", Patterns: []domain.RoutePattern{trimmed}}, ValidateOptions{})
	for _, code := range []string{IssueLinePastLastStop, IssuePrematureArrival} {
		if _, ok := find(after, code); ok {
			t.Errorf("trimmed pattern still has %s: %v", code, codes(after))
		}
	}
	if _, changed, _ := TrimPastLastStop(straightPattern(), 0); changed {
		t.Error("a line that ends at the last stop must not be trimmed")
	}
	curved := straightPattern()
	curved.Shape = shapeOf(append(densify([2]float64{0, 0}, [2]float64{5800, 0}), [2]float64{5900, 60}, [2]float64{6000, 0})...)
	if is := Validate(domain.Plan{PlanVersion: "v1", Patterns: []domain.RoutePattern{curved}}, ValidateOptions{}); len(is) != 0 {
		t.Errorf("the final approach to the end is not a premature arrival zone: %v", codes(is))
	}
}

// TestAlongInOrderRoute10 - строка route-10: остановки линии, которая
// проходит мимо них дважды, привязываются к первому проходу после
// предыдущей остановки; остановка вне порядка отмечается.
func TestAlongInOrderRoute10(t *testing.T) {
	line, _ := geo.NewPolyline(shapeOf([2]float64{0, 0}, [2]float64{2000, 0}, [2]float64{2000, 30}, [2]float64{0, 30}))
	pts := []domain.LatLon{xy(0, 0), xy(1500, 15), xy(1900, 15), xy(1500, 15), xy(200, 15)}
	alongs, bad := AlongInOrder(line, pts)
	want := []float64{0, 1500, 1900, 2530, 3830}
	for i := range want {
		if math.Abs(alongs[i]-want[i]) > 2 {
			t.Fatalf("alongs = %v, want about %v", alongs, want)
		}
	}
	if len(bad) != 0 {
		t.Fatalf("out of order %v", bad)
	}
	straight, _ := geo.NewPolyline(shapeOf([2]float64{0, 0}, [2]float64{2000, 0}))
	_, bad = AlongInOrder(straight, []domain.LatLon{xy(1500, -5), xy(500, -5)})
	if len(bad) != 1 || bad[0] != 1 {
		t.Fatalf("out of order %v, want [1]", bad)
	}
}

// TestValidateTripsStops05 - строка stops-05: совпадающие рейсы ТС,
// вложенные и пересекающиеся рейсы отклоняются с названием пар, рейсы встык
// допустимы; повтор идентификатора и неизвестный вариант - ошибки.
func TestValidateTripsStops05(t *testing.T) {
	pat := straightPattern()
	run := func(trips ...domain.TripInstance) []domain.PlanIssue {
		return Validate(domain.Plan{PlanVersion: "v1", Patterns: []domain.RoutePattern{pat}, Trips: trips}, ValidateOptions{})
	}
	dup := run(tripAt("A", "R1-F", "BUS1", 0, 30), tripAt("A-dup", "R1-F", "BUS1", 0, 30))
	if is, ok := find(dup, IssueTripOverlap); !ok || !strings.Contains(is.Message, "A и A-dup ТС BUS1 совпадают") {
		t.Fatalf("duplicate: %v", dup)
	}
	nested := run(tripAt("A", "R1-F", "BUS1", 0, 60), tripAt("B", "R1-F", "BUS1", 10, 30), tripAt("C", "R1-F", "BUS1", 20, 100))
	var pairs []string
	for _, is := range nested {
		if is.Code == IssueTripOverlap {
			pairs = append(pairs, is.TripID)
		}
	}
	if fmt.Sprint(pairs) != "[B C C]" {
		t.Fatalf("nested pairs %v (all %v)", pairs, codes(nested))
	}
	if got := run(tripAt("A", "R1-F", "BUS1", 0, 30), tripAt("B", "R1-F", "BUS1", 30, 60)); len(got) != 0 {
		t.Fatalf("back-to-back trips: %v", got)
	}
	block := tripAt("B1", "R1-F", "", 10, 40)
	block.BlockID = "7"
	block2 := tripAt("B2", "R1-F", "", 20, 50)
	block2.BlockID = "7"
	if _, ok := find(run(block, block2), IssueTripOverlap); !ok {
		t.Fatal("trips of one block must not overlap")
	}
	bad := run(tripAt("X", "R1-F", "BUS1", 0, 30), tripAt("X", "R1-F", "BUS2", 40, 60), tripAt("Y", "nope", "", 0, 1), tripAt("Z", "R1-F", "", 30, 10))
	if got := fmt.Sprint(codes(bad)); got != "[TRIP_DUPLICATE/E TRIP_INVALID/E TRIP_INVALID/E]" {
		t.Fatalf("invalid trips: %s", got)
	}
}

// TestValidateCheckpointsStops18 - строка stops-18: при включённом
// критерии A вариант без КП и КП без планового времени в рейсе отклоняются
// с перечнем рейсов; без критерия A замечаний нет.
func TestValidateCheckpointsStops18(t *testing.T) {
	pat := straightPattern()
	for i := range pat.Stops {
		pat.Stops[i].IsCheckpoint = false
	}
	p := domain.Plan{PlanVersion: "v1", Patterns: []domain.RoutePattern{pat}, Trips: []domain.TripInstance{tripAt("T1", "R1-F", "BUS1", 0, 30)}}
	if got := codes(Validate(p, ValidateOptions{CheckpointsRequired: true})); fmt.Sprint(got) != "[NO_CHECKPOINTS/E]" {
		t.Fatalf("no checkpoints: %v", got)
	}
	if got := Validate(p, ValidateOptions{}); len(got) != 0 {
		t.Fatalf("criterion A off: %v", got)
	}
	p.Patterns[0].Stops[2].IsCheckpoint = true
	t2 := tripAt("T2", "R1-F", "BUS1", 40, 70)
	t2.StopTimes = make([]time.Time, 13)
	t2.StopTimes[2] = t2.PlannedStart.Add(5 * time.Minute)
	p.Trips = append(p.Trips, t2)
	is, ok := find(Validate(p, ValidateOptions{CheckpointsRequired: true}), IssueCheckpointNoTime)
	if !ok || !strings.Contains(is.Message, "КП 3") || !strings.Contains(is.Message, "T1") || strings.Contains(is.Message, "T2") {
		t.Fatalf("checkpoint without time: %+v", is)
	}
}

// TestValidateSegmentSpeedRoute05 - строка route-05: участок 6 км за 4
// минуты между соседними остановками даёт предупреждение о плановой
// скорости.
func TestValidateSegmentSpeedRoute05(t *testing.T) {
	pat := domain.RoutePattern{PatternID: "R1-F", RouteNumber: "R1", Direction: domain.DirectionForward,
		Shape: shapeOf(densify([2]float64{0, 0}, [2]float64{7000, 0})...), Stops: stopsAt([2]float64{0, 0}, [2]float64{500, 0}, [2]float64{6500, 0})}
	trip := tripAt("T1", "R1-F", "BUS1", 0, 10)
	trip.StopTimes = []time.Time{trip.PlannedStart, trip.PlannedStart.Add(2 * time.Minute), trip.PlannedStart.Add(6 * time.Minute)}
	is, ok := find(Validate(domain.Plan{PlanVersion: "v1", Patterns: []domain.RoutePattern{pat}, Trips: []domain.TripInstance{trip}}, ValidateOptions{}), IssueSegmentSpeed)
	if !ok || is.Severity != domain.IssueWarning || !strings.Contains(is.Message, "90 км/ч") || *is.StopSeq != 3 {
		t.Fatalf("segment speed = %+v", is)
	}
}

// TestValidateSchemesAndCalendar проверяет временные схемы (route-06),
// календарь (stops-15) и строки расписания: ошибки при неизвестном
// исходном варианте, пересечении схем, схеме без причины, неверной маске
// дня, неизвестном типе дня и неверных временах.
func TestValidateSchemesAndCalendar(t *testing.T) {
	base := straightPattern()
	at := func(h int) time.Time { return time.Date(2026, 11, 24, h, 0, 0, 0, time.UTC) }
	scheme := func(id, replaces string, from, to int, reason string) domain.RoutePattern {
		s := straightPattern()
		s.PatternID, s.ReplacesPatternID, s.ValidFrom, s.ValidTo, s.Reason = id, replaces, at(from), at(to), reason
		return s
	}
	p := domain.Plan{PlanVersion: "v1", Timezone: "+05:00", Patterns: []domain.RoutePattern{
		base, scheme("S1", "R1-F", 3, 7, "ремонт"), scheme("S2", "R1-F", 6, 9, "ремонт"), scheme("S3", "nope", 3, 4, "x"), scheme("S4", "R1-F", 10, 11, ""),
	}}
	var got []string
	for _, is := range Validate(p, ValidateOptions{}) {
		got = append(got, is.PatternID+":"+is.Code)
	}
	if fmt.Sprint(got) != "[S2:SCHEME_INVALID S3:SCHEME_INVALID S4:SCHEME_INVALID]" {
		t.Fatalf("schemes: %v", got)
	}
	cal := &domain.ServiceCalendar{CalendarID: "c1", DayTypes: []domain.DayType{{ID: "wd", Weekdays: "1111100"}, {ID: "bad", Weekdays: "11111"}},
		HolidayDayType: "holiday", Exceptions: []domain.CalendarException{{Date: "2026-11-04", DayType: "we"}}}
	p = domain.Plan{PlanVersion: "v1", Timezone: "+05:00", Patterns: []domain.RoutePattern{base}, Calendar: cal, Schedule: []domain.ScheduleTrip{
		{ScheduleID: "r1", PatternID: "R1-F", DayType: "wd", StartS: 36000, EndS: 37800},
		{ScheduleID: "r2", PatternID: "R1-F", DayType: "sun", StartS: 36000, EndS: 37800},
		{ScheduleID: "r3", PatternID: "R1-F", DayType: "wd", StartS: 37800, EndS: 36000},
		{ScheduleID: "r4", PatternID: "R1-F", DayType: "wd", StartS: 36000, EndS: 39000},
	}}
	got = codes(Validate(p, ValidateOptions{}))
	if fmt.Sprint(got) != "[CALENDAR_INVALID/E CALENDAR_INVALID/E CALENDAR_INVALID/E SCHEDULE_INVALID/E SCHEDULE_INVALID/E SCHEDULE_INVALID/E]" {
		t.Fatalf("calendar and schedule: %v", got)
	}
}

// TestValidateDoesNotModifyPlan проверяет, что проверка не меняет план.
func TestValidateDoesNotModifyPlan(t *testing.T) {
	pat := lassoPattern()
	before := fmt.Sprintf("%+v", pat)
	Validate(domain.Plan{PlanVersion: "v1", Patterns: []domain.RoutePattern{pat}}, ValidateOptions{})
	if after := fmt.Sprintf("%+v", pat); after != before {
		t.Fatal("Validate changed the pattern")
	}
}
