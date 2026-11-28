package sim

import (
	"math"
	"sort"
)

// cellM - шаг дискретизации профиля скорости по расстоянию в метрах. Внутри
// ячейки ускорение постоянно, поэтому ограничения ускорения и торможения
// выполняются точно при любом шаге выборки по времени.
const cellM = 2.0

// minLegM - минимальная длина перегона в метрах; более короткие перегоны
// не создают движения.
const minLegM = 0.5

// piece - участок профиля с постоянным ускорением: начало t0 и
// длительность dur в секундах от отправления, начальные положение s0 (м
// вдоль пути профиля) и скорость v0 (м/с), ускорение a (м/с²). stop -
// индекс точки остановки профиля для стоянки или -1 для движения.
type piece struct {
	t0, dur, s0, v0, a float64
	stop               int
}

// stopPoint - точка остановки профиля: положение alongM (м вдоль пути
// профиля; без срезок совпадает с положением вдоль трассы), положение
// routeM (м вдоль трассы), длительность стоянки dwellS (с; +Inf - поломка
// без продолжения рейса), индекс вхождения остановки варианта occ (-1 -
// вынужденная остановка) и индекс внедрённого события inj (-1 - нет).
type stopPoint struct {
	alongM float64
	routeM float64
	dwellS float64
	occ    int
	inj    int
}

// profile - кинематический профиль рейса по пути длиной length метров:
// последовательность участков, время прибытия на конечную (или начала
// поломки) total в секундах от отправления, признак поломки и точки
// остановки.
type profile struct {
	pieces []piece
	total  float64
	length float64
	broken bool
	stops  []stopPoint
}

// legPieces строит участки движения от остановки в sA до остановки в sB
// (метры вдоль трассы) с нулевой скоростью на концах. limit(s) - допустимая
// скорость в м/с в точке s; aMax и dMax - предельные ускорение и торможение
// в м/с². Прямой проход ограничивает разгон, обратный - торможение, поэтому
// профиль не превышает ни одно из ограничений. Возвращает участки со
// временем от начала перегона и длительность перегона в секундах.
func legPieces(sA, sB float64, limit func(float64) float64, aMax, dMax float64) ([]piece, float64) {
	n := int(math.Ceil((sB - sA) / cellM))
	if n < 2 {
		n = 2
	}
	ds := (sB - sA) / float64(n)
	v := make([]float64, n+1)
	for i := 1; i < n; i++ {
		v[i] = limit(sA + float64(i)*ds)
	}
	for i := 1; i <= n; i++ {
		v[i] = math.Min(v[i], math.Sqrt(v[i-1]*v[i-1]+2*aMax*ds))
	}
	for i := n - 1; i >= 0; i-- {
		v[i] = math.Min(v[i], math.Sqrt(v[i+1]*v[i+1]+2*dMax*ds))
	}
	var out []piece
	t := 0.0
	for i := 0; i < n; i++ {
		v0, v1 := v[i], v[i+1]
		dt := 2 * ds / (v0 + v1)
		a := (v1 - v0) / dt
		if k := len(out); k > 0 && math.Abs(out[k-1].a-a) < 1e-9 {
			out[k-1].dur += dt
		} else {
			out = append(out, piece{t0: t, dur: dt, s0: sA + float64(i)*ds, v0: v0, a: a, stop: -1})
		}
		t += dt
	}
	return out, t
}

// buildProfile строит профиль рейса по пути длиной length метров: движение
// от начала пути через точки остановки points (упорядочены по alongM) до
// конца пути со стоянками заданной длительности. Точка с бесконечной
// стоянкой завершает профиль поломкой.
func buildProfile(points []stopPoint, length float64, limit func(float64) float64, ph Physics) profile {
	pr := profile{length: length, stops: points}
	s, t := 0.0, 0.0
	move := func(to float64) {
		if to-s < minLegM {
			return
		}
		leg, dur := legPieces(s, to, limit, ph.MaxAccelMps2, ph.MaxDecelMps2)
		for _, p := range leg {
			p.t0 += t
			pr.pieces = append(pr.pieces, p)
		}
		t += dur
		s = to
	}
	for i, p := range points {
		move(p.alongM)
		if math.IsInf(p.dwellS, 1) {
			pr.pieces = append(pr.pieces, piece{t0: t, dur: math.Inf(1), s0: s, stop: i})
			pr.total, pr.broken = t, true
			return pr
		}
		if p.dwellS > 0 {
			pr.pieces = append(pr.pieces, piece{t0: t, dur: p.dwellS, s0: s, stop: i})
			t += p.dwellS
		}
	}
	move(length)
	pr.total = t
	return pr
}

// state возвращает положение вдоль пути (м), скорость (м/с) и индекс
// точки остановки (или -1) в момент t секунд от отправления. До отправления
// ТС стоит в начале пути, после прибытия - в конце.
func (pr *profile) state(t float64) (s, v float64, stop int) {
	if len(pr.pieces) == 0 {
		return 0, 0, -1
	}
	if t <= 0 {
		return pr.pieces[0].s0, 0, -1
	}
	i := sort.Search(len(pr.pieces), func(i int) bool { return pr.pieces[i].t0 > t }) - 1
	if i < 0 {
		i = 0
	}
	p := pr.pieces[i]
	tau := t - p.t0
	if tau > p.dur {
		if i == len(pr.pieces)-1 {
			return p.s0 + p.v0*p.dur + 0.5*p.a*p.dur*p.dur, 0, -1
		}
		tau = p.dur
	}
	s = p.s0 + p.v0*tau + 0.5*p.a*tau*tau
	v = math.Max(0, p.v0+p.a*tau)
	if p.stop >= 0 {
		return p.s0, 0, p.stop
	}
	return s, v, -1
}
