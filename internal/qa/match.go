package qa

import "math"

// iouScale - число единиц веса на единицу IoU. Веса пар целые, поэтому
// сравнение сумм IoU точное до 1e-6 и не зависит от ошибок округления.
const iouScale = 1_000_000

// matchPairs выбирает пары (истина, обнаружение) по матрице IoU iou[i][j]:
// допустимы пары с IoU не меньше tau, каждая строка и каждый столбец входят
// не более чем в одну пару. Оптимизация лексикографическая, как на стр. 52
// спецификации: сначала наибольшее число пар, затем наибольшая суммарная
// IoU. Вес допустимой пары K + IoU при K = min(n, m) + 1 делает любую пару
// дороже суммы IoU всех остальных пар, поэтому максимум веса даёт
// максимальную мощность. Задача о назначениях решается венгерским
// алгоритмом на квадратной матрице n + m с фиктивными строками и
// столбцами веса 0. Результат - индекс столбца для каждой строки или -1;
// при равенстве весов выбор детерминирован порядком строк и столбцов.
func matchPairs(iou [][]float64, tau float64) []int {
	n := len(iou)
	out := make([]int, n)
	for i := range out {
		out[i] = -1
	}
	if n == 0 {
		return out
	}
	m := len(iou[0])
	if m == 0 {
		return out
	}
	k := int64(min(n, m)+1) * iouScale
	size := n + m
	w := make([][]int64, size)
	for i := range w {
		w[i] = make([]int64, size)
		if i >= n {
			continue
		}
		for j := 0; j < m; j++ {
			if v := iou[i][j]; v >= tau && v > 0 {
				w[i][j] = k + int64(math.Round(v*iouScale))
			} else {
				w[i][j] = -k
			}
		}
	}
	cols := assignMax(w)
	for i := 0; i < n; i++ {
		if j := cols[i]; j < m && w[i][j] > 0 {
			out[i] = j
		}
	}
	return out
}

// assignMax решает задачу о назначениях на квадратной матрице весов w:
// возвращает столбец для каждой строки так, что сумма весов максимальна.
// Реализация - венгерский алгоритм с потенциалами за O(N^3) в целых числах.
func assignMax(w [][]int64) []int {
	size := len(w)
	const inf = math.MaxInt64 / 4
	u := make([]int64, size+1)
	v := make([]int64, size+1)
	p := make([]int, size+1)
	way := make([]int, size+1)
	minv := make([]int64, size+1)
	used := make([]bool, size+1)
	for i := 1; i <= size; i++ {
		p[0] = i
		j0 := 0
		for j := range minv {
			minv[j], used[j] = inf, false
		}
		for {
			used[j0] = true
			i0, delta, j1 := p[j0], int64(inf), 0
			for j := 1; j <= size; j++ {
				if used[j] {
					continue
				}
				if cur := -w[i0-1][j-1] - u[i0] - v[j]; cur < minv[j] {
					minv[j], way[j] = cur, j0
				}
				if minv[j] < delta {
					delta, j1 = minv[j], j
				}
			}
			for j := 0; j <= size; j++ {
				if used[j] {
					u[p[j]] += delta
					v[j] -= delta
				} else {
					minv[j] -= delta
				}
			}
			j0 = j1
			if p[j0] == 0 {
				break
			}
		}
		for j0 != 0 {
			j1 := way[j0]
			p[j0] = p[j1]
			j0 = j1
		}
	}
	cols := make([]int, size)
	for j := 1; j <= size; j++ {
		if p[j] > 0 {
			cols[p[j]-1] = j - 1
		}
	}
	return cols
}
