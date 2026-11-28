// Package assign назначает наблюдения плановым рейсам опубликованного плана
// по времени измерения. Окно рейса - [PlannedStart - EarlyToleranceS,
// PlannedEnd + LateToleranceS], разделённое посередине перерыва между
// соседними рейсами одного ТС. Неоднозначные и неназначенные наблюдения не
// отбрасываются: результат назначения сообщает их кандидатов для разбора.
package assign

import (
	"sort"
	"time"

	"transitlab/internal/domain"
)

// Outcome - результат назначения наблюдения рейсу.
type Outcome string

// Результаты назначения. Ambiguous - наблюдение попадает в окна нескольких
// рейсов или рейс заявлен несколькими устройствами; такое наблюдение
// направляется на разбор и не используется как доказательство ни одного
// рейса.
const (
	Assigned   Outcome = "ASSIGNED"
	Unassigned Outcome = "UNASSIGNED"
	Ambiguous  Outcome = "AMBIGUOUS"
)

// Window - окно назначения рейса. Start входит в окно всегда; End входит,
// если EndExclusive = false (граница допуска), и не входит, если окно
// обрезано серединой перерыва до следующего рейса того же ТС.
type Window struct {
	TripID       string    `json:"trip_id"`
	DeviceID     string    `json:"device_id,omitempty"`
	Start        time.Time `json:"start"`
	End          time.Time `json:"end"`
	EndExclusive bool      `json:"end_exclusive"`
}

// Contains сообщает, лежит ли момент t в окне.
func (w Window) Contains(t time.Time) bool {
	if t.Before(w.Start) || t.After(w.End) {
		return false
	}
	return !(w.EndExclusive && t.Equal(w.End))
}

// Assignment - результат назначения: рейс при Assigned, кандидаты при
// Ambiguous (по возрастанию идентификатора).
type Assignment struct {
	Outcome    Outcome  `json:"outcome"`
	TripID     string   `json:"trip_id,omitempty"`
	Candidates []string `json:"candidates,omitempty"`
}

// Config - параметры назначения. EarlyToleranceS и LateToleranceS - допуски
// окна в секундах. DevicePatterns сопоставляет устройству варианты маршрута,
// рейсы которых без VehicleID обслуживает это устройство.
type Config struct {
	EarlyToleranceS int
	LateToleranceS  int
	DevicePatterns  map[string][]string
}

// Assigner - неизменяемая после создания таблица окон рейсов по устройствам;
// безопасна для конкурентного чтения.
type Assigner struct {
	byDevice map[string][]Window
	claims   map[string][]string
	windows  map[string]Window
}

// New строит окна назначения для всех рейсов плана p. Кандидаты устройства -
// рейсы с VehicleID, равным устройству, и рейсы без VehicleID с вариантом из
// cfg.DevicePatterns этого устройства. Рейс без устройства или заявленный
// несколькими устройствами получает окно допуска без разделения и не
// принимает наблюдений.
func New(p domain.Plan, cfg Config) *Assigner {
	early := time.Duration(cfg.EarlyToleranceS) * time.Second
	late := time.Duration(cfg.LateToleranceS) * time.Second
	a := &Assigner{byDevice: map[string][]Window{}, claims: map[string][]string{}, windows: map[string]Window{}}
	devices := map[string]bool{}
	for _, t := range p.Trips {
		if t.VehicleID != "" {
			devices[t.VehicleID] = true
		}
	}
	for d := range cfg.DevicePatterns {
		devices[d] = true
	}
	for d := range devices {
		patterns := map[string]bool{}
		for _, id := range cfg.DevicePatterns[d] {
			patterns[id] = true
		}
		var cand []domain.TripInstance
		for _, t := range p.Trips {
			if t.VehicleID == d || (t.VehicleID == "" && patterns[t.PatternID]) {
				cand = append(cand, t)
			}
		}
		sort.Slice(cand, func(i, j int) bool {
			if !cand[i].PlannedStart.Equal(cand[j].PlannedStart) {
				return cand[i].PlannedStart.Before(cand[j].PlannedStart)
			}
			return cand[i].TripID < cand[j].TripID
		})
		ws := make([]Window, 0, len(cand))
		for i, t := range cand {
			w := Window{TripID: t.TripID, DeviceID: d, Start: t.PlannedStart.Add(-early), End: t.PlannedEnd.Add(late)}
			if i > 0 {
				prev := cand[i-1].PlannedEnd
				if mid := prev.Add(t.PlannedStart.Sub(prev) / 2); mid.After(w.Start) {
					w.Start = mid
				}
			}
			if i+1 < len(cand) {
				next := cand[i+1].PlannedStart
				if mid := t.PlannedEnd.Add(next.Sub(t.PlannedEnd) / 2); !mid.After(w.End) {
					w.End, w.EndExclusive = mid, true
				}
			}
			ws = append(ws, w)
			a.claims[t.TripID] = append(a.claims[t.TripID], d)
		}
		a.byDevice[d] = ws
	}
	for _, t := range p.Trips {
		if c := a.claims[t.TripID]; len(c) == 1 {
			for _, w := range a.byDevice[c[0]] {
				if w.TripID == t.TripID {
					a.windows[t.TripID] = w
				}
			}
			continue
		}
		sort.Strings(a.claims[t.TripID])
		a.windows[t.TripID] = Window{TripID: t.TripID, Start: t.PlannedStart.Add(-early), End: t.PlannedEnd.Add(late)}
	}
	return a
}

// Assign назначает наблюдение устройства deviceID с временем измерения t.
// Нулевое время (пояс не подтверждён) и время вне окон дают Unassigned.
func (a *Assigner) Assign(deviceID string, t time.Time) Assignment {
	if t.IsZero() {
		return Assignment{Outcome: Unassigned}
	}
	var hits []string
	for _, w := range a.byDevice[deviceID] {
		if w.Contains(t) {
			hits = append(hits, w.TripID)
		}
	}
	switch {
	case len(hits) == 0:
		return Assignment{Outcome: Unassigned}
	case len(hits) > 1:
		sort.Strings(hits)
		return Assignment{Outcome: Ambiguous, Candidates: hits}
	case len(a.claims[hits[0]]) > 1:
		return Assignment{Outcome: Ambiguous, Candidates: hits}
	}
	return Assignment{Outcome: Assigned, TripID: hits[0]}
}

// Window возвращает окно рейса; второе значение false, если рейс неизвестен.
func (a *Assigner) Window(tripID string) (Window, bool) {
	w, ok := a.windows[tripID]
	return w, ok
}

// Device возвращает единственное устройство, наблюдения которого назначаются
// рейсу; второе значение false, если устройства нет или их несколько.
func (a *Assigner) Device(tripID string) (string, bool) {
	c := a.claims[tripID]
	if len(c) != 1 {
		return "", false
	}
	return c[0], true
}

// Claims возвращает устройства, заявляющие рейс, по возрастанию.
func (a *Assigner) Claims(tripID string) []string {
	return append([]string(nil), a.claims[tripID]...)
}

// Near возвращает рейсы устройства deviceID с единственным устройством,
// окно которых, расширенное на margin в обе стороны, содержит момент t, по
// возрастанию идентификатора. Наблюдение в такой окрестности влияет на
// контекст кинематического фильтра рейса, даже если назначено другому рейсу
// или не назначено никому. Нулевое время даёт пустой результат.
func (a *Assigner) Near(deviceID string, t time.Time, margin time.Duration) []string {
	if t.IsZero() {
		return nil
	}
	var out []string
	for _, w := range a.byDevice[deviceID] {
		if len(a.claims[w.TripID]) != 1 {
			continue
		}
		if !t.Before(w.Start.Add(-margin)) && !t.After(w.End.Add(margin)) {
			out = append(out, w.TripID)
		}
	}
	sort.Strings(out)
	return out
}
