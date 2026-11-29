// Package policy реализует Policy Engine: проверку конфигурации политики и
// трёхзначное объединение критериев зачёта A (КП), B (остановки) и C (трасса).
package policy

import (
	"errors"
	"strings"

	"transitlab/internal/domain"
)

// ErrBothCriteriaDisabled возвращается, если выключены и КП, и остановки:
// такая политика не публикуется до согласования.
var ErrBothCriteriaDisabled = errors.New("policy: both checkpoint and stop criteria are disabled")

// ErrNoCheckpoints возвращается, если критерий КП включён, а КП не заданы.
var ErrNoCheckpoints = errors.New("policy: checkpoint criterion enabled but no checkpoints configured")

// ErrInvalidParameter возвращается при недопустимом числовом параметре.
var ErrInvalidParameter = errors.New("policy: invalid parameter")

// ErrManualResult возвращается, если итог ручного решения не PASS и не FAIL.
var ErrManualResult = errors.New("policy: manual decision result must be PASS or FAIL")

// ErrManualReason возвращается, если у ручного решения нет причины.
var ErrManualReason = errors.New("policy: manual decision needs a reason")

// Validate проверяет политику p для варианта маршрута pattern. Включённый
// критерий без КП - ошибка настройки, а не автоматическое выполнение.
// Настройки привязки с учётом прогресса и скорость автобуса не могут быть
// отрицательными (ноль - значение по умолчанию); режим подтверждения схода -
// пустой, OBSERVED_SPAN, ESTIMATED_DURATION или INTERPOLATED_SPAN, настройки
// правила схода из исследования точности не отрицательны (validConfirm).
// Настройки альтернативных
// доказательств не отрицательны; отношение объезда по одометру - ноль или
// не меньше 1; режим объезда - пустой, FAIL, EVENT или OFF; групповая
// подмена требует не меньше двух устройств (ноль - по умолчанию); явный
// конец рейса варианта не отрицателен.
func Validate(p domain.Policy, pattern domain.RoutePattern) error {
	if !p.CheckpointEnabled && !p.StopEnabled {
		return ErrBothCriteriaDisabled
	}
	if p.StopMinPct < 0 || p.StopMinPct > 100 || p.StopRadiusM <= 0 || p.TraceThresholdM <= 0 ||
		p.EarlyToleranceS < 0 || p.LateToleranceS < 0 || p.TraceHoldS < 0 || p.ObservationGapS <= 0 ||
		(p.Combine != domain.CombineOR && p.Combine != domain.CombineAND) ||
		p.VehicleMaxKmh < 0 || p.TraceBacktrackM < 0 || p.TraceSkipToleranceM < 0 ||
		!validConfirm(p) || !validAlternative(p) || (pattern.EndAlongM != nil && *pattern.EndAlongM < 0) {
		return ErrInvalidParameter
	}
	if p.CheckpointEnabled {
		for _, s := range pattern.Stops {
			if s.IsCheckpoint {
				return nil
			}
		}
		return ErrNoCheckpoints
	}
	return nil
}

// validConfirm проверяет настройки подтверждения схода: режим пустой,
// OBSERVED_SPAN, ESTIMATED_DURATION или INTERPOLATED_SPAN; число точек,
// скорость и коэффициент шума отбраковки и коэффициент проверки среднего не
// отрицательны.
func validConfirm(p domain.Policy) bool {
	switch p.TraceConfirmMode {
	case "", domain.ConfirmObservedSpan, domain.ConfirmEstimatedDuration, domain.ConfirmInterpolatedSpan:
	default:
		return false
	}
	return p.TraceMinPoints >= 0 && p.TraceArtifactMaxMps >= 0 && p.TraceArtifactNoiseK >= 0 &&
		p.TraceEpisodeMeanZ >= 0
}

// validAlternative проверяет настройки альтернативных доказательств и
// обнаружения групповой подмены.
func validAlternative(p domain.Policy) bool {
	switch p.OdometerDetourMode {
	case "", domain.OdometerDetourFail, domain.OdometerDetourEvent, domain.OdometerDetourOff:
	default:
		return false
	}
	return p.AltMaxAccuracyM >= 0 && p.OdometerDetourMinExcessM >= 0 &&
		(p.OdometerDetourRatio == 0 || p.OdometerDetourRatio >= 1) &&
		(p.SpoofMinDevices == 0 || p.SpoofMinDevices >= 2) &&
		p.SpoofRadiusM >= 0 && p.SpoofWindowS >= 0 && p.SpoofMinOffRouteM >= 0
}

// ValidateManual проверяет ручное решение диспетчера: итог только PASS или
// FAIL, причина не пустая.
func ValidateManual(m domain.ManualDecision) error {
	if m.Result != domain.TriPass && m.Result != domain.TriFail {
		return ErrManualResult
	}
	if strings.TrimSpace(m.Reason) == "" {
		return ErrManualReason
	}
	return nil
}

// ApplyManual применяет ручное решение m к автоматическому вердикту v и
// возвращает результат. С решением: AutoResult - автоматический итог,
// Result - итог диспетчера, Manual - копия решения, первой причиной
// становится MANUAL_CREDIT (PASS) или MANUAL_FAIL (FAIL), автоматические
// причины сохраняются после неё как доказательство пересмотра; статус,
// критерии и доказательства не меняются. Без решения (m = nil) ручные поля и
// причины снимаются, итог возвращается к автоматическому. Повторное
// применение к уже изменённому вердикту не теряет автоматический итог.
func ApplyManual(v domain.Verdict, m *domain.ManualDecision) domain.Verdict {
	auto := v.Result
	if v.Manual != nil && v.AutoResult != "" {
		auto = v.AutoResult
	}
	reasons := make([]string, 0, len(v.ReasonCodes)+1)
	for _, r := range v.ReasonCodes {
		if r != domain.ReasonManualCredit && r != domain.ReasonManualFail {
			reasons = append(reasons, r)
		}
	}
	if m == nil {
		v.Result, v.Manual, v.AutoResult, v.ReasonCodes = auto, nil, "", reasons
		return v
	}
	code := domain.ReasonManualFail
	if m.Result == domain.TriPass {
		code = domain.ReasonManualCredit
	}
	d := *m
	v.AutoResult, v.Result, v.Manual = auto, m.Result, &d
	v.ReasonCodes = append([]string{code}, reasons...)
	return v
}

// CombineAB объединяет включённые критерии A и B по режиму mode в трёхзначной
// логике. OR: PASS, если хотя бы один активный PASS; FAIL, если все активные
// FAIL; иначе UNKNOWN. AND: FAIL, если хотя бы один активный FAIL; PASS, если
// все активные PASS; иначе UNKNOWN. Выключенные критерии не участвуют; если
// оба выключены, результат UNKNOWN.
func CombineAB(mode domain.CombineMode, a, b domain.Criterion) domain.Tri {
	var states []domain.Tri
	for _, c := range []domain.Criterion{a, b} {
		if c.Enabled {
			states = append(states, c.State)
		}
	}
	if len(states) == 0 {
		return domain.TriUnknown
	}
	count := func(t domain.Tri) int {
		n := 0
		for _, s := range states {
			if s == t {
				n++
			}
		}
		return n
	}
	if mode == domain.CombineAND {
		switch {
		case count(domain.TriFail) > 0:
			return domain.TriFail
		case count(domain.TriPass) == len(states):
			return domain.TriPass
		}
		return domain.TriUnknown
	}
	switch {
	case count(domain.TriPass) > 0:
		return domain.TriPass
	case count(domain.TriFail) == len(states):
		return domain.TriFail
	}
	return domain.TriUnknown
}

// ApplyTrace применяет независимый контроль трассы C через трёхзначное И:
// FAIL, если любой операнд FAIL; PASS, если оба PASS; иначе UNKNOWN.
// Подтверждённый сход не компенсируется прохождением КП и остановок.
func ApplyTrace(combined, c domain.Tri) domain.Tri {
	switch {
	case combined == domain.TriFail || c == domain.TriFail:
		return domain.TriFail
	case combined == domain.TriPass && c == domain.TriPass:
		return domain.TriPass
	}
	return domain.TriUnknown
}

// Decide возвращает итог и статус решения для состояния рейса lifecycle.
// Во время движения итог может быть UNKNOWN со статусом PROVISIONAL. После
// завершения рейса недоказанный итог переводится в FAIL с отдельной причиной
// INSUFFICIENT_EVIDENCE (второе значение true), а не в доказанный сход.
func Decide(raw domain.Tri, lifecycle domain.Lifecycle) (domain.Tri, domain.VerdictStatus, bool) {
	if lifecycle != domain.LifecycleFinished {
		return raw, domain.StatusProvisional, false
	}
	if raw == domain.TriUnknown {
		return domain.TriFail, domain.StatusFinal, true
	}
	return raw, domain.StatusFinal, false
}
