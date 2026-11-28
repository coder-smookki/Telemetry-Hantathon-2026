package mapmatch

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"transitlab/internal/geo"
)

// DefaultMaxGap - разрыв по времени события, на котором трек делится на участки
// для оконной привязки; совпадает с порогом OBSERVATION_GAP (60 с) и с порогом
// разбиения трека в OSRM.
const DefaultMaxGap = 60 * time.Second

// DefaultHalfWindow - число соседей с каждой стороны центральной точки окна
// (окно 15 точек), на котором откалиброван DefaultRule.
const DefaultHalfWindow = 7

// PointEvidence - признаки привязки точки из окна /match с центром в этой
// точке. Requested=false - окно не запрашивалось (в участке без разрывов меньше
// двух точек). Code - "Ok", "NoMatch" или "NoSegment". Matched, SnapM и
// Confidence - привязка центральной точки, расстояние до неё в метрах и
// уверенность её сопоставления. NearestChecked и NearestM - выполнен ли запрос
// /nearest и расстояние до ближайшей дороги в метрах без учёта трека.
type PointEvidence struct {
	Requested      bool
	Code           string
	Matched        bool
	SnapM          float64
	Confidence     float64
	NearestChecked bool
	NearestM       float64
}

// WindowOptions - параметры оконной привязки: Half - число соседей с каждой
// стороны (0 - DefaultHalfWindow; окно 2*Half+1 точек не больше MaxPoints),
// MaxGap - разрыв, на котором участок делится (0 - DefaultMaxGap), Nearest -
// дополнительно запросить /nearest для каждой точки.
type WindowOptions struct {
	Half    int
	MaxGap  time.Duration
	Nearest bool
}

// MatchWindows привязывает каждую точку pts в окне из её соседей по тому же
// участку без разрывов и возвращает признаки по одной на точку в исходном
// порядке. pts должны идти со строго возрастающим временем в целых секундах.
// ErrNoMatch окна записывается в признаки точки; ErrUnavailable, ErrRejected и
// ErrInvalidInput прерывают обработку и возвращаются, чтобы вызывающий код
// перешёл на работу без привязки. Выполняет до len(pts) последовательных
// запросов /match и при opt.Nearest ещё len(pts) запросов /nearest.
func (c *Client) MatchWindows(ctx context.Context, pts []Point, opt WindowOptions) ([]PointEvidence, error) {
	half, gap := opt.Half, opt.MaxGap
	if half == 0 {
		half = DefaultHalfWindow
	}
	if gap == 0 {
		gap = DefaultMaxGap
	}
	if half < 1 || 2*half+1 > c.maxPts || gap < 0 {
		return nil, fmt.Errorf("%w: half window %d, max gap %v, max points %d", ErrInvalidInput, half, gap, c.maxPts)
	}
	for i := 1; i < len(pts); i++ {
		if pts[i].Time.Unix() <= pts[i-1].Time.Unix() {
			return nil, fmt.Errorf("%w: point %d time is not strictly increasing in seconds", ErrInvalidInput, i)
		}
	}
	out := make([]PointEvidence, len(pts))
	for _, seg := range splitByGap(pts, gap) {
		for i := seg[0]; i <= seg[1]; i++ {
			lo, hi := max(seg[0], i-half), min(seg[1], i+half)
			if hi-lo+1 < 2 {
				continue
			}
			ev, err := c.matchCenter(ctx, pts[lo:hi+1], i-lo)
			if err != nil {
				return nil, err
			}
			out[i] = ev
		}
	}
	if !opt.Nearest {
		return out, nil
	}
	for i, p := range pts {
		d, err := c.Nearest(ctx, p.Pos)
		if errors.Is(err, ErrNoMatch) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out[i].NearestChecked, out[i].NearestM = true, d
	}
	return out, nil
}

// matchCenter запрашивает одно окно window и возвращает признаки точки с
// индексом center внутри окна. ErrNoMatch превращается в признак без привязки.
func (c *Client) matchCenter(ctx context.Context, window []Point, center int) (PointEvidence, error) {
	res, err := c.Match(ctx, window)
	if err != nil {
		var osrmErr *Error
		if errors.Is(err, ErrNoMatch) && errors.As(err, &osrmErr) {
			return PointEvidence{Requested: true, Code: osrmErr.Code}, nil
		}
		return PointEvidence{}, err
	}
	tp := res.Tracepoints[center]
	ev := PointEvidence{Requested: true, Code: "Ok", Matched: tp.Matched}
	if tp.Matched {
		ev.SnapM = tp.DistanceM
		ev.Confidence = res.Matchings[tp.MatchingIndex].Confidence
	}
	return ev, nil
}

// splitByGap возвращает включительные пары индексов участков pts, внутри
// которых соседние точки отстоят по времени не больше чем на gap.
func splitByGap(pts []Point, gap time.Duration) [][2]int {
	var out [][2]int
	start := 0
	for i := 1; i < len(pts); i++ {
		if pts[i].Time.Sub(pts[i-1].Time) > gap {
			out = append(out, [2]int{start, i - 1})
			start = i
		}
	}
	if len(pts) > 0 {
		out = append(out, [2]int{start, len(pts) - 1})
	}
	return out
}

// Evidence - сводка признаков эпизода схода: Points - число точек; Requested -
// число запрошенных окон; Matched - число привязанных точек; OnRoad - число
// точек, привязанных не дальше порога в метрах; MedianConfidence - медиана
// уверенности по привязанным точкам (0, если таких нет); PathM - длина ломаной
// входных точек в метрах; NearChecked - число точек с ответом /nearest;
// NearRoad - число таких точек не дальше порога от ближайшей дороги.
type Evidence struct {
	Points           int
	Requested        int
	Matched          int
	OnRoad           int
	MedianConfidence float64
	PathM            float64
	NearChecked      int
	NearRoad         int
}

// NearRoadFrac возвращает долю точек с ответом /nearest, у которых ближайшая
// дорога не дальше порога; 0, если /nearest не запрашивался.
func (e Evidence) NearRoadFrac() float64 {
	if e.NearChecked == 0 {
		return 0
	}
	return float64(e.NearRoad) / float64(e.NearChecked)
}

// NullFrac возвращает долю запрошенных окон без привязки центральной точки
// (выброс или NoMatch/NoSegment); 0, если окон не было.
func (e Evidence) NullFrac() float64 {
	if e.Requested == 0 {
		return 0
	}
	return float64(e.Requested-e.Matched) / float64(e.Requested)
}

// OnRoadFrac возвращает долю запрошенных окон, где точка привязана не дальше
// порога; 0, если окон не было.
func (e Evidence) OnRoadFrac() float64 {
	if e.Requested == 0 {
		return 0
	}
	return float64(e.OnRoad) / float64(e.Requested)
}

// Summarize сводит признаки эпизода: pts - точки эпизода, pe - их признаки из
// MatchWindows в том же порядке, snapLimitM - порог привязки "на дороге" в
// метрах. При разной длине срезов используется общая часть.
func Summarize(pts []Point, pe []PointEvidence, snapLimitM float64) Evidence {
	n := min(len(pts), len(pe))
	e := Evidence{Points: n}
	var conf []float64
	for i := range n {
		if i > 0 {
			e.PathM += geo.DistanceM(pts[i-1].Pos, pts[i].Pos)
		}
		ev := pe[i]
		if ev.NearestChecked {
			e.NearChecked++
			if ev.NearestM <= snapLimitM {
				e.NearRoad++
			}
		}
		if !ev.Requested {
			continue
		}
		e.Requested++
		if !ev.Matched {
			continue
		}
		e.Matched++
		conf = append(conf, ev.Confidence)
		if ev.SnapM <= snapLimitM {
			e.OnRoad++
		}
	}
	e.MedianConfidence = median(conf)
	return e
}

// median возвращает медиану значений (среднее двух центральных для чётного
// числа) или 0 для пустого среза; исходный срез не меняется.
func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := slices.Clone(v)
	slices.Sort(s)
	mid := len(s) / 2
	if len(s)%2 == 1 {
		return s[mid]
	}
	return (s[mid-1] + s[mid]) / 2
}

// Class - итог правила для эпизода схода с маршрута.
type Class string

// Классы эпизода схода.
const (
	// ClassRoadConsistent - точки эпизода лежат на дорогах и связно
	// привязываются: реальное движение по другим улицам, отклонение подтверждено.
	ClassRoadConsistent Class = "ROAD_CONSISTENT"
	// ClassDriftSuspected - точки эпизода не согласуются с дорожным графом:
	// вероятный дрейф GPS, отклонение этими точками не доказано.
	ClassDriftSuspected Class = "DRIFT_SUSPECTED"
	// ClassUndetermined - признаков недостаточно или они противоречат друг другу.
	ClassUndetermined Class = "UNDETERMINED"
)

// Rule - пороги правила (гипотеза; откалибрована на трёх треках заказчика при
// окне 15 точек и радиусе 25 м). SnapLimitM - порог "на дороге" в метрах для
// привязки и для /nearest; MinRequested - минимум запрошенных окон для решения;
// RoadMinOnRoadFrac, RoadMaxNullFrac, RoadMinConfidence и RoadMinNearRoadFrac -
// условия ClassRoadConsistent; DriftMaxOnRoadFrac и DriftMinNullFrac - признаки
// дрейфа по /match (доля на дороге ниже порога или доля выброшенных не ниже
// порога), DriftMaxNearRoadFrac - обязательное условие дрейфа по /nearest (доля
// точек рядом с дорогой ниже порога); условия по /nearest применяются, только
// если он запрашивался. StationaryPathM - длина пути в метрах, ниже которой
// эпизод считается стоянкой: уверенность не учитывается, дрейф не объявляется.
type Rule struct {
	SnapLimitM           float64
	MinRequested         int
	RoadMinOnRoadFrac    float64
	RoadMaxNullFrac      float64
	RoadMinConfidence    float64
	RoadMinNearRoadFrac  float64
	DriftMaxOnRoadFrac   float64
	DriftMinNullFrac     float64
	DriftMaxNearRoadFrac float64
	StationaryPathM      float64
}

// DefaultRule возвращает пороги, измеренные на треках заказчика: у реальных
// объездов доля точек с привязкой до 15 м 0.88-1.0, выброшенных 0, медиана
// уверенности 0.95-0.98, доля точек в 15 м от дороги 1.0; у дрейфа доля с
// привязкой до 15 м 0-0.39, выброшенных 0.33-1.0, медиана уверенности не выше
// 0.01, доля точек в 15 м от дороги 0-0.61.
func DefaultRule() Rule {
	return Rule{
		SnapLimitM:           15,
		MinRequested:         4,
		RoadMinOnRoadFrac:    0.8,
		RoadMaxNullFrac:      0.05,
		RoadMinConfidence:    0.5,
		RoadMinNearRoadFrac:  0.9,
		DriftMaxOnRoadFrac:   0.5,
		DriftMinNullFrac:     0.2,
		DriftMaxNearRoadFrac: 0.7,
		StationaryPathM:      30,
	}
}

// Classify относит эпизод с признаками e к одному из классов. Эпизод с числом
// окон меньше MinRequested - ClassUndetermined. Стоянка (PathM меньше
// StationaryPathM) никогда не объявляется дрейфом. Дрейф требует признаков
// /match и, если /nearest запрашивался, отсутствия дорог рядом с большинством
// точек: точки рядом с дорогой, которые OSRM не связал в путь (одностороннее
// движение, запреты профиля car), дают ClassUndetermined, а не дрейф.
func (r Rule) Classify(e Evidence) Class {
	if e.Requested < r.MinRequested {
		return ClassUndetermined
	}
	stationary := e.PathM < r.StationaryPathM
	nearChecked := e.NearChecked > 0
	matchDrift := e.OnRoadFrac() < r.DriftMaxOnRoadFrac || e.NullFrac() >= r.DriftMinNullFrac
	offRoad := !nearChecked || e.NearRoadFrac() < r.DriftMaxNearRoadFrac
	if !stationary && matchDrift && offRoad {
		return ClassDriftSuspected
	}
	confident := stationary || e.MedianConfidence >= r.RoadMinConfidence
	nearRoad := !nearChecked || e.NearRoadFrac() >= r.RoadMinNearRoadFrac
	if e.OnRoadFrac() >= r.RoadMinOnRoadFrac && e.NullFrac() <= r.RoadMaxNullFrac && confident && nearRoad {
		return ClassRoadConsistent
	}
	return ClassUndetermined
}
