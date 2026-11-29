package domain

import "time"

// Direction - направление движения варианта маршрута.
type Direction string

// Направления движения.
const (
	DirectionForward Direction = "forward"
	DirectionReverse Direction = "reverse"
)

// PositionSource описывает происхождение координаты остановки.
type PositionSource string

// Источники координат остановок. PositionDerivedLinearRef означает, что
// координата вычислена по расстоянию вдоль трассы из расписания и является
// оценкой, а не утверждённой заказчиком точкой.
const (
	PositionProvided         PositionSource = "PROVIDED"
	PositionDerivedLinearRef PositionSource = "DERIVED_LINEAR_REF"
)

// StopOccurrence - вхождение остановки в вариант маршрута в порядке следования.
// Одна и та же остановка может входить в вариант несколько раз (петли, кольца);
// каждое вхождение сопоставляется с наблюдениями однократно.
// DistAlongM - расстояние от начала трассы в метрах, PlannedOffsetS - плановое
// время прибытия в секундах от начала рейса. BeaconID - идентификатор
// Bluetooth-маяка остановки (пусто - маяка нет): посещение по маяку
// доказывает факт и время посещения.
type StopOccurrence struct {
	Seq            int            `json:"seq"`
	StopID         string         `json:"stop_id"`
	Name           string         `json:"name"`
	Pos            LatLon         `json:"pos"`
	PosSource      PositionSource `json:"pos_source"`
	DistAlongM     *float64       `json:"dist_along_m,omitempty"`
	PlannedOffsetS *int           `json:"planned_offset_s,omitempty"`
	IsCheckpoint   bool           `json:"is_checkpoint"`
	BeaconID       string         `json:"beacon_id,omitempty"`
}

// RoutePattern - версионированный вариант движения: геометрия трассы и
// упорядоченные вхождения остановок. Профили источников (например, CTRL-RZV и
// SIM-RNIS) не смешиваются: у каждого свой SourceProfile и PlanVersion.
// Shape задаётся в порядке движения. EndAlongM - явное положение конца
// рейса вдоль трассы в метрах (nil - конец линии): нужно для линий, конец
// которых лежит рядом с более ранним участком (петля, «шестёрка»), чтобы
// прибытие определялось по прогрессу до этого положения, а не по первому
// проезду рядом с концом.
//
// Временная схема (route-06, бэклог 4) - отдельный вариант с интервалом
// действия [ValidFrom, ValidTo) (нулевая граница не ограничивает), который
// на это время заменяет вариант ReplacesPatternID: рейсы исходного
// варианта с плановым началом в интервале оцениваются по схеме. Reason и
// CreatedBy - причина и автор публикации схемы. У обычного варианта эти
// поля пусты.
type RoutePattern struct {
	PatternID     string           `json:"pattern_id"`
	RouteNumber   string           `json:"route_number"`
	Direction     Direction        `json:"direction"`
	IsLoop        bool             `json:"is_loop"`
	SourceProfile string           `json:"source_profile"`
	PlanVersion   string           `json:"plan_version"`
	Shape         []LatLon         `json:"shape"`
	Stops         []StopOccurrence `json:"stops"`
	EndAlongM     *float64         `json:"end_along_m,omitempty"`

	ValidFrom         time.Time `json:"valid_from,omitzero"`
	ValidTo           time.Time `json:"valid_to,omitzero"`
	ReplacesPatternID string    `json:"replaces_pattern_id,omitempty"`
	Reason            string    `json:"reason,omitempty"`
	CreatedBy         string    `json:"created_by,omitempty"`
}

// TripInstance - плановый рейс на конкретную дату. Все времена в UTC.
// StopTimes содержит плановое время прибытия для каждого вхождения остановки
// варианта (тот же порядок, что RoutePattern.Stops) либо пуст, если времена
// по остановкам не заданы. BlockID - выход (блок рейсов одного ТС в
// суточном наряде; пусто - не задан), DayType - тип дня календаря, по
// которому рейс материализован, ScheduleID - строка расписания
// (ScheduleTrip), из которой он получен (пусто - рейс задан планом
// напрямую).
type TripInstance struct {
	TripID       string      `json:"trip_id"`
	PatternID    string      `json:"pattern_id"`
	VehicleID    string      `json:"vehicle_id,omitempty"`
	ServiceDate  string      `json:"service_date"`
	PlannedStart time.Time   `json:"planned_start"`
	PlannedEnd   time.Time   `json:"planned_end"`
	StopTimes    []time.Time `json:"stop_times,omitempty"`

	BlockID    string `json:"block_id,omitempty"`
	DayType    string `json:"day_type,omitempty"`
	ScheduleID string `json:"schedule_id,omitempty"`
}

// Plan - опубликованная версия плана одного профиля источника: варианты
// маршрутов и плановые рейсы. Timezone - IANA-имя или смещение вида "+05:00",
// в котором задано исходное расписание.
//
// Поля волны 5 (реестр и календарь планов, бэклог 4; у планов до волны 5
// пусты): TenantID - арендатор плана в реестре; ServiceDate - дата
// обслуживания, на которую материализованы Trips (пусто - даты берутся из
// рейсов); Status - DRAFT или PUBLISHED (пусто - опубликован);
// EffectiveFrom - с какого момента опубликованная версия действует,
// PublishedAt и PublishedBy - когда и кем опубликована; ServiceDayStartS -
// начало суток обслуживания в секундах после местной полуночи (0 -
// полночь), граница суточного наряда для окон пересчёта
// (NewRecomputeWindow) и даты по умолчанию; Calendar - календарь
// обслуживания (nil - нет); Schedule - строки расписания, из которых
// материализуются рейсы на дату; Issues - предупреждения проверки плана,
// записанные при публикации (ошибки публикацию блокируют). Для новых
// планов Timezone - IANA-имя.
type Plan struct {
	PlanVersion   string         `json:"plan_version"`
	SourceProfile string         `json:"source_profile"`
	Timezone      string         `json:"timezone"`
	Patterns      []RoutePattern `json:"patterns"`
	Trips         []TripInstance `json:"trips"`

	TenantID         string           `json:"tenant_id,omitempty"`
	ServiceDate      string           `json:"service_date,omitempty"`
	Status           PlanStatus       `json:"status,omitempty"`
	EffectiveFrom    time.Time        `json:"effective_from,omitzero"`
	PublishedAt      time.Time        `json:"published_at,omitzero"`
	PublishedBy      string           `json:"published_by,omitempty"`
	ServiceDayStartS int              `json:"service_day_start_s,omitempty"`
	Calendar         *ServiceCalendar `json:"calendar,omitempty"`
	Schedule         []ScheduleTrip   `json:"schedule,omitempty"`
	Issues           []PlanIssue      `json:"issues,omitempty"`
}

// Pattern возвращает вариант маршрута по идентификатору.
func (p Plan) Pattern(id string) (RoutePattern, bool) {
	for _, x := range p.Patterns {
		if x.PatternID == id {
			return x, true
		}
	}
	return RoutePattern{}, false
}
