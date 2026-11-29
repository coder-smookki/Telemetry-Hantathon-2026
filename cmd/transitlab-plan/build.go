package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
	"transitlab/internal/plan"
)

// errInput возвращается (в обёртке с подробностями) при отсутствующих
// обязательных параметрах и несогласованных входных данных.
var errInput = errors.New("transitlab-plan: invalid input")

// errValidation возвращается (в обёртке со списком ошибок), если проверка
// собранного плана (plan.Validate) нашла ошибки: такой план не
// записывается.
var errValidation = errors.New("transitlab-plan: plan has validation errors")

// Форматы идентификаторов рейсов (-trip-ids).
const (
	// tripIDsStable - устойчивый идентификатор plan.TripID
	// (<маршрут>/<дата>/<F|R>/<ЧЧММ>[/<выход>], stops-17).
	tripIDsStable = "stable"
	// tripIDsRound - идентификатор контрольной точки 1
	// (<маршрут>/<дата>/<кругорейс><F|R>) для сверки со старыми списками
	// рейсов.
	tripIDsRound = "round"
)

// planInput - входные параметры сборки плана: пути к файлам геометрии,
// остановок и расписания, дата рейсов (YYYY-MM-DD), часовой пояс
// расписания, номер маршрута, профиль источника, версия плана,
// необязательное устройство всех рейсов, выход (блок) всех кругорейсов,
// формат идентификаторов рейсов, арендатор, начало действия версии (RFC
// 3339), начало суток обслуживания (ЧЧ:ММ), файл календаря и тип дня
// расписания, обрезка линии после последней остановки, проверка КП и
// радиус остановки для проверки плана.
type planInput struct {
	ForwardPath         string
	ReversePath         string
	StopsPath           string
	SchedulePath        string
	ServiceDate         string
	Timezone            string
	Route               string
	Profile             string
	PlanVersion         string
	VehicleID           string
	BlockID             string
	TripIDs             string
	TenantID            string
	EffectiveFrom       string
	ServiceDayStart     string
	CalendarPath        string
	DayType             string
	TrimPastLastStop    bool
	CheckpointsRequired bool
	StopRadiusM         float64
}

// scheduleStop - остановка направления в schedule.json: порядковый номер,
// название и плановые времена "ЧЧ:ММ" по ключам round_trip_<N> (часы 24 и
// больше - после полуночи своих суток обслуживания).
type scheduleStop struct {
	Order   int               `json:"order"`
	Name    string            `json:"name"`
	Planned map[string]string `json:"planned"`
}

// scheduleDirection - направление в schedule.json: номера кругорейсов и
// остановки.
type scheduleDirection struct {
	RoundTrips []int          `json:"round_trips"`
	Stops      []scheduleStop `json:"stops"`
}

// scheduleFile - расписание, выгруженное из файла заказчика: направления
// forward и reverse.
type scheduleFile struct {
	Directions map[domain.Direction]scheduleDirection `json:"directions"`
}

// directions - направления плана в порядке выполнения кругорейса и
// суффиксы идентификаторов вариантов и рейсов.
var directions = []struct {
	dir    domain.Direction
	suffix string
}{
	{domain.DirectionForward, "F"},
	{domain.DirectionReverse, "R"},
}

// roundRow - строка расписания кругорейса k направления с суффиксом suffix.
type roundRow struct {
	k      int
	dirIdx int
	row    domain.ScheduleTrip
}

// buildPlan читает файлы in и собирает план: варианты маршрута по
// направлениям с остановками в порядке point_order (оси координат
// выбираются по совпадению с геометрией, положение вдоль линии - по
// порядку следования, первая и последняя остановки - КП) и рейсы по
// кругорейсам расписания. Времена расписания - секунды суток обслуживания
// (plan.ParseServiceTime): время остановки меньше предыдущего в рейсе и
// начало рейса раньше начала предыдущего рейса выхода переносятся на 24 ч
// вперёд с предупреждением (stops-14). Рейсы материализуются на дату
// plan.Materialize: с календарём (-calendar, -day-type) план хранит
// календарь и строки расписания, без него - только рейсы даты.
// Идентификаторы рейсов - устойчивые (plan.TripID) или, при -trip-ids
// round, прежние по номеру кругорейса. Собранный план проверяется
// plan.Validate: ошибки - errValidation, предупреждения записываются в
// Plan.Issues и возвращаются вместе с предупреждениями сборки
// (переставленные оси, расхождение названий, перенос на 24 ч, обрезка
// линии). Ошибка errInput - отсутствуют параметры, число остановок в
// расписании и в файле координат не совпадает, у рейса нет времени первой
// или последней остановки, неверное время, дата, пояс или календарь.
func buildPlan(in planInput) (domain.Plan, []string, error) {
	switch {
	case in.ForwardPath == "" || in.ReversePath == "" || in.StopsPath == "" || in.SchedulePath == "":
		return domain.Plan{}, nil, fmt.Errorf("%w: flags -forward, -reverse, -stops and -schedule are required", errInput)
	case in.Route == "":
		return domain.Plan{}, nil, fmt.Errorf("%w: flag -route is required", errInput)
	case in.TripIDs != "" && in.TripIDs != tripIDsStable && in.TripIDs != tripIDsRound:
		return domain.Plan{}, nil, fmt.Errorf("%w: -trip-ids must be %s or %s", errInput, tripIDsStable, tripIDsRound)
	case (in.CalendarPath == "") != (in.DayType == ""):
		return domain.Plan{}, nil, fmt.Errorf("%w: flags -calendar and -day-type go together", errInput)
	}
	if _, err := time.Parse(time.DateOnly, in.ServiceDate); err != nil {
		return domain.Plan{}, nil, fmt.Errorf("%w: service date %q: %v", errInput, in.ServiceDate, err)
	}
	if _, err := plan.LoadLocation(in.Timezone); err != nil {
		return domain.Plan{}, nil, fmt.Errorf("%w: %v", errInput, err)
	}
	dayStart := 0
	if in.ServiceDayStart != "" {
		s, err := plan.ParseServiceTime(in.ServiceDayStart)
		if err != nil || s >= 86400 {
			return domain.Plan{}, nil, fmt.Errorf("%w: service day start %q", errInput, in.ServiceDayStart)
		}
		dayStart = s
	}
	var effective time.Time
	if in.EffectiveFrom != "" {
		t, err := time.Parse(time.RFC3339, in.EffectiveFrom)
		if err != nil {
			return domain.Plan{}, nil, fmt.Errorf("%w: effective from %q: %v", errInput, in.EffectiveFrom, err)
		}
		effective = t.UTC()
	}
	sched, err := readSchedule(in.SchedulePath)
	if err != nil {
		return domain.Plan{}, nil, err
	}
	sf, err := os.Open(in.StopsPath)
	if err != nil {
		return domain.Plan{}, nil, err
	}
	rows, err := plan.ParseStopCSV(sf)
	sf.Close()
	if err != nil {
		return domain.Plan{}, nil, err
	}
	version := in.PlanVersion
	if version == "" {
		version = in.Profile + "/" + in.ServiceDate
	}
	out := domain.Plan{PlanVersion: version, SourceProfile: in.Profile, Timezone: in.Timezone, TenantID: in.TenantID,
		ServiceDate: in.ServiceDate, Status: domain.PlanPublished, EffectiveFrom: effective, ServiceDayStartS: dayStart}
	var warnings []string
	var all []roundRow
	for di, d := range directions {
		path := in.ForwardPath
		if d.dir == domain.DirectionReverse {
			path = in.ReversePath
		}
		shape, line, err := readLine(path)
		if err != nil {
			return domain.Plan{}, nil, err
		}
		occ, swapped, err := plan.OrientStops(rows, d.dir, line)
		if err != nil {
			return domain.Plan{}, nil, err
		}
		if swapped {
			warnings = append(warnings, fmt.Sprintf("%s: latitude/longitude columns are swapped for direction %s", in.StopsPath, d.dir))
		}
		sd, ok := sched.Directions[d.dir]
		if !ok {
			return domain.Plan{}, nil, fmt.Errorf("%w: schedule has no direction %s", errInput, d.dir)
		}
		stops := append([]scheduleStop(nil), sd.Stops...)
		sort.SliceStable(stops, func(i, j int) bool { return stops[i].Order < stops[j].Order })
		if len(stops) != len(occ) {
			return domain.Plan{}, nil, fmt.Errorf("%w: direction %s has %d schedule stops and %d stop coordinates", errInput, d.dir, len(stops), len(occ))
		}
		for i := range occ {
			if !sameName(occ[i].Name, stops[i].Name) {
				warnings = append(warnings, fmt.Sprintf("direction %s stop %d: schedule name %q differs from coordinates name %q", d.dir, i+1, stops[i].Name, occ[i].Name))
			}
		}
		occ[0].IsCheckpoint, occ[len(occ)-1].IsCheckpoint = true, true
		pattern := domain.RoutePattern{
			PatternID:     in.Route + "-" + d.suffix,
			RouteNumber:   in.Route,
			Direction:     d.dir,
			SourceProfile: in.Profile,
			PlanVersion:   version,
			Shape:         shape,
			Stops:         occ,
		}
		if in.TrimPastLastStop {
			trimmed, changed, err := plan.TrimPastLastStop(pattern, in.StopRadiusM)
			if err != nil {
				return domain.Plan{}, nil, err
			}
			if changed {
				pattern = trimmed
				warnings = append(warnings, fmt.Sprintf("variant %s: trip end set to the first approach to the last stop, %.0f m of %.0f m (-trim-past-last-stop)", pattern.PatternID, *pattern.EndAlongM, line.Length()))
			}
		}
		rounds := sd.RoundTrips
		if len(rounds) == 0 {
			rounds = roundTripsOf(stops)
		}
		for _, k := range rounds {
			row, rowWarnings, err := scheduleRow(in, pattern, d.suffix, k, stops)
			if err != nil {
				return domain.Plan{}, nil, err
			}
			warnings = append(warnings, rowWarnings...)
			all = append(all, roundRow{k: k, dirIdx: di, row: row})
		}
		out.Patterns = append(out.Patterns, pattern)
	}
	warnings = append(warnings, orderBlock(all)...)
	for _, r := range all {
		out.Schedule = append(out.Schedule, r.row)
	}
	materialized, err := materialize(in, out)
	if err != nil {
		return domain.Plan{}, nil, err
	}
	out.Trips = materialized.Trips
	if in.TripIDs == tripIDsRound {
		for i := range out.Trips {
			out.Trips[i].TripID = fmt.Sprintf("%s/%s/%s", in.Route, in.ServiceDate, out.Trips[i].ScheduleID)
		}
	}
	for i := range out.Patterns {
		var trips []domain.TripInstance
		for _, t := range out.Trips {
			if t.PatternID == out.Patterns[i].PatternID {
				trips = append(trips, t)
			}
		}
		setOffsets(&out.Patterns[i], trips)
	}
	if in.CalendarPath == "" {
		out.Schedule = nil
	} else {
		out.Calendar, out.Schedule = materialized.Calendar, materialized.Schedule
	}
	issues := plan.Validate(out, plan.ValidateOptions{StopRadiusM: in.StopRadiusM, CheckpointsRequired: in.CheckpointsRequired})
	if errs := plan.Errors(issues); len(errs) > 0 {
		var msgs []string
		for _, is := range errs {
			msgs = append(msgs, fmt.Sprintf("%s %s: %s", is.Code, is.PatternID+is.TripID, is.Message))
		}
		return domain.Plan{}, nil, fmt.Errorf("%w:\n  %s", errValidation, strings.Join(msgs, "\n  "))
	}
	for _, is := range issues {
		warnings = append(warnings, fmt.Sprintf("%s %s: %s", is.Code, is.PatternID, is.Message))
	}
	out.Issues = issues
	return out, warnings, nil
}

// materialize материализует рейсы плана p на дату in.ServiceDate: с
// календарём in.CalendarPath строки расписания получают тип дня
// in.DayType, и дата без движения по этому типу - errInput; без календаря
// действуют все строки.
func materialize(in planInput, p domain.Plan) (domain.Plan, error) {
	if in.CalendarPath != "" {
		raw, err := os.ReadFile(in.CalendarPath)
		if err != nil {
			return domain.Plan{}, err
		}
		var cal domain.ServiceCalendar
		if err := json.Unmarshal(raw, &cal); err != nil {
			return domain.Plan{}, fmt.Errorf("%s: %w", in.CalendarPath, err)
		}
		p.Calendar = &cal
		rows := make([]domain.ScheduleTrip, len(p.Schedule))
		for i, r := range p.Schedule {
			r.DayType = in.DayType
			rows[i] = r
		}
		p.Schedule = rows
		dt, ok, err := cal.DayTypeOn(in.ServiceDate)
		if err != nil {
			return domain.Plan{}, fmt.Errorf("%w: %v", errInput, err)
		}
		if !ok || dt != in.DayType {
			return domain.Plan{}, fmt.Errorf("%w: service date %s has day type %q in calendar %s, the schedule is for %q", errInput, in.ServiceDate, dt, cal.CalendarID, in.DayType)
		}
	}
	m, _, err := plan.Materialize(p, in.ServiceDate)
	if err != nil {
		return domain.Plan{}, fmt.Errorf("%w: %v", errInput, err)
	}
	return m, nil
}

// scheduleRow строит строку расписания кругорейса k варианта pattern:
// идентификатор строки <k><F|R>, плановые времена остановок в секундах
// суток обслуживания (время меньше предыдущего в рейсе переносится на 24 ч
// вперёд с предупреждением; остановка без времени получает -1), начало -
// время первой остановки, окончание - время последней. Ошибка errInput -
// нет времени первой или последней остановки или время не в формате
// ЧЧ:ММ.
func scheduleRow(in planInput, pattern domain.RoutePattern, suffix string, k int, stops []scheduleStop) (domain.ScheduleTrip, []string, error) {
	key := fmt.Sprintf("round_trip_%d", k)
	row := domain.ScheduleTrip{ScheduleID: fmt.Sprintf("%d%s", k, suffix), PatternID: pattern.PatternID, BlockID: in.BlockID, VehicleID: in.VehicleID,
		StopTimesS: make([]int, len(stops))}
	var warnings []string
	prev, shift := -1, 0
	for i, s := range stops {
		row.StopTimesS[i] = -1
		hm, ok := s.Planned[key]
		if !ok || strings.TrimSpace(hm) == "" {
			continue
		}
		sec, err := plan.ParseServiceTime(hm)
		if err != nil {
			return domain.ScheduleTrip{}, nil, fmt.Errorf("%w: round trip %s stop %d: planned time %q: %v", errInput, row.ScheduleID, i+1, hm, err)
		}
		sec += shift
		if prev >= 0 && sec < prev {
			shift += 86400
			sec += 86400
			warnings = append(warnings, fmt.Sprintf("round trip %s stop %d: planned time %s is earlier than the previous stop, moved 24 h forward (%s)", row.ScheduleID, i+1, strings.TrimSpace(hm), plan.FormatServiceTime(sec)))
		}
		row.StopTimesS[i] = sec
		prev = sec
	}
	first, last := row.StopTimesS[0], row.StopTimesS[len(row.StopTimesS)-1]
	if first < 0 || last < 0 {
		return domain.ScheduleTrip{}, nil, fmt.Errorf("%w: round trip %s has no planned time for the first or last stop", errInput, row.ScheduleID)
	}
	row.StartS, row.EndS = first, last
	return row, warnings, nil
}

// orderBlock упорядочивает строки расписания выхода по кругорейсу и
// направлению и переносит на 24 ч вперёд рейс, который начинается раньше
// начала предыдущего рейса выхода (рейс после полуночи, записанный
// временем 00:30 после рейса 23:50), с предупреждением.
func orderBlock(rows []roundRow) []string {
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].k != rows[j].k {
			return rows[i].k < rows[j].k
		}
		return rows[i].dirIdx < rows[j].dirIdx
	})
	var warnings []string
	prevStart := -1
	for i := range rows {
		r := &rows[i].row
		if prevStart >= 0 && r.StartS < prevStart {
			for k := range r.StopTimesS {
				if r.StopTimesS[k] >= 0 {
					r.StopTimesS[k] += 86400
				}
			}
			r.StartS += 86400
			r.EndS += 86400
			warnings = append(warnings, fmt.Sprintf("round trip %s starts before the previous trip of the block, moved 24 h forward (%s)", r.ScheduleID, plan.FormatServiceTime(r.StartS)))
		}
		prevStart = r.StartS
	}
	return warnings
}

// setOffsets заполняет PlannedOffsetS остановок варианта, если смещение
// планового времени от начала рейса одинаково во всех рейсах trips; иначе
// смещение не задаётся и действуют StopTimes рейсов.
func setOffsets(pattern *domain.RoutePattern, trips []domain.TripInstance) {
	if len(trips) == 0 {
		return
	}
	for i := range pattern.Stops {
		var offset *int
		agree := true
		for _, t := range trips {
			if i >= len(t.StopTimes) || t.StopTimes[i].IsZero() {
				agree = false
				break
			}
			v := int(t.StopTimes[i].Sub(t.PlannedStart) / time.Second)
			if offset != nil && *offset != v {
				agree = false
				break
			}
			offset = &v
		}
		if agree {
			pattern.Stops[i].PlannedOffsetS = offset
		}
	}
}

// roundTripsOf возвращает номера кругорейсов, упомянутые в ключах
// round_trip_<N> плановых времён остановок, по возрастанию.
func roundTripsOf(stops []scheduleStop) []int {
	seen := map[int]bool{}
	for _, s := range stops {
		for key := range s.Planned {
			var k int
			if _, err := fmt.Sscanf(key, "round_trip_%d", &k); err == nil {
				seen[k] = true
			}
		}
	}
	out := make([]int, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Ints(out)
	return out
}

// readSchedule читает расписание из path. Ошибка возвращается при ошибке
// чтения или разбора JSON.
func readSchedule(path string) (scheduleFile, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return scheduleFile{}, err
	}
	var s scheduleFile
	if err := json.Unmarshal(raw, &s); err != nil {
		return scheduleFile{}, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

// readLine читает WKT LINESTRING из path и возвращает вершины и
// полилинию для линейной привязки остановок.
func readLine(path string) ([]domain.LatLon, *geo.Polyline, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	pts, err := plan.ParseWKTLineString(string(raw))
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	line, err := geo.NewPolyline(pts)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	return pts, line, nil
}

// sameName сравнивает названия остановок без учёта регистра и пробелов по
// краям.
func sameName(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}
