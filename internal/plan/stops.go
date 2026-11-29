package plan

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// StopRow - строка файла координат остановок: направление, порядок,
// название и две координаты в том порядке, в котором они записаны в файле.
type StopRow struct {
	Direction domain.Direction
	Order     int
	Name      string
	First     float64
	Second    float64
}

// ParseStopCSV читает CSV с колонками direction, point_order, name,
// latitude, longitude (UTF-8, допускается BOM). Значения координат
// возвращаются как записаны, без интерпретации осей. Ошибка возвращается
// при отсутствии колонок или нечисловых значениях.
func ParseStopCSV(r io.Reader) ([]StopRow, error) {
	cr := csv.NewReader(r)
	header, err := cr.Read()
	if err != nil {
		return nil, fmt.Errorf("plan: stops header: %w", err)
	}
	idx := map[string]int{}
	for i, h := range header {
		idx[strings.TrimSpace(strings.TrimPrefix(h, "\ufeff"))] = i
	}
	for _, c := range []string{"direction", "point_order", "name", "latitude", "longitude"} {
		if _, ok := idx[c]; !ok {
			return nil, fmt.Errorf("plan: stops: missing column %s", c)
		}
	}
	var rows []StopRow
	for line := 2; ; line++ {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("plan: stops line %d: %w", line, err)
		}
		order, err1 := strconv.Atoi(strings.TrimSpace(rec[idx["point_order"]]))
		a, err2 := strconv.ParseFloat(strings.TrimSpace(rec[idx["latitude"]]), 64)
		b, err3 := strconv.ParseFloat(strings.TrimSpace(rec[idx["longitude"]]), 64)
		if err1 != nil || err2 != nil || err3 != nil {
			return nil, fmt.Errorf("plan: stops line %d: invalid number", line)
		}
		rows = append(rows, StopRow{
			Direction: domain.Direction(strings.TrimSpace(rec[idx["direction"]])),
			Order:     order,
			Name:      strings.TrimSpace(rec[idx["name"]]),
			First:     a,
			Second:    b,
		})
	}
	return rows, nil
}

// Привязка остановок к проходам линии в порядке следования: проход линии
// мимо остановки учитывается, если он не дальше ближайшего прохода плюс
// passSlackM (и не дальше minPassRadiusM в любом случае); проходы в
// пределах passClusterM вдоль линии от первого подходящего - одно
// посещение (петля вокруг квартала у остановки), из них берётся
// ближайший к остановке.
const (
	passSlackM     = 30.0
	minPassRadiusM = 50.0
	passClusterM   = 400.0
	passMergeM     = 50.0
)

// OrientStops строит вхождения остановок направления dir по линии трассы
// line. Порядок осей выбирается по совпадению с геометрией: из вариантов
// «широта, долгота» и «долгота, широта» берётся тот, при котором медианное
// расстояние остановок до линии меньше. Второе значение равно true, если
// оси в файле переставлены относительно заголовка. Остановки возвращаются
// в порядке point_order с номерами Seq от 1. DistAlongM считается по
// порядку следования (AlongInOrder): первый проход линии мимо остановки
// после предыдущей остановки, а не ближайший проход по всей линии, поэтому
// на линии, которая возвращается к уже пройденным остановкам, положение
// остановки не перескакивает на поздний проход.
func OrientStops(rows []StopRow, dir domain.Direction, line *geo.Polyline) ([]domain.StopOccurrence, bool, error) {
	var sel []StopRow
	for _, r := range rows {
		if r.Direction == dir {
			sel = append(sel, r)
		}
	}
	if len(sel) == 0 {
		return nil, false, fmt.Errorf("plan: no stops for direction %s", dir)
	}
	sort.Slice(sel, func(i, j int) bool { return sel[i].Order < sel[j].Order })
	median := func(swap bool) float64 {
		var d []float64
		for _, r := range sel {
			p := domain.LatLon{Lat: r.First, Lon: r.Second}
			if swap {
				p = domain.LatLon{Lat: r.Second, Lon: r.First}
			}
			d = append(d, line.Locate(p).DistanceM)
		}
		sort.Float64s(d)
		return d[len(d)/2]
	}
	swapped := median(true) < median(false)
	pos := make([]domain.LatLon, len(sel))
	for i, r := range sel {
		pos[i] = domain.LatLon{Lat: r.First, Lon: r.Second}
		if swapped {
			pos[i] = domain.LatLon{Lat: r.Second, Lon: r.First}
		}
	}
	alongs, _ := AlongInOrder(line, pos)
	out := make([]domain.StopOccurrence, 0, len(sel))
	for i, r := range sel {
		along := alongs[i]
		out = append(out, domain.StopOccurrence{
			Seq:        i + 1,
			StopID:     fmt.Sprintf("%s-%02d", dir, r.Order),
			Name:       r.Name,
			Pos:        pos[i],
			PosSource:  domain.PositionProvided,
			DistAlongM: &along,
		})
	}
	return out, swapped, nil
}

// AlongInOrder возвращает положение вдоль линии line каждой остановки pts
// в порядке следования и номера (индексы pts) остановок, у которых после
// положения предыдущих остановок нет прохода линии рядом (остановка вне
// порядка; для неё возвращается ближайший проход по всей линии, а
// дальнейший поиск продолжается от наибольшего уже найденного положения).
// Для каждой остановки берутся проходы линии после предыдущей остановки не
// дальше max(ближайший проход по всей линии + passSlackM, minPassRadiusM);
// первый из них и проходы в пределах passClusterM от него вдоль линии -
// одно посещение, положение - ближайший к остановке из этих проходов.
func AlongInOrder(line *geo.Polyline, pts []domain.LatLon) ([]float64, []int) {
	out := make([]float64, len(pts))
	var outOfOrder []int
	prev := 0.0
	for i, p := range pts {
		nearest := line.Locate(p)
		radius := nearest.DistanceM + passSlackM
		if radius < minPassRadiusM {
			radius = minPassRadiusM
		}
		cands, _ := line.Candidates(p, prev, line.Length(), radius, passMergeM)
		if len(cands) == 0 {
			out[i] = nearest.AlongM
			if nearest.AlongM < prev {
				outOfOrder = append(outOfOrder, i)
			}
			if nearest.AlongM > prev {
				prev = nearest.AlongM
			}
			continue
		}
		best := cands[0]
		for _, c := range cands[1:] {
			if c.AlongM-cands[0].AlongM > passClusterM {
				break
			}
			if c.DistanceM < best.DistanceM {
				best = c
			}
		}
		out[i] = best.AlongM
		if best.AlongM > prev {
			prev = best.AlongM
		}
	}
	return out, outOfOrder
}
