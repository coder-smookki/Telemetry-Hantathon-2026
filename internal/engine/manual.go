package engine

import (
	"strings"
	"unicode/utf8"

	"transitlab/internal/domain"
	"transitlab/internal/memstore"
	"transitlab/internal/policy"
)

// maxReasonRunes - наибольшая длина причины ручного решения или зоны помех
// в символах.
const maxReasonRunes = 500

// Поводы ревизий ручного решения (префикс ChangeReason). Текст на русском,
// потому что его показывают диспетчеру как есть.
const (
	triggerManualCredit = "ручной зачёт"
	triggerManualFail   = "ручной незачёт"
	triggerManualCancel = "рейс снят"
	triggerManualRevoke = "ручное решение отменено"
)

// manualTrigger возвращает повод ревизии ручного решения m.
func manualTrigger(m domain.ManualDecision) string {
	switch m.EffectiveKind() {
	case domain.DecisionCredit:
		return triggerManualCredit
	case domain.DecisionCancel:
		return triggerManualCancel
	}
	return triggerManualFail
}

// withManual возвращает вердикт auto с наложенным ручным решением m
// (policy.ApplyManual): итог - решение диспетчера, автоматический итог
// сохраняется в AutoResult, первой причиной становится MANUAL_CREDIT,
// MANUAL_FAIL или, для снятого рейса (DecisionCancel), TRIP_CANCELLED;
// критерии, остановки, нарушения и доказательства остаются
// автоматическими, поэтому видно, принято ли решение вопреки расчёту.
// Охват решения копируется, а не разделяется с m.
func withManual(auto domain.Verdict, m domain.ManualDecision) domain.Verdict {
	m = memstore.CloneDecision(m)
	v := policy.ApplyManual(stripCancel(auto), &m)
	if m.EffectiveKind() == domain.DecisionCancel && len(v.ReasonCodes) > 0 {
		v.ReasonCodes[0] = domain.ReasonTripCancelled
	}
	return v
}

// automatic возвращает автоматическую часть вердикта v без ручного
// решения: автоматический итог и коды причин без кода ручного решения и
// без состояния «нужно повторное решение».
func automatic(v domain.Verdict) domain.Verdict {
	v = policy.ApplyManual(stripCancel(v), nil)
	v.NeedsDecision = domain.NeedsDecision{}
	return v
}

// stripCancel убирает из причин вердикта v код снятого рейса
// TRIP_CANCELLED, который ставит только ручное решение: ApplyManual знает
// только коды ручного зачёта и незачёта.
func stripCancel(v domain.Verdict) domain.Verdict {
	if !hasCode(v.ReasonCodes, domain.ReasonTripCancelled) {
		return v
	}
	out := make([]string, 0, len(v.ReasonCodes))
	for _, r := range v.ReasonCodes {
		if r != domain.ReasonTripCancelled {
			out = append(out, r)
		}
	}
	v.ReasonCodes = out
	return v
}

// hasCode сообщает, есть ли код c в списке codes.
func hasCode(codes []string, c string) bool {
	for _, x := range codes {
		if x == c {
			return true
		}
	}
	return false
}

// autoResult возвращает автоматический итог вердикта v: AutoResult при
// ручном решении, иначе Result.
func autoResult(v domain.Verdict) domain.Tri {
	if v.Manual != nil {
		return v.AutoResult
	}
	return v.Result
}

// manualKey - каноническое содержание ручного решения: вид, итог, причина,
// автор и охват (время решения и ключ идемпотентности не входят: повтор
// того же решения не создаёт ревизию). Пусто, если решения нет.
func manualKey(m *domain.ManualDecision) string {
	if m == nil {
		return ""
	}
	return strings.Join([]string{string(m.EffectiveKind()), string(m.Result), m.Reason, m.DecidedBy, strings.Join(scopeIDs(m.Scope), ",")}, "|")
}

// cleanReason возвращает причину без пробелов по краям, с переводами строк
// CR LF и CR, заменёнными на LF, и сообщает, можно ли её принять: непустая,
// корректный UTF-8, не длиннее maxReasonRunes символов, из управляющих
// символов - только перевод строки и табуляция (причину вводят в
// многострочном поле).
func cleanReason(s string) (string, bool) {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n"))
	if s == "" || !utf8.ValidString(s) || utf8.RuneCountInString(s) > maxReasonRunes {
		return s, false
	}
	for _, r := range s {
		if (r < 0x20 && r != '\n' && r != '\t') || (r >= 0x7f && r < 0xa0) {
			return s, false
		}
	}
	return s, true
}
