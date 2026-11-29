package plan

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"pgregory.net/rapid"

	"transitlab/internal/domain"
)

// TestParseServiceTimeStops14 - строка stops-14: время расписания в
// секундах суток обслуживания, часы 24 и больше допустимы, ошибки формата
// отклоняются.
func TestParseServiceTimeStops14(t *testing.T) {
	good := map[string]int{"23:40": 85200, "24:05": 86700, " 24:20 ": 87600, "7:05": 25500, "07:05:30": 25530, "00:00": 0, "47:59:59": 172799}
	for in, want := range good {
		if got, err := ParseServiceTime(in); err != nil || got != want {
			t.Errorf("%q = %d %v, want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "24:5", "48:00", "-1:00", "+1:00", "ab:cd", "12:60", "12:00:60", "12", "12:00:00:00", "123:00"} {
		if _, err := ParseServiceTime(in); !errors.Is(err, ErrServiceTime) {
			t.Errorf("%q: err = %v, want ErrServiceTime", in, err)
		}
	}
	if got := FormatServiceTime(86700); got != "24:05" {
		t.Errorf("format 86700 = %s", got)
	}
}

// TestServiceTimeRoundTrip проверяет на случайных значениях, что
// FormatServiceTime и ParseServiceTime согласованы с точностью до минуты.
func TestServiceTimeRoundTrip(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		sec := rapid.IntRange(0, MaxServiceTimeS-1).Draw(t, "sec")
		got, err := ParseServiceTime(FormatServiceTime(sec))
		if err != nil || got != sec-sec%60 {
			t.Fatalf("%d -> %q -> %d %v", sec, FormatServiceTime(sec), got, err)
		}
	})
}

// schedulePlan - синтетический план с календарём будней, выходных и
// праздников и строками расписания каждого типа дня в поясе +05:00.
func schedulePlan() domain.Plan {
	pat := straightPattern()
	stops := func(start int) []int {
		out := make([]int, len(pat.Stops))
		for i := range out {
			out[i] = start + i*120
		}
		return out
	}
	return domain.Plan{
		PlanVersion: "v1", Timezone: "+05:00", Patterns: []domain.RoutePattern{pat},
		Calendar: &domain.ServiceCalendar{
			CalendarID: "c1", ValidFrom: "2026-11-01", ValidTo: "2026-12-31",
			DayTypes: []domain.DayType{{ID: "weekday", Weekdays: "1111100"}, {ID: "weekend", Weekdays: "0000011"}},
			Holidays: []domain.CalendarHoliday{{Date: "2026-11-25", Name: "праздник"}}, HolidayDayType: "weekend",
			Exceptions: []domain.CalendarException{{Date: "2026-11-04", DayType: "weekend", Reason: "перенос"}},
		},
		Schedule: []domain.ScheduleTrip{
			{ScheduleID: "wd-1", PatternID: "R1-F", DayType: "weekday", BlockID: "1", StartS: 23*3600 + 40*60, EndS: 24*3600 + 20*60,
				StopTimesS: []int{85200, 85320, 85440, 85560, 85680, 85800, 85920, 86040, 86160, 86280, 86400, 86520, -1}},
			{ScheduleID: "wd-2", PatternID: "R1-F", DayType: "weekday", BlockID: "1", StartS: 24*3600 + 30*60, EndS: 25 * 3600, StopTimesS: stops(24*3600 + 30*60)},
			{ScheduleID: "we-1", PatternID: "R1-F", DayType: "weekend", StartS: 10 * 3600, EndS: 10*3600 + 1800},
		},
	}
}

// TestMaterializeCalendarStops15 - строка stops-15: будни Пн-Пт и
// исключение 04.11 = выходной: на 03.11 и 05.11 рейсы будней, на 04.11 -
// выходного; праздник по типу праздников; вне срока действия движения нет.
func TestMaterializeCalendarStops15(t *testing.T) {
	cases := []struct {
		date    string
		service bool
		trips   string
	}{
		{"2026-11-03", true, "[wd-1 wd-2]"},
		{"2026-11-04", true, "[we-1]"},
		{"2026-11-05", true, "[wd-1 wd-2]"},
		{"2026-11-07", true, "[we-1]"},
		{"2026-11-25", true, "[we-1]"},
		{"2027-01-11", false, "[]"},
	}
	for _, tc := range cases {
		got, service, err := Materialize(schedulePlan(), tc.date)
		if err != nil {
			t.Fatalf("%s: %v", tc.date, err)
		}
		var rows []string
		for _, tr := range got.Trips {
			rows = append(rows, tr.ScheduleID)
			if tr.ServiceDate != tc.date || tr.DayType == "" {
				t.Errorf("%s: trip %s date %s day type %q", tc.date, tr.TripID, tr.ServiceDate, tr.DayType)
			}
		}
		if service != tc.service || fmt.Sprint(rows) != tc.trips || got.ServiceDate != tc.date {
			t.Errorf("%s: service %v trips %v, want %v %s", tc.date, service, rows, tc.service, tc.trips)
		}
	}
	if _, _, err := Materialize(schedulePlan(), "24.11.2026"); !errors.Is(err, ErrMaterialize) {
		t.Errorf("bad date: %v", err)
	}
}

// TestMaterializeAfterMidnightStops14 - строка stops-14: 24.11, пояс
// +05:00: рейс [23:40, ..., 24:20] - 18:40Z-19:20Z, рейс того же выхода с
// началом 24:30 - 19:30Z, оба с датой обслуживания 24.11; устойчивые
// идентификаторы с выходом; остановка без времени остаётся без времени.
func TestMaterializeAfterMidnightStops14(t *testing.T) {
	got, _, err := Materialize(schedulePlan(), "2026-11-24")
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		id, start, end string
	}{
		{"R1/2026-11-24/F/2340/1", "2026-11-24T18:40:00Z", "2026-11-24T19:20:00Z"},
		{"R1/2026-11-24/F/2430/1", "2026-11-24T19:30:00Z", "2026-11-24T20:00:00Z"},
	}
	if len(got.Trips) != len(want) {
		t.Fatalf("trips %+v", got.Trips)
	}
	for i, w := range want {
		tr := got.Trips[i]
		if tr.TripID != w.id || tr.PlannedStart.Format(time.RFC3339) != w.start || tr.PlannedEnd.Format(time.RFC3339) != w.end || tr.BlockID != "1" || tr.ServiceDate != "2026-11-24" {
			t.Errorf("trip %d = %s %s-%s block %q", i, tr.TripID, tr.PlannedStart.Format(time.RFC3339), tr.PlannedEnd.Format(time.RFC3339), tr.BlockID)
		}
	}
	first := got.Trips[0]
	if first.StopTimes[10].Format(time.RFC3339) != "2026-11-24T19:00:00Z" || !first.StopTimes[12].IsZero() {
		t.Errorf("stop times %v", first.StopTimes)
	}
	if issues := Validate(got, ValidateOptions{}); len(issues) != 0 {
		t.Errorf("materialized plan issues: %v", issues)
	}
}

// TestTripIDStableStops17 - строка stops-17: идентификатор рейса не зависит
// от других рейсов дня, поэтому вставка кругорейса не меняет
// идентификаторы остальных рейсов.
func TestTripIDStableStops17(t *testing.T) {
	p := schedulePlan()
	before, _, err := Materialize(p, "2026-11-24")
	if err != nil {
		t.Fatal(err)
	}
	p.Schedule = append(p.Schedule, domain.ScheduleTrip{ScheduleID: "wd-extra", PatternID: "R1-F", DayType: "weekday", BlockID: "1", StartS: 22 * 3600, EndS: 22*3600 + 1800})
	after, _, err := Materialize(p, "2026-11-24")
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, tr := range after.Trips {
		ids[tr.TripID] = true
	}
	for _, tr := range before.Trips {
		if !ids[tr.TripID] {
			t.Errorf("trip %s disappeared after inserting a round trip", tr.TripID)
		}
	}
	if got := TripID("R1", "2026-11-24", domain.DirectionReverse, 9*3600+5*60, ""); got != "R1/2026-11-24/R/0905" {
		t.Errorf("trip id = %s", got)
	}
	p.Schedule = append(p.Schedule, domain.ScheduleTrip{ScheduleID: "wd-dup", PatternID: "R1-F", DayType: "weekday", BlockID: "1", StartS: 22 * 3600, EndS: 22*3600 + 900})
	if _, _, err := Materialize(p, "2026-11-24"); !errors.Is(err, ErrMaterialize) {
		t.Errorf("duplicate trip id: %v", err)
	}
	if is, ok := find(Validate(p, ValidateOptions{}), IssueScheduleInvalid); !ok || is.PatternID != "R1-F" {
		t.Errorf("validator must report the duplicate schedule rows: %+v", is)
	}
}

// TestPatternForRoute06 - строка route-06: временная схема 08:00-12:00
// заменяет вариант для рейса 09:00, рейс 13:00 и рейс, начинающийся ровно
// в конце интервала, остаются на исходном варианте; из двух подходящих
// схем берётся более поздняя.
func TestPatternForRoute06(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 11, 24, h, m, 0, 0, time.UTC) }
	base := straightPattern()
	scheme := straightPattern()
	scheme.PatternID, scheme.ReplacesPatternID, scheme.ValidFrom, scheme.ValidTo, scheme.Reason = "R1-F-tmp", "R1-F", at(8, 0), at(12, 0), "ремонт моста"
	late := straightPattern()
	late.PatternID, late.ReplacesPatternID, late.ValidFrom, late.ValidTo, late.Reason = "R1-F-tmp2", "R1-F", at(8, 30), time.Time{}, "перекрытие"
	p := domain.Plan{Patterns: []domain.RoutePattern{base, scheme}}
	cases := []struct {
		start time.Time
		want  string
	}{
		{at(7, 59), "R1-F"}, {at(8, 0), "R1-F-tmp"}, {at(9, 0), "R1-F-tmp"}, {at(12, 0), "R1-F"}, {at(13, 0), "R1-F"},
	}
	for _, c := range cases {
		got, ok := PatternFor(p, domain.TripInstance{PatternID: "R1-F", PlannedStart: c.start})
		if !ok || got.PatternID != c.want {
			t.Errorf("%s: %s %v, want %s", c.start.Format("15:04"), got.PatternID, ok, c.want)
		}
	}
	p.Patterns = append(p.Patterns, late)
	if got, _ := PatternFor(p, domain.TripInstance{PatternID: "R1-F", PlannedStart: at(9, 0)}); got.PatternID != "R1-F-tmp2" {
		t.Errorf("later scheme: %s", got.PatternID)
	}
	if _, ok := PatternFor(p, domain.TripInstance{PatternID: "nope"}); ok {
		t.Error("unknown pattern must give false")
	}
	if issues := Validate(domain.Plan{Patterns: []domain.RoutePattern{base, scheme}}, ValidateOptions{}); len(issues) != 0 {
		t.Errorf("valid scheme issues: %v", issues)
	}
}

// TestLoadLocation проверяет пояса плана: IANA-имя, UTC, смещение и отказ
// на пустом и неизвестном значении.
func TestLoadLocation(t *testing.T) {
	for _, tz := range []string{"Europe/Moscow", "UTC", "+05:00", "-03:30"} {
		if _, err := LoadLocation(tz); err != nil {
			t.Errorf("%s: %v", tz, err)
		}
	}
	for _, tz := range []string{"", "Mars/Olympus", "+5"} {
		if _, err := LoadLocation(tz); !errors.Is(err, ErrTimezone) {
			t.Errorf("%q: %v", tz, err)
		}
	}
}

// TestMaterializeDirectTripsStops15 - строка stops-15: рейс плана без даты
// обслуживания относится к дате своего планового начала в поясе плана (с
// учётом начала суток обслуживания), а не к каждой дате, и получает эту
// дату; рейс с датой - только к своей дате.
func TestMaterializeDirectTripsStops15(t *testing.T) {
	p := domain.Plan{PlanVersion: "v1", Timezone: "+05:00", ServiceDayStartS: 3 * 3600, Patterns: []domain.RoutePattern{straightPattern()}}
	at := func(day, h, m int) time.Time { return time.Date(2026, 11, day, h, m, 0, 0, time.UTC) }
	p.Trips = []domain.TripInstance{
		{TripID: "late", PatternID: "R1-F", PlannedStart: at(24, 20, 30), PlannedEnd: at(24, 21, 0)},
		{TripID: "day", PatternID: "R1-F", PlannedStart: at(24, 5, 0), PlannedEnd: at(24, 5, 30)},
		{TripID: "dated", PatternID: "R1-F", ServiceDate: "2026-11-25", PlannedStart: at(24, 23, 0), PlannedEnd: at(24, 23, 30)},
	}
	ids := func(date string) string {
		got, _, err := Materialize(p, date)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, tr := range got.Trips {
			out = append(out, tr.TripID+"@"+tr.ServiceDate)
		}
		return fmt.Sprint(out)
	}
	if got := ids("2026-11-24"); got != "[day@2026-11-24 late@2026-11-24]" {
		t.Errorf("24.11: %s", got)
	}
	if got := ids("2026-11-25"); got != "[dated@2026-11-25]" {
		t.Errorf("25.11: %s", got)
	}
	if p.Trips[0].ServiceDate != "" {
		t.Error("Materialize must not change the input plan")
	}
}
