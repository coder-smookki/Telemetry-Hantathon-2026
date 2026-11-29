package policy

import (
	"errors"
	"testing"
	"time"

	"transitlab/internal/domain"
)

func crit(enabled bool, s domain.Tri) domain.Criterion {
	return domain.Criterion{Enabled: enabled, State: s}
}

// TestVerdictTable проверяет таблицу Policy Engine из спецификации 4.1
// (стр. 78) для режимов ИЛИ и И с независимым применением критерия C.
func TestVerdictTable(t *testing.T) {
	P, F, U := domain.TriPass, domain.TriFail, domain.TriUnknown
	cases := []struct {
		a, b     domain.Criterion
		c        domain.Tri
		or, and  domain.Tri
		testName string
	}{
		{crit(true, P), crit(true, F), P, P, F, "КП да, остановки нет"},
		{crit(true, F), crit(true, P), P, P, F, "КП нет, остановки да"},
		{crit(true, P), crit(true, P), F, F, F, "сход при выполненных A и B"},
		{crit(true, F), crit(true, F), P, F, F, "ни КП, ни остановки"},
		{crit(true, P), crit(true, P), P, P, P, "всё выполнено"},
		{crit(true, P), crit(true, U), P, P, U, "остановки неизвестны"},
		{crit(true, P), crit(true, P), U, U, U, "трасса неизвестна"},
		{crit(true, P), crit(false, F), P, P, P, "остановки выключены"},
	}
	for _, c := range cases {
		if got := ApplyTrace(CombineAB(domain.CombineOR, c.a, c.b), c.c); got != c.or {
			t.Errorf("%s: OR = %s, want %s", c.testName, got, c.or)
		}
		if got := ApplyTrace(CombineAB(domain.CombineAND, c.a, c.b), c.c); got != c.and {
			t.Errorf("%s: AND = %s, want %s", c.testName, got, c.and)
		}
	}
}

// TestDecideFinishedUnknown проверяет, что на завершённом рейсе
// недоказанный итог становится FAIL с признаком недостаточности
// доказательств, а во время движения остаётся PROVISIONAL UNKNOWN.
func TestDecideFinishedUnknown(t *testing.T) {
	r, s, ins := Decide(domain.TriUnknown, domain.LifecycleFinished)
	if r != domain.TriFail || s != domain.StatusFinal || !ins {
		t.Fatalf("finished unknown = %s %s %v", r, s, ins)
	}
	r, s, ins = Decide(domain.TriUnknown, domain.LifecycleInProgress)
	if r != domain.TriUnknown || s != domain.StatusProvisional || ins {
		t.Fatalf("in-progress unknown = %s %s %v", r, s, ins)
	}
	r, _, ins = Decide(domain.TriFail, domain.LifecycleFinished)
	if r != domain.TriFail || ins {
		t.Fatalf("finished fail = %s %v", r, ins)
	}
}

// TestValidate проверяет запрет публикации при выключенных критериях и
// включённом критерии КП без заданных КП.
func TestValidate(t *testing.T) {
	p := domain.DefaultPolicy("t", 100)
	pat := domain.RoutePattern{Stops: []domain.StopOccurrence{{Seq: 1}, {Seq: 2, IsCheckpoint: true}}}
	if err := Validate(p, pat); err != nil {
		t.Fatalf("valid policy: %v", err)
	}
	off := p
	off.CheckpointEnabled, off.StopEnabled = false, false
	if err := Validate(off, pat); !errors.Is(err, ErrBothCriteriaDisabled) {
		t.Fatalf("both disabled: %v", err)
	}
	if err := Validate(p, domain.RoutePattern{Stops: []domain.StopOccurrence{{Seq: 1}}}); !errors.Is(err, ErrNoCheckpoints) {
		t.Fatalf("no checkpoints: %v", err)
	}
}

// TestValidateTraceSettings проверяет настройки привязки с учётом прогресса
// и режим подтверждения: нули и оба режима допустимы, отрицательные
// значения и неизвестный режим - нет.
func TestValidateTraceSettings(t *testing.T) {
	pat := domain.RoutePattern{Stops: []domain.StopOccurrence{{Seq: 1, IsCheckpoint: true}}}
	ok := []func(*domain.Policy){
		func(p *domain.Policy) {
			p.VehicleMaxKmh, p.TraceBacktrackM, p.TraceSkipToleranceM, p.TraceConfirmMode = 0, 0, 0, ""
		},
		func(p *domain.Policy) { p.TraceConfirmMode = domain.ConfirmEstimatedDuration },
	}
	for i, f := range ok {
		p := domain.DefaultPolicy("t", 100)
		f(&p)
		if err := Validate(p, pat); err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
	}
	bad := []func(*domain.Policy){
		func(p *domain.Policy) { p.VehicleMaxKmh = -1 },
		func(p *domain.Policy) { p.TraceBacktrackM = -1 },
		func(p *domain.Policy) { p.TraceSkipToleranceM = -1 },
		func(p *domain.Policy) { p.TraceConfirmMode = "TRUE_DURATION" },
	}
	for i, f := range bad {
		p := domain.DefaultPolicy("t", 100)
		f(&p)
		if err := Validate(p, pat); !errors.Is(err, ErrInvalidParameter) {
			t.Fatalf("case %d: %v", i, err)
		}
	}
}

// TestEvaluateCheckpoints проверяет критерий A: все КП в окне - PASS;
// пропуск - FAIL CHECKPOINT_MISSED; вне окна - FAIL CHECKPOINT_OUT_OF_WINDOW;
// неизвестный или ожидаемый КП при остальных в окне - UNKNOWN; обычные
// остановки не влияют; без КП - UNKNOWN NO_CHECKPOINTS_CONFIGURED.
func TestEvaluateCheckpoints(t *testing.T) {
	cp := func(s domain.VisitStatus) domain.StopVisit { return domain.StopVisit{IsCheckpoint: true, Status: s} }
	stop := func(s domain.VisitStatus) domain.StopVisit { return domain.StopVisit{Status: s} }
	on, miss, early, late := domain.VisitOnTime, domain.VisitMissed, domain.VisitEarly, domain.VisitLate
	cases := []struct {
		name   string
		visits []domain.StopVisit
		state  domain.Tri
		reason string
	}{
		{"all on time", []domain.StopVisit{cp(on), stop(miss), cp(on)}, domain.TriPass, ""},
		{"missed", []domain.StopVisit{cp(on), cp(miss)}, domain.TriFail, domain.ReasonCheckpointMissed},
		{"early", []domain.StopVisit{cp(early), cp(on)}, domain.TriFail, domain.ReasonCheckpointOutOfWindow},
		{"late", []domain.StopVisit{cp(on), cp(late)}, domain.TriFail, domain.ReasonCheckpointOutOfWindow},
		{"unknown", []domain.StopVisit{cp(on), cp(domain.VisitUnknown)}, domain.TriUnknown, ""},
		{"pending", []domain.StopVisit{cp(domain.VisitPending), cp(on)}, domain.TriUnknown, ""},
		{"fail beats unknown", []domain.StopVisit{cp(domain.VisitUnknown), cp(miss)}, domain.TriFail, domain.ReasonCheckpointMissed},
		{"no checkpoints", []domain.StopVisit{stop(on), stop(on)}, domain.TriUnknown, domain.ReasonNoCheckpoints},
	}
	for _, c := range cases {
		got := EvaluateCheckpoints(c.visits, true)
		if got.State != c.state || !got.Enabled {
			t.Errorf("%s: state %s, want %s", c.name, got.State, c.state)
		}
		if c.reason != "" && (len(got.Reasons) != 1 || got.Reasons[0] != c.reason) {
			t.Errorf("%s: reasons %v, want %s", c.name, got.Reasons, c.reason)
		}
		if c.reason == "" && len(got.Reasons) != 0 {
			t.Errorf("%s: unexpected reasons %v", c.name, got.Reasons)
		}
	}
	if got := EvaluateCheckpoints([]domain.StopVisit{cp(miss)}, false); got.Enabled {
		t.Fatal("disabled criterion must stay disabled")
	}
}

// TestRequiredStops проверяет ceil(N*50/100) для нечётного и чётного N.
func TestRequiredStops(t *testing.T) {
	for _, c := range []struct{ n, want int }{{13, 7}, {14, 7}, {1, 1}, {0, 0}, {26, 13}} {
		if got := RequiredStops(c.n, 50); got != c.want {
			t.Errorf("RequiredStops(%d, 50) = %d, want %d", c.n, got, c.want)
		}
	}
}

// TestEvaluateStopsRules проверяет критерий B: ровно 50 % посещений даёт
// PASS, любое опоздание сверх допуска даёт FAIL, недобор при отсутствии
// неизвестных вхождений даёт FAIL.
func TestEvaluateStopsRules(t *testing.T) {
	p := domain.DefaultPolicy("t", 100)
	mk := func(statuses ...domain.VisitStatus) []domain.StopVisit {
		var v []domain.StopVisit
		for _, s := range statuses {
			v = append(v, domain.StopVisit{Status: s})
		}
		return v
	}
	on, miss, late := domain.VisitOnTime, domain.VisitMissed, domain.VisitLate
	if c, _ := EvaluateStops(mk(on, on, miss, miss), p); c.State != domain.TriPass {
		t.Fatalf("exactly 50%%: %s", c.State)
	}
	if c, _ := EvaluateStops(mk(on, on, late, miss), p); c.State != domain.TriFail {
		t.Fatalf("late beyond tolerance: %s", c.State)
	}
	if c, _ := EvaluateStops(mk(on, miss, miss, miss), p); c.State != domain.TriFail {
		t.Fatalf("below share: %s", c.State)
	}
	if c, _ := EvaluateStops(mk(on, domain.VisitUnknown, miss, miss), p); c.State != domain.TriUnknown {
		t.Fatalf("open share: %s", c.State)
	}
}

// TestPassedUnobservedStops06 проверяет правило stops-06 для критерия B:
// проезд остановки между точками (PASSED_UNOBSERVED) по умолчанию открыт,
// как UNKNOWN (не пропуск и не посещение), а при StopPassedUnobservedCounts
// засчитывается по интервалу проезда: весь интервал в окне допуска - в
// окне, весь вне окна - вне окна, частично в окне или без интервала -
// открыт.
func TestPassedUnobservedStops06(t *testing.T) {
	planned := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
	visit := func(s domain.VisitStatus) domain.StopVisit {
		p := planned
		return domain.StopVisit{Status: s, PlannedTime: &p}
	}
	pass := func(from, to time.Duration) domain.StopVisit {
		v := visit(domain.VisitPassedUnobserved)
		v.PassBounds = domain.TimeBound{Earliest: planned.Add(from), Latest: planned.Add(to)}
		return v
	}
	on := visit(domain.VisitOnTime)
	missed := visit(domain.VisitMissed)
	cases := []struct {
		name   string
		counts bool
		visits []domain.StopVisit
		want   domain.Tri
		reason string
	}{
		{"open by default", false, []domain.StopVisit{on, pass(-30*time.Second, 10*time.Second), missed, missed}, domain.TriUnknown, ""},
		{"not a visit by default", false, []domain.StopVisit{on, pass(0, 20*time.Second), on, missed}, domain.TriPass, ""},
		{"counted in window", true, []domain.StopVisit{on, pass(-30*time.Second, 10*time.Second), missed, missed}, domain.TriPass, ""},
		{"counted late", true, []domain.StopVisit{on, pass(16*time.Minute, 17*time.Minute), on, missed}, domain.TriFail, domain.ReasonStopOutOfWindow},
		{"counted early", true, []domain.StopVisit{on, pass(-12*time.Minute, -11*time.Minute), on, missed}, domain.TriFail, domain.ReasonStopOutOfWindow},
		{"straddles the window", true, []domain.StopVisit{on, pass(14*time.Minute, 16*time.Minute), missed, missed}, domain.TriUnknown, ""},
		{"no bounds", true, []domain.StopVisit{on, visit(domain.VisitPassedUnobserved), missed, missed}, domain.TriUnknown, ""},
		{"without the pass the share is below the minimum", false, []domain.StopVisit{on, missed, missed, missed}, domain.TriFail, domain.ReasonStopShareBelowMin},
	}
	for _, c := range cases {
		pol := domain.DefaultPolicy("p", 100)
		pol.StopPassedUnobservedCounts = c.counts
		got, _ := EvaluateStops(c.visits, pol)
		if got.State != c.want || (c.reason != "" && (len(got.Reasons) != 1 || got.Reasons[0] != c.reason)) {
			t.Errorf("%s: B = %s %v, want %s %s", c.name, got.State, got.Reasons, c.want, c.reason)
		}
	}
}
