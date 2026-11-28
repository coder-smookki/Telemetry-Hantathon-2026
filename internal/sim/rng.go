package sim

import (
	"hash/fnv"
	"math"
)

// Независимые потоки случайных чисел одного ТС: кинематика, эмиссия, шум
// измерений и транспорт. Разделение потоков гарантирует, что смена режима
// эмиссии не меняет истинную траекторию.
const (
	streamPhysics   uint64 = 0x5048590000000001
	streamEmission  uint64 = 0x454d490000000002
	streamNoise     uint64 = 0x4e4f490000000003
	streamTransport uint64 = 0x5452410000000004
)

// rng - детерминированный генератор SplitMix64. Алгоритм зафиксирован в
// коде, поэтому последовательность не зависит от версии стандартной
// библиотеки Go.
type rng struct{ state uint64 }

// newRNG создаёт генератор потока stream для ТС vehicleID из зерна прогона seed.
func newRNG(seed uint64, vehicleID string, stream uint64) *rng {
	h := fnv.New64a()
	_, _ = h.Write([]byte(vehicleID))
	r := &rng{state: seed ^ h.Sum64()*0x9e3779b97f4a7c15 ^ stream}
	r.next()
	return r
}

// next возвращает следующее 64-битное значение.
func (r *rng) next() uint64 {
	r.state += 0x9e3779b97f4a7c15
	z := r.state
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

// float64 возвращает равномерное значение в [0, 1).
func (r *rng) float64() float64 { return float64(r.next()>>11) / (1 << 53) }

// intn возвращает равномерное целое в [0, n) без смещения (отбор с отказом);
// при n <= 1 возвращает 0.
func (r *rng) intn(n int) int {
	if n <= 1 {
		return 0
	}
	const maxU = ^uint64(0)
	un := uint64(n)
	limit := maxU - maxU%un
	for {
		if v := r.next(); v < limit {
			return int(v % un)
		}
	}
}

// intRange возвращает равномерное целое в [lo, hi] включительно.
func (r *rng) intRange(lo, hi int) int { return lo + r.intn(hi-lo+1) }

// uniform возвращает равномерное значение в [lo, hi).
func (r *rng) uniform(lo, hi float64) float64 { return lo + (hi-lo)*r.float64() }

// norm возвращает стандартное нормальное значение (преобразование Бокса-Мюллера).
func (r *rng) norm() float64 {
	u1 := r.float64()
	for u1 <= 0 {
		u1 = r.float64()
	}
	return math.Sqrt(-2*math.Log(u1)) * math.Cos(2*math.Pi*r.float64())
}

// chance возвращает true с вероятностью p; одно значение потока
// расходуется при любом p.
func (r *rng) chance(p float64) bool { return r.float64() < p }
