package routecontrol

import (
	"math"
	"sort"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// Настройки привязки с учётом прогресса по умолчанию (используются, если
// соответствующее поле политики равно нулю).
const (
	defaultVehicleMaxKmh  = 100.0
	defaultBacktrackM     = 150.0
	defaultSkipToleranceM = 500.0
)

// Внутренние параметры отслеживания прогресса: число одновременно
// проверяемых гипотез о ветви трассы, расстояние вдоль трассы, ближе
// которого гипотезы и кандидаты объединяются, штраф за секунду вне трассы
// (в метрах необъяснённого пропуска), запас длины на кривизну дороги между
// редкими точками и наименьшее время, приписываемое точке.
const (
	beamWidth      = 4
	mergeAlongM    = 50.0
	offCostPerS    = 100.0
	chordSlackM    = 50.0
	minAttributedS = 1.0
)

// trackParams - параметры отслеживания прогресса одного рейса: порог,
// допустимый откат, допуск пропуска, наибольшая скорость, длина линии,
// радиус конечной, предел разрыва наблюдений (ObservationGapS), плановое
// начало рейса (нулевое - не задано), положение конца рейса вдоль линии
// endM и признак явного конца explicit (EndAlongM задан; значение больше
// длины линии ограничивается длиной).
type trackParams struct {
	thr      float64
	backM    float64
	skipM    float64
	vmaxMps  float64
	length   float64
	terminal float64
	gapS     float64
	planned  time.Time
	endM     float64
	explicit bool
}

func newTrackParams(pol domain.Policy, length float64, planned time.Time, endAlongM float64) trackParams {
	p := trackParams{
		thr:      pol.TraceThresholdM,
		backM:    pol.TraceBacktrackM,
		skipM:    pol.TraceSkipToleranceM,
		vmaxMps:  pol.VehicleMaxKmh / 3.6,
		length:   length,
		terminal: terminalRadiusM,
		gapS:     float64(pol.ObservationGapS),
		planned:  planned,
		endM:     length,
	}
	if endAlongM > 0 {
		p.endM, p.explicit = math.Min(endAlongM, length), true
	}
	if p.backM <= 0 {
		p.backM = defaultBacktrackM
	}
	if p.skipM <= 0 {
		p.skipM = defaultSkipToleranceM
	}
	if p.vmaxMps <= 0 {
		p.vmaxMps = defaultVehicleMaxKmh / 3.6
	}
	return p
}

// trackNode - привязка одной точки в цепочке гипотезы: признак точки на
// трассе и признак начатого к этой точке контроля прогресса.
type trackNode struct {
	prev    *trackNode
	loc     geo.Location
	on      bool
	started bool
}

// hypothesis - гипотеза о прохождении трассы. До начала контроля прогресса
// (started = false) точки проверяются по всей линии; после - прогресс s
// (наибольшая привязка точек на трассе) и начальная привязка s0 в зоне
// отправления, последняя точка на трассе (lastOn), последняя точка, у
// которой в окне прогресса была ветвь линии не дальше порога, даже если
// гипотеза признала её выбросом (lastNear), накопленная цена объяснения
// наблюдений и момент прибытия на конечную. seenHalf - до начала контроля
// была точка на трассе дальше половины линии.
type hypothesis struct {
	started  bool
	seenHalf bool
	s0       float64
	s        float64
	lastOn   int
	lastNear int
	cost     float64
	arrived  int
	node     *trackNode
}

// tracking - результат отслеживания прогресса: привязка каждой точки
// (расстояние до участка трассы, допустимого по прогрессу, и положение вдоль
// трассы), признак точки на трассе, признак начатого к точке контроля
// прогресса (до него привязка - ко всей линии), индекс точки прибытия (-1 -
// прибытия не было), признак начала контроля прогресса и наибольший
// подтверждённый прогресс.
type tracking struct {
	locs      []geo.Location
	on        []bool
	ctl       []bool
	arrival   int
	started   bool
	progressM float64
}

// trackProgress привязывает точки pts к линии с учётом прогресса. glob -
// привязка каждой точки ко всей линии.
//
// Контроль прогресса начинается с первой точки на трассе в зоне отправления:
// первые TraceSkipToleranceM метров линии, а после планового начала рейса
// зона растёт на VehicleMax x время от планового начала, так что рейс с
// ненаблюдённым отправлением (пропажа связи на конечной, холодный старт)
// начинает контроль по первой точке на трассе. До этого точки проверяются
// по всей линии: так не считаются сходом манёвры у начальной конечной и
// хвост опоздавшего предыдущего рейса, который до планового начала едет к
// начальной конечной навстречу направлению линии.
//
// После отправления точка на трассе, если в окне [прогресс - откат,
// прогресс + допуск пропуска + путь] есть ветвь линии не дальше порога
// (пока прогресс не ушёл от начальной привязки дальше допуска пропуска,
// нижняя граница окна - ноль). Путь - хорда от последней точки на трассе
// плюс запас chordSlackM, если с неё прошло не больше ObservationGapS
// (прогресс вдоль линии между наблюдёнными точками не может превышать
// перемещение по прямой больше чем на допуск пропуска), и VehicleMax x
// время от неё через разрыв наблюдений. Иначе расстояние точки -
// расстояние до этого окна, так что проезд вдоль другого, ещё не
// пройденного или уже пройденного участка линии и пропуск участка длиннее
// допуска - сход. Неоднозначные ветви (петли, встречные проходы по одной
// улице) проверяются несколькими гипотезами одновременно, любая точка
// может быть признана выбросом, не двигающим прогресс; выбирается гипотеза
// с наименьшим временем вне трассы и наименьшим необъяснённым пропуском
// длины. Прибытие - первая точка на трассе после прохождения половины
// линии, у которой прогресс или привязка ко всей линии лежит в пределах
// terminalRadiusM от конца, либо прибытие во время разрыва наблюдений (см.
// arrivedInGap). При явном конце рейса (EndAlongM) «конец» - это положение
// endM, «половина» - половина endM, а привязка ко всей линии засчитывается,
// только если лежит в пределах terminalRadiusM от endM и внутри окна
// прогресса: проезд мимо более раннего участка рядом с концом петли не
// прибытие.
func trackProgress(line *geo.Polyline, pts []domain.Observation, glob []geo.Location, p trackParams) tracking {
	beam := []*hypothesis{{lastOn: -1, arrived: -1}}
	var best *hypothesis
	for i := range pts {
		attributed := minAttributedS
		if i > 0 {
			attributed = math.Max(attributed, pts[i].EventTime.Sub(pts[i-1].EventTime).Seconds())
		}
		var next []*hypothesis
		for _, h := range beam {
			next = append(next, h.extend(line, pts, glob, i, attributed, p)...)
		}
		beam = beam[:0]
		for _, h := range next {
			if h.arrived >= 0 {
				if better(h, best) {
					best = h
				}
				continue
			}
			beam = append(beam, h)
		}
		beam = prune(beam)
		if len(beam) == 0 || (best != nil && !better(beam[0], best)) {
			break
		}
	}
	for _, h := range beam {
		if better(h, best) {
			best = h
		}
	}
	return best.result()
}

// extend продолжает гипотезу точкой i. До отправления: начало контроля
// прогресса в каждой ветви зоны отправления либо проверка по всей линии.
// После отправления: по одной гипотезе на каждую ветвь линии в окне
// прогресса и одна гипотеза, в которой точка не используется для прогресса
// (выброс или точка вне трассы) с ценой времени вне трассы; так одиночная
// ошибочная точка рядом с трассой впереди не переносит прогресс вперёд.
func (h *hypothesis) extend(line *geo.Polyline, pts []domain.Observation, glob []geo.Location, i int, attributed float64, p trackParams) []*hypothesis {
	pt := *pts[i].Pos
	g := glob[i]
	if !h.started {
		zoneM := p.departureZone(pts[i].EventTime)
		zone, _ := line.Candidates(pt, 0, zoneM, p.thr+distEpsM, mergeAlongM)
		if zone = withoutEndZone(zone, p); len(zone) > 0 {
			out := make([]*hypothesis, 0, len(zone))
			for _, c := range zone {
				n := &hypothesis{started: true, s0: c.AlongM, s: c.AlongM, lastOn: i, lastNear: i, cost: h.cost, arrived: -1, node: &trackNode{prev: h.node, loc: c, on: true, started: true}}
				n.checkArrival(g, i, zoneM, p)
				out = append(out, n)
			}
			return out
		}
		on := g.DistanceM <= p.thr+distEpsM
		n := &hypothesis{seenHalf: h.seenHalf || (on && g.AlongM >= p.endM/2), lastOn: -1, cost: h.cost, arrived: -1, node: &trackNode{prev: h.node, loc: g, on: on}}
		if !on {
			n.cost += offCostPerS * attributed
		}
		if on && n.seenHalf && p.nearEnd(g.AlongM) {
			n.arrived = i
		}
		return []*hypothesis{n}
	}
	chord := geo.DistanceM(*pts[h.lastOn].Pos, pt)
	lo, hi := h.window(pts, i, chord, p)
	cands, loc := line.Candidates(pt, lo, hi, p.thr+distEpsM, mergeAlongM)
	if math.IsInf(loc.DistanceM, 1) {
		loc = g
	}
	near := h.lastNear
	if len(cands) > 0 {
		near = i
	}
	out := []*hypothesis{h.off(loc, attributed, near)}
	if a := h.arrivedInGap(pts, g, i, p); a != nil {
		out = append(out, a)
	}
	if afterGap(pts, i, p) {
		cands = append(cands, h.beyondWindow(line, pt, hi, p)...)
	}
	for _, c := range cands {
		skipped := math.Max(0, c.AlongM-h.s-chord-chordSlackM)
		n := &hypothesis{started: true, s0: h.s0, s: math.Max(h.s, c.AlongM), lastOn: i, lastNear: i, cost: h.cost + skipped, arrived: -1, node: &trackNode{prev: h.node, loc: c, on: true, started: true}}
		n.checkArrival(g, i, hi, p)
		out = append(out, n)
	}
	return out
}

// afterGap сообщает, что точке i предшествует разрыв наблюдений: шаг от
// предыдущей точки длиннее ObservationGapS.
func afterGap(pts []domain.Observation, i int, p trackParams) bool {
	return i > 0 && p.gapS > 0 && pts[i].EventTime.Sub(pts[i-1].EventTime).Seconds() > p.gapS
}

// beyondWindow возвращает ветви линии не дальше порога от точки pt впереди
// окна прогресса (дальше его верхней границы hi): после разрыва наблюдений
// автобус мог оказаться дальше, чем позволяет VehicleMax x время, только
// срезав участок трассы. Такая привязка дорога (цена - необъяснённый
// пропуск длины) и выигрывает, только если следующие точки продолжают её;
// переход через разрыв затем оценивает DetectTrace (sectionParams.classify):
// пропуск участка SECTION_SKIPPED или ненаблюдённый участок.
func (h *hypothesis) beyondWindow(line *geo.Polyline, pt domain.LatLon, hi float64, p trackParams) []geo.Location {
	if hi >= p.length {
		return nil
	}
	far, _ := line.Candidates(pt, hi, p.length, p.thr+distEpsM, mergeAlongM)
	var out []geo.Location
	for _, c := range far {
		if c.AlongM > hi+mergeAlongM {
			out = append(out, c)
		}
	}
	return out
}

// window возвращает допустимый по прогрессу участок линии для точки i;
// chord - расстояние по прямой от последней точки на трассе. Пока прогресс
// не ушёл дальше начальной привязки на допуск пропуска, нижняя граница
// окна - ноль: автобус ещё у начальной конечной. Верхняя граница - прогресс
// плюс допуск пропуска плюс хорда с запасом chordSlackM, если от последней
// точки рядом с окном прогресса (lastNear) прошло не больше
// ObservationGapS, иначе плюс VehicleMax x время от этой же точки: широкое
// окно открывают только разрыв наблюдений или долгий сход, а не признание
// точек на трассе выбросами (гипотеза, отбросившая точки у входа в петлю,
// не получает лишнего времени на её срез, route-03).
func (h *hypothesis) window(pts []domain.Observation, i int, chord float64, p trackParams) (float64, float64) {
	lo := h.s - p.backM
	if h.s <= h.s0+p.skipM {
		lo = 0
	}
	since := pts[i].EventTime.Sub(pts[h.lastNear].EventTime).Seconds()
	if p.gapS > 0 && since <= p.gapS {
		return lo, h.s + p.skipM + chord + chordSlackM
	}
	return lo, h.s + p.skipM + p.vmaxMps*math.Max(0, since)
}

// departureZone возвращает длину зоны отправления от начала линии для
// точки со временем at: допуск пропуска, а после планового начала рейса
// ещё VehicleMax x время от планового начала.
func (p trackParams) departureZone(at time.Time) float64 {
	zone := p.skipM
	if !p.planned.IsZero() {
		if late := at.Sub(p.planned).Seconds(); late > 0 {
			zone += p.vmaxMps * late
		}
	}
	return zone
}

// arrivedInGap возвращает гипотезу прибытия на конечную во время разрыва
// наблюдений перед точкой i (nil - прибытие невозможно): шаг до точки i
// длиннее ObservationGapS, прогресс прошёл половину линии, остаток линии
// достижим за время разрыва (допуск пропуска + VehicleMax x разрыв), а
// точка после разрыва лежит на линии (привязка g ко всей линии не дальше
// порога), то есть автобус уже едет вдоль трассы назад: стоянка,
// возвращение по той же улице, отъезд в парк. Рейс тогда заканчивается на
// последней точке перед разрывом, интервал разрыва остаётся неизвестным;
// цена гипотезы - непройденный остаток линии, поэтому она выигрывает, только
// если продолжение после разрыва не укладывается в окно прогресса. Точка
// после разрыва вдали от линии гипотезы не даёт: сход после разрыва у
// конца линии не скрывается.
func (h *hypothesis) arrivedInGap(pts []domain.Observation, g geo.Location, i int, p trackParams) *hypothesis {
	if i == 0 || p.gapS <= 0 || h.s < p.endM/2 || g.DistanceM > p.thr+distEpsM {
		return nil
	}
	gap := pts[i].EventTime.Sub(pts[i-1].EventTime).Seconds()
	rest := math.Max(0, p.endM-h.s)
	if gap <= p.gapS || rest > p.skipM+p.vmaxMps*gap {
		return nil
	}
	return &hypothesis{started: true, s0: h.s0, s: h.s, lastOn: h.lastOn, lastNear: h.lastNear, cost: h.cost + rest, arrived: i - 1, node: h.node}
}

// off возвращает продолжение начатой гипотезы точкой, не использованной для
// прогресса; near - новое значение lastNear.
func (h *hypothesis) off(loc geo.Location, attributed float64, near int) *hypothesis {
	return &hypothesis{started: true, s0: h.s0, s: h.s, lastOn: h.lastOn, lastNear: near, cost: h.cost + offCostPerS*attributed, arrived: -1, node: &trackNode{prev: h.node, loc: loc, on: false, started: true}}
}

// checkArrival отмечает прибытие на конечную точку рейса; hi - верхняя
// граница окна прогресса точки i (для явного конца рейса привязка ко всей
// линии засчитывается только внутри окна).
func (h *hypothesis) checkArrival(g geo.Location, i int, hi float64, p trackParams) {
	if h.s < p.endM/2 {
		return
	}
	whole := g.DistanceM <= p.thr+distEpsM && p.nearEnd(g.AlongM) && (!p.explicit || g.AlongM <= hi)
	if h.s >= p.endM-p.terminal || whole {
		h.arrived = i
	}
}

// nearEnd сообщает, что положение alongM вдоль линии лежит в зоне конца
// рейса: не ближе terminalRadiusM до конца, а при явном конце - ещё и не
// дальше terminalRadiusM за ним.
func (p trackParams) nearEnd(alongM float64) bool {
	if alongM < p.endM-p.terminal {
		return false
	}
	return !p.explicit || alongM <= p.endM+p.terminal
}

// withoutEndZone исключает начало контроля в зоне конечной точки, если есть
// другие ветви: рейс не может начинаться с прибытия.
func withoutEndZone(cands []geo.Location, p trackParams) []geo.Location {
	var keep []geo.Location
	for _, c := range cands {
		if !p.nearEnd(c.AlongM) {
			keep = append(keep, c)
		}
	}
	if len(keep) == 0 {
		return cands
	}
	return keep
}

// better сообщает, предпочтительнее ли гипотеза a гипотезы b: меньшая цена,
// затем прибытие, затем меньший прогресс.
func better(a, b *hypothesis) bool {
	if b == nil {
		return true
	}
	if a.cost != b.cost {
		return a.cost < b.cost
	}
	if (a.arrived >= 0) != (b.arrived >= 0) {
		return a.arrived >= 0
	}
	return a.s < b.s
}

// prune оставляет не больше beamWidth гипотез, объединяя гипотезы с близким
// прогрессом и одинаковым состоянием в лучшую из них.
func prune(beam []*hypothesis) []*hypothesis {
	sort.SliceStable(beam, func(i, j int) bool { return better(beam[i], beam[j]) })
	var out []*hypothesis
	for _, h := range beam {
		dup := false
		for _, k := range out {
			if k.started == h.started && k.lastOn == h.lastOn && math.Abs(k.s-h.s) < mergeAlongM {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		out = append(out, h)
		if len(out) == beamWidth {
			break
		}
	}
	return out
}

// result восстанавливает привязку точек по цепочке гипотезы: для гипотезы с
// прибытием цепочка заканчивается точкой прибытия.
func (h *hypothesis) result() tracking {
	t := tracking{arrival: h.arrived, started: h.started}
	if h.started {
		t.progressM = h.s
	}
	count := 0
	for x := h.node; x != nil; x = x.prev {
		count++
	}
	t.locs = make([]geo.Location, count)
	t.on = make([]bool, count)
	t.ctl = make([]bool, count)
	k := count - 1
	for x := h.node; x != nil; x = x.prev {
		t.locs[k], t.on[k], t.ctl[k] = x.loc, x.on, x.started
		k--
	}
	return t
}
