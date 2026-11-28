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

// planInput - входные параметры сборки плана: пути к файлам геометрии,
// остановок и расписания, дата рейсов (YYYY-MM-DD), часовой пояс
// расписания, номер маршрута, профиль источника, версия плана и
// необязательное устройство всех рейсов.
type planInput struct {
	ForwardPath  string
	ReversePath  string
	StopsPath    string
	SchedulePath string
	ServiceDate  string
	Timezone     string
	Route        string
	Profile      string
	PlanVersion  string
	VehicleID    string
}

// scheduleStop - остановка направления в schedule.json: порядковый номер,
// название и плановые времена "HH:MM" по ключам round_trip_<N>.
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

// buildPlan читает файлы in и собирает план: варианты маршрута по
// направлениям с остановками в порядке point_order (оси координат
// выбираются по совпадению с геометрией, первая и последняя остановки -
// КП) и рейсы по кругорейсам расписания с плановыми временами остановок в
// UTC. Возвращает план и предупреждения (переставленные оси, расхождение
// названий). Ошибка errInput - отсутствуют параметры, число остановок в
// расписании и в файле координат не совпадает или у рейса нет времени
// первой или последней остановки.
func buildPlan(in planInput) (domain.Plan, []string, error) {
	switch {
	case in.ForwardPath == "" || in.ReversePath == "" || in.StopsPath == "" || in.SchedulePath == "":
		return domain.Plan{}, nil, fmt.Errorf("%w: flags -forward, -reverse, -stops and -schedule are required", errInput)
	case in.Route == "":
		return domain.Plan{}, nil, fmt.Errorf("%w: flag -route is required", errInput)
	}
	date, err := time.Parse("2006-01-02", in.ServiceDate)
	if err != nil {
		return domain.Plan{}, nil, fmt.Errorf("%w: service date %q: %v", errInput, in.ServiceDate, err)
	}
	loc, err := parseLocation(in.Timezone)
	if err != nil {
		return domain.Plan{}, nil, err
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
	out := domain.Plan{PlanVersion: version, SourceProfile: in.Profile, Timezone: in.Timezone}
	var warnings []string
	byRound := map[int][]domain.TripInstance{}
	for _, d := range directions {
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
		rounds := sd.RoundTrips
		if len(rounds) == 0 {
			rounds = roundTripsOf(stops)
		}
		var trips []domain.TripInstance
		for _, k := range rounds {
			t, err := buildTrip(in, date, loc, pattern, d.suffix, k, stops)
			if err != nil {
				return domain.Plan{}, nil, err
			}
			trips = append(trips, t)
			byRound[k] = append(byRound[k], t)
		}
		setOffsets(&pattern, trips)
		out.Patterns = append(out.Patterns, pattern)
	}
	rounds := make([]int, 0, len(byRound))
	for k := range byRound {
		rounds = append(rounds, k)
	}
	sort.Ints(rounds)
	for _, k := range rounds {
		out.Trips = append(out.Trips, byRound[k]...)
	}
	sort.SliceStable(out.Trips, func(i, j int) bool { return out.Trips[i].PlannedStart.Before(out.Trips[j].PlannedStart) })
	return out, warnings, nil
}

// buildTrip строит рейс кругорейса k варианта pattern: идентификатор
// <маршрут>/<дата>/<k><F|R>, плановые времена остановок из расписания в
// поясе loc, переведённые в UTC, начало - время первой остановки,
// окончание - время последней. Остановка без времени получает нулевое
// время. Ошибка errInput - нет времени первой или последней остановки или
// время не в формате HH:MM.
func buildTrip(in planInput, date time.Time, loc *time.Location, pattern domain.RoutePattern, suffix string, k int, stops []scheduleStop) (domain.TripInstance, error) {
	key := fmt.Sprintf("round_trip_%d", k)
	t := domain.TripInstance{
		TripID:      fmt.Sprintf("%s/%s/%d%s", in.Route, in.ServiceDate, k, suffix),
		PatternID:   pattern.PatternID,
		VehicleID:   in.VehicleID,
		ServiceDate: in.ServiceDate,
		StopTimes:   make([]time.Time, len(stops)),
	}
	for i, s := range stops {
		hm, ok := s.Planned[key]
		if !ok || strings.TrimSpace(hm) == "" {
			continue
		}
		clock, err := time.Parse("15:04", strings.TrimSpace(hm))
		if err != nil {
			return domain.TripInstance{}, fmt.Errorf("%w: trip %s stop %d: planned time %q: %v", errInput, t.TripID, i+1, hm, err)
		}
		t.StopTimes[i] = time.Date(date.Year(), date.Month(), date.Day(), clock.Hour(), clock.Minute(), 0, 0, loc).UTC()
	}
	first, last := t.StopTimes[0], t.StopTimes[len(t.StopTimes)-1]
	if first.IsZero() || last.IsZero() {
		return domain.TripInstance{}, fmt.Errorf("%w: trip %s has no planned time for the first or last stop", errInput, t.TripID)
	}
	if last.Before(first) {
		return domain.TripInstance{}, fmt.Errorf("%w: trip %s ends before it starts", errInput, t.TripID)
	}
	t.PlannedStart, t.PlannedEnd = first, last
	return t, nil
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
			if t.StopTimes[i].IsZero() {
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

// parseLocation разбирает часовой пояс расписания: "UTC", смещение вида
// +05:00 или IANA-имя. Ошибка errInput - пустое или нераспознанное значение.
func parseLocation(tz string) (*time.Location, error) {
	switch tz {
	case "":
		return nil, fmt.Errorf("%w: flag -tz is required", errInput)
	case "UTC", "Z", "+00:00":
		return time.UTC, nil
	}
	if strings.HasPrefix(tz, "+") || strings.HasPrefix(tz, "-") {
		t, err := time.Parse("-07:00", tz)
		if err != nil {
			return nil, fmt.Errorf("%w: timezone %q: %v", errInput, tz, err)
		}
		_, off := t.Zone()
		return time.FixedZone(tz, off), nil
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return nil, fmt.Errorf("%w: timezone %q: %v", errInput, tz, err)
	}
	return loc, nil
}

// sameName сравнивает названия остановок без учёта регистра и пробелов по
// краям.
func sameName(a, b string) bool {
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}
