package engine

import (
	"strings"
	"unicode/utf8"

	"transitlab/internal/domain"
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
	triggerManualRevoke = "ручное решение отменено"
)

// manualTrigger возвращает повод ревизии ручного решения с итогом r.
func manualTrigger(r domain.Tri) string {
	if r == domain.TriPass {
		return triggerManualCredit
	}
	return triggerManualFail
}

// withManual возвращает вердикт auto с наложенным ручным решением m
// (policy.ApplyManual): итог - решение диспетчера, автоматический итог
// сохраняется в AutoResult, первой причиной становится MANUAL_CREDIT или
// MANUAL_FAIL; критерии, остановки, нарушения и доказательства остаются
// автоматическими, поэтому видно, принято ли решение вопреки расчёту.
func withManual(auto domain.Verdict, m domain.ManualDecision) domain.Verdict {
	return policy.ApplyManual(auto, &m)
}

// automatic возвращает автоматическую часть вердикта v без ручного
// решения: автоматический итог и коды причин без кода ручного решения.
func automatic(v domain.Verdict) domain.Verdict {
	return policy.ApplyManual(v, nil)
}

// autoResult возвращает автоматический итог вердикта v: AutoResult при
// ручном решении, иначе Result.
func autoResult(v domain.Verdict) domain.Tri {
	if v.Manual != nil {
		return v.AutoResult
	}
	return v.Result
}

// manualKey - каноническое содержание ручного решения: итог, причина и
// автор (время решения не входит: повтор того же решения не создаёт
// ревизию). Пусто, если решения нет.
func manualKey(m *domain.ManualDecision) string {
	if m == nil {
		return ""
	}
	return strings.Join([]string{string(m.Result), m.Reason, m.DecidedBy}, "|")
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
