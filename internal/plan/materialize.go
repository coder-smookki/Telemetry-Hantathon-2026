package plan

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// ErrMaterialize возвращается (в обёртке с подробностями), если рейсы на
// дату не материализуются: неверная дата или пояс, неизвестный вариант
// строки расписания, неверный календарь, неверные времена или повтор
// идентификатора рейса.
var ErrMaterialize = errors.New("plan: cannot materialize trips")

// DirectionCode возвращает код направления в идентификаторе рейса: F для
// прямого, R для обратного, иначе само значение направления.
func DirectionCode(dir domain.Direction) string {
	switch dir {
	case domain.DirectionForward:
		return "F"
	case domain.DirectionReverse:
		return "R"
	}
	return string(dir)
}

// TripID возвращает устойчивый идентификатор рейса (stops-17):
// <маршрут>/<дата>/<направление>/<ЧЧММ>[/<выход>], где направление - код
// DirectionCode, ЧЧММ - плановое начало startS в секундах суток
// обслуживания (часы 24 и больше у рейса после полуночи), выход - blockID,
// если он задан. Идентификатор не зависит от числа и порядка других рейсов
// дня, поэтому вставка или удаление кругорейса не меняет идентификаторы и
// цепочки ревизий остальных рейсов.
func TripID(route, serviceDate string, dir domain.Direction, startS int, blockID string) string {
	id := fmt.Sprintf("%s/%s/%s/%02d%02d", route, serviceDate, DirectionCode(dir), startS/3600, startS%3600/60)
	if blockID != "" {
		id += "/" + blockID
	}
	return id
}

// Materialize возвращает план p на дату обслуживания date (stops-15,
// stops-14): копию p с ServiceDate = date, в которой Trips - рейсы p.Trips
// этой даты (дата рейса без ServiceDate - дата обслуживания его планового
// начала в поясе плана с началом суток ServiceDayStartS,
// domain.ServiceDateOf; она записывается в рейс) и рейсы из строк
// расписания p.Schedule для типа дня даты. Тип дня выбирает календарь
// p.Calendar (ServiceCalendar.DayTypeOn); без календаря действуют строки с
// пустым DayType. Плановые времена строки - секунды суток обслуживания в
// поясе p.Timezone (domain.ServiceDayInstant): 24 ч и больше - после
// полуночи того же дня обслуживания; отрицательное время остановки -
// планового времени нет. Идентификатор материализованного рейса - TripID.
// Второе значение false - в эту дату по календарю движения нет (рейсов из
// расписания нет). Рейсы упорядочены по плановому началу и
// идентификатору. Ошибка ErrMaterialize - неверная дата, пояс, календарь,
// вариант или времена строки, повтор идентификатора рейса.
func Materialize(p domain.Plan, date string) (domain.Plan, bool, error) {
	if _, err := time.Parse(time.DateOnly, date); err != nil {
		return domain.Plan{}, false, fmt.Errorf("%w: date %q is not YYYY-MM-DD", ErrMaterialize, date)
	}
	out := p
	out.ServiceDate = date
	out.Trips = nil
	var tripLoc *time.Location
	for _, t := range p.Trips {
		if t.ServiceDate == "" {
			if tripLoc == nil {
				loc, err := LoadLocation(p.Timezone)
				if err != nil {
					loc = time.UTC
				}
				tripLoc = loc
			}
			t.ServiceDate = domain.ServiceDateOf(t.PlannedStart, tripLoc, p.ServiceDayStartS)
		}
		if t.ServiceDate == date {
			out.Trips = append(out.Trips, t)
		}
	}
	dayType, service := "", true
	if p.Calendar != nil {
		dt, ok, err := p.Calendar.DayTypeOn(date)
		if err != nil {
			return domain.Plan{}, false, fmt.Errorf("%w: %v", ErrMaterialize, err)
		}
		dayType, service = dt, ok
	}
	if service && len(p.Schedule) > 0 {
		loc, err := LoadLocation(p.Timezone)
		if err != nil {
			return domain.Plan{}, false, fmt.Errorf("%w: %v", ErrMaterialize, err)
		}
		for _, row := range p.Schedule {
			if row.DayType != dayType {
				continue
			}
			t, err := materializeRow(p, row, date, loc)
			if err != nil {
				return domain.Plan{}, false, err
			}
			out.Trips = append(out.Trips, t)
		}
	}
	sort.SliceStable(out.Trips, func(i, j int) bool {
		a, b := out.Trips[i], out.Trips[j]
		if !a.PlannedStart.Equal(b.PlannedStart) {
			return a.PlannedStart.Before(b.PlannedStart)
		}
		return a.TripID < b.TripID
	})
	seen := map[string]bool{}
	for _, t := range out.Trips {
		if seen[t.TripID] {
			return domain.Plan{}, false, fmt.Errorf("%w: duplicate trip id %q", ErrMaterialize, t.TripID)
		}
		seen[t.TripID] = true
	}
	return out, service, nil
}

// materializeRow строит рейс даты date в поясе loc из строки расписания row
// плана p.
func materializeRow(p domain.Plan, row domain.ScheduleTrip, date string, loc *time.Location) (domain.TripInstance, error) {
	pat, ok := p.Pattern(row.PatternID)
	if !ok {
		return domain.TripInstance{}, fmt.Errorf("%w: schedule row %s: unknown pattern %s", ErrMaterialize, row.ScheduleID, row.PatternID)
	}
	if row.EndS < row.StartS || row.EndS >= MaxServiceTimeS {
		return domain.TripInstance{}, fmt.Errorf("%w: schedule row %s: end %d s before start %d s or out of the service day", ErrMaterialize, row.ScheduleID, row.EndS, row.StartS)
	}
	start, err := domain.ServiceDayInstant(date, loc, row.StartS)
	if err != nil {
		return domain.TripInstance{}, fmt.Errorf("%w: schedule row %s: %v", ErrMaterialize, row.ScheduleID, err)
	}
	end, err := domain.ServiceDayInstant(date, loc, row.EndS)
	if err != nil {
		return domain.TripInstance{}, fmt.Errorf("%w: schedule row %s: %v", ErrMaterialize, row.ScheduleID, err)
	}
	t := domain.TripInstance{
		TripID:       TripID(pat.RouteNumber, date, pat.Direction, row.StartS, row.BlockID),
		PatternID:    row.PatternID,
		VehicleID:    row.VehicleID,
		ServiceDate:  date,
		PlannedStart: start,
		PlannedEnd:   end,
		BlockID:      row.BlockID,
		DayType:      row.DayType,
		ScheduleID:   row.ScheduleID,
	}
	if len(row.StopTimesS) == 0 {
		return t, nil
	}
	if len(row.StopTimesS) != len(pat.Stops) {
		return domain.TripInstance{}, fmt.Errorf("%w: schedule row %s: %d stop times for %d stops", ErrMaterialize, row.ScheduleID, len(row.StopTimesS), len(pat.Stops))
	}
	t.StopTimes = make([]time.Time, len(row.StopTimesS))
	for k, s := range row.StopTimesS {
		if s < 0 {
			continue
		}
		at, err := domain.ServiceDayInstant(date, loc, s)
		if err != nil {
			return domain.TripInstance{}, fmt.Errorf("%w: schedule row %s stop %d: %v", ErrMaterialize, row.ScheduleID, k+1, err)
		}
		t.StopTimes[k] = at
	}
	return t, nil
}

// PatternFor возвращает вариант, по которому оценивается рейс t плана p
// (route-06): временную схему - вариант с ReplacesPatternID, равным
// варианту рейса, если плановое начало рейса лежит в интервале действия
// схемы [ValidFrom, ValidTo) (нулевая граница не ограничивает); иначе сам
// вариант рейса. Из нескольких подходящих схем берётся схема с наибольшим
// ValidFrom, затем с меньшим PatternID. Второе значение false - вариант
// рейса неизвестен.
func PatternFor(p domain.Plan, t domain.TripInstance) (domain.RoutePattern, bool) {
	base, ok := p.Pattern(t.PatternID)
	if !ok {
		return domain.RoutePattern{}, false
	}
	var best *domain.RoutePattern
	for i := range p.Patterns {
		s := &p.Patterns[i]
		if s.ReplacesPatternID != t.PatternID {
			continue
		}
		if (!s.ValidFrom.IsZero() && t.PlannedStart.Before(s.ValidFrom)) || (!s.ValidTo.IsZero() && !t.PlannedStart.Before(s.ValidTo)) {
			continue
		}
		if best == nil || s.ValidFrom.After(best.ValidFrom) || (s.ValidFrom.Equal(best.ValidFrom) && s.PatternID < best.PatternID) {
			best = s
		}
	}
	if best != nil {
		return *best, true
	}
	return base, true
}

// TrimPastLastStop задаёт варианту pattern явный конец рейса EndAlongM по
// первому подходу линии к последней остановке (положение по порядку
// следования, AlongInOrder), если линия продолжается после неё дольше
// radiusM метров (0 - DefaultStopRadiusM), и возвращает изменённую копию и
// признак изменения. Исходная линия сохраняется: меняется только положение
// конца рейса, по которому засчитывается прибытие. Это действие инженера
// (обратная линия CTRL-RZV, вопрос заказчику открыт); проверка плана его не
// выполняет, и сборка плана включает его только явной настройкой.
func TrimPastLastStop(pattern domain.RoutePattern, radiusM float64) (domain.RoutePattern, bool, error) {
	if radiusM <= 0 {
		radiusM = DefaultStopRadiusM
	}
	if len(pattern.Stops) == 0 {
		return pattern, false, nil
	}
	line, err := geo.NewPolyline(pattern.Shape)
	if err != nil {
		return pattern, false, err
	}
	pos := make([]domain.LatLon, len(pattern.Stops))
	for i, s := range pattern.Stops {
		pos[i] = s.Pos
	}
	alongs, _ := AlongInOrder(line, pos)
	last := alongs[len(alongs)-1]
	endM := line.Length()
	if pattern.EndAlongM != nil && *pattern.EndAlongM < endM {
		endM = *pattern.EndAlongM
	}
	if endM-last <= radiusM {
		return pattern, false, nil
	}
	out := pattern
	end := last
	out.EndAlongM = &end
	return out, true, nil
}
