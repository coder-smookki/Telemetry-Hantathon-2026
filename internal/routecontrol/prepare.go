package routecontrol

import (
	"math"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
	"transitlab/internal/telemetry"
)

// teleportNoiseM - смещение между соседними точками, которое считается шумом
// позиционирования и не проверяется на скорость перехода (как в
// кинематическом фильтре telemetry.FlagKinematics).
const teleportNoiseM = 30.0

// defaultImpliedSpeedMaxKmh - предел скорости перехода между соседними
// точками, если Policy.ImpliedSpeedMaxKmh не задан.
const defaultImpliedSpeedMaxKmh = 150.0

// axisCheckM - медиана расстояния точек окна до линии рейса, не больше
// которой порядок осей и формат координат заведомо в порядке
// (telemetry.CheckAxes даёт заключение только при медиане больше 300 м), и
// проверка не выполняется.
const axisCheckM = 300.0

// prepareWindow возвращает копии наблюдений obs из окна [from, to] (порядок
// сохраняется, признаки копируются, вход не меняется) с признаками качества
// волны 5, которые зависят только от потока точек окна и линии рейса, в
// таком порядке: переставленные оси или формат ddmm (telemetry.CheckAxes по
// линии рейса, telemetry-16), участки телепорта (flagTeleports,
// telemetry-10; подменённая позиция, стоящая на месте, - телепорт, а не
// заморозка), заморозка позиции (telemetry.FlagFrozen, telemetry-09),
// повтор буфера (telemetry.FlagReplay, telemetry-15) и подозрительные
// единицы скорости (telemetry.CheckSpeedUnits, telemetry-21). Помеченные координаты не
// доказательство (domain.Observation.UsableForGeometry), кроме единиц
// скорости. Проверки выполняются по точкам окна, поэтому контроль одного
// рейса даёт тот же результат, получил ли он точки рейса (ядро) или весь
// поток устройства (transitlab-eval). Повторный вызов на результате даёт тот
// же результат. Точки в действующих зонах помех filter не проверяются на
// заморозку, повтор буфера и телепорт: их исключает зона со своей причиной;
// участки дальше grossM от линии остаются грубыми ошибками положения.
func prepareWindow(obs []domain.Observation, from, to time.Time, line *geo.Polyline, pol domain.Policy, filter evidenceFilter, grossM float64) preparedWindow {
	var pw preparedWindow
	for _, o := range obs {
		if o.EventTime.Before(from) || o.EventTime.After(to) {
			continue
		}
		o.Flags = append([]domain.QualityFlag(nil), o.Flags...)
		pw.obs = append(pw.obs, o)
	}
	w := pw.obs
	maxKmh := pol.ImpliedSpeedMaxKmh
	if maxKmh <= 0 {
		maxKmh = defaultImpliedSpeedMaxKmh
	}
	if line != nil {
		pw.locs = make([]geo.Location, len(w))
		var dists []float64
		for i, o := range w {
			if o.Pos != nil {
				pw.locs[i] = line.Locate(*o.Pos)
				dists = append(dists, pw.locs[i].DistanceM)
			}
		}
		if len(dists) > 0 && medianOf(dists) > axisCheckM {
			telemetry.ApplyAxisFinding(w, telemetry.CheckAxes(w, []*geo.Polyline{line}))
		}
		flagTeleports(pw, line.Projection(), pol.TraceThresholdM, grossM, maxKmh/3.6, filter)
	}
	outside := outsideZones(w, filter)
	telemetry.FlagFrozen(outside.obs, maxKmh)
	telemetry.FlagReplay(outside.obs)
	outside.copyFlags(w)
	telemetry.ApplySpeedUnits(w, telemetry.CheckSpeedUnits(w))
	return pw
}

// preparedWindow - наблюдения окна рейса с признаками качества волны 5 и
// привязка каждого из них ко всей линии рейса (locs[i] для obs[i]; нулевая
// для точки без координаты; locs пуст без линии).
type preparedWindow struct {
	obs  []domain.Observation
	locs []geo.Location
}

// zoneFree - копии наблюдений окна вне действующих зон помех и их индексы в
// окне: заморозку и повтор буфера ищут только среди них, потому что
// исключение точки зоной (с причиной зоны) важнее автоматического признака.
type zoneFree struct {
	obs []domain.Observation
	idx []int
}

func outsideZones(w []domain.Observation, filter evidenceFilter) zoneFree {
	var z zoneFree
	for i, o := range w {
		if filter.zoneReason(o) == "" {
			z.obs = append(z.obs, o)
			z.idx = append(z.idx, i)
		}
	}
	return z
}

// copyFlags переносит признаки копий обратно в наблюдения окна w.
func (z zoneFree) copyFlags(w []domain.Observation) {
	for k, i := range z.idx {
		w[i].Flags = z.obs[k].Flags
	}
}

// flagTeleports помечает участки телепорта (telemetry-10) среди
// спутниковых точек окна pw, пригодных как доказательство и вне зон помех
// (расстояние до линии - привязка pw.locs, расстояния между точками - в
// локальной проекции proj линии):
// участок начинается переходом быстрее maxMps от точки на трассе (не дальше
// порога thr от линии) и заканчивается переходом быстрее maxMps к точке на
// трассе, причём точки до и после участка связаны правдоподобно (переход
// между ними не быстрее maxMps), а медиана расстояния точек участка до
// линии больше порога и не больше grossM (дальние участки исключает
// правило грубой ошибки положения). Длительность участка не ограничена, в отличие от
// кинематического выброса (120 с): подмена координат на восемь минут в 3 км
// от трассы не становится сходом, как и та же подмена в 6 км. Точки участка
// получают GNSS_SPOOF_SUSPECTED и не используются нигде, включая
// сопоставление остановок; интервал оценивается как разрыв наблюдений.
// Реальный объезд со скоростью автобуса не помечается: у него нет
// неправдоподобных переходов. Возвращает число помеченных точек.
func flagTeleports(pw preparedWindow, proj geo.LocalProjection, thr, grossM, maxMps float64, filter evidenceFilter) int {
	w := pw.obs
	var g []int
	for i, o := range w {
		if o.UsableForGeometry() && !o.AlternativePosition() && filter.zoneReason(o) == "" {
			g = append(g, i)
		}
	}
	if len(g) < 3 {
		return 0
	}
	dist := make([]float64, len(g))
	xs, ys := make([]float64, len(g)), make([]float64, len(g))
	for k, i := range g {
		dist[k] = pw.locs[i].DistanceM
		xs[k], ys[k] = proj.Forward(*w[i].Pos)
	}
	jump := func(a, b int) bool {
		d := math.Hypot(xs[b]-xs[a], ys[b]-ys[a])
		dt := w[g[b]].EventTime.Sub(w[g[a]].EventTime).Seconds()
		return d > teleportNoiseM && (dt <= 0 || d/dt > maxMps)
	}
	onRoute := func(k int) bool { return dist[k] <= thr+distEpsM }
	flagged := 0
	for k := 0; k+2 < len(g); {
		if !onRoute(k) || !jump(k, k+1) {
			k++
			continue
		}
		end := -1
		for m := k + 2; m < len(g); m++ {
			if jump(m-1, m) && onRoute(m) && !jump(k, m) {
				end = m
				break
			}
		}
		if med := medianOf(dist[k+1 : max(end, k+1)]); end < 0 || med <= thr+distEpsM || med > grossM {
			k++
			continue
		}
		for m := k + 1; m < end; m++ {
			w[g[m]].AddFlag(domain.FlagGNSSSpoofSuspected)
			flagged++
		}
		k = end
	}
	return flagged
}
