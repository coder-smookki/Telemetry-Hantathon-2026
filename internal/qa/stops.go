package qa

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"sort"
	"time"

	"transitlab/internal/sim"
)

// Статусы вхождения остановки в оценке: статусы ядра (domain.VisitStatus)
// и NO_RECORD - у истинного вхождения нет результата проверки (рейс без
// вердикта или без этой остановки).
const (
	StopOnTime     = "ON_TIME"
	StopEarly      = "EARLY"
	StopLate       = "LATE"
	StopNoSchedule = "VISITED_NO_SCHEDULE"
	StopMissed     = "MISSED"
	StopPending    = "PENDING"
	StopUnknown    = "UNKNOWN"
	StopNoRecord   = "NO_RECORD"
)

// StopDetection - результат проверки вхождения остановки из вердикта или
// отчёта: рейс, номер вхождения, остановка, признак КП, статус и
// фактическое время.
type StopDetection struct {
	TripID     string     `json:"trip_id"`
	Seq        int        `json:"seq"`
	StopID     string     `json:"stop_id"`
	Checkpoint bool       `json:"is_checkpoint"`
	Status     string     `json:"status"`
	ActualTime *time.Time `json:"actual_time,omitempty"`
}

// StopConfig - допуски раннего и позднего посещения в секундах (граница
// включительно), по которым статус истинного посещения выводится из
// планового времени.
type StopConfig struct {
	EarlyToleranceS int `json:"early_tolerance_s"`
	LateToleranceS  int `json:"late_tolerance_s"`
}

// DefaultStopConfig возвращает допуски заказчика: 600 с раньше и 900 с
// позже планового времени.
func DefaultStopConfig() StopConfig { return StopConfig{EarlyToleranceS: 600, LateToleranceS: 900} }

// StopMetrics - метрики проверки остановок по набору истинных вхождений.
// WithRecord - вхождения, для которых есть результат проверки; Agree -
// совпадения статуса с истиной; Undecided - результат UNKNOWN или PENDING.
// StatusAccuracy = Agree / WithRecord, DecidedAccuracy = Agree /
// (WithRecord - Undecided). Факт посещения (статус ON_TIME, EARLY, LATE
// или VISITED_NO_SCHEDULE) против истинного посещения по радиусу: VisitTP,
// VisitFP (посещение без истинного), VisitFN (MISSED при истинном
// посещении), VisitTN; неопределённые результаты в них не входят. Ошибка
// времени - фактическое время минус истинное время посещения по
// вхождениям, посещённым и по истине, и по результату: число, средняя
// ошибка со знаком, MAE, медиана, 95-й перцентиль и максимум модуля.
// Отношения и статистики равны nil при пустом знаменателе.
type StopMetrics struct {
	Stops           int      `json:"stops"`
	WithRecord      int      `json:"with_record"`
	Agree           int      `json:"status_agree"`
	Undecided       int      `json:"undecided"`
	StatusAccuracy  *float64 `json:"status_accuracy"`
	DecidedAccuracy *float64 `json:"decided_accuracy"`
	VisitTP         int      `json:"visit_tp"`
	VisitFP         int      `json:"visit_fp"`
	VisitFN         int      `json:"visit_fn"`
	VisitTN         int      `json:"visit_tn"`
	VisitPrecision  *float64 `json:"visit_precision"`
	VisitRecall     *float64 `json:"visit_recall"`
	TimingN         int      `json:"timing_n"`
	TimingMeanS     *float64 `json:"timing_mean_error_s"`
	TimingMAES      *float64 `json:"timing_mae_s"`
	TimingP50AbsS   *float64 `json:"timing_p50_abs_s"`
	TimingP95AbsS   *float64 `json:"timing_p95_abs_s"`
	TimingMaxAbsS   *float64 `json:"timing_max_abs_s"`
}

// StopMismatch - вхождение, статус которого не совпал с истиной.
type StopMismatch struct {
	TripID      string     `json:"trip_id"`
	Seq         int        `json:"seq"`
	Truth       string     `json:"truth"`
	Detected    string     `json:"detected"`
	TruthTime   *time.Time `json:"truth_time,omitempty"`
	DetectedAt  *time.Time `json:"detected_time,omitempty"`
	MinDistance float64    `json:"min_distance_m"`
}

// StopReport - итог оценки остановок: все вхождения, только КП, начальные
// остановки (время отправления) и прочие остановки (время прибытия),
// матрица статусов истина -> результат и список расхождений статуса.
type StopReport struct {
	Config      StopConfig                `json:"config"`
	All         StopMetrics               `json:"all"`
	Checkpoints StopMetrics               `json:"checkpoints"`
	Origins     StopMetrics               `json:"origins"`
	Arrivals    StopMetrics               `json:"arrivals"`
	Confusion   map[string]map[string]int `json:"confusion"`
	Mismatches  []StopMismatch            `json:"mismatches"`
}

// TruthStatus возвращает статус истинного вхождения st при допусках cfg:
// MISSED без истинного посещения, VISITED_NO_SCHEDULE без планового
// времени, иначе ON_TIME, EARLY или LATE по разности истинного и планового
// времени без округления.
func TruthStatus(st sim.TruthStop, cfg StopConfig) string {
	switch {
	case st.VisitAt == nil:
		return StopMissed
	case st.PlannedAt == nil:
		return StopNoSchedule
	}
	d := st.VisitAt.Sub(*st.PlannedAt).Seconds()
	switch {
	case d < -float64(cfg.EarlyToleranceS):
		return StopEarly
	case d > float64(cfg.LateToleranceS):
		return StopLate
	}
	return StopOnTime
}

// visited сообщает, означает ли статус проверки посещение остановки.
func visited(status string) bool {
	switch status {
	case StopOnTime, StopEarly, StopLate, StopNoSchedule:
		return true
	}
	return false
}

// stopAcc накапливает счётчики и ошибки времени одного набора вхождений.
type stopAcc struct {
	m    StopMetrics
	errs []float64
}

// add учитывает вхождение с истинным статусом truth, результатом det и
// ошибкой времени errS (nil - нет пары времён).
func (a *stopAcc) add(truth, det string, errS *float64) {
	a.m.Stops++
	if det == StopNoRecord {
		return
	}
	a.m.WithRecord++
	if det == truth {
		a.m.Agree++
	}
	if det == StopUnknown || det == StopPending {
		a.m.Undecided++
	} else {
		switch tv, dv := truth != StopMissed, visited(det); {
		case tv && dv:
			a.m.VisitTP++
		case !tv && dv:
			a.m.VisitFP++
		case tv && !dv:
			a.m.VisitFN++
		default:
			a.m.VisitTN++
		}
	}
	if errS != nil {
		a.errs = append(a.errs, *errS)
	}
}

// finish вычисляет отношения и статистики ошибки времени.
func (a *stopAcc) finish() StopMetrics {
	m := a.m
	m.StatusAccuracy = ratio(float64(m.Agree), float64(m.WithRecord))
	m.DecidedAccuracy = ratio(float64(m.Agree), float64(m.WithRecord-m.Undecided))
	m.VisitPrecision = ratio(float64(m.VisitTP), float64(m.VisitTP+m.VisitFP))
	m.VisitRecall = ratio(float64(m.VisitTP), float64(m.VisitTP+m.VisitFN))
	m.TimingN = len(a.errs)
	if len(a.errs) == 0 {
		return m
	}
	sum, abs := 0.0, make([]float64, len(a.errs))
	for i, e := range a.errs {
		sum += e
		abs[i] = math.Abs(e)
	}
	sort.Float64s(abs)
	mae := 0.0
	for _, v := range abs {
		mae += v
	}
	n := float64(len(abs))
	m.TimingMeanS, m.TimingMAES = ratio(sum, n), ratio(mae, n)
	p50, p95, mx := quantile(abs, 0.5), quantile(abs, 0.95), abs[len(abs)-1]
	m.TimingP50AbsS, m.TimingP95AbsS, m.TimingMaxAbsS = &p50, &p95, &mx
	return m
}

// EvaluateStops сравнивает результаты проверки остановок dets с истинными
// вхождениями truth (симулятор, правило радиуса) по ключу (рейс, номер
// вхождения). Истинный статус выводится TruthStatus с допусками cfg;
// вхождение без результата получает NO_RECORD, результаты для вхождений
// без истины не учитываются. Повтор результата для того же ключа
// игнорируется.
func EvaluateStops(truth []sim.TruthStop, dets []StopDetection, cfg StopConfig) StopReport {
	type key struct {
		trip string
		seq  int
	}
	byKey := map[key]StopDetection{}
	for _, d := range dets {
		k := key{d.TripID, d.Seq}
		if _, ok := byKey[k]; !ok {
			byKey[k] = d
		}
	}
	rep := StopReport{Config: cfg, Confusion: map[string]map[string]int{}}
	var all, cps, origins, arrivals stopAcc
	for _, st := range truth {
		ts := TruthStatus(st, cfg)
		ds := StopNoRecord
		d, ok := byKey[key{st.TripID, st.Seq}]
		if ok {
			ds = d.Status
		}
		if rep.Confusion[ts] == nil {
			rep.Confusion[ts] = map[string]int{}
		}
		rep.Confusion[ts][ds]++
		var errS *float64
		if ok && st.VisitAt != nil && d.ActualTime != nil && visited(ds) {
			e := d.ActualTime.Sub(*st.VisitAt).Seconds()
			errS = &e
		}
		accs := []*stopAcc{&all}
		if st.Checkpoint {
			accs = append(accs, &cps)
		}
		if st.Origin {
			accs = append(accs, &origins)
		} else {
			accs = append(accs, &arrivals)
		}
		for _, a := range accs {
			a.add(ts, ds, errS)
		}
		if ds != ts {
			mm := StopMismatch{TripID: st.TripID, Seq: st.Seq, Truth: ts, Detected: ds, TruthTime: st.VisitAt, MinDistance: st.MinDistanceM}
			if ok {
				mm.DetectedAt = d.ActualTime
			}
			rep.Mismatches = append(rep.Mismatches, mm)
		}
	}
	rep.All, rep.Checkpoints, rep.Origins, rep.Arrivals = all.finish(), cps.finish(), origins.finish(), arrivals.finish()
	return rep
}

// ReadTruthStops читает truth_stops.json симулятора.
func ReadTruthStops(r io.Reader) ([]sim.TruthStop, error) {
	var stops []sim.TruthStop
	if err := json.NewDecoder(r).Decode(&stops); err != nil {
		return nil, fmt.Errorf("qa: decode truth stops: %w", err)
	}
	return stops, nil
}

// ParseStopVisits извлекает результаты проверки остановок из JSON
// вердикта, массива вердиктов, отчёта transitlab-eval или документа
// обнаружений transitlab-qa: элементы массивов stops с полями seq и status.
// Рейс берётся из trip_id ближайшего внешнего объекта. Повтор (рейс, номер
// вхождения) учитывается один раз. Ошибка - неразборный JSON или неверный
// формат actual_time.
func ParseStopVisits(r io.Reader) ([]StopDetection, error) {
	var doc any
	if err := json.NewDecoder(r).Decode(&doc); err != nil {
		return nil, fmt.Errorf("qa: decode stop visits: %w", err)
	}
	var out []StopDetection
	seen := map[string]bool{}
	var walk func(v any, trip string) error
	walk = func(v any, trip string) error {
		switch x := v.(type) {
		case []any:
			for _, e := range x {
				if err := walk(e, trip); err != nil {
					return err
				}
			}
		case map[string]any:
			if s, ok := x["trip_id"].(string); ok && s != "" {
				trip = s
			}
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				list, isList := x[k].([]any)
				if k != "stops" || !isList {
					if err := walk(x[k], trip); err != nil {
						return err
					}
					continue
				}
				for _, e := range list {
					m, _ := e.(map[string]any)
					d, ok, err := stopVisit(m, trip)
					if err != nil {
						return err
					}
					if id := fmt.Sprintf("%s\x1f%d", d.TripID, d.Seq); ok && !seen[id] {
						seen[id] = true
						out = append(out, d)
					}
				}
			}
		}
		return nil
	}
	if err := walk(doc, ""); err != nil {
		return nil, err
	}
	return out, nil
}

// stopVisit разбирает объект результата проверки вхождения; второе
// значение false, если у объекта нет seq или status (например, вхождение
// плана).
func stopVisit(m map[string]any, trip string) (StopDetection, bool, error) {
	seq, okSeq := m["seq"].(float64)
	status, okStatus := m["status"].(string)
	if !okSeq || !okStatus || status == "" {
		return StopDetection{}, false, nil
	}
	d := StopDetection{TripID: trip, Seq: int(seq), Status: status}
	d.StopID, _ = m["stop_id"].(string)
	d.Checkpoint, _ = m["is_checkpoint"].(bool)
	if s, ok := m["actual_time"].(string); ok && s != "" {
		t, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			return d, false, fmt.Errorf("qa: trip %s stop %d actual_time: %w", trip, d.Seq, err)
		}
		t = t.UTC()
		d.ActualTime = &t
	}
	return d, true, nil
}
