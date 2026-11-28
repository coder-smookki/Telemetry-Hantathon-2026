package policy

import (
	"errors"
	"slices"
	"testing"
	"time"

	"transitlab/internal/domain"
)

// TestValidateManual проверяет правила ручного решения: итог только PASS
// или FAIL, причина обязательна.
func TestValidateManual(t *testing.T) {
	ok := domain.ManualDecision{TripID: "t1", Result: domain.TriPass, Reason: "авария на маршруте", DecidedBy: "disp"}
	if err := ValidateManual(ok); err != nil {
		t.Fatal(err)
	}
	unknown := ok
	unknown.Result = domain.TriUnknown
	if err := ValidateManual(unknown); !errors.Is(err, ErrManualResult) {
		t.Fatalf("unknown result: %v", err)
	}
	blank := ok
	blank.Reason = "  "
	if err := ValidateManual(blank); !errors.Is(err, ErrManualReason) {
		t.Fatalf("blank reason: %v", err)
	}
}

// TestApplyManual проверяет ручной зачёт и ручной незачёт: итог диспетчера,
// сохранённый автоматический итог, первая причина MANUAL_CREDIT или
// MANUAL_FAIL с автоматическими причинами после неё, неизменные критерии и
// статус; повторное применение не теряет автоматический итог, снятие
// решения возвращает автоматический вердикт.
func TestApplyManual(t *testing.T) {
	auto := domain.Verdict{TripID: "t1", Status: domain.StatusFinal, Result: domain.TriFail, ReasonCodes: []string{domain.ReasonGNSSInterference, domain.ReasonInsufficientEvidence},
		C: domain.Criterion{Enabled: true, State: domain.TriUnknown}}
	credit := &domain.ManualDecision{TripID: "t1", Result: domain.TriPass, Reason: "помехи у аэропорта, остановки подтверждены маяками", DecidedBy: "disp", DecidedAt: time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)}
	v := ApplyManual(auto, credit)
	if v.Result != domain.TriPass || v.AutoResult != domain.TriFail || v.Manual == nil || v.Manual == credit || v.Status != domain.StatusFinal || v.C.State != domain.TriUnknown {
		t.Fatalf("credit %+v", v)
	}
	if !slices.Equal(v.ReasonCodes, []string{domain.ReasonManualCredit, domain.ReasonGNSSInterference, domain.ReasonInsufficientEvidence}) {
		t.Fatalf("reasons %v", v.ReasonCodes)
	}
	fail := &domain.ManualDecision{TripID: "t1", Result: domain.TriFail, Reason: "проверено: объезд", DecidedBy: "disp"}
	w := ApplyManual(v, fail)
	if w.Result != domain.TriFail || w.AutoResult != domain.TriFail || !slices.Equal(w.ReasonCodes, []string{domain.ReasonManualFail, domain.ReasonGNSSInterference, domain.ReasonInsufficientEvidence}) {
		t.Fatalf("re-apply %+v", w)
	}
	back := ApplyManual(w, nil)
	if back.Result != domain.TriFail || back.Manual != nil || back.AutoResult != "" || !slices.Equal(back.ReasonCodes, auto.ReasonCodes) {
		t.Fatalf("revoke %+v", back)
	}
	pass := domain.Verdict{Result: domain.TriPass, ReasonCodes: []string{}}
	if r := ApplyManual(pass, fail); r.Result != domain.TriFail || r.AutoResult != domain.TriPass || !slices.Equal(r.ReasonCodes, []string{domain.ReasonManualFail}) {
		t.Fatalf("manual fail of a pass %+v", r)
	}
}

// TestValidateAlternativeSettings проверяет настройки альтернативных
// доказательств: значения по умолчанию и нули допустимы, отрицательные
// значения, отношение объезда меньше 1, неизвестный режим, одно устройство
// группы и отрицательный явный конец рейса - нет.
func TestValidateAlternativeSettings(t *testing.T) {
	pattern := domain.RoutePattern{Stops: []domain.StopOccurrence{{IsCheckpoint: true}}}
	base := domain.DefaultPolicy("p", 100)
	if err := Validate(base, pattern); err != nil {
		t.Fatal(err)
	}
	zero := base
	zero.AltMaxAccuracyM, zero.OdometerDetourRatio, zero.OdometerDetourMinExcessM, zero.OdometerDetourMode = 0, 0, 0, ""
	zero.SpoofMinDevices, zero.SpoofRadiusM, zero.SpoofWindowS, zero.SpoofMinOffRouteM = 0, 0, 0, 0
	if err := Validate(zero, pattern); err != nil {
		t.Fatalf("zero settings: %v", err)
	}
	bad := map[string]func(*domain.Policy){
		"negative accuracy":   func(p *domain.Policy) { p.AltMaxAccuracyM = -1 },
		"ratio below one":     func(p *domain.Policy) { p.OdometerDetourRatio = 0.9 },
		"negative excess":     func(p *domain.Policy) { p.OdometerDetourMinExcessM = -5 },
		"unknown mode":        func(p *domain.Policy) { p.OdometerDetourMode = "WARN" },
		"single spoof device": func(p *domain.Policy) { p.SpoofMinDevices = 1 },
		"negative radius":     func(p *domain.Policy) { p.SpoofRadiusM = -1 },
		"negative window":     func(p *domain.Policy) { p.SpoofWindowS = -1 },
		"negative off route":  func(p *domain.Policy) { p.SpoofMinOffRouteM = -1 },
	}
	for name, mutate := range bad {
		p := base
		mutate(&p)
		if err := Validate(p, pattern); !errors.Is(err, ErrInvalidParameter) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	end := -1.0
	withEnd := pattern
	withEnd.EndAlongM = &end
	if err := Validate(base, withEnd); !errors.Is(err, ErrInvalidParameter) {
		t.Fatalf("negative end: %v", err)
	}
}
