// Package qa оценивает качество обнаружения сходов с трассы и проверки
// остановок по истине симулятора. Сходы: обнаруженные события OFF_ROUTE
// однозначно сопоставляются с истинными сходами по перекрытию во времени
// (IoU) с максимальной мощностью сопоставления и затем максимальной
// суммарной IoU (стр. 52 и 67 спецификации); считаются точность, полнота,
// F1, ложные срабатывания на 100 рейсов, ошибки границ, длительности и
// расстояния с разбивкой по интервалу передачи точек и длительности события
// и доверительные интервалы бутстрепа по рейсам. Сход, целиком лежащий
// между двумя соседними точками GPS, считается ненаблюдаемым и не входит в
// пропуски (сценарий U08). Остановки: статусы и время посещения сравниваются
// с истинным посещением по радиусу (EvaluateStops).
package qa

import (
	"math"
	"math/rand/v2"
	"sort"
	"time"

	"transitlab/internal/sim"
)

// DefaultMinIoU - основной порог IoU допустимой пары (стр. 16 и 52
// спецификации); детальные списки отчёта строятся по нему.
const DefaultMinIoU = 0.3

// StrictMinIoU - строгий порог IoU допустимой пары (стр. 67
// спецификации); отчёт по умолчанию приводит метрики и при нём.
const StrictMinIoU = 0.5

// truthTick - шаг истинной траектории. Истинный сход с первой и последней
// секундной точкой Start и End сравнивается как полуоткрытый интервал
// [Start, End + truthTick), обнаружение - как [начало, конец) по оценкам
// границ; интервал короче шага расширяется до шага.
const truthTick = time.Second

// Параметры бутстрепа (стр. 52 спецификации): число повторов выборки
// целых рейсов с возвращением и зерно генератора PCG.
const (
	BootstrapReps = 1000
	BootstrapSeed = 42
)

// gapS - разрыв наблюдений в секундах: интервалы длиннее не считаются
// интервалом передачи при разбивке по интервалам.
const gapS = 60.0

// Классы наблюдаемости истинного схода по числу точек внутри него.
const (
	ObservableNone   = "UNOBSERVABLE"
	ObservableSingle = "SINGLE_POINT"
	ObservableMulti  = "OBSERVABLE"
)

// Причины ложного срабатывания: дробление уже сопоставленного схода,
// ненаблюдаемый сход, дрейф или выброс GPS, сход ниже порога, нет истинной
// причины.
const (
	FPSplit         = "SPLIT"
	FPUnobservable  = "UNOBSERVABLE_TRUTH"
	FPDrift         = "GPS_DRIFT"
	FPSpike         = "GPS_SPIKE"
	FPSubthreshold  = "SUBTHRESHOLD_DEVIATION"
	FPNoTruthReason = "NONE"
)

// Detection - обнаруженное событие OFF_ROUTE: интервалы неопределённости
// начала и конца (как в domain.Event) и наибольшее наблюдённое расстояние до
// трассы в метрах. VehicleID может быть пустым, тогда ТС определяется по
// рейсу из истины.
type Detection struct {
	ID            string    `json:"id"`
	TripID        string    `json:"trip_id"`
	VehicleID     string    `json:"vehicle_id,omitempty"`
	StartEarliest time.Time `json:"start_earliest"`
	StartLatest   time.Time `json:"start_latest"`
	EndEarliest   time.Time `json:"end_earliest"`
	EndLatest     time.Time `json:"end_latest"`
	MaxDistanceM  float64   `json:"max_distance_m"`
}

// midpoint возвращает середину интервала [a, b].
func midpoint(a, b time.Time) time.Time { return a.Add(b.Sub(a) / 2) }

// estimate возвращает оценки начала и конца схода - середины интервалов
// неопределённости.
func (d Detection) estimate() (time.Time, time.Time) {
	return midpoint(d.StartEarliest, d.StartLatest), midpoint(d.EndEarliest, d.EndLatest)
}

// Config - параметры оценки сходов. MinIoU - основной порог IoU (0 -
// DefaultMinIoU), по нему строятся пары, списки и разбивки отчёта.
// ReportIoU - пороги, при которых отчёт приводит сводку метрик (пусто -
// DefaultMinIoU и StrictMinIoU; основной порог добавляется, если его нет).
// Trips - число рейсов для нормировки ложных срабатываний (0 - по числу
// рейсов в истине). MinDurationS - минимальная длительность истинного схода
// в секундах (порог удержания политики): более короткий несопоставленный
// сход не считается пропуском и учитывается в Short.
type Config struct {
	MinIoU       float64   `json:"min_iou"`
	ReportIoU    []float64 `json:"report_iou,omitempty"`
	Trips        int       `json:"trips"`
	MinDurationS float64   `json:"min_duration_s"`
}

// thresholds возвращает пороги сводки: основной порог первым, затем
// остальные положительные пороги ReportIoU по возрастанию без повторов.
func (c Config) thresholds() []float64 {
	list := c.ReportIoU
	if len(list) == 0 {
		list = []float64{DefaultMinIoU, StrictMinIoU}
	}
	rest := append([]float64(nil), list...)
	sort.Float64s(rest)
	out := []float64{c.MinIoU}
	for _, v := range rest {
		if v > 0 && v != c.MinIoU && v != out[len(out)-1] {
			out = append(out, v)
		}
	}
	return out
}

// Match - сопоставленная пара: IoU, ошибки начала, конца и длительности в
// секундах (оценка минус истина) и ошибка наибольшего расстояния в метрах.
type Match struct {
	TruthID     string  `json:"truth_id"`
	DetectionID string  `json:"detection_id"`
	TripID      string  `json:"trip_id"`
	IoU         float64 `json:"iou"`
	StartErrS   float64 `json:"start_error_s"`
	EndErrS     float64 `json:"end_error_s"`
	DurErrS     float64 `json:"duration_error_s"`
	DistErrM    float64 `json:"max_distance_error_m"`
}

// TruthOutcome - итог по истинному сходу: класс наблюдаемости, число точек
// внутри схода, признак длительности меньше Config.MinDurationS, корзины
// интервала и длительности и сопоставленное событие при основном пороге.
type TruthOutcome struct {
	TruthID          string `json:"truth_id"`
	Type             string `json:"type"`
	TripID           string `json:"trip_id"`
	Observability    string `json:"observability"`
	PointsInside     int    `json:"points_inside"`
	BelowMinDuration bool   `json:"below_min_duration,omitempty"`
	IntervalBin      string `json:"interval_bin"`
	DurationBin      string `json:"duration_bin"`
	MatchedBy        string `json:"matched_by,omitempty"`
}

// FalsePositive - несопоставленное обнаружение с причиной, корзинами
// интервала и длительности.
type FalsePositive struct {
	DetectionID string `json:"detection_id"`
	TripID      string `json:"trip_id"`
	Reason      string `json:"reason"`
	IntervalBin string `json:"interval_bin"`
	DurationBin string `json:"duration_bin"`
}

// Metrics - метрики набора событий. Precision, Recall, F1 и средние ошибки
// равны nil, если знаменатель нулевой. Unobservable (ненаблюдаемые) и Short
// (несопоставленные сходы короче минимальной длительности) не входят в
// Observable и FN.
type Metrics struct {
	Truth        int      `json:"truth"`
	Observable   int      `json:"observable"`
	Unobservable int      `json:"unobservable"`
	Short        int      `json:"short"`
	TP           int      `json:"tp"`
	FP           int      `json:"fp"`
	FN           int      `json:"fn"`
	Precision    *float64 `json:"precision"`
	Recall       *float64 `json:"recall"`
	F1           *float64 `json:"f1"`
	StartMAES    *float64 `json:"start_mae_s"`
	EndMAES      *float64 `json:"end_mae_s"`
	DurationMAES *float64 `json:"duration_mae_s"`
	MaxDistMAEM  *float64 `json:"max_distance_mae_m"`
}

// Stratum - метрики одной корзины разбивки.
type Stratum struct {
	Bin string `json:"bin"`
	Metrics
}

// BootstrapCI - 95-процентные интервалы бутстрепа по рейсам (перцентили
// 2,5 и 97,5): Reps выборок рейсов с возвращением с зерном Seed. Интервал
// метрики равен nil, если ни в одной выборке метрика не определена.
type BootstrapCI struct {
	Reps      int         `json:"reps"`
	Seed      uint64      `json:"seed"`
	Precision *[2]float64 `json:"precision"`
	Recall    *[2]float64 `json:"recall"`
	F1        *[2]float64 `json:"f1"`
}

// ThresholdReport - метрики при одном пороге IoU. FPPer100Trips - ложные
// срабатывания на 100 рейсов, TripsWithFP и TripsWithFPShare - число и доля
// рейсов хотя бы с одним ложным срабатыванием; SplitDetections - лишние
// обнаружения внутри уже сопоставленного схода; MergedTruths - истинные
// сходы, не получившие пару, потому что их перекрыло обнаружение,
// сопоставленное с другим сходом.
type ThresholdReport struct {
	MinIoU           float64        `json:"min_iou"`
	Overall          Metrics        `json:"overall"`
	FPPer100Trips    *float64       `json:"fp_per_100_trips"`
	TripsWithFP      int            `json:"trips_with_fp"`
	TripsWithFPShare *float64       `json:"trips_with_fp_share"`
	SplitDetections  int            `json:"split_detections"`
	MergedTruths     int            `json:"merged_truths"`
	FPByReason       map[string]int `json:"fp_by_reason"`
	ByInterval       []Stratum      `json:"by_interval"`
	ByDuration       []Stratum      `json:"by_duration"`
	CI95             *BootstrapCI   `json:"ci95,omitempty"`
}

// Report - итог оценки сходов. Встроенный ThresholdReport и списки Matches,
// Truths, FalsePositives относятся к основному порогу Config.MinIoU;
// Thresholds - сводка при каждом пороге сводки (основной первым).
type Report struct {
	Config     Config `json:"config"`
	Trips      int    `json:"trips"`
	Detections int    `json:"detections"`
	ThresholdReport
	Thresholds     []ThresholdReport `json:"thresholds"`
	Matches        []Match           `json:"matches"`
	Truths         []TruthOutcome    `json:"truths"`
	FalsePositives []FalsePositive   `json:"false_positives"`
}

// IntervalBins - корзины интервала передачи точек, с.
var IntervalBins = []string{"1-4", "5-10", "11-20", "21-30", ">30", "no_data"}

// DurationBins - корзины длительности события, с.
var DurationBins = []string{"<15", "15-30", "30-60", "60-120", "120-300", ">=300"}

// intervalBin относит средний интервал передачи в секундах к корзине
// IntervalBins; отрицательное значение означает отсутствие данных.
func intervalBin(mean float64) string {
	switch m := math.Round(mean); {
	case mean < 0:
		return "no_data"
	case m <= 4:
		return "1-4"
	case m <= 10:
		return "5-10"
	case m <= 20:
		return "11-20"
	case m <= 30:
		return "21-30"
	}
	return ">30"
}

// durationBin относит длительность события в секундах к корзине DurationBins.
func durationBin(d float64) string {
	switch {
	case d < 15:
		return "<15"
	case d < 30:
		return "15-30"
	case d < 60:
		return "30-60"
	case d < 120:
		return "60-120"
	case d < 300:
		return "120-300"
	}
	return ">=300"
}

// ObservedTimes возвращает по каждому ТС упорядоченные уникальные (по
// event_id) моменты измерения точек с допустимыми координатами: широта в
// [-90, 90], долгота в [-180, 180], не нулевая точка. Строки с неразборным
// временем пропускаются.
func ObservedTimes(rows []sim.ObservedRow) map[string][]time.Time {
	seen := map[string]bool{}
	out := map[string][]time.Time{}
	for _, r := range rows {
		if seen[r.EventID] {
			continue
		}
		seen[r.EventID] = true
		if r.Latitude < -90 || r.Latitude > 90 || r.Longitude < -180 || r.Longitude > 180 || (r.Latitude == 0 && r.Longitude == 0) {
			continue
		}
		t, err := time.Parse(time.RFC3339, r.Timestamp)
		if err != nil {
			continue
		}
		out[r.VehicleID] = append(out[r.VehicleID], t.UTC())
	}
	for _, ts := range out {
		sort.Slice(ts, func(i, j int) bool { return ts[i].Before(ts[j]) })
	}
	return out
}

// pointsInside возвращает число моментов ts в интервале [from, to].
func pointsInside(ts []time.Time, from, to time.Time) int {
	i := sort.Search(len(ts), func(i int) bool { return !ts[i].Before(from) })
	n := 0
	for ; i < len(ts) && !ts[i].After(to); i++ {
		n++
	}
	return n
}

// meanInterval возвращает средний интервал в секундах между соседними
// моментами ts, пары которых перекрывают [from, to], без разрывов длиннее
// gapS; -1, если таких пар нет.
func meanInterval(ts []time.Time, from, to time.Time) float64 {
	sum, n := 0.0, 0
	for i := 1; i < len(ts); i++ {
		if !ts[i].After(from) || ts[i-1].After(to) {
			continue
		}
		if dt := ts[i].Sub(ts[i-1]).Seconds(); dt <= gapS {
			sum += dt
			n++
		}
	}
	if n == 0 {
		return -1
	}
	return sum / float64(n)
}

// iou возвращает отношение длины пересечения к длине объединения
// полуоткрытых интервалов [a0, a1) и [b0, b1) (формула стр. 52
// спецификации); интервал короче truthTick расширяется до truthTick.
func iou(a0, a1, b0, b1 time.Time) float64 {
	if a1.Sub(a0) < truthTick {
		a1 = a0.Add(truthTick)
	}
	if b1.Sub(b0) < truthTick {
		b1 = b0.Add(truthTick)
	}
	lo, hi := maxTime(a0, b0), minTime(a1, b1)
	if !hi.After(lo) {
		return 0
	}
	union := maxTime(a1, b1).Sub(minTime(a0, b0))
	return hi.Sub(lo).Seconds() / union.Seconds()
}

// pairIoU возвращает IoU истинного схода t (полуоткрытый интервал по
// секундным точкам) и оценки интервала обнаружения d.
func pairIoU(t sim.TruthEvent, d Detection) float64 {
	s, e := d.estimate()
	return iou(t.Start, t.End.Add(truthTick), s, e)
}

// maxTime возвращает более поздний момент.
func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// minTime возвращает более ранний момент.
func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// overlaps сообщает, пересекаются ли интервалы [a0, a1] и [b0, b1].
func overlaps(a0, a1, b0, b1 time.Time) bool { return !a0.After(b1) && !b0.After(a1) }

// ratio возвращает num/den или nil при нулевом знаменателе.
func ratio(num, den float64) *float64 {
	if den == 0 {
		return nil
	}
	v := num / den
	return &v
}

// prf возвращает точность, полноту и F1 по счётчикам; nil - знаменатель
// нулевой.
func prf(tp, fp, fn int) (p, r, f1 *float64) {
	p = ratio(float64(tp), float64(tp+fp))
	r = ratio(float64(tp), float64(tp+fn))
	if p != nil && r != nil {
		v := 0.0
		if *p+*r > 0 {
			v = 2 * *p * *r / (*p + *r)
		}
		f1 = &v
	}
	return p, r, f1
}

// accumulator накапливает счётчики и ошибки для метрик.
type accumulator struct {
	m                     Metrics
	start, end, dur, dist float64
	matchedWithErrors     int
}

// finish вычисляет производные метрики набора.
func (a *accumulator) finish() Metrics {
	m := a.m
	m.FN = m.Observable - m.TP
	m.Precision, m.Recall, m.F1 = prf(m.TP, m.FP, m.FN)
	n := float64(a.matchedWithErrors)
	m.StartMAES, m.EndMAES, m.DurationMAES, m.MaxDistMAEM = ratio(a.start, n), ratio(a.end, n), ratio(a.dur, n), ratio(a.dist, n)
	return m
}

// evaluation - подготовленные данные оценки: истинные сходы и обнаружения,
// упорядоченные по идентификаторам, прочие истинные искажения, базовые
// итоги по сходам без сопоставления, моменты точек по ТС, число рейсов и
// идентификаторы рейсов для бутстрепа.
type evaluation struct {
	cfg       Config
	devs      []sim.TruthEvent
	artifacts []sim.TruthEvent
	outcomes  []TruthOutcome
	dets      []Detection
	obs       map[string][]time.Time
	trips     int
	tripIDs   []string
}

// thresholdResult - сопоставление и метрики при одном пороге IoU, списки
// пар, итогов и ложных срабатываний и счётчики TP, FP, FN по рейсам.
type thresholdResult struct {
	ThresholdReport
	matches  []Match
	outcomes []TruthOutcome
	fps      []FalsePositive
	perTrip  map[string]*[3]int
}

// same сообщает, относятся ли истинный сход t и обнаружение d к одному
// рейсу (или ТС, если рейс одного из них не задан).
func same(t sim.TruthEvent, d Detection) bool {
	if d.TripID != "" && t.TripID != "" {
		return d.TripID == t.TripID
	}
	return d.VehicleID == t.VehicleID
}

// tripKey возвращает единицу бутстрепа: рейс или ТС, если рейс не задан.
func tripKey(trip, vehicle string) string {
	if trip != "" {
		return trip
	}
	return "vehicle:" + vehicle
}

// Evaluate сопоставляет обнаружения dets с истинными сходами из truth
// (события с Deviation = true) и считает метрики. obs - моменты точек по ТС
// (ObservedTimes), по ним определяются наблюдаемость и интервал передачи.
// Пустой VehicleID обнаружения берётся из рейса истины; входной срез не
// изменяется.
//
// Пары строятся только внутри одного рейса (или ТС, если рейс обнаружения
// не задан); пара допустима при IoU не меньше порога, где истина -
// полуоткрытый интервал [Start, End + 1 с), обнаружение - [оценка начала,
// оценка конца), оценки - середины интервалов неопределённости. Среди
// допустимых пар выбирается сопоставление наибольшей мощности, затем
// наибольшей суммарной IoU (matchPairs) отдельно в каждой связной
// компоненте графа допустимых пар; истинные сходы и обнаружения
// упорядочены по идентификаторам, поэтому итог не зависит от порядка входа.
// Ненаблюдаемые сходы (ни одной точки внутри) не сопоставляются и не
// считаются пропуском; несопоставленный сход короче cfg.MinDurationS
// учитывается в Short, а не в FN. Метрики вычисляются при каждом пороге
// сводки, детальные списки и бутстреп - при основном пороге.
func Evaluate(truth []sim.TruthEvent, dets []Detection, obs map[string][]time.Time, cfg Config) Report {
	if cfg.MinIoU <= 0 {
		cfg.MinIoU = DefaultMinIoU
	}
	ev := prepare(truth, dets, obs, cfg)
	rep := Report{Config: cfg, Trips: ev.trips, Detections: len(dets)}
	for i, tau := range cfg.thresholds() {
		res := ev.at(tau)
		if i == 0 {
			res.CI95 = ev.bootstrap(res.perTrip)
			rep.ThresholdReport = res.ThresholdReport
			rep.Matches, rep.Truths, rep.FalsePositives = res.matches, res.outcomes, res.fps
		}
		rep.Thresholds = append(rep.Thresholds, res.ThresholdReport)
	}
	return rep
}

// prepare отбирает истинные сходы и искажения, рейсы и их ТС, заполняет
// ТС обнаружений, упорядочивает сходы и обнаружения по идентификаторам и
// вычисляет наблюдаемость и корзины каждого схода.
func prepare(truth []sim.TruthEvent, dets []Detection, obs map[string][]time.Time, cfg Config) *evaluation {
	ev := &evaluation{cfg: cfg, obs: obs}
	tripVehicle := map[string]string{}
	for _, t := range truth {
		switch {
		case t.Type == sim.TruthTrip:
			tripVehicle[t.TripID] = t.VehicleID
			ev.tripIDs = append(ev.tripIDs, t.TripID)
		case t.Deviation:
			ev.devs = append(ev.devs, t)
		case t.Type == sim.TruthLateral || t.Type == sim.TruthShortcut || t.Type == sim.TruthDrift || t.Type == sim.TruthSpike:
			ev.artifacts = append(ev.artifacts, t)
		}
	}
	sort.Strings(ev.tripIDs)
	ev.trips = len(ev.tripIDs)
	if cfg.Trips > 0 {
		ev.trips = cfg.Trips
	}
	ev.dets = append([]Detection(nil), dets...)
	for i := range ev.dets {
		if ev.dets[i].VehicleID == "" {
			ev.dets[i].VehicleID = tripVehicle[ev.dets[i].TripID]
		}
	}
	sort.SliceStable(ev.devs, func(i, j int) bool { return ev.devs[i].ID < ev.devs[j].ID })
	sort.SliceStable(ev.dets, func(i, j int) bool {
		a, b := ev.dets[i], ev.dets[j]
		if a.TripID != b.TripID {
			return a.TripID < b.TripID
		}
		if a.VehicleID != b.VehicleID {
			return a.VehicleID < b.VehicleID
		}
		return a.ID < b.ID
	})
	ev.outcomes = make([]TruthOutcome, len(ev.devs))
	for i, t := range ev.devs {
		ts := obs[t.VehicleID]
		n := pointsInside(ts, t.Start, t.End)
		cls := ObservableMulti
		switch n {
		case 0:
			cls = ObservableNone
		case 1:
			cls = ObservableSingle
		}
		dur := t.End.Sub(t.Start).Seconds()
		ev.outcomes[i] = TruthOutcome{TruthID: t.ID, Type: t.Type, TripID: t.TripID, Observability: cls, PointsInside: n,
			BelowMinDuration: dur < cfg.MinDurationS, IntervalBin: intervalBin(meanInterval(ts, t.Start, t.End)), DurationBin: durationBin(dur)}
	}
	return ev
}

// assign сопоставляет наблюдаемые истинные сходы с обнаружениями при
// пороге tau и возвращает индекс обнаружения для каждого схода и индекс
// схода для каждого обнаружения (-1 - нет пары). Граф допустимых пар
// разбивается на связные компоненты, в каждой вызывается matchPairs.
func (ev *evaluation) assign(tau float64) ([]int, []int) {
	n, m := len(ev.devs), len(ev.dets)
	truthMatch, detMatch := make([]int, n), make([]int, m)
	for i := range truthMatch {
		truthMatch[i] = -1
	}
	for j := range detMatch {
		detMatch[j] = -1
	}
	parent := make([]int, n+m)
	for i := range parent {
		parent[i] = i
	}
	find := func(x int) int {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	vals := map[[2]int]float64{}
	for i, t := range ev.devs {
		if ev.outcomes[i].Observability == ObservableNone {
			continue
		}
		for j, d := range ev.dets {
			if !same(t, d) {
				continue
			}
			if v := pairIoU(t, d); v >= tau && v > 0 {
				vals[[2]int{i, j}] = v
				if a, b := find(i), find(n+j); a != b {
					parent[a] = b
				}
			}
		}
	}
	rows, cols := map[int][]int{}, map[int][]int{}
	for key := range vals {
		rows[find(key[0])] = nil
	}
	for i := 0; i < n; i++ {
		if r := find(i); hasKey(rows, r) {
			rows[r] = append(rows[r], i)
		}
	}
	for j := 0; j < m; j++ {
		if r := find(n + j); hasKey(rows, r) {
			cols[r] = append(cols[r], j)
		}
	}
	roots := make([]int, 0, len(rows))
	for r := range rows {
		roots = append(roots, r)
	}
	sort.Ints(roots)
	for _, r := range roots {
		mat := make([][]float64, len(rows[r]))
		for a, i := range rows[r] {
			mat[a] = make([]float64, len(cols[r]))
			for b, j := range cols[r] {
				mat[a][b] = vals[[2]int{i, j}]
			}
		}
		for a, b := range matchPairs(mat, tau) {
			if b >= 0 {
				i, j := rows[r][a], cols[r][b]
				truthMatch[i], detMatch[j] = j, i
			}
		}
	}
	return truthMatch, detMatch
}

// hasKey сообщает, есть ли в m ключ k.
func hasKey(m map[int][]int, k int) bool {
	_, ok := m[k]
	return ok
}

// at выполняет сопоставление при пороге tau и считает метрики, разбивки,
// причины ложных срабатываний и счётчики по рейсам.
func (ev *evaluation) at(tau float64) thresholdResult {
	truthMatch, detMatch := ev.assign(tau)
	res := thresholdResult{ThresholdReport: ThresholdReport{MinIoU: tau, FPByReason: map[string]int{}}, perTrip: map[string]*[3]int{}}
	unit := func(key string) *[3]int {
		if res.perTrip[key] == nil {
			res.perTrip[key] = &[3]int{}
		}
		return res.perTrip[key]
	}
	res.outcomes = append([]TruthOutcome(nil), ev.outcomes...)
	matchErr := map[int]Match{}
	for i, j := range truthMatch {
		if j < 0 {
			continue
		}
		t, d := ev.devs[i], ev.dets[j]
		s, e := d.estimate()
		mt := Match{TruthID: t.ID, DetectionID: d.ID, TripID: t.TripID, IoU: pairIoU(t, d),
			StartErrS: s.Sub(t.Start).Seconds(), EndErrS: e.Sub(t.End).Seconds(),
			DurErrS: e.Sub(s).Seconds() - t.End.Sub(t.Start).Seconds(), DistErrM: d.MaxDistanceM - t.MaxDistanceM}
		res.matches = append(res.matches, mt)
		res.outcomes[i].MatchedBy = d.ID
		matchErr[i] = mt
	}
	overall := &accumulator{}
	byInterval, byDuration := map[string]*accumulator{}, map[string]*accumulator{}
	get := func(m map[string]*accumulator, bin string) *accumulator {
		if m[bin] == nil {
			m[bin] = &accumulator{}
		}
		return m[bin]
	}
	for i, o := range res.outcomes {
		for _, acc := range []*accumulator{overall, get(byInterval, o.IntervalBin), get(byDuration, o.DurationBin)} {
			acc.m.Truth++
			if o.Observability == ObservableNone {
				acc.m.Unobservable++
				continue
			}
			if o.BelowMinDuration && truthMatch[i] < 0 {
				acc.m.Short++
				continue
			}
			acc.m.Observable++
			if truthMatch[i] >= 0 {
				mt := matchErr[i]
				acc.m.TP++
				acc.start += math.Abs(mt.StartErrS)
				acc.end += math.Abs(mt.EndErrS)
				acc.dur += math.Abs(mt.DurErrS)
				acc.dist += math.Abs(mt.DistErrM)
				acc.matchedWithErrors++
			}
		}
		if o.Observability == ObservableNone || (o.BelowMinDuration && truthMatch[i] < 0) {
			continue
		}
		u := unit(tripKey(ev.devs[i].TripID, ev.devs[i].VehicleID))
		if truthMatch[i] >= 0 {
			u[0]++
			continue
		}
		u[2]++
		for j, d := range ev.dets {
			if detMatch[j] >= 0 && same(ev.devs[i], d) && overlaps(ev.devs[i].Start, ev.devs[i].End, d.StartEarliest, d.EndLatest) {
				res.MergedTruths++
				break
			}
		}
	}
	fpTrips := map[string]bool{}
	for j, d := range ev.dets {
		if detMatch[j] >= 0 {
			continue
		}
		reason := ev.fpReason(d, truthMatch)
		if reason == FPSplit {
			res.SplitDetections++
		}
		res.FPByReason[reason]++
		s, e := d.estimate()
		fp := FalsePositive{DetectionID: d.ID, TripID: d.TripID, Reason: reason,
			IntervalBin: intervalBin(meanInterval(ev.obs[d.VehicleID], d.StartEarliest, d.EndLatest)), DurationBin: durationBin(e.Sub(s).Seconds())}
		res.fps = append(res.fps, fp)
		for _, acc := range []*accumulator{overall, get(byInterval, fp.IntervalBin), get(byDuration, fp.DurationBin)} {
			acc.m.FP++
		}
		key := tripKey(d.TripID, d.VehicleID)
		unit(key)[1]++
		fpTrips[key] = true
	}
	res.Overall = overall.finish()
	res.FPPer100Trips = ratio(100*float64(res.Overall.FP), float64(ev.trips))
	res.TripsWithFP = len(fpTrips)
	res.TripsWithFPShare = ratio(float64(len(fpTrips)), float64(ev.trips))
	for _, bin := range IntervalBins {
		if acc := byInterval[bin]; acc != nil {
			res.ByInterval = append(res.ByInterval, Stratum{Bin: bin, Metrics: acc.finish()})
		}
	}
	for _, bin := range DurationBins {
		if acc := byDuration[bin]; acc != nil {
			res.ByDuration = append(res.ByDuration, Stratum{Bin: bin, Metrics: acc.finish()})
		}
	}
	return res
}

// fpReason возвращает причину ложного срабатывания d: дробление
// сопоставленного схода или ненаблюдаемый сход по первому перекрытому
// истинному сходу, иначе искажение истины (дрейф, выброс, сход ниже
// порога) по перекрытию интервалов.
func (ev *evaluation) fpReason(d Detection, truthMatch []int) string {
	for i, t := range ev.devs {
		if !same(t, d) || !overlaps(t.Start, t.End, d.StartEarliest, d.EndLatest) {
			continue
		}
		switch {
		case truthMatch[i] >= 0:
			return FPSplit
		case ev.outcomes[i].Observability == ObservableNone:
			return FPUnobservable
		}
		break
	}
	for _, t := range ev.artifacts {
		if !same(t, d) || !overlaps(t.Start, t.End, d.StartEarliest, d.EndLatest) {
			continue
		}
		switch t.Type {
		case sim.TruthDrift:
			return FPDrift
		case sim.TruthSpike:
			return FPSpike
		}
		return FPSubthreshold
	}
	return FPNoTruthReason
}

// bootstrap возвращает 95-процентные интервалы точности, полноты и F1 по
// BootstrapReps выборкам рейсов с возвращением (генератор PCG с зерном
// BootstrapSeed). Единицы выборки - все рейсы истины и рейсы или ТС
// обнаружений вне истины; рейс без событий входит с нулевыми счётчиками.
// Возвращает nil, если единиц выборки нет.
func (ev *evaluation) bootstrap(perTrip map[string]*[3]int) *BootstrapCI {
	units := append([]string(nil), ev.tripIDs...)
	known := map[string]bool{}
	for _, id := range units {
		known[id] = true
	}
	var extra []string
	for key := range perTrip {
		if !known[key] {
			extra = append(extra, key)
		}
	}
	sort.Strings(extra)
	units = append(units, extra...)
	if len(units) == 0 {
		return nil
	}
	counts := make([][3]int, len(units))
	for i, id := range units {
		if c := perTrip[id]; c != nil {
			counts[i] = *c
		}
	}
	r := rand.New(rand.NewPCG(BootstrapSeed, BootstrapSeed))
	var ps, rs, fs []float64
	for range BootstrapReps {
		var tp, fp, fn int
		for range units {
			c := counts[r.IntN(len(units))]
			tp, fp, fn = tp+c[0], fp+c[1], fn+c[2]
		}
		p, rc, f1 := prf(tp, fp, fn)
		if p != nil {
			ps = append(ps, *p)
		}
		if rc != nil {
			rs = append(rs, *rc)
		}
		if f1 != nil {
			fs = append(fs, *f1)
		}
	}
	return &BootstrapCI{Reps: BootstrapReps, Seed: BootstrapSeed, Precision: interval95(ps), Recall: interval95(rs), F1: interval95(fs)}
}

// interval95 возвращает перцентили 2,5 и 97,5 значений vs с линейной
// интерполяцией между порядковыми статистиками; nil - значений нет.
func interval95(vs []float64) *[2]float64 {
	if len(vs) == 0 {
		return nil
	}
	sort.Float64s(vs)
	return &[2]float64{quantile(vs, 0.025), quantile(vs, 0.975)}
}

// quantile возвращает квантиль q упорядоченных значений sorted с линейной
// интерполяцией.
func quantile(sorted []float64, q float64) float64 {
	pos := q * float64(len(sorted)-1)
	lo := int(math.Floor(pos))
	hi := min(lo+1, len(sorted)-1)
	return sorted[lo] + (pos-float64(lo))*(sorted[hi]-sorted[lo])
}
