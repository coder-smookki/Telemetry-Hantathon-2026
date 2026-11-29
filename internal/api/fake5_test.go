package api

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// fake5 - состояние возможностей волны 5 фальшивого ядра: варианты
// маршрутов и треки, наряд, этапы пересчёта и ожидающие данные рейсов,
// переоценки, оповещения и ручные решения по ключам идемпотентности.
type fake5 struct {
	patterns    map[string]domain.RoutePattern
	tracks      map[string]ports.TripTrack
	assignments []domain.VehicleAssignment
	bindings    []domain.DeviceBinding
	suggestions []domain.AssignmentSuggestion
	finished    map[string]bool
	stages      map[string]domain.RecomputeStage
	pending     map[string]int
	reevals     []ports.ReEvaluationRequest
	alerts      []ports.Alert
	decisions   map[string]decided
	decideCalls int
	recomputes  []ports.TripRecomputeRequest
	ranges      []string
}

// decided - ручное решение, записанное под ключом идемпотентности: его
// содержание и ревизия, которую оно создало.
type decided struct {
	content  string
	revision int
}

// plainEngine скрывает возможности волны 5 фальшивого ядра: виден только
// ports.Engine, как у ядра без новых интерфейсов.
type plainEngine struct{ ports.Engine }

// state5 возвращает состояние волны 5, создавая его при первом обращении.
// Вызывается под f.mu.
func (f *fakeEngine) state5() *fake5 {
	if f.w5 == nil {
		f.w5 = &fake5{
			patterns: map[string]domain.RoutePattern{}, tracks: map[string]ports.TripTrack{},
			finished: map[string]bool{}, stages: map[string]domain.RecomputeStage{}, pending: map[string]int{},
			decisions: map[string]decided{},
		}
	}
	return f.w5
}

// Pattern возвращает вариант маршрута арендатора.
func (f *fakeEngine) Pattern(_ context.Context, tenantID, patternID string) (domain.RoutePattern, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.state5().patterns[tenantID+"/"+patternID]
	return p, ok, nil
}

// Track возвращает трек рейса арендатора.
func (f *fakeEngine) Track(_ context.Context, tenantID, tripID string) (ports.TripTrack, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.state5().tracks[tripID]
	if !ok || t.TenantID != tenantID {
		return ports.TripTrack{}, false, nil
	}
	return t, true, nil
}

// Assignments возвращает назначения и привязки арендатора на дату (пусто -
// 2026-11-28).
func (f *fakeEngine) Assignments(_ context.Context, tenantID, serviceDate string) (ports.AssignmentList, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	date := cmp.Or(serviceDate, "2026-11-28")
	out := ports.AssignmentList{ServiceDate: date}
	for _, a := range f.state5().assignments {
		if a.TenantID == tenantID && a.ServiceDate == date {
			out.Items = append(out.Items, a)
		}
	}
	for _, b := range f.state5().bindings {
		if b.TenantID == tenantID {
			out.Bindings = append(out.Bindings, b)
		}
	}
	return out, nil
}

// Assign записывает назначение: рейс должен быть известен ядру; рейс,
// завершённый до записи, получает ожидающие данные (подмена после рейса),
// незавершённый пересчитывается.
func (f *fakeEngine) Assign(_ context.Context, a domain.VehicleAssignment, actor ports.Actor) (ports.AssignmentChange, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actors = append(f.actors, actor)
	if f.opErr != nil {
		return ports.AssignmentChange{}, f.opErr
	}
	if a.Reason == "" {
		return ports.AssignmentChange{}, ports.ErrReasonRequired
	}
	if a.TripID != "" && len(f.verdicts[a.TripID]) == 0 {
		return ports.AssignmentChange{}, ports.ErrNotFound
	}
	if a.BlockID != "" && a.BlockID != "B1" {
		return ports.AssignmentChange{}, ports.ErrNotFound
	}
	st := f.state5()
	a.ID, a.CreatedBy, a.CreatedAt = fmt.Sprintf("as-%d", len(st.assignments)+1), actor.ID, testNow
	st.assignments = append(st.assignments, a)
	ch := ports.AssignmentChange{Assignment: a}
	if st.finished[a.TripID] {
		ch.Pending = []string{a.TripID}
	} else if a.TripID != "" {
		ch.Revised = []string{a.TripID}
	}
	return ch, nil
}

// Bind записывает привязку устройства.
func (f *fakeEngine) Bind(_ context.Context, b domain.DeviceBinding, actor ports.Actor) (ports.BindingChange, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actors = append(f.actors, actor)
	st := f.state5()
	b.ID, b.CreatedBy, b.CreatedAt = fmt.Sprintf("bind-%d", len(st.bindings)+1), actor.ID, testNow
	st.bindings = append(st.bindings, b)
	return ports.BindingChange{Binding: b}, nil
}

// AssignmentSuggestions возвращает предложения арендатора на дату.
func (f *fakeEngine) AssignmentSuggestions(_ context.Context, tenantID, serviceDate string) ([]domain.AssignmentSuggestion, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dates = append(f.dates, serviceDate)
	var out []domain.AssignmentSuggestion
	for _, s := range f.state5().suggestions {
		if s.TenantID == tenantID && s.ServiceDate == serviceDate {
			out = append(out, s)
		}
	}
	return out, nil
}

// RecomputeTripAs пересчитывает рейс по правилу этапов: AUTO и MANUAL -
// диспетчер или инженер, ENGINEER - только инженер с причиной; ожидающие
// данные применяются и обнуляются.
func (f *fakeEngine) RecomputeTripAs(_ context.Context, req ports.TripRecomputeRequest, actor ports.Actor) (ports.TripRecomputeOutcome, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actors = append(f.actors, actor)
	st := f.state5()
	st.recomputes = append(st.recomputes, req)
	v, err := f.latestOf(req.TenantID, req.TripID)
	if err != nil {
		return ports.TripRecomputeOutcome{}, err
	}
	stage := cmp.Or(st.stages[req.TripID], domain.RecomputeAuto)
	if stage == domain.RecomputeEngineer {
		if actor.Role != string(RoleEngineer) {
			return ports.TripRecomputeOutcome{}, ports.ErrRecomputeWindowClosed
		}
		if req.Reason == "" {
			return ports.TripRecomputeOutcome{}, ports.ErrReasonRequired
		}
	}
	applied := st.pending[req.TripID]
	delete(st.pending, req.TripID)
	return ports.TripRecomputeOutcome{Verdict: v, Revised: applied > 0, Stage: stage, AppliedPending: applied}, nil
}

// RecomputeRangeAs запоминает причину пересчёта интервала и возвращает
// рейс T1 как пересчитанный.
func (f *fakeEngine) RecomputeRangeAs(_ context.Context, tenantID string, from, to time.Time, reason string, actor ports.Actor) (ports.RecomputeResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actors = append(f.actors, actor)
	st := f.state5()
	st.ranges = append(st.ranges, reason)
	if !from.Before(to) {
		return ports.RecomputeResult{}, ports.ErrInvalid
	}
	return ports.RecomputeResult{Trips: []string{"T1"}, Revised: []string{"T1"}}, nil
}

// ReEvaluate запоминает запрос и возвращает одно изменение рейса T1.
func (f *fakeEngine) ReEvaluate(_ context.Context, req ports.ReEvaluationRequest, actor ports.Actor) (ports.ReEvaluationResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actors = append(f.actors, actor)
	st := f.state5()
	st.reevals = append(st.reevals, req)
	res := ports.ReEvaluationResult{DryRun: req.DryRun, From: req.From, To: req.To, PolicyID: "p", PolicyVersion: 2, AlgorithmVersion: "trace-4", Trips: 2, Unchanged: 1}
	change := ports.ReEvaluationChange{TripID: "T1", ServiceDate: "2026-11-27", FromRevision: 4, FromResult: domain.TriFail, ToResult: domain.TriPass, FromReasons: []string{domain.ReasonOffRoute}}
	if !req.DryRun {
		change.ToRevision = 5
	}
	res.Changed = []ports.ReEvaluationChange{change}
	return res, nil
}

// Alerts возвращает оповещения арендатора по отбору q по убыванию момента
// срабатывания.
func (f *fakeEngine) Alerts(_ context.Context, tenantID string, q ports.AlertQuery) ([]ports.Alert, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []ports.Alert
	for _, a := range f.state5().alerts {
		if a.TenantID != tenantID || (q.State != "" && a.State != q.State) || (q.Audience != "" && a.Audience != q.Audience) ||
			(q.Code != "" && a.Code != q.Code) || (q.TripID != "" && a.TripID != q.TripID) || (q.ID != "" && a.ID != q.ID) {
			continue
		}
		out = append(out, a)
	}
	slices.SortFunc(out, compareAlerts)
	if q.Limit > 0 && len(out) > q.Limit {
		out = out[:q.Limit]
	}
	return out, nil
}

// AckAlert переводит оповещение арендатора в ACK.
func (f *fakeEngine) AckAlert(_ context.Context, tenantID, alertID string, actor ports.Actor) (ports.Alert, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actors = append(f.actors, actor)
	st := f.state5()
	for i, a := range st.alerts {
		if a.TenantID == tenantID && a.ID == alertID {
			if a.State == ports.AlertNew {
				a.State, a.AckedBy, a.AckedAt = ports.AlertAcked, actor.ID, testNow
				st.alerts[i] = a
			}
			return a, nil
		}
	}
	return ports.Alert{}, ports.ErrNotFound
}

// decisionKey возвращает содержание решения d для сравнения повторов по
// ключу идемпотентности.
func decisionKey(d domain.ManualDecision) string {
	scope := make([]string, 0, len(d.Scope))
	for id := range d.Scope {
		scope = append(scope, id)
	}
	slices.Sort(scope)
	return strings.Join([]string{d.TripID, string(d.Result), d.Reason, string(d.Kind), strings.Join(scope, ","), fmt.Sprint(d.BaseRevision)}, "|")
}

// alertAt возвращает оповещение арендатора t1 с кодом code, адресатом
// audience и моментом срабатывания через minutes минут после testNow.
func alertAt(id, code, audience string, minutes int) ports.Alert {
	at := testNow.Add(time.Duration(minutes) * time.Minute)
	return ports.Alert{ID: id, TenantID: "t1", Code: code, Audience: audience, State: ports.AlertNew, Priority: ports.PriorityHigh, RaisedAt: at, UpdatedAt: at}
}
