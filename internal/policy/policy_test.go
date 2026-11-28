package policy

import (
	"errors"
	"testing"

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
