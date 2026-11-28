// Package qa оценивает качество обнаружения сходов с трассы по истине
// симулятора: однозначно сопоставляет обнаруженные события OFF_ROUTE с
// истинными сходами по перекрытию во времени (IoU), считает точность,
// полноту, F1, ложные срабатывания на 100 рейсов и ошибки границ и
// расстояния, с разбивкой по интервалу передачи точек и длительности
// события. Сход, целиком лежащий между двумя соседними точками GPS,
// считается ненаблюдаемым и не входит в пропуски (сценарий U08).
package qa

import (
	"math"
	"sort"
	"time"

	"transitlab/internal/sim"
)

// DefaultMinIoU - минимальное перекрытие IoU для сопоставления по умолчанию.
const DefaultMinIoU = 0.1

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

// Config - параметры оценки: минимальное IoU для сопоставления, число
// рейсов для нормировки ложных срабатываний (0 - по числу рейсов в истине) и
// минимальная длительность истинного схода MinDurationS в секундах (порог
// удержания политики): более короткий несопоставленный сход не считается
// пропуском и учитывается в Short.
type Config struct {
	MinIoU       float64 `json:"min_iou"`
	Trips        int     `json:"trips"`
	MinDurationS float64 `json:"min_duration_s"`
}

// Match - сопоставленная пара: IoU, ошибки начала и конца в секундах
// (оценка минус истина) и ошибка наибольшего расстояния в метрах.
type Match struct {
	TruthID     string  `json:"truth_id"`
	DetectionID string  `json:"detection_id"`
	TripID      string  `json:"trip_id"`
	IoU         float64 `json:"iou"`
	StartErrS   float64 `json:"start_error_s"`
	EndErrS     float64 `json:"end_error_s"`
	DistErrM    float64 `json:"max_distance_error_m"`
}

// TruthOutcome - итог по истинному сходу: класс наблюдаемости, число точек
// внутри схода, признак длительности меньше Config.MinDurationS, корзины
// интервала и длительности и сопоставленное событие.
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
	MaxDistMAEM  *float64 `json:"max_distance_mae_m"`
}

// Stratum - метрики одной корзины разбивки.
type Stratum struct {
	Bin string `json:"bin"`
	Metrics
}

// Report - итог оценки. FPPer100Trips - ложные срабатывания на 100 рейсов;
// SplitDetections - лишние обнаружения внутри уже сопоставленного схода;
// MergedTruths - истинные сходы, не получившие пару, потому что их
// перекрыло обнаружение, сопоставленное с другим сходом.
type Report struct {
	Config          Config          `json:"config"`
	Trips           int             `json:"trips"`
	Detections      int             `json:"detections"`
	Overall         Metrics         `json:"overall"`
	FPPer100Trips   *float64        `json:"fp_per_100_trips"`
	SplitDetections int             `json:"split_detections"`
	MergedTruths    int             `json:"merged_truths"`
	FPByReason      map[string]int  `json:"fp_by_reason"`
	ByInterval      []Stratum       `json:"by_interval"`
	ByDuration      []Stratum       `json:"by_duration"`
	Matches         []Match         `json:"matches"`
	Truths          []TruthOutcome  `json:"truths"`
	FalsePositives  []FalsePositive `json:"false_positives"`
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
// интервалов [a0, a1] и [b0, b1]; интервал короче 1 с расширяется до 1 с
// (шаг истинной траектории).
func iou(a0, a1, b0, b1 time.Time) float64 {
	if a1.Sub(a0) < time.Second {
		a1 = a0.Add(time.Second)
	}
	if b1.Sub(b0) < time.Second {
		b1 = b0.Add(time.Second)
	}
	lo, hi := maxTime(a0, b0), minTime(a1, b1)
	if !hi.After(lo) {
		return 0
	}
	union := maxTime(a1, b1).Sub(minTime(a0, b0))
	return hi.Sub(lo).Seconds() / union.Seconds()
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

// accumulator накапливает счётчики и ошибки для метрик.
type accumulator struct {
	m                 Metrics
	start, end, dist  float64
	matchedWithErrors int
}

// finish вычисляет производные метрики набора.
func (a *accumulator) finish() Metrics {
	m := a.m
	m.FN = m.Observable - m.TP
	m.Precision = ratio(float64(m.TP), float64(m.TP+m.FP))
	m.Recall = ratio(float64(m.TP), float64(m.TP+m.FN))
	if m.Precision != nil && m.Recall != nil {
		p, r := *m.Precision, *m.Recall
		f1 := 0.0
		if p+r > 0 {
			f1 = 2 * p * r / (p + r)
		}
		m.F1 = &f1
	}
	n := float64(a.matchedWithErrors)
	m.StartMAES, m.EndMAES, m.MaxDistMAEM = ratio(a.start, n), ratio(a.end, n), ratio(a.dist, n)
	return m
}

// Evaluate сопоставляет обнаружения dets с истинными сходами из truth
// (события с Deviation = true) и считает метрики. obs - моменты точек по ТС
// (ObservedTimes), по ним определяются наблюдаемость и интервал передачи.
// Пустой VehicleID обнаружения берётся из рейса истины; входной срез не
// изменяется.
// Несопоставленный сход короче cfg.MinDurationS учитывается в Short, а не
// в FN. Пары строятся только внутри одного рейса (или ТС, если рейс обнаружения
// не задан) с IoU не меньше cfg.MinIoU по интервалу обнаружения
// [StartEarliest, EndLatest] и выбираются жадно по убыванию IoU, так что
// каждый сход и каждое обнаружение входят не более чем в одну пару.
// Ненаблюдаемые сходы (ни одной точки внутри) не сопоставляются и не
// считаются пропуском.
func Evaluate(truth []sim.TruthEvent, dets []Detection, obs map[string][]time.Time, cfg Config) Report {
	if cfg.MinIoU <= 0 {
		cfg.MinIoU = DefaultMinIoU
	}
	tripVehicle := map[string]string{}
	trips := 0
	var devs, artifacts []sim.TruthEvent
	for _, ev := range truth {
		switch {
		case ev.Type == sim.TruthTrip:
			tripVehicle[ev.TripID] = ev.VehicleID
			trips++
		case ev.Deviation:
			devs = append(devs, ev)
		case ev.Type == sim.TruthLateral || ev.Type == sim.TruthShortcut || ev.Type == sim.TruthDrift || ev.Type == sim.TruthSpike:
			artifacts = append(artifacts, ev)
		}
	}
	if cfg.Trips > 0 {
		trips = cfg.Trips
	}
	rep := Report{Config: cfg, Trips: trips, Detections: len(dets), FPByReason: map[string]int{}}
	dets = append([]Detection(nil), dets...)
	for i := range dets {
		if dets[i].VehicleID == "" {
			dets[i].VehicleID = tripVehicle[dets[i].TripID]
		}
	}
	outcomes := make([]TruthOutcome, len(devs))
	for i, ev := range devs {
		ts := obs[ev.VehicleID]
		n := pointsInside(ts, ev.Start, ev.End)
		cls := ObservableMulti
		switch n {
		case 0:
			cls = ObservableNone
		case 1:
			cls = ObservableSingle
		}
		dur := ev.End.Sub(ev.Start).Seconds()
		outcomes[i] = TruthOutcome{TruthID: ev.ID, Type: ev.Type, TripID: ev.TripID, Observability: cls, PointsInside: n,
			BelowMinDuration: dur < cfg.MinDurationS, IntervalBin: intervalBin(meanInterval(ts, ev.Start, ev.End)), DurationBin: durationBin(dur)}
	}
	same := func(ev sim.TruthEvent, d Detection) bool {
		if d.TripID != "" && ev.TripID != "" {
			return d.TripID == ev.TripID
		}
		return d.VehicleID == ev.VehicleID
	}
	type pair struct {
		t, d int
		iou  float64
	}
	var pairs []pair
	for i, ev := range devs {
		if outcomes[i].Observability == ObservableNone {
			continue
		}
		for j, d := range dets {
			if !same(ev, d) {
				continue
			}
			if v := iou(ev.Start, ev.End, d.StartEarliest, d.EndLatest); v >= cfg.MinIoU {
				pairs = append(pairs, pair{i, j, v})
			}
		}
	}
	sort.SliceStable(pairs, func(a, b int) bool {
		if pairs[a].iou != pairs[b].iou {
			return pairs[a].iou > pairs[b].iou
		}
		if pairs[a].t != pairs[b].t {
			return pairs[a].t < pairs[b].t
		}
		return pairs[a].d < pairs[b].d
	})
	truthMatch := make([]int, len(devs))
	detMatch := make([]int, len(dets))
	for i := range truthMatch {
		truthMatch[i] = -1
	}
	for j := range detMatch {
		detMatch[j] = -1
	}
	for _, p := range pairs {
		if truthMatch[p.t] >= 0 || detMatch[p.d] >= 0 {
			continue
		}
		truthMatch[p.t], detMatch[p.d] = p.d, p.t
		ev, d := devs[p.t], dets[p.d]
		s, e := d.estimate()
		rep.Matches = append(rep.Matches, Match{TruthID: ev.ID, DetectionID: d.ID, TripID: ev.TripID, IoU: p.iou,
			StartErrS: s.Sub(ev.Start).Seconds(), EndErrS: e.Sub(ev.End).Seconds(), DistErrM: d.MaxDistanceM - ev.MaxDistanceM})
		outcomes[p.t].MatchedBy = d.ID
	}
	overall := &accumulator{}
	byInterval, byDuration := map[string]*accumulator{}, map[string]*accumulator{}
	get := func(m map[string]*accumulator, bin string) *accumulator {
		if m[bin] == nil {
			m[bin] = &accumulator{}
		}
		return m[bin]
	}
	matchErr := map[string]Match{}
	for _, m := range rep.Matches {
		matchErr[m.TruthID] = m
	}
	for i, o := range outcomes {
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
				m := matchErr[o.TruthID]
				acc.m.TP++
				acc.start += math.Abs(m.StartErrS)
				acc.end += math.Abs(m.EndErrS)
				acc.dist += math.Abs(m.DistErrM)
				acc.matchedWithErrors++
			}
		}
		if truthMatch[i] < 0 && o.Observability != ObservableNone && !o.BelowMinDuration {
			for j, d := range dets {
				if detMatch[j] >= 0 && same(devs[i], d) && overlaps(devs[i].Start, devs[i].End, d.StartEarliest, d.EndLatest) {
					rep.MergedTruths++
					break
				}
			}
		}
	}
	for j, d := range dets {
		if detMatch[j] >= 0 {
			continue
		}
		reason := FPNoTruthReason
		for i, ev := range devs {
			if same(ev, d) && overlaps(ev.Start, ev.End, d.StartEarliest, d.EndLatest) {
				if truthMatch[i] >= 0 {
					reason = FPSplit
				} else if outcomes[i].Observability == ObservableNone {
					reason = FPUnobservable
				}
				break
			}
		}
		if reason == FPNoTruthReason {
			for _, ev := range artifacts {
				if same(ev, d) && overlaps(ev.Start, ev.End, d.StartEarliest, d.EndLatest) {
					switch ev.Type {
					case sim.TruthDrift:
						reason = FPDrift
					case sim.TruthSpike:
						reason = FPSpike
					default:
						reason = FPSubthreshold
					}
					break
				}
			}
		}
		if reason == FPSplit {
			rep.SplitDetections++
		}
		rep.FPByReason[reason]++
		s, e := d.estimate()
		fp := FalsePositive{DetectionID: d.ID, TripID: d.TripID, Reason: reason,
			IntervalBin: intervalBin(meanInterval(obs[d.VehicleID], d.StartEarliest, d.EndLatest)), DurationBin: durationBin(e.Sub(s).Seconds())}
		rep.FalsePositives = append(rep.FalsePositives, fp)
		for _, acc := range []*accumulator{overall, get(byInterval, fp.IntervalBin), get(byDuration, fp.DurationBin)} {
			acc.m.FP++
		}
	}
	rep.Overall = overall.finish()
	rep.FPPer100Trips = ratio(100*float64(rep.Overall.FP), float64(trips))
	for _, bin := range IntervalBins {
		if acc := byInterval[bin]; acc != nil {
			rep.ByInterval = append(rep.ByInterval, Stratum{Bin: bin, Metrics: acc.finish()})
		}
	}
	for _, bin := range DurationBins {
		if acc := byDuration[bin]; acc != nil {
			rep.ByDuration = append(rep.ByDuration, Stratum{Bin: bin, Metrics: acc.finish()})
		}
	}
	rep.Truths = outcomes
	return rep
}
