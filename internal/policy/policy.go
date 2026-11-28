// Package policy реализует Policy Engine: проверку конфигурации политики и
// трёхзначное объединение критериев зачёта A (КП), B (остановки) и C (трасса).
package policy

import (
	"errors"

	"transitlab/internal/domain"
)

// ErrBothCriteriaDisabled возвращается, если выключены и КП, и остановки:
// такая политика не публикуется до согласования.
var ErrBothCriteriaDisabled = errors.New("policy: both checkpoint and stop criteria are disabled")

// ErrNoCheckpoints возвращается, если критерий КП включён, а КП не заданы.
var ErrNoCheckpoints = errors.New("policy: checkpoint criterion enabled but no checkpoints configured")

// ErrInvalidParameter возвращается при недопустимом числовом параметре.
var ErrInvalidParameter = errors.New("policy: invalid parameter")

// Validate проверяет политику p для варианта маршрута pattern. Включённый
// критерий без КП - ошибка настройки, а не автоматическое выполнение.
// Настройки привязки с учётом прогресса и скорость автобуса не могут быть
// отрицательными (ноль - значение по умолчанию); режим подтверждения схода -
// пустой, OBSERVED_SPAN или ESTIMATED_DURATION.
func Validate(p domain.Policy, pattern domain.RoutePattern) error {
	if !p.CheckpointEnabled && !p.StopEnabled {
		return ErrBothCriteriaDisabled
	}
	if p.StopMinPct < 0 || p.StopMinPct > 100 || p.StopRadiusM <= 0 || p.TraceThresholdM <= 0 ||
		p.EarlyToleranceS < 0 || p.LateToleranceS < 0 || p.TraceHoldS < 0 || p.ObservationGapS <= 0 ||
		(p.Combine != domain.CombineOR && p.Combine != domain.CombineAND) ||
		p.VehicleMaxKmh < 0 || p.TraceBacktrackM < 0 || p.TraceSkipToleranceM < 0 ||
		(p.TraceConfirmMode != "" && p.TraceConfirmMode != domain.ConfirmObservedSpan && p.TraceConfirmMode != domain.ConfirmEstimatedDuration) {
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
