package e2e

import (
	"context"
	"errors"
	"sort"
	"strings"

	"transitlab/internal/domain"
	"transitlab/internal/engine"
	"transitlab/internal/ports"
)

// RevisionBrief - краткая запись ревизии вердикта: номер, жизненный цикл,
// статус, итог, коды причин и причина изменения.
type RevisionBrief struct {
	Revision     int                  `json:"revision"`
	Lifecycle    domain.Lifecycle     `json:"lifecycle"`
	Status       domain.VerdictStatus `json:"status"`
	Result       domain.Tri           `json:"result"`
	ReasonCodes  []string             `json:"reason_codes"`
	ChangeReason string               `json:"change_reason,omitempty"`
}

// TripOutcome - итог рейса по данным API: сводка списка, последняя ревизия
// (nil - ревизий нет) и краткая история ревизий.
type TripOutcome struct {
	Summary   ports.TripSummary `json:"summary"`
	Latest    *domain.Verdict   `json:"-"`
	Revisions []RevisionBrief   `json:"revisions"`
}

// Collect читает через API сводки всех рейсов, карточку и историю ревизий
// каждого рейса с ревизиями. Рейс без ревизий получает пустую историю.
func Collect(ctx context.Context, c *Client) ([]TripOutcome, error) {
	trips, err := c.Trips(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]TripOutcome, 0, len(trips))
	for _, s := range trips {
		o := TripOutcome{Summary: s, Revisions: []RevisionBrief{}}
		if s.Revision > 0 {
			view, err := c.Trip(ctx, s.TripID)
			if err != nil && !errors.Is(err, ErrNotFound) {
				return nil, err
			}
			if err == nil {
				v := view.Verdict
				o.Latest = &v
			}
			revs, err := c.Revisions(ctx, s.TripID)
			if err != nil && !errors.Is(err, ErrNotFound) {
				return nil, err
			}
			for _, r := range revs {
				o.Revisions = append(o.Revisions, RevisionBrief{Revision: r.Revision, Lifecycle: r.Lifecycle, Status: r.Status,
					Result: r.Result, ReasonCodes: r.ReasonCodes, ChangeReason: r.ChangeReason})
			}
		}
		out = append(out, o)
	}
	return out, nil
}

// Verdicts возвращает последние ревизии итогов outcomes по рейсам.
func Verdicts(outcomes []TripOutcome) map[string]domain.Verdict {
	out := map[string]domain.Verdict{}
	for _, o := range outcomes {
		if o.Latest != nil {
			out[o.Summary.TripID] = *o.Latest
		}
	}
	return out
}

// RevisionsContiguous сообщает, что номера ревизий каждого рейса идут
// подряд с 1, и возвращает рейсы с нарушением.
func RevisionsContiguous(outcomes []TripOutcome) []string {
	var bad []string
	for _, o := range outcomes {
		for i, r := range o.Revisions {
			if r.Revision != i+1 {
				bad = append(bad, o.Summary.TripID)
				break
			}
		}
	}
	return bad
}

// SameDecisions сравнивает каноническое содержание решений (engine.Canonical)
// двух наборов вердиктов по рейсам и возвращает рейсы, где решения
// различаются или рейс есть только в одном наборе, по возрастанию.
func SameDecisions(got, want map[string]domain.Verdict) []string {
	ids := map[string]bool{}
	for id := range got {
		ids[id] = true
	}
	for id := range want {
		ids[id] = true
	}
	var diff []string
	for id := range ids {
		g, okG := got[id]
		w, okW := want[id]
		if !okG || !okW || !engine.Canonical(g).Equal(engine.Canonical(w)) {
			diff = append(diff, id)
		}
	}
	sort.Strings(diff)
	return diff
}

// TripLine - строка сводной таблицы рейса: итог, состояния критериев A, B,
// C, коды причин, число подтверждённых сходов, распределение статусов
// остановок и число ревизий.
type TripLine struct {
	TripID      string         `json:"trip_id"`
	Lifecycle   string         `json:"lifecycle"`
	Status      string         `json:"status"`
	Result      domain.Tri     `json:"result"`
	A           domain.Tri     `json:"a"`
	B           domain.Tri     `json:"b"`
	C           domain.Tri     `json:"c"`
	Reasons     string         `json:"reasons"`
	Deviations  int            `json:"deviations"`
	StopStatus  map[string]int `json:"stop_status"`
	Revisions   int            `json:"revisions"`
	FinalChange string         `json:"final_change_reason,omitempty"`
}

// Lines строит сводные строки по итогам outcomes в порядке списка API.
func Lines(outcomes []TripOutcome) []TripLine {
	out := make([]TripLine, 0, len(outcomes))
	for _, o := range outcomes {
		l := TripLine{TripID: o.Summary.TripID, Lifecycle: string(o.Summary.Lifecycle), Status: string(o.Summary.Status),
			Result: o.Summary.Result, Revisions: len(o.Revisions), StopStatus: map[string]int{}}
		if v := o.Latest; v != nil {
			l.A, l.B, l.C = v.A.State, v.B.State, v.C.State
			l.Reasons = strings.Join(v.ReasonCodes, ",")
			l.FinalChange = v.ChangeReason
			for _, ev := range v.Violations {
				if ev.Type == domain.EventOffRoute && ev.Confirmed {
					l.Deviations++
				}
			}
			for _, s := range v.Stops {
				l.StopStatus[string(s.Status)]++
			}
		}
		out = append(out, l)
	}
	return out
}
