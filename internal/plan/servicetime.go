package plan

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ErrServiceTime возвращается, если время расписания не в формате ЧЧ:ММ
// или ЧЧ:ММ:СС либо вне допустимого диапазона.
var ErrServiceTime = errors.New("plan: invalid service time")

// ErrTimezone возвращается, если пояс плана пуст или не распознан.
var ErrTimezone = errors.New("plan: invalid timezone")

// MaxServiceTimeS - верхняя граница (не включительно) времени расписания в
// секундах от начала суток обслуживания: 48 часов. Рейс после полуночи
// записывается временем 24:00 и больше своих суток обслуживания, как в
// GTFS; время 48:00 и больше считается ошибкой ввода.
const MaxServiceTimeS = 48 * 3600

// ParseServiceTime разбирает время расписания "ЧЧ:ММ" или "ЧЧ:ММ:СС" в
// секунды от начала суток обслуживания (stops-14): часы от 0 до 47 (24 и
// больше - рейс после полуночи остаётся рейсом своих суток), минуты и
// секунды от 0 до 59, пробелы по краям допускаются. Ошибка ErrServiceTime -
// другой формат или значение вне диапазона.
func ParseServiceTime(s string) (int, error) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 2 && len(parts) != 3 {
		return 0, fmt.Errorf("%w: %q", ErrServiceTime, s)
	}
	limits := []int{MaxServiceTimeS / 3600, 60, 60}
	scale := []int{3600, 60, 1}
	total := 0
	for i, p := range parts {
		if len(p) == 0 || len(p) > 2 || (i > 0 && len(p) != 2) {
			return 0, fmt.Errorf("%w: %q", ErrServiceTime, s)
		}
		v, err := strconv.Atoi(p)
		if err != nil || v < 0 || v >= limits[i] || p[0] == '+' || p[0] == '-' {
			return 0, fmt.Errorf("%w: %q", ErrServiceTime, s)
		}
		total += v * scale[i]
	}
	return total, nil
}

// FormatServiceTime возвращает время sec секунд от начала суток
// обслуживания в виде "ЧЧ:ММ" (часы могут быть 24 и больше, секунды
// отбрасываются); отрицательное значение даёт "-".
func FormatServiceTime(sec int) string {
	if sec < 0 {
		return "-"
	}
	return fmt.Sprintf("%02d:%02d", sec/3600, sec%3600/60)
}

// LoadLocation возвращает пояс плана tz: IANA-имя (предпочтительно для
// новых планов, например "Europe/Moscow"), "UTC" или постоянное смещение
// вида "+05:00". Ошибка ErrTimezone - пустое или нераспознанное значение.
func LoadLocation(tz string) (*time.Location, error) {
	switch tz {
	case "":
		return nil, fmt.Errorf("%w: empty", ErrTimezone)
	case "UTC", "Z", "+00:00":
		return time.UTC, nil
	}
	if strings.HasPrefix(tz, "+") || strings.HasPrefix(tz, "-") {
		t, err := time.Parse("-07:00", tz)
		if err != nil {
			return nil, fmt.Errorf("%w: %q: %v", ErrTimezone, tz, err)
		}
		_, off := t.Zone()
		return time.FixedZone(tz, off), nil
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return nil, fmt.Errorf("%w: %q: %v", ErrTimezone, tz, err)
	}
	return loc, nil
}
