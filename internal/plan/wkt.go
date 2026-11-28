// Package plan импортирует плановые данные маршрутов в доменную модель:
// геометрию трасс, остановки и плановые рейсы.
package plan

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"transitlab/internal/domain"
)

// ErrNotLineString возвращается, если текст не является WKT LINESTRING.
var ErrNotLineString = errors.New("plan: not a WKT LINESTRING")

// ParseWKTLineString разбирает WKT LINESTRING с порядком осей «долгота
// широта» (SRID 4326) и возвращает вершины в порядке движения.
// Ошибка возвращается при неверном формате, нечисловых или выходящих за
// допустимые пределы координатах.
func ParseWKTLineString(s string) ([]domain.LatLon, error) {
	s = strings.TrimSpace(s)
	upper := strings.ToUpper(s)
	if !strings.HasPrefix(upper, "LINESTRING") {
		return nil, ErrNotLineString
	}
	open, closing := strings.Index(s, "("), strings.LastIndex(s, ")")
	if open < 0 || closing <= open {
		return nil, ErrNotLineString
	}
	var out []domain.LatLon
	for i, part := range strings.Split(s[open+1:closing], ",") {
		f := strings.Fields(part)
		if len(f) < 2 {
			return nil, fmt.Errorf("plan: vertex %d: %w", i, ErrNotLineString)
		}
		lon, err1 := strconv.ParseFloat(f[0], 64)
		lat, err2 := strconv.ParseFloat(f[1], 64)
		if err1 != nil || err2 != nil || lat < -90 || lat > 90 || lon < -180 || lon > 180 {
			return nil, fmt.Errorf("plan: vertex %d: invalid coordinate %q", i, strings.TrimSpace(part))
		}
		out = append(out, domain.LatLon{Lat: lat, Lon: lon})
	}
	if len(out) < 2 {
		return nil, ErrNotLineString
	}
	return out, nil
}

// ErrEndOutsideLine возвращается, если явный конец рейса лежит вне линии.
var ErrEndOutsideLine = errors.New("plan: trip end position outside the line")

// CheckEndAlong проверяет явное положение конца рейса endAlongM
// (RoutePattern.EndAlongM) для линии длиной lengthM метров: nil - конец
// линии; отрицательное значение или больше длины линии (с допуском 1 м на
// округление) - ErrEndOutsideLine. Если конец раньше конца линии больше чем
// на 1 м, возвращается предупреждение о непроверяемом остатке линии после
// конца рейса.
func CheckEndAlong(endAlongM *float64, lengthM float64) (string, error) {
	if endAlongM == nil {
		return "", nil
	}
	end := *endAlongM
	if end < 0 || end > lengthM+1 {
		return "", fmt.Errorf("%w: %.1f m of %.1f m", ErrEndOutsideLine, end, lengthM)
	}
	if rest := lengthM - end; rest > 1 {
		return fmt.Sprintf("участок линии после конца рейса (%.0f м) не проверяется", rest), nil
	}
	return "", nil
}
