package policy

import (
	"transitlab/internal/domain"
)

// RequiredStops возвращает требуемое число посещённых вхождений
// ceil(total×pct/100) без округления процента: доля сравнивается в целых
// числах (pct задаётся с точностью до сотых).
func RequiredStops(total int, pct float64) int {
	num := int64(total) * int64(pct*100+0.5)
	return int((num + 9999) / 10000)
}

// EvaluateCheckpoints оценивает критерий A по вхождениям с признаком КП:
// FAIL, если хотя бы один КП пропущен или пройден вне окна допуска; PASS,
// если все КП пройдены в окне; иначе UNKNOWN. Без КП критерий получает
// UNKNOWN с причиной NO_CHECKPOINTS_CONFIGURED (ошибка настройки, а не
// автоматическое выполнение).
func EvaluateCheckpoints(visits []domain.StopVisit, enabled bool) domain.Criterion {
	c := domain.Criterion{Enabled: enabled, State: domain.TriPass}
	n := 0
	unknown := false
	for _, v := range visits {
		if !v.IsCheckpoint {
			continue
		}
		n++
		switch v.Status {
		case domain.VisitMissed:
			c.State = domain.TriFail
			c.Reasons = appendOnce(c.Reasons, domain.ReasonCheckpointMissed)
		case domain.VisitEarly, domain.VisitLate:
			c.State = domain.TriFail
			c.Reasons = appendOnce(c.Reasons, domain.ReasonCheckpointOutOfWindow)
		case domain.VisitOnTime:
		default:
			unknown = true
		}
	}
	if n == 0 {
		return domain.Criterion{Enabled: enabled, State: domain.TriUnknown, Reasons: []string{domain.ReasonNoCheckpoints}}
	}
	if c.State == domain.TriPass && unknown {
		c.State = domain.TriUnknown
	}
	return c
}

// EvaluateStops оценивает критерий B по всем вхождениям остановок.
// Посещённым считается вхождение со статусом ON_TIME, EARLY, LATE или
// VISITED_NO_SCHEDULE. Правило ALL_VISITED_IN_WINDOW: FAIL, если любое
// посещение вне окна допуска или если даже с неизвестными и ожидаемыми
// вхождениями не набрать требуемое число; PASS, если посещено не меньше
// требуемого; иначе UNKNOWN. Правило COUNT_IN_WINDOW засчитывает только
// посещения в окне. Возвращает критерий и счётчики.
func EvaluateStops(visits []domain.StopVisit, p domain.Policy) (domain.Criterion, domain.StopCounts) {
	cnt := domain.StopCounts{Total: len(visits), Required: RequiredStops(len(visits), p.StopMinPct)}
	open, outOfWindow := 0, 0
	for _, v := range visits {
		switch v.Status {
		case domain.VisitOnTime, domain.VisitNoSchedule:
			cnt.Visited++
			cnt.OnTime++
		case domain.VisitEarly, domain.VisitLate:
			cnt.Visited++
			outOfWindow++
		case domain.VisitPending, domain.VisitUnknown:
			open++
		}
	}
	c := domain.Criterion{Enabled: p.StopEnabled}
	counted := cnt.Visited
	if p.StopTimeRule == domain.StopTimeCountInWindow {
		counted = cnt.OnTime
	} else if outOfWindow > 0 {
		c.State = domain.TriFail
		c.Reasons = []string{domain.ReasonStopOutOfWindow}
		return c, cnt
	}
	switch {
	case counted >= cnt.Required:
		c.State = domain.TriPass
	case counted+open < cnt.Required:
		c.State = domain.TriFail
		c.Reasons = []string{domain.ReasonStopShareBelowMin}
	default:
		c.State = domain.TriUnknown
	}
	return c, cnt
}

func appendOnce(list []string, s string) []string {
	for _, x := range list {
		if x == s {
			return list
		}
	}
	return append(list, s)
}
