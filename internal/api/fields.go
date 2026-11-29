package api

import (
	"strings"
	"time"
	"unicode/utf8"
)

// Пределы полей запросов действий: длина причины в символах, длина ссылки
// на рейс, событие или оповещение в байтах, длина идентификатора ТС или
// устройства в байтах, наибольший интервал дат обслуживания в сутках.
const (
	maxReasonRunes  = 500
	maxRefBytes     = 512
	maxVehicleBytes = 128
	maxServiceDays  = 31
)

// cleanReason нормализует причину действия: переводы строк CR LF и CR
// заменяются на LF, пробелы по краям убираются. Пустая причина допустима,
// если required = false; обязательная пустая причина - 400 REASON_REQUIRED.
// Причина длиннее maxReasonRunes символов, некорректный UTF-8 и
// управляющие символы, кроме перевода строки и табуляции, - 400
// INVALID_PARAMETER.
func cleanReason(s string, required bool) (string, *requestError) {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n"))
	if s == "" {
		if required {
			return "", badRequest(CodeReasonRequired, "укажите причину действия: она сохраняется в журнале и в истории решения")
		}
		return "", nil
	}
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > maxReasonRunes {
		return "", badRequest(CodeInvalidParameter, "причина: от 1 до 500 символов")
	}
	for _, r := range s {
		if (r < 0x20 && r != '\n' && r != '\t') || (r >= 0x7f && r < 0xa0) {
			return "", badRequest(CodeInvalidParameter, "причина содержит служебные символы: допустимы только переводы строк и табуляция")
		}
	}
	return s, nil
}

// validRef сообщает, допустима ли ссылка на объект ядра (рейс, событие,
// оповещение, предложение): от 1 до maxRefBytes байт корректного UTF-8 без
// управляющих символов. Идентификаторы рейсов и событий содержат «/» и
// другие знаки, поэтому шаблон Identifier к ним не применяется.
func validRef(s string) bool {
	if s == "" || len(s) > maxRefBytes || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || (r >= 0x7f && r < 0xa0) {
			return false
		}
	}
	return true
}

// validVehicle сообщает, допустим ли идентификатор ТС или устройства: от 1
// до maxVehicleBytes байт корректного UTF-8 без управляющих символов и без
// пробелов по краям (как записи devices ключа, но без звёздочки).
func validVehicle(s string) bool {
	return len(s) <= maxVehicleBytes && strings.TrimSpace(s) == s && !strings.Contains(s, "*") && validRef(s)
}

// parseServiceDate разбирает дату обслуживания name (YYYY-MM-DD); пустая
// строка допустима, если optional. Неверная дата - 400 INVALID_PARAMETER.
func parseServiceDate(name, raw string, optional bool) (string, *requestError) {
	raw = strings.TrimSpace(raw)
	if raw == "" && optional {
		return "", nil
	}
	if _, err := time.Parse(time.DateOnly, raw); err != nil {
		return "", badRequest(CodeInvalidParameter, name+": дата в формате ГГГГ-ММ-ДД")
	}
	return raw, nil
}

// checkDateRange проверяет интервал дат обслуживания [from, to]: обе даты
// заданы, from не позже to и интервал не длиннее maxServiceDays суток.
func checkDateRange(from, to string) *requestError {
	a, errA := time.Parse(time.DateOnly, from)
	b, errB := time.Parse(time.DateOnly, to)
	switch {
	case errA != nil || errB != nil:
		return badRequest(CodeInvalidParameter, "from и to: даты в формате ГГГГ-ММ-ДД")
	case b.Before(a):
		return badRequest(CodeInvalidParameter, "дата to раньше даты from")
	case b.Sub(a) > time.Duration(maxServiceDays-1)*24*time.Hour:
		return badRequest(CodeInvalidParameter, "интервал дат не длиннее 31 суток")
	}
	return nil
}
