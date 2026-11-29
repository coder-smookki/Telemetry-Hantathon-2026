package assign

import (
	"math"
	"sort"
	"time"

	"transitlab/internal/domain"
)

// Правила общего кода устройства (DEVICE_ID_COLLISION, telemetry-19): под
// одним кодом чередуются точки двух согласованных треков.
const (
	// CollisionWindowS - окно проверки, с.
	CollisionWindowS = 600
	// CollisionMinShare - меньший из двух треков занимает не меньше этой
	// доли точек окна.
	CollisionMinShare = 0.3
	// CollisionMinSwitchShare - доля соседних пар точек окна из разных
	// треков: треки чередуются, а не идут один за другим (отлёт на
	// несколько минут с возвратом - не общий код).
	CollisionMinSwitchShare = 0.25
	// CollisionMinSeparationM - медиана расстояния между треками.
	CollisionMinSeparationM = 500.0
	// collisionMinPoints - наименьшее число точек в окне проверки.
	collisionMinPoints = 6
	// collisionNoiseM - смещение, которое считается шумом позиционирования
	// и всегда достижимо (как порог шума кинематического фильтра).
	collisionNoiseM = 30.0
	// defaultImpliedKmh - скорость перемещения между точками, выше которой
	// переход недостижим, если в политике она не задана.
	defaultImpliedKmh = 150.0
)

// Collision - отрезок [From, To], на котором под кодом устройства DeviceID
// идут два трека, чередуясь (DEVICE_ID_COLLISION): Points - точек на
// отрезке, Major и Minor - точек в большем и меньшем треке, Switches -
// соседних пар точек из разных треков, MedianSeparationM - медиана
// расстояния от точки до ближайшей по времени точки другого трека. Числа не
// зависят от того, точка какого трека пришла первой.
type Collision struct {
	DeviceID          string    `json:"device_id"`
	From              time.Time `json:"from"`
	To                time.Time `json:"to"`
	Points            int       `json:"points"`
	Major             int       `json:"major"`
	Minor             int       `json:"minor"`
	Switches          int       `json:"switches"`
	MedianSeparationM float64   `json:"median_separation_m"`
}

// DetectCollision ищет отрезки, на которых под одним кодом устройства
// чередуются два трека (telemetry-19). Точки obs одного устройства с
// координатой и подтверждённым временем (признак POSITION_SPIKE не
// учитывается: при чередовании кинематический фильтр помечает точки того
// трека, который пришёл вторым) делятся на две цепочки по порядку времени:
// точка продолжает цепочку, с последней точкой которой переход достижим
// (не быстрее maxKmh км/ч, 0 - 150 км/ч, или не дальше 30 м), при двух
// вариантах - ближайшую; недостижимая для обеих точка начинает вторую
// цепочку или пропускается. Окно CollisionWindowS с - общий код, если в нём
// не меньше 6 точек, меньшая цепочка занимает не меньше CollisionMinShare
// точек, соседние точки из разных цепочек составляют не меньше
// CollisionMinSwitchShare пар и медиана расстояния между цепочками больше
// CollisionMinSeparationM. Пересекающиеся окна объединяются. Выбор одного
// трека не делается: контроль трассы на отрезке получает C UNKNOWN с
// причиной DEVICE_ID_COLLISION, обе цепочки видны в карточке.
func DetectCollision(obs []domain.Observation, maxKmh float64) []Collision {
	if maxKmh <= 0 {
		maxKmh = defaultImpliedKmh
	}
	var pts []domain.Observation
	for _, o := range obs {
		if o.Pos != nil && o.TimeTrusted() {
			pts = append(pts, o)
		}
	}
	sort.SliceStable(pts, func(i, j int) bool {
		if !pts[i].EventTime.Equal(pts[j].EventTime) {
			return pts[i].EventTime.Before(pts[j].EventTime)
		}
		return pts[i].EventID < pts[j].EventID
	})
	labels := chains(pts, maxKmh)
	var idx []int
	for i, l := range labels {
		if l >= 0 {
			idx = append(idx, i)
		}
	}
	window := CollisionWindowS * time.Second
	var found []Collision
	for s := 0; s < len(idx); s++ {
		e := s
		for e+1 < len(idx) && pts[idx[e+1]].EventTime.Sub(pts[idx[s]].EventTime) <= window {
			e++
		}
		c, ok := collisionOn(pts, labels, idx[s:e+1])
		if !ok {
			continue
		}
		if n := len(found); n > 0 && !c.From.After(found[n-1].To) {
			found[n-1].To = c.To
			continue
		}
		found = append(found, c)
	}
	out := make([]Collision, 0, len(found))
	for _, f := range found {
		var span []int
		for _, i := range idx {
			if !pts[i].EventTime.Before(f.From) && !pts[i].EventTime.After(f.To) {
				span = append(span, i)
			}
		}
		c := summarize(pts, labels, span)
		c.DeviceID, c.From, c.To = pts[span[0]].DeviceID, f.From, f.To
		out = append(out, c)
	}
	return out
}

// chains делит точки pts (по времени) на две цепочки достижимых переходов:
// метка 0 или 1, -1 - точка недостижима для обеих цепочек и пропущена.
func chains(pts []domain.Observation, maxKmh float64) []int {
	labels := make([]int, len(pts))
	last := [2]int{-1, -1}
	for i := range pts {
		can := [2]bool{}
		dist := [2]float64{math.Inf(1), math.Inf(1)}
		for c := 0; c < 2; c++ {
			if last[c] < 0 {
				continue
			}
			dist[c] = flatDistanceM(*pts[last[c]].Pos, *pts[i].Pos)
			can[c] = reachable(pts[last[c]], pts[i], dist[c], maxKmh)
		}
		switch {
		case last[0] < 0:
			labels[i] = 0
		case can[0] && can[1]:
			labels[i] = 0
			if dist[1] < dist[0] {
				labels[i] = 1
			}
		case can[0]:
			labels[i] = 0
		case can[1]:
			labels[i] = 1
		case last[1] < 0:
			labels[i] = 1
		default:
			labels[i] = -1
			continue
		}
		last[labels[i]] = i
	}
	return labels
}

// reachable сообщает, достижим ли переход от точки a к точке b на
// расстояние d: смещение не больше шума или скорость не выше maxKmh.
func reachable(a, b domain.Observation, d, maxKmh float64) bool {
	if d <= collisionNoiseM {
		return true
	}
	dt := b.EventTime.Sub(a.EventTime).Seconds()
	return dt > 0 && d/dt*3.6 <= maxKmh
}

// collisionOn проверяет правило общего кода на точках window (индексы pts
// по времени) и возвращает отрезок окна.
func collisionOn(pts []domain.Observation, labels []int, window []int) (Collision, bool) {
	if len(window) < collisionMinPoints {
		return Collision{}, false
	}
	var count [2]int
	switches := 0
	for k, i := range window {
		count[labels[i]]++
		if k > 0 && labels[window[k-1]] != labels[i] {
			switches++
		}
	}
	n := float64(len(window))
	if float64(min(count[0], count[1])) < CollisionMinShare*n || float64(switches) < CollisionMinSwitchShare*(n-1) {
		return Collision{}, false
	}
	c := summarize(pts, labels, window)
	if c.MedianSeparationM <= CollisionMinSeparationM {
		return Collision{}, false
	}
	c.From, c.To = pts[window[0]].EventTime, pts[window[len(window)-1]].EventTime
	return c, true
}

// flatDistanceM - расстояние между точками в метрах в равнопромежуточной
// проекции на средней широте: для сравнения с порогом в сотни метров
// погрешность меньше 1 %, а вычисление намного быстрее формул Винсенти.
func flatDistanceM(a, b domain.LatLon) float64 {
	const mPerDeg = 111195.0
	lat := (a.Lat + b.Lat) / 2 * math.Pi / 180
	return math.Hypot((b.Lon-a.Lon)*mPerDeg*math.Cos(lat), (b.Lat-a.Lat)*mPerDeg)
}

// summarize считает число точек, размеры цепочек, переключения и медиану
// расстояния между цепочками на точках window.
func summarize(pts []domain.Observation, labels []int, window []int) Collision {
	var c Collision
	var count [2]int
	var byChain [2][]int
	for k, i := range window {
		count[labels[i]]++
		byChain[labels[i]] = append(byChain[labels[i]], i)
		if k > 0 && labels[window[k-1]] != labels[i] {
			c.Switches++
		}
	}
	c.Points = len(window)
	c.Major, c.Minor = count[0], count[1]
	if c.Minor > c.Major {
		c.Major, c.Minor = c.Minor, c.Major
	}
	if count[0] == 0 || count[1] == 0 {
		return c
	}
	var seps []float64
	for chain := 0; chain < 2; chain++ {
		other := byChain[1-chain]
		j := 0
		for _, i := range byChain[chain] {
			t := pts[i].EventTime
			for j+1 < len(other) && !pts[other[j+1]].EventTime.After(t) {
				j++
			}
			best := math.Inf(1)
			for _, k := range []int{j, j + 1} {
				if k < len(other) {
					best = math.Min(best, flatDistanceM(*pts[i].Pos, *pts[other[k]].Pos))
				}
			}
			seps = append(seps, best)
		}
	}
	sort.Float64s(seps)
	c.MedianSeparationM = math.Round(seps[len(seps)/2])
	return c
}
