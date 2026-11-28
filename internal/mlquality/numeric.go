package mlquality

import (
	"math"
	"slices"
)

// piValue - число пи как переменная: деление 180/piValue выполняется в
// арифметике float64 во время работы, так же как константа 180.0/NPY_PI
// в NumPy.
var piValue = math.Pi

// radToDeg - множитель перевода радиан в градусы, как в np.degrees.
var radToDeg = 180.0 / piValue

// kmhToMps переводит км/ч в м/с делением в арифметике float64, как
// выражение 150.0 / 3.6 в Python.
func kmhToMps(kmh float64) float64 {
	return kmh / 3.6
}

// hypot возвращает длину вектора (x, y), округлённую корректно, как
// math.hypot в Python 3.12 и hypot в libm: квадраты и сумма считаются с
// двойной точностью через FMA, корень уточняется одним шагом Ньютона.
// Произведения явно приводятся к float64, чтобы компилятор не объединял
// их со сложением.
func hypot(x, y float64) float64 {
	x, y = math.Abs(x), math.Abs(y)
	switch {
	case math.IsInf(x, 0) || math.IsInf(y, 0):
		return math.Inf(1)
	case math.IsNaN(x) || math.IsNaN(y):
		return math.NaN()
	}
	if x < y {
		x, y = y, x
	}
	if y == 0 {
		return x
	}
	scale := 1.0
	switch {
	case x > 0x1p+500:
		x, y, scale = x*0x1p-600, y*0x1p-600, 0x1p+600
	case y < 0x1p-500:
		x, y, scale = x*0x1p+600, y*0x1p+600, 0x1p-600
	}
	hx := float64(x * x)
	lx := math.FMA(x, x, -hx)
	hy := float64(y * y)
	ly := math.FMA(y, y, -hy)
	s := hx + hy
	bv := s - hx
	lo := ((hx - (s - bv)) + (hy - bv)) + (lx + ly)
	h := math.Sqrt(s)
	r := math.FMA(-h, h, s) + lo
	return (h + r/(2*h)) * scale
}

// pairwiseSum суммирует значения в том же порядке, что np.add.reduce для
// float64: до 8 значений подряд, до 128 значений - восемью накопителями,
// длиннее - рекурсивно пополам по границе, кратной 8. Результат
// прибавляется к начальному нулю редукции.
func pairwiseSum(a []float64) float64 {
	return 0.0 + pairwiseBlock(a)
}

// pairwiseBlock - блок попарного суммирования NumPy без начального нуля.
func pairwiseBlock(a []float64) float64 {
	n := len(a)
	if n < 8 {
		res := 0.0
		for _, v := range a {
			res += v
		}
		return res
	}
	if n <= 128 {
		var r [8]float64
		copy(r[:], a[:8])
		i := 8
		for ; i < n-n%8; i += 8 {
			r[0] += a[i]
			r[1] += a[i+1]
			r[2] += a[i+2]
			r[3] += a[i+3]
			r[4] += a[i+4]
			r[5] += a[i+5]
			r[6] += a[i+6]
			r[7] += a[i+7]
		}
		res := ((r[0] + r[1]) + (r[2] + r[3])) + ((r[4] + r[5]) + (r[6] + r[7]))
		for ; i < n; i++ {
			res += a[i]
		}
		return res
	}
	n2 := n / 2
	n2 -= n2 % 8
	return pairwiseBlock(a[:n2]) + pairwiseBlock(a[n2:])
}

// mean - среднее как ndarray.mean для float64: попарная сумма, делённая на
// число значений.
func mean(a []float64) float64 {
	return pairwiseSum(a) / float64(len(a))
}

// medianInPlace - медиана как np.median для конечных значений: среднее
// одного или двух средних элементов упорядоченной выборки. Срез
// переупорядочивается; пустой срез даёт NaN.
func medianInPlace(a []float64) float64 {
	n := len(a)
	if n == 0 {
		return math.NaN()
	}
	slices.Sort(a)
	if n%2 == 1 {
		return a[n/2]
	}
	return (a[n/2-1] + a[n/2]) / 2
}

// pyMod - остаток от деления со знаком делителя, как оператор % в NumPy и
// Python: fmod с поправкой на делитель, нулевой остаток получает знак
// делителя.
func pyMod(a, b float64) float64 {
	m := math.Mod(a, b)
	if m != 0 {
		if (b < 0) != (m < 0) {
			m += b
		}
		return m
	}
	return math.Copysign(0, b)
}

// wrapDeg возвращает модуль разности углов, приведённый к [0, 180] градусов.
func wrapDeg(a float64) float64 {
	return math.Abs(pyMod(a+180.0, 360.0) - 180.0)
}

// mathToCompass переводит направление от востока против часовой стрелки в
// курс от севера по часовой стрелке, градусы.
func mathToCompass(deg float64) float64 {
	return pyMod(90.0-deg, 360.0)
}

// degrees переводит атан2(y, x) в градусы, как np.degrees(np.arctan2(y, x)).
// Явное приведение к float64 не даёт компилятору объединить умножение с
// последующим вычитанием.
func degrees(y, x float64) float64 {
	return float64(math.Atan2(y, x) * radToDeg)
}

// minNaN - наименьшее из двух значений с распространением NaN, как np.minimum.
func minNaN(a, b float64) float64 {
	if math.IsNaN(a) || math.IsNaN(b) {
		return math.NaN()
	}
	if a < b {
		return a
	}
	return b
}
