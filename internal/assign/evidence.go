package assign

import (
	"fmt"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
	"transitlab/internal/telemetry"
)

// Reader читает историю устройства для TripEvidence: наблюдения
// устройства deviceID с временем измерения в [from, to], уже прошедшие
// кинематический фильтр по истории устройства, упорядоченные по времени
// измерения (telemetry.SortByEventTime). Срез принадлежит вызывающему
// TripEvidence и не меняется.
type Reader func(deviceID string, from, to time.Time) ([]domain.Observation, error)

// Evidence - доказательства рейса из всех его источников: состояние
// назначения, ТС и запись наряда на плановое начало, окно оценки Window
// (наблюдённые границы основного устройства, объединение при нескольких
// основных устройствах, окно допуска у рейса без ТС), границы по каждому
// основному устройству, наблюдения Obs (по времени измерения), точки
// запасных устройств в разрывах основного (Secondary), отрезки
// расхождения устройств (Disagreements) и отрезки общего кода устройства
// (Collisions: на них контроль трассы получает C UNKNOWN с причиной
// DEVICE_ID_COLLISION).
type Evidence struct {
	TripID        string               `json:"trip_id"`
	State         State                `json:"state"`
	VehicleID     string               `json:"vehicle_id,omitempty"`
	AssignmentID  string               `json:"assignment_id,omitempty"`
	Window        Window               `json:"window"`
	Bounds        []Bounds             `json:"bounds,omitempty"`
	Obs           []domain.Observation `json:"obs,omitempty"`
	Secondary     []string             `json:"secondary,omitempty"`
	Disagreements []Interval           `json:"disagreements,omitempty"`
	Collisions    []Collision          `json:"collisions,omitempty"`
}

// TripEvidence собирает доказательства рейса tripID по политике pol,
// читая историю устройств через read. Для каждого основного устройства
// рейса читается история HistorySpan, окно оценки - ObservedBounds, в
// доказательства идут его точки внутри окна и интервала источника
// (Source); на этих точках ищется общий код устройства (DetectCollision).
// Точки запасных устройств добавляются только в разрывы основного
// (MergeSecondary). У рейса без ТС или в ожидании назначения наблюдений
// нет (ядро ставит ASSIGNMENT_PENDING или ASSIGNMENT_UNRESOLVED). Ошибка
// ports.ErrNotFound - рейс неизвестен; ошибка read возвращается как есть.
func (a *Assigner) TripEvidence(tripID string, read Reader, pol domain.Policy) (Evidence, error) {
	r, ok := a.res[tripID]
	if !ok {
		return Evidence{}, fmt.Errorf("%w: trip %s", ports.ErrNotFound, tripID)
	}
	t := a.trips[tripID]
	tol := a.toleranceSpan(t)
	ev := Evidence{TripID: tripID, State: r.State, VehicleID: r.VehicleID, AssignmentID: r.AssignmentID,
		Window: Window{TripID: tripID, Start: tol.from, End: tol.to}}
	if r.State != StateAssigned {
		return ev, nil
	}
	primaries := r.primaryDevices()
	var obs []domain.Observation
	for k, d := range primaries {
		from, to, ok := a.HistorySpan(tripID, d)
		if !ok {
			continue
		}
		hist, err := read(d, from, to)
		if err != nil {
			return Evidence{}, err
		}
		b, _ := a.ObservedBounds(tripID, d, hist, pol)
		ev.Bounds = append(ev.Bounds, b)
		var own []domain.Observation
		for _, o := range hist {
			if b.Contains(o.EventTime) && inSources(r.Sources, d, domain.DevicePrimary, o.EventTime) {
				own = append(own, o)
			}
		}
		ev.Collisions = append(ev.Collisions, DetectCollision(own, pol.ImpliedSpeedMaxKmh)...)
		obs = append(obs, own...)
		if k == 0 {
			ev.Window = b.Window
			continue
		}
		if b.Start.Before(ev.Window.Start) {
			ev.Window.Start = b.Start
		}
		if b.End.After(ev.Window.End) || (b.End.Equal(ev.Window.End) && !b.EndExclusive) {
			ev.Window.End, ev.Window.EndExclusive = b.End, b.EndExclusive
		}
	}
	if len(primaries) != 1 {
		ev.Window.DeviceID = ""
	}
	seen := map[string]bool{}
	for _, s := range r.Sources {
		if s.Role != domain.DeviceSecondary || seen[s.DeviceID] {
			continue
		}
		seen[s.DeviceID] = true
		hist, err := read(s.DeviceID, ev.Window.Start, ev.Window.End)
		if err != nil {
			return Evidence{}, err
		}
		var sec []domain.Observation
		for _, o := range hist {
			if ev.Window.Contains(o.EventTime) && inSources(r.Sources, s.DeviceID, domain.DeviceSecondary, o.EventTime) {
				sec = append(sec, o)
			}
		}
		m := MergeSecondary(obs, sec, ev.Window.Start, ev.Window.End, pol.ObservationGapS)
		obs = m.Obs
		ev.Secondary = append(ev.Secondary, m.Secondary...)
		ev.Disagreements = append(ev.Disagreements, m.Disagreements...)
	}
	telemetry.SortByEventTime(obs)
	ev.Obs = obs
	return ev, nil
}

// inSources сообщает, назначена ли точка устройства device с ролью role
// и временем t рейсу по одному из источников sources.
func inSources(sources []Source, device string, role domain.DeviceRole, t time.Time) bool {
	for _, s := range sources {
		if s.DeviceID == device && s.Role == role && s.Contains(t) {
			return true
		}
	}
	return false
}
