package telemetry

import (
	"math"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// Пороги признаков качества волны 5 по потоку одного устройства.
//
// Заморозка позиции (telemetry-09): не меньше frozenMinPoints спутниковых
// точек подряд с побитно одинаковыми координатами за не меньше frozenMinS
// секунд при признаке движения - скорость выше frozenMovingMps (3 км/ч)
// после первой точки серии или выход из серии быстрее предела скорости.
//
// Повтор буфера (telemetry-15): не меньше replayMinPoints точек подряд
// совпадают в том же порядке с точностью replayMatchM метров с идущими
// подряд точками истории, записанными не меньше чем на replayMinLagS секунд
// раньше, и исходный участок - движение: соседние исходные точки
// различаются больше чем на replayMatchM и средняя скорость участка выше
// replayMovingMps (10 км/ч). replayCellM - размер ячейки поиска совпадений.
const (
	frozenMinPoints = 3
	frozenMinS      = 60.0
	frozenMovingMps = 3 / 3.6
	replayMinPoints = 3
	replayMatchM    = 2.0
	replayMinLagS   = 60.0
	replayMovingMps = 10 / 3.6
	replayCellM     = 4.0
)

// positionEvidence сообщает, что координата точки была бы доказательством
// положения без признака own: проверка, которая ставит own, видит свои же
// прежние пометки и потому повторяема, а точки, исключённые по другим
// причинам (выброс, телепорт, другие признаки волны 5), не рассматривает.
func positionEvidence(o domain.Observation, own domain.QualityFlag) bool {
	if !o.HasFlag(own) {
		return o.UsableForGeometry()
	}
	o.Flags = withoutFlag(o.Flags, own)
	return o.UsableForGeometry()
}

// FlagFrozen помечает замороженные позиции одного устройства (telemetry-09):
// obs упорядочены SortByEventTime. Серия - спутниковые точки подряд (среди
// точек, координата которых доказательство положения) с побитно одинаковыми
// координатами; серия из не меньше 3 точек за не меньше 60 с заморожена,
// если после её первой точки есть валидная скорость выше 3 км/ч или переход
// от последней точки серии к следующей точке быстрее maxKmh при смещении
// больше шума (автобус ехал, а приёмник повторял старую позицию). Все точки
// такой серии, кроме первой, получают FROZEN_POSITION: координата не
// доказательство ни схода, ни посещения, ни стоянки, а интервал серии
// оценивается как разрыв наблюдений. Стоящий автобус с нулевой скоростью и
// без скачка на выходе не помечается. Точки счисления пути и Wi-Fi не
// проверяются: у Wi-Fi одинаковые координаты при движении - норма.
// Повторный вызов на помеченных точках даёт тот же результат. Возвращает
// число помеченных точек.
func FlagFrozen(obs []domain.Observation, maxKmh float64) int {
	maxMps := maxKmh / 3.6
	var idx []int
	for i, o := range obs {
		if positionEvidence(o, domain.FlagFrozenPosition) && !o.AlternativePosition() {
			idx = append(idx, i)
		}
	}
	flagged := 0
	for s := 0; s < len(idx); {
		e := s
		for e+1 < len(idx) && samePosition(obs[idx[e+1]], obs[idx[s]]) {
			e++
		}
		first, last := obs[idx[s]], obs[idx[e]]
		if e-s+1 >= frozenMinPoints && last.EventTime.Sub(first.EventTime).Seconds() >= frozenMinS && frozenMoving(obs, idx, s, e, maxMps) {
			for k := s + 1; k <= e; k++ {
				if !obs[idx[k]].HasFlag(domain.FlagFrozenPosition) {
					obs[idx[k]].AddFlag(domain.FlagFrozenPosition)
					flagged++
				}
			}
		}
		s = e + 1
	}
	return flagged
}

// samePosition сообщает, что координаты точек побитно совпадают.
func samePosition(a, b domain.Observation) bool {
	return a.Pos.Lat == b.Pos.Lat && a.Pos.Lon == b.Pos.Lon
}

// frozenMoving сообщает, что во время серии idx[s..e] ТС двигалось:
// валидная скорость выше frozenMovingMps после первой точки или выход из
// серии к следующей точке быстрее maxMps.
func frozenMoving(obs []domain.Observation, idx []int, s, e int, maxMps float64) bool {
	for k := s + 1; k <= e; k++ {
		o := obs[idx[k]]
		if o.SpeedMps != nil && !o.HasFlag(domain.FlagSpeedInvalid) && *o.SpeedMps > frozenMovingMps {
			return true
		}
	}
	if e+1 >= len(idx) {
		return false
	}
	last, next := obs[idx[e]], obs[idx[e+1]]
	d := geo.DistanceM(*last.Pos, *next.Pos)
	dt := next.EventTime.Sub(last.EventTime).Seconds()
	return d > noiseFloorM && (dt <= 0 || d/dt > maxMps)
}

// FlagReplay помечает повтор буфера одного устройства (telemetry-15): obs
// упорядочены SortByEventTime. Точки, которые в том же порядке совпадают с
// точностью до 2 м не меньше чем с тремя идущими подряд точками истории,
// записанными на 60 с и больше раньше, при движении на исходном участке
// (соседние исходные точки различаются больше чем на 2 м, средняя скорость
// выше 10 км/ч), получают BUFFER_REPLAY: это ранее отправленные координаты
// с новыми метками времени, а не движение назад по трассе. Исходные точки не
// меняются. Стоящий автобус и повторный проезд той же улицы (точки другого
// момента не совпадают до 2 м три раза подряд) не помечаются. Повторный
// вызов даёт тот же результат. Возвращает число помеченных точек.
func FlagReplay(obs []domain.Observation) int {
	var idx []int
	for i, o := range obs {
		if positionEvidence(o, domain.FlagBufferReplay) {
			idx = append(idx, i)
		}
	}
	if len(idx) < 2*replayMinPoints {
		return 0
	}
	sc := newReplayScan(obs, idx)
	flagged := 0
	for a := 0; a < len(idx); a++ {
		n := sc.match(a)
		for k := a; k < a+n; k++ {
			if !obs[idx[k]].HasFlag(domain.FlagBufferReplay) {
				obs[idx[k]].AddFlag(domain.FlagBufferReplay)
				flagged++
			}
		}
		for k := a; k < a+max(n, 1); k++ {
			sc.insert(k)
		}
		if n > 0 {
			a += n - 1
		}
	}
	return flagged
}

// replayCell - ячейка сетки поиска совпадающих точек.
type replayCell struct{ x, y int64 }

// replayScan - точки потока устройства в локальной метрической проекции
// (метры) с временем в секундах от первой точки и сетка уже просмотренных
// точек для поиска совпадений.
type replayScan struct {
	xs, ys, ts []float64
	grid       map[replayCell][]int
}

func newReplayScan(obs []domain.Observation, idx []int) *replayScan {
	sc := &replayScan{xs: make([]float64, len(idx)), ys: make([]float64, len(idx)), ts: make([]float64, len(idx)), grid: map[replayCell][]int{}}
	proj := geo.NewLocalProjection(*obs[idx[0]].Pos)
	t0 := obs[idx[0]].EventTime
	for k, i := range idx {
		sc.xs[k], sc.ys[k] = proj.Forward(*obs[i].Pos)
		sc.ts[k] = obs[i].EventTime.Sub(t0).Seconds()
	}
	return sc
}

func (sc *replayScan) cell(k int) replayCell {
	return replayCell{int64(math.Floor(sc.xs[k] / replayCellM)), int64(math.Floor(sc.ys[k] / replayCellM))}
}

func (sc *replayScan) insert(k int) {
	c := sc.cell(k)
	sc.grid[c] = append(sc.grid[c], k)
}

func (sc *replayScan) near(a, b int) bool {
	return math.Hypot(sc.xs[a]-sc.xs[b], sc.ys[a]-sc.ys[b]) <= replayMatchM
}

// match возвращает длину повтора, начинающегося с точки a (0 - повтора
// нет): наибольшее совпадение с просмотренными ранее точками, если оно не
// короче replayMinPoints и исходный участок - движение.
func (sc *replayScan) match(a int) int {
	c := sc.cell(a)
	best := 0
	for dx := int64(-1); dx <= 1; dx++ {
		for dy := int64(-1); dy <= 1; dy++ {
			for _, j := range sc.grid[replayCell{c.x + dx, c.y + dy}] {
				if sc.ts[a]-sc.ts[j] < replayMinLagS || !sc.near(a, j) {
					continue
				}
				if n := sc.length(a, j); n >= replayMinPoints && n > best && sc.moving(j, n) {
					best = n
				}
			}
		}
	}
	return best
}

// length возвращает длину совпадения точек a, a+1, ... с исходными точками
// j, j+1, ...: каждая пара ближе replayMatchM, исходная точка раньше
// повторной не меньше чем на replayMinLagS и раньше начала повтора a,
// соседние исходные точки различаются больше чем на replayMatchM.
func (sc *replayScan) length(a, j int) int {
	n := 0
	for a+n < len(sc.xs) && j+n < a {
		p, q := a+n, j+n
		if !sc.near(p, q) || sc.ts[p]-sc.ts[q] < replayMinLagS || (n > 0 && sc.near(q, q-1)) {
			break
		}
		n++
	}
	return n
}

// moving сообщает, что исходный участок j..j+n-1 - движение: средняя
// скорость по хордам выше replayMovingMps.
func (sc *replayScan) moving(j, n int) bool {
	dt := sc.ts[j+n-1] - sc.ts[j]
	if dt <= 0 {
		return false
	}
	path := 0.0
	for k := j; k < j+n-1; k++ {
		path += math.Hypot(sc.xs[k+1]-sc.xs[k], sc.ys[k+1]-sc.ys[k])
	}
	return path/dt > replayMovingMps
}

// Пороги проверки порядка осей и формата координат (telemetry-16):
// проверка по не меньше axisMinSamples точкам (не больше axisMaxSamples,
// равномерно по времени); оси переставлены, если медиана расстояния точек до
// линий плана больше axisFarM, а с переставленными широтой и долготой - меньше
// axisNearM; координаты похожи на запись ddmm.mmmm, если медиана больше
// ddmmFarM, а при чтении дробной части как минут - меньше ddmmNearM.
const (
	axisMinSamples = 5
	axisMaxSamples = 64
	axisFarM       = 5000.0
	axisNearM      = 200.0
	ddmmFarM       = 300.0
	ddmmNearM      = 50.0
)

// AxisFinding - результат проверки порядка осей и формата координат точек
// одного источника и устройства: Flag - AXIS_SWAPPED, COORD_FORMAT_SUSPECT
// или пусто (координаты в порядке), Samples - число проверенных точек,
// MedianM, SwappedM и DDMMM - медиана расстояния до ближайшей линии плана в
// метрах для координат как есть, с переставленными широтой и долготой и при
// чтении дробной части градусов как минут (ddmm.mmmm); бесконечность -
// толкование невозможно.
type AxisFinding struct {
	Flag     domain.QualityFlag `json:"flag,omitempty"`
	Samples  int                `json:"samples"`
	MedianM  float64            `json:"median_m"`
	SwappedM float64            `json:"swapped_m"`
	DDMMM    float64            `json:"ddmm_m"`
}

// CheckAxes проверяет порядок осей и формат координат точек obs одного
// источника и устройства по линиям плана lines (telemetry-16): медиана
// расстояния точек до ближайшей линии больше 5 км, а с переставленными
// широтой и долготой меньше 200 м - AXIS_SWAPPED; медиана больше 300 м, а
// при чтении дробной части градусов как минут меньше 50 м -
// COORD_FORMAT_SUSPECT. Меньше 5 точек с координатами или нет линий -
// заключения нет. Координаты не исправляются: инженер правит настройку
// источника и запускает пересчёт (ApplyAxisFinding помечает точки до этого).
func CheckAxes(obs []domain.Observation, lines []*geo.Polyline) AxisFinding {
	var idx []int
	for i, o := range obs {
		if o.Pos != nil && o.TimeTrusted() && !o.HasFlag(domain.FlagCoordInvalid) {
			idx = append(idx, i)
		}
	}
	f := AxisFinding{Samples: len(idx)}
	if len(lines) == 0 || len(idx) < axisMinSamples {
		return f
	}
	if len(idx) > axisMaxSamples {
		step := float64(len(idx)) / axisMaxSamples
		sample := make([]int, axisMaxSamples)
		for k := range sample {
			sample[k] = idx[int(float64(k)*step)]
		}
		idx = sample
		f.Samples = len(idx)
	}
	asIs, swapped, ddmm := make([]float64, len(idx)), make([]float64, len(idx)), make([]float64, len(idx))
	for k, i := range idx {
		p := *obs[i].Pos
		asIs[k] = nearestLineM(lines, p, true)
		swapped[k] = nearestLineM(lines, domain.LatLon{Lat: p.Lon, Lon: p.Lat}, p.Lon >= -90 && p.Lon <= 90)
		lat, okLat := minutesAsFraction(p.Lat)
		lon, okLon := minutesAsFraction(p.Lon)
		ddmm[k] = nearestLineM(lines, domain.LatLon{Lat: lat, Lon: lon}, okLat && okLon)
	}
	f.MedianM, f.SwappedM, f.DDMMM = median(asIs), median(swapped), median(ddmm)
	switch {
	case f.MedianM > axisFarM && f.SwappedM < axisNearM:
		f.Flag = domain.FlagAxisSwapped
	case f.MedianM > ddmmFarM && f.DDMMM < ddmmNearM:
		f.Flag = domain.FlagCoordFormatSuspect
	}
	return f
}

// nearestLineM возвращает расстояние в метрах от точки p до ближайшей из
// линий; +Inf, если толкование координаты невозможно (ok = false).
func nearestLineM(lines []*geo.Polyline, p domain.LatLon, ok bool) float64 {
	best := math.Inf(1)
	if !ok {
		return best
	}
	for _, l := range lines {
		if l != nil {
			best = math.Min(best, l.Locate(p).DistanceM)
		}
	}
	return best
}

// minutesAsFraction читает дробную часть градусов v как минуты
// (61.0030 - 61°00,30') и возвращает градусы; false - дробная часть не может
// быть минутами (60 и больше).
func minutesAsFraction(v float64) (float64, bool) {
	a := math.Abs(v)
	deg := math.Floor(a)
	minutes := (a - deg) * 100
	if minutes >= 60 {
		return 0, false
	}
	return math.Copysign(deg+minutes/60, v), true
}

// ApplyAxisFinding ставит признак заключения f (AXIS_SWAPPED или
// COORD_FORMAT_SUSPECT) всем точкам obs с координатами и возвращает число
// помеченных точек; без заключения ничего не меняет.
func ApplyAxisFinding(obs []domain.Observation, f AxisFinding) int {
	if f.Flag == "" {
		return 0
	}
	n := 0
	for i := range obs {
		if obs[i].Pos != nil && !obs[i].HasFlag(f.Flag) {
			obs[i].AddFlag(f.Flag)
			n++
		}
	}
	return n
}

// Пороги проверки единиц скорости (telemetry-21): не меньше speedMinPairs
// пар соседних точек с шагом не больше speedMaxStepS секунд и средней
// скоростью по хорде не ниже speedMinMps; единицы подозрительны, если
// медиана отношения присланной скорости к скорости по хорде отличается от
// одного из множителей speedFactors (м/с, узлы и мили в час, прочитанные как
// км/ч, и обратный случай) не больше чем на speedFactorTol.
const (
	speedMinPairs  = 20
	speedMaxStepS  = 60.0
	speedMinMps    = 3.0
	speedFactorTol = 0.1
)

var speedFactors = []float64{1 / 3.6, 1 / 1.852, 1 / 1.609344, 3.6}

// SpeedUnitsFinding - результат проверки единиц скорости устройства:
// Suspect - скорость, похоже, прислана в других единицах; Pairs - число пар
// точек; Ratio - медиана отношения присланной скорости к скорости по хорде
// между соседними точками; Factor - совпавший множитель.
type SpeedUnitsFinding struct {
	Suspect bool    `json:"suspect"`
	Pairs   int     `json:"pairs"`
	Ratio   float64 `json:"ratio"`
	Factor  float64 `json:"factor,omitempty"`
}

// CheckSpeedUnits проверяет единицы скорости точек obs одного устройства,
// упорядоченных SortByEventTime (telemetry-21): по парам соседних
// спутниковых точек с шагом до 60 с и скоростью по хорде не ниже 3 м/с
// считается медиана отношения присланной скорости (среднее двух точек) к
// скорости по хорде; при 20 и больше парах медиана около 0,28, 0,54, 0,62 или
// 3,6 означает другие единицы. Координаты остаются доказательством, а
// скорость - нет (ApplySpeedUnits).
func CheckSpeedUnits(obs []domain.Observation) SpeedUnitsFinding {
	var ratios []float64
	prev := -1
	var proj geo.LocalProjection
	for i, o := range obs {
		if !o.UsableForGeometry() || o.AlternativePosition() {
			continue
		}
		if prev < 0 {
			proj = geo.NewLocalProjection(*o.Pos)
		} else if r, ok := speedRatio(proj, obs[prev], o); ok {
			ratios = append(ratios, r)
		}
		prev = i
	}
	f := SpeedUnitsFinding{Pairs: len(ratios)}
	if len(ratios) < speedMinPairs {
		return f
	}
	f.Ratio = median(ratios)
	for _, k := range speedFactors {
		if math.Abs(f.Ratio-k) <= speedFactorTol*k {
			f.Suspect, f.Factor = true, k
			break
		}
	}
	return f
}

// speedRatio возвращает отношение присланной скорости пары точек (среднее
// валидных скоростей) к скорости по хорде между ними (расстояние в локальной
// проекции proj); false - пара не годится (шаг больше speedMaxStepS,
// скорость по хорде ниже speedMinMps, нет валидной скорости).
func speedRatio(proj geo.LocalProjection, a, b domain.Observation) (float64, bool) {
	dt := b.EventTime.Sub(a.EventTime).Seconds()
	if dt <= 0 || dt > speedMaxStepS {
		return 0, false
	}
	ax, ay := proj.Forward(*a.Pos)
	bx, by := proj.Forward(*b.Pos)
	chord := math.Hypot(bx-ax, by-ay) / dt
	if chord < speedMinMps {
		return 0, false
	}
	sum, n := 0.0, 0
	for _, o := range []domain.Observation{a, b} {
		if o.SpeedMps != nil && !o.HasFlag(domain.FlagSpeedInvalid) {
			sum += *o.SpeedMps
			n++
		}
	}
	if n == 0 {
		return 0, false
	}
	return sum / float64(n) / chord, true
}

// ApplySpeedUnits ставит SPEED_UNITS_SUSPECT точкам obs со скоростью, если
// заключение f подозрительно, и возвращает число помеченных точек.
func ApplySpeedUnits(obs []domain.Observation, f SpeedUnitsFinding) int {
	if !f.Suspect {
		return 0
	}
	n := 0
	for i := range obs {
		if obs[i].SpeedMps != nil && !obs[i].HasFlag(domain.FlagSpeedUnitsSuspect) {
			obs[i].AddFlag(domain.FlagSpeedUnitsSuspect)
			n++
		}
	}
	return n
}
