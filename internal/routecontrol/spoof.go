package routecontrol

import (
	"context"
	"fmt"
	"math"
	"sort"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// Пороги обнаружения групповой подмены по умолчанию (если поля политики
// равны нулю): не меньше трёх ТС в пределах 100 м друг от друга за 60 с,
// каждое дальше 1000 м от своей трассы. Три ТС разных рейсов в одной точке
// вдали от своих трасс одновременно - типичная картина подмены координат
// (точки «у аэропорта»); 1000 м - в десять раз больше порога схода, чтобы
// обычные сходы и объезды сюда не попадали.
// spoofReason - текст причины предложенной зоны групповой подмены.
const spoofReason = "групповая подмена ГЛОНАСС/GPS: несколько ТС одновременно в одной точке вдали от своих трасс"

const (
	defaultSpoofMinDevices   = 3
	defaultSpoofRadiusM      = 100.0
	defaultSpoofWindowS      = 60
	defaultSpoofMinOffRouteM = 1000.0
)

// SpoofPoint - наблюдение ТС для обнаружения групповой подмены: само
// наблюдение, рейс, к которому оно назначено, линия трассы этого рейса и
// плановое время рейса (нулевые границы - не ограничено). Точки вне
// планового времени рейса не рассматриваются: до начала и после конца рейса
// автобус может законно стоять в парке вдали от трассы.
type SpoofPoint struct {
	Obs          domain.Observation
	TripID       string
	Line         *geo.Polyline
	PlannedStart time.Time
	PlannedEnd   time.Time
}

// maxSpoofCandidates - наибольшее число точек-кандидатов, среди которых
// ищется групповая подмена: при большем числе берутся самые поздние. Предел
// держит обнаружение в пределах долей секунды даже при подмене у всего
// парка сразу (60 ТС за два часа с шагом 10 с - 43 200 точек).
const maxSpoofCandidates = 20_000

// SpoofSuggestion - предложенная зона групповой подмены ГЛОНАСС/GPS: зона
// (Kind = group_spoof, CreatedBy = "auto"), устройства и рейсы, чьи точки
// образовали группу, идентификаторы этих точек и признак Truncated: точек
// вдали от трасс было больше maxSpoofCandidates, и рассмотрены только самые
// поздние.
type SpoofSuggestion struct {
	Zone      domain.InterferenceZone `json:"zone"`
	Devices   []string                `json:"devices"`
	TripIDs   []string                `json:"trip_ids"`
	Evidence  []string                `json:"evidence"`
	Truncated bool                    `json:"truncated,omitempty"`
}

// DetectGroupSpoof ищет групповую подмену ГЛОНАСС/GPS среди недавних
// наблюдений арендатора tenantID: не меньше SpoofMinDevices разных
// устройств сообщают точки в пределах SpoofRadiusM метров друг от друга (все
// пары) за SpoofWindowS секунд, и каждая точка дальше SpoofMinOffRouteM от
// линии своего рейса. Рассматриваются только спутниковые точки с
// координатами и подтверждённым временем внутри планового времени рейса
// (признак выброса не мешает: подменённые точки и есть выбросы); точки
// другого арендатора пропускаются. Точка устройства участвует, только если
// устройство попало в это место скачком: предыдущая точка устройства
// дальше SpoofMinOffRouteM или переход к ней быстрее VehicleMaxKmh, и с тех
// пор устройство не возвращалось к своей трассе. ТС, которое стоит в парке
// или на отстое вдали от трассы с начала данных или приехало туда своим
// ходом, подменой не считается. Пересекающиеся группы объединяются.
// Возвращает предложенные зоны в порядке времени: центр - среднее точек
// группы, радиус - наибольшее удаление точки от центра плюс SpoofRadiusM,
// интервал - от первой до последней точки группы с запасом SpoofWindowS;
// now - время создания предложения. Предложение не меняет вердикты само по
// себе: его подтверждает диспетчер, после чего зона действует как зона
// помех вида group_spoof с причиной GNSS_GROUP_SPOOF. Число кандидатов
// ограничено maxSpoofCandidates (самые поздние); расстояния внутри группы
// считаются в локальной метрической проекции, объединение групп - по
// накопленным суммам координат, поэтому время почти линейно по числу
// точек. Отмена ctx прерывает поиск с ошибкой ctx.Err().
func DetectGroupSpoof(ctx context.Context, tenantID string, points []SpoofPoint, pol domain.Policy, now time.Time) ([]SpoofSuggestion, error) {
	minDev, radius, windowS, minOff := pol.SpoofMinDevices, pol.SpoofRadiusM, pol.SpoofWindowS, pol.SpoofMinOffRouteM
	if minDev <= 0 {
		minDev = defaultSpoofMinDevices
	}
	if radius <= 0 {
		radius = defaultSpoofRadiusM
	}
	if windowS <= 0 {
		windowS = defaultSpoofWindowS
	}
	if minOff <= 0 {
		minOff = defaultSpoofMinOffRouteM
	}
	vmax := pol.VehicleMaxKmh
	if vmax <= 0 {
		vmax = domain.DefaultPolicy("", 0).VehicleMaxKmh
	}
	window := time.Duration(windowS) * time.Second
	cand, err := spoofCandidates(ctx, tenantID, points, minOff, vmax/3.6)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(cand, func(i, j int) bool {
		a, b := cand[i].Obs, cand[j].Obs
		if !a.EventTime.Equal(b.EventTime) {
			return a.EventTime.Before(b.EventTime)
		}
		if a.DeviceID != b.DeviceID {
			return a.DeviceID < b.DeviceID
		}
		return a.EventID < b.EventID
	})
	truncated := len(cand) > maxSpoofCandidates
	if truncated {
		cand = cand[len(cand)-maxSpoofCandidates:]
	}
	sc := newSpoofScan(cand)
	var active, done []*spoofCluster
	for i := range cand {
		if i%1024 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		g := sc.group(i, window, radius)
		if sc.devices(g) < minDev {
			continue
		}
		from := cand[i].Obs.EventTime
		keep := active[:0]
		for _, c := range active {
			if c.to.Add(window).Before(from) {
				done = append(done, c)
				continue
			}
			keep = append(keep, c)
		}
		active = keep
		active = sc.merge(active, g, radius, window)
	}
	done = append(done, active...)
	out := make([]SpoofSuggestion, 0, len(done))
	for _, c := range done {
		sg := suggestion(tenantID, cand, c.order, radius, window, now)
		sg.Truncated = truncated
		out = append(out, sg)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Zone.From.Before(out[j].Zone.From) })
	return out, nil
}

// spoofCandidates отбирает точки-кандидаты групповой подмены: спутниковые
// точки арендатора с координатами и подтверждённым временем, дальше minOff
// от линии своего рейса, внутри планового времени рейса, в которые
// устройство попало скачком (teleported) и с тех пор не возвращалось к
// своей трассе ближе minOff. Точки каждого устройства просматриваются по
// времени измерения.
func spoofCandidates(ctx context.Context, tenantID string, points []SpoofPoint, minOff, vmaxMps float64) ([]SpoofPoint, error) {
	byDev := map[string][]int{}
	var devs []string
	for i, p := range points {
		o := p.Obs
		if p.Line == nil || o.Pos == nil || !o.TimeTrusted() || o.HasFlag(domain.FlagCoordInvalid) || o.AlternativePosition() {
			continue
		}
		if tenantID != "" && o.TenantID != "" && o.TenantID != tenantID {
			continue
		}
		if _, ok := byDev[o.DeviceID]; !ok {
			devs = append(devs, o.DeviceID)
		}
		byDev[o.DeviceID] = append(byDev[o.DeviceID], i)
	}
	sort.Strings(devs)
	var cand []SpoofPoint
	for _, dev := range devs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		idx := byDev[dev]
		sort.SliceStable(idx, func(a, b int) bool {
			x, y := points[idx[a]].Obs, points[idx[b]].Obs
			if !x.EventTime.Equal(y.EventTime) {
				return x.EventTime.Before(y.EventTime)
			}
			return x.EventID < y.EventID
		})
		jumped := false
		prev := -1
		for _, i := range idx {
			p := points[i]
			far := p.Line.Locate(*p.Obs.Pos).DistanceM > minOff
			switch {
			case !far:
				jumped = false
			case prev >= 0 && teleported(points[prev].Obs, p.Obs, minOff, vmaxMps):
				jumped = true
			}
			if far && jumped && inPlannedTime(p) {
				cand = append(cand, p)
			}
			prev = i
		}
	}
	return cand, nil
}

// teleported сообщает, что переход устройства от точки q к точке p - скачок,
// а не движение: точки дальше minOff метров друг от друга или переход
// требует скорости выше vmaxMps (промежуток меньше секунды считается
// секундой).
func teleported(q, p domain.Observation, minOff, vmaxMps float64) bool {
	d := geo.DistanceM(*q.Pos, *p.Pos)
	dt := math.Max(p.EventTime.Sub(q.EventTime).Seconds(), 1)
	return d > minOff || d > vmaxMps*dt
}

// inPlannedTime сообщает, лежит ли точка p внутри планового времени своего
// рейса (нулевая граница не ограничивает).
func inPlannedTime(p SpoofPoint) bool {
	t := p.Obs.EventTime
	return (p.PlannedStart.IsZero() || !t.Before(p.PlannedStart)) && (p.PlannedEnd.IsZero() || !t.After(p.PlannedEnd))
}

// spoofScan - рабочие данные поиска групп: кандидаты по времени, их
// координаты в локальной метрической проекции, номер устройства каждой
// точки и буферы, переиспользуемые между точками-якорями.
type spoofScan struct {
	cand    []SpoofPoint
	x, y    []float64
	dev     []int
	ndev    int
	bestIdx []int
	bestD   []float64
	touched []int
	nears   []spoofNear
	seen    []int
	mark    int
}

// spoofNear - ближайшая к якорю точка другого устройства и расстояние до
// якоря в метрах.
type spoofNear struct {
	idx int
	d   float64
}

// spoofCluster - объединённая группа точек: точки в порядке добавления,
// множество точек, суммы координат проекции для центра и границы времени.
type spoofCluster struct {
	order    []int
	members  map[int]bool
	sx, sy   float64
	from, to time.Time
}

// newSpoofScan готовит поиск групп по кандидатам cand (по времени): проекция
// вокруг срединной точки, номера устройств и буферы.
func newSpoofScan(cand []SpoofPoint) *spoofScan {
	sc := &spoofScan{cand: cand, x: make([]float64, len(cand)), y: make([]float64, len(cand)), dev: make([]int, len(cand))}
	if len(cand) == 0 {
		return sc
	}
	proj := geo.NewLocalProjection(*cand[len(cand)/2].Obs.Pos)
	ids := map[string]int{}
	for i, p := range cand {
		sc.x[i], sc.y[i] = proj.Forward(*p.Obs.Pos)
		d, ok := ids[p.Obs.DeviceID]
		if !ok {
			d = len(ids)
			ids[p.Obs.DeviceID] = d
		}
		sc.dev[i] = d
	}
	sc.ndev = len(ids)
	sc.bestIdx = make([]int, sc.ndev)
	sc.bestD = make([]float64, sc.ndev)
	sc.seen = make([]int, sc.ndev)
	for i := range sc.bestIdx {
		sc.bestIdx[i] = -1
	}
	return sc
}

// dist возвращает расстояние между кандидатами i и j в метрах проекции.
func (sc *spoofScan) dist(i, j int) float64 {
	return math.Hypot(sc.x[i]-sc.x[j], sc.y[i]-sc.y[j])
}

// group собирает группу для точки-якоря i: по одной точке каждого другого
// устройства в окне [t_i, t_i + window], ближайшей к якорю, если она не
// дальше radius от якоря и от всех уже выбранных точек (пары, сумма
// расстояний которых до якоря не больше radius, не проверяются: по
// неравенству треугольника они ближе radius). Возвращаемый срез
// переиспользуется следующим вызовом.
func (sc *spoofScan) group(i int, window time.Duration, radius float64) []int {
	anchor := sc.cand[i].Obs
	sc.touched = sc.touched[:0]
	for j := i + 1; j < len(sc.cand); j++ {
		if sc.cand[j].Obs.EventTime.Sub(anchor.EventTime) > window {
			break
		}
		dj := sc.dev[j]
		if dj == sc.dev[i] {
			continue
		}
		d := sc.dist(i, j)
		if d > radius {
			continue
		}
		switch {
		case sc.bestIdx[dj] < 0:
			sc.touched = append(sc.touched, dj)
			sc.bestIdx[dj], sc.bestD[dj] = j, d
		case d < sc.bestD[dj]:
			sc.bestIdx[dj], sc.bestD[dj] = j, d
		}
	}
	sc.nears = sc.nears[:0]
	for _, dv := range sc.touched {
		sc.nears = append(sc.nears, spoofNear{sc.bestIdx[dv], sc.bestD[dv]})
		sc.bestIdx[dv] = -1
	}
	sort.Slice(sc.nears, func(a, b int) bool {
		if sc.nears[a].d != sc.nears[b].d {
			return sc.nears[a].d < sc.nears[b].d
		}
		return sc.nears[a].idx < sc.nears[b].idx
	})
	group := []int{i}
	dists := []float64{0}
	for _, n := range sc.nears {
		ok := true
		for k, g := range group {
			if n.d+dists[k] <= radius {
				continue
			}
			if sc.dist(g, n.idx) > radius {
				ok = false
				break
			}
		}
		if ok {
			group = append(group, n.idx)
			dists = append(dists, n.d)
		}
	}
	return group
}

// devices возвращает число разных устройств точек группы g.
func (sc *spoofScan) devices(g []int) int {
	sc.mark++
	n := 0
	for _, x := range g {
		if d := sc.dev[x]; sc.seen[d] != sc.mark {
			sc.seen[d] = sc.mark
			n++
		}
	}
	return n
}

// merge добавляет группу g к действующим группам active: объединяет её с
// первой группой, центр которой ближе radius к центру g и интервал которой
// пересекается с интервалом g с запасом window, иначе добавляет как новую.
// Центры и интервалы считаются по накопленным суммам за O(1).
func (sc *spoofScan) merge(active []*spoofCluster, g []int, radius float64, window time.Duration) []*spoofCluster {
	var gx, gy float64
	from, to := sc.cand[g[0]].Obs.EventTime, sc.cand[g[0]].Obs.EventTime
	for _, x := range g {
		gx, gy = gx+sc.x[x], gy+sc.y[x]
		t := sc.cand[x].Obs.EventTime
		if t.Before(from) {
			from = t
		}
		if t.After(to) {
			to = t
		}
	}
	n := float64(len(g))
	gx, gy = gx/n, gy/n
	for _, c := range active {
		m := float64(len(c.order))
		if math.Hypot(gx-c.sx/m, gy-c.sy/m) > radius || from.After(c.to.Add(window)) || c.from.After(to.Add(window)) {
			continue
		}
		for _, x := range g {
			if !c.members[x] {
				c.members[x] = true
				c.order = append(c.order, x)
				c.sx, c.sy = c.sx+sc.x[x], c.sy+sc.y[x]
			}
		}
		if from.Before(c.from) {
			c.from = from
		}
		if to.After(c.to) {
			c.to = to
		}
		return active
	}
	c := &spoofCluster{members: map[int]bool{}, from: from, to: to}
	for _, x := range g {
		if !c.members[x] {
			c.members[x] = true
			c.order = append(c.order, x)
			c.sx, c.sy = c.sx+sc.x[x], c.sy+sc.y[x]
		}
	}
	return append(active, c)
}

// suggestion строит предложенную зону по точкам группы g.
func suggestion(tenantID string, cand []SpoofPoint, g []int, radius float64, window time.Duration, now time.Time) SpoofSuggestion {
	c := centroid(cand, g)
	from, to := span(cand, g)
	maxD := 0.0
	devices, trips := map[string]bool{}, map[string]bool{}
	var evidence []string
	for _, x := range g {
		p := cand[x]
		maxD = math.Max(maxD, geo.DistanceM(c, *p.Obs.Pos))
		devices[p.Obs.DeviceID] = true
		if p.TripID != "" {
			trips[p.TripID] = true
		}
		evidence = append(evidence, p.Obs.EventID)
	}
	sort.Strings(evidence)
	zoneFrom := from.Add(-window)
	return SpoofSuggestion{
		Zone: domain.InterferenceZone{
			ID:        fmt.Sprintf("spoof/%s/%.5f,%.5f", idStamp(zoneFrom), c.Lat, c.Lon),
			TenantID:  tenantID,
			Center:    c,
			Kind:      domain.ZoneKindGroupSpoof,
			RadiusM:   maxD + radius,
			From:      zoneFrom,
			To:        to.Add(window),
			Reason:    spoofReason,
			CreatedBy: domain.ZoneCreatedByAuto,
			CreatedAt: now,
		},
		Devices:  sortedKeys(devices),
		TripIDs:  sortedKeys(trips),
		Evidence: evidence,
	}
}

// centroid возвращает среднюю координату точек группы (группа занимает
// сотни метров, поэтому среднее градусов достаточно).
func centroid(cand []SpoofPoint, g []int) domain.LatLon {
	var lat, lon float64
	for _, x := range g {
		lat += cand[x].Obs.Pos.Lat
		lon += cand[x].Obs.Pos.Lon
	}
	n := float64(len(g))
	return domain.LatLon{Lat: lat / n, Lon: lon / n}
}

// span возвращает первый и последний момент точек группы.
func span(cand []SpoofPoint, g []int) (time.Time, time.Time) {
	from, to := cand[g[0]].Obs.EventTime, cand[g[0]].Obs.EventTime
	for _, x := range g[1:] {
		t := cand[x].Obs.EventTime
		if t.Before(from) {
			from = t
		}
		if t.After(to) {
			to = t
		}
	}
	return from, to
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
