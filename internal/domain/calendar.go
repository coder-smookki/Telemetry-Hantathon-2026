package domain

import (
	"fmt"
	"time"
)

// DayType - тип дня календаря обслуживания (будни, выходные и подобные):
// идентификатор, название и маска дней недели Weekdays из семи символов
// '0' или '1' с понедельника по воскресенье ("1111100" - будни).
type DayType struct {
	ID       string `json:"id"`
	Name     string `json:"name,omitempty"`
	Weekdays string `json:"weekdays"`
}

// CalendarHoliday - праздничный день региона (YYYY-MM-DD): в этот день
// действует ServiceCalendar.HolidayDayType.
type CalendarHoliday struct {
	Date string `json:"date"`
	Name string `json:"name,omitempty"`
}

// CalendarException - исключение календаря на дату (YYYY-MM-DD): в этот
// день действует тип DayType (пусто - движения нет) с причиной Reason,
// например перенос рабочего дня. Исключение сильнее праздника и маски дней
// недели.
type CalendarException struct {
	Date    string `json:"date"`
	DayType string `json:"day_type,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// ServiceCalendar - календарь обслуживания плана (stops-15): срок действия
// расписания [ValidFrom, ValidTo] (YYYY-MM-DD включительно, пусто - не
// ограничен), типы дней с масками дней недели, праздники региона с типом
// дня HolidayDayType (пусто - в праздник движения нет) и исключения на
// даты. Пояс календаря - Plan.Timezone. Порядок выбора типа дня -
// DayTypeOn.
type ServiceCalendar struct {
	CalendarID     string              `json:"calendar_id"`
	ValidFrom      string              `json:"valid_from,omitempty"`
	ValidTo        string              `json:"valid_to,omitempty"`
	DayTypes       []DayType           `json:"day_types"`
	Holidays       []CalendarHoliday   `json:"holidays,omitempty"`
	HolidayDayType string              `json:"holiday_day_type,omitempty"`
	Exceptions     []CalendarException `json:"exceptions,omitempty"`
}

// DayTypeOn возвращает тип дня на дату date (YYYY-MM-DD) и признак, что в
// этот день есть движение. Порядок: дата вне срока действия - движения
// нет; исключение на дату; праздник (тип HolidayDayType); первый тип дня,
// маска которого включает день недели; иначе движения нет. Ошибка - дата
// не в формате YYYY-MM-DD или маска типа дня не из семи символов '0' и
// '1'.
func (c ServiceCalendar) DayTypeOn(date string) (string, bool, error) {
	d, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return "", false, fmt.Errorf("calendar %s: date %q is not YYYY-MM-DD", c.CalendarID, date)
	}
	if (c.ValidFrom != "" && date < c.ValidFrom) || (c.ValidTo != "" && date > c.ValidTo) {
		return "", false, nil
	}
	for _, x := range c.Exceptions {
		if x.Date == date {
			return x.DayType, x.DayType != "", nil
		}
	}
	for _, h := range c.Holidays {
		if h.Date == date {
			return c.HolidayDayType, c.HolidayDayType != "", nil
		}
	}
	idx := (int(d.Weekday()) + 6) % 7
	for _, t := range c.DayTypes {
		if len(t.Weekdays) != 7 {
			return "", false, fmt.Errorf("calendar %s: day type %s weekdays %q must have 7 characters", c.CalendarID, t.ID, t.Weekdays)
		}
		for _, ch := range t.Weekdays {
			if ch != '0' && ch != '1' {
				return "", false, fmt.Errorf("calendar %s: day type %s weekdays %q must contain only 0 and 1", c.CalendarID, t.ID, t.Weekdays)
			}
		}
		if t.Weekdays[idx] == '1' {
			return t.ID, true, nil
		}
	}
	return "", false, nil
}

// ScheduleTrip - строка расписания (шаблон рейса) для типа дня: из неё на
// дату обслуживания материализуется TripInstance. Времена - секунды от
// начала суток обслуживания (ServiceDayInstant): 24 ч и больше допустимы
// для рейсов после полуночи (stops-14). StartS и EndS - плановые начало и
// окончание, StopTimesS - плановое время каждого вхождения остановки
// варианта (порядок RoutePattern.Stops, заданные времена не убывают;
// отрицательное значение - у вхождения нет планового времени, так пишет
// transitlab-plan; пусто - времён по остановкам нет). BlockID - выход
// (блок рейсов одного ТС), VehicleID -
// ТС, если оно задано расписанием.
type ScheduleTrip struct {
	ScheduleID string `json:"schedule_id"`
	PatternID  string `json:"pattern_id"`
	DayType    string `json:"day_type"`
	BlockID    string `json:"block_id,omitempty"`
	VehicleID  string `json:"vehicle_id,omitempty"`
	StartS     int    `json:"start_s"`
	EndS       int    `json:"end_s"`
	StopTimesS []int  `json:"stop_times_s,omitempty"`
}

// PlanStatus - состояние версии плана в реестре планов.
type PlanStatus string

// Состояния версии плана: черновик (виден только инженеру, на вердикты не
// влияет) и опубликованная версия (действует с Plan.EffectiveFrom).
// Пустое значение у планов до волны 5 означает опубликованный план.
const (
	PlanDraft     PlanStatus = "DRAFT"
	PlanPublished PlanStatus = "PUBLISHED"
)

// IssueSeverity - важность замечания проверки плана.
type IssueSeverity string

// Важность замечаний: ошибка блокирует публикацию плана и запуск ядра,
// предупреждение записывается в план.
const (
	IssueError   IssueSeverity = "ERROR"
	IssueWarning IssueSeverity = "WARNING"
)

// PlanIssue - замечание проверки плана (бэклог 7): код (задаёт валидатор
// internal/plan), важность, вариант, рейс и вхождение остановки, к
// которым оно относится (пусто и nil - не относится), и пояснение для
// инженера.
type PlanIssue struct {
	Code      string        `json:"code"`
	Severity  IssueSeverity `json:"severity"`
	PatternID string        `json:"pattern_id,omitempty"`
	TripID    string        `json:"trip_id,omitempty"`
	StopSeq   *int          `json:"stop_seq,omitempty"`
	Message   string        `json:"message"`
}
