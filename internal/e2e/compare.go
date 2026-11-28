package e2e

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"transitlab/internal/domain"
)

// EvalTrip - поля рейса отчёта transitlab-eval, нужные для сравнения с
// вердиктом API.
type EvalTrip struct {
	TripID       string     `json:"trip_id"`
	Result       domain.Tri `json:"result"`
	Insufficient bool       `json:"insufficient_evidence"`
	Trace        struct {
		Trace      domain.Tri     `json:"trace"`
		Deviations []domain.Event `json:"deviations"`
	} `json:"trace"`
	Stops    []domain.StopVisit `json:"stops"`
	A        domain.Criterion   `json:"criterion_a"`
	B        domain.Criterion   `json:"criterion_b"`
	Combined domain.Tri         `json:"combined_ab"`
	Reasons  []string           `json:"reason_codes"`
}

// EvalReport - отчёт transitlab-eval: политика и рейсы.
type EvalReport struct {
	Policy domain.Policy `json:"policy"`
	Trips  []EvalTrip    `json:"trips"`
}

// ReadEvalReport читает отчёт transitlab-eval из r.
func ReadEvalReport(r io.Reader) (EvalReport, error) {
	var rep EvalReport
	if err := json.NewDecoder(r).Decode(&rep); err != nil {
		return EvalReport{}, fmt.Errorf("e2e: decode eval report: %w", err)
	}
	return rep, nil
}

// TripComparison - итог сравнения рейса: совпадение и список различающихся
// полей (result, a, b, c, combined, reasons, deviations,
// deviation_bounds, stops, missing).
type TripComparison struct {
	TripID string   `json:"trip_id"`
	Equal  bool     `json:"equal"`
	Diff   []string `json:"diff,omitempty"`
	API    string   `json:"api"`
	Eval   string   `json:"eval"`
}

// CompareEval сравнивает вердикты API verdicts с рейсами отчёта rep по
// итогу, состояниям критериев A, B, C и их объединения, множеству кодов
// причин, числу и границам подтверждённых сходов (до секунды) и статусам
// и фактическим временам остановок. Возвращает сравнения в порядке
// отчёта.
func CompareEval(rep EvalReport, verdicts map[string]domain.Verdict) []TripComparison {
	out := make([]TripComparison, 0, len(rep.Trips))
	for _, et := range rep.Trips {
		cmp := TripComparison{TripID: et.TripID, Eval: evalSummary(et)}
		v, ok := verdicts[et.TripID]
		if !ok {
			cmp.Diff = []string{"missing"}
			out = append(out, cmp)
			continue
		}
		cmp.API = verdictSummary(v)
		var diff []string
		check := func(name string, equal bool) {
			if !equal {
				diff = append(diff, name)
			}
		}
		check("result", v.Result == et.Result)
		check("a", v.A.State == et.A.State)
		check("b", v.B.State == et.B.State)
		check("c", v.C.State == et.Trace.Trace)
		check("combined", v.Combined == et.Combined)
		check("reasons", strings.Join(sortedSet(v.ReasonCodes), ",") == strings.Join(sortedSet(et.Reasons), ","))
		apiDev := offRoute(v.Violations)
		check("deviations", len(apiDev) == len(et.Trace.Deviations))
		if len(apiDev) == len(et.Trace.Deviations) {
			check("deviation_bounds", boundsEqual(apiDev, et.Trace.Deviations))
		}
		check("stops", stopsEqual(v.Stops, et.Stops))
		cmp.Diff = diff
		cmp.Equal = len(diff) == 0
		out = append(out, cmp)
	}
	return out
}

// verdictSummary возвращает строку "итог A/B/C причины сходы" вердикта.
func verdictSummary(v domain.Verdict) string {
	return fmt.Sprintf("%s A=%s B=%s C=%s [%s] dev=%d", v.Result, v.A.State, v.B.State, v.C.State,
		strings.Join(sortedSet(v.ReasonCodes), ","), len(offRoute(v.Violations)))
}

// evalSummary возвращает ту же строку для рейса отчёта transitlab-eval.
func evalSummary(t EvalTrip) string {
	return fmt.Sprintf("%s A=%s B=%s C=%s [%s] dev=%d", t.Result, t.A.State, t.B.State, t.Trace.Trace,
		strings.Join(sortedSet(t.Reasons), ","), len(t.Trace.Deviations))
}

// offRoute возвращает подтверждённые события OFF_ROUTE из evs по началу.
func offRoute(evs []domain.Event) []domain.Event {
	var out []domain.Event
	for _, e := range evs {
		if e.Type == domain.EventOffRoute && e.Confirmed {
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Start.Earliest.Before(out[j].Start.Earliest) })
	return out
}

// boundsEqual сравнивает границы событий a и b попарно с точностью до
// секунды.
func boundsEqual(a, b []domain.Event) bool {
	b = append([]domain.Event(nil), b...)
	sort.SliceStable(b, func(i, j int) bool { return b[i].Start.Earliest.Before(b[j].Start.Earliest) })
	for i := range a {
		for _, pair := range [][2]time.Time{
			{a[i].Start.Earliest, b[i].Start.Earliest}, {a[i].Start.Latest, b[i].Start.Latest},
			{a[i].End.Earliest, b[i].End.Earliest}, {a[i].End.Latest, b[i].End.Latest},
		} {
			if !pair[0].Truncate(time.Second).Equal(pair[1].Truncate(time.Second)) {
				return false
			}
		}
	}
	return true
}

// stopsEqual сравнивает статусы и фактические времена посещений остановок
// a и b по порядку вхождений.
func stopsEqual(a, b []domain.StopVisit) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Seq != b[i].Seq || a[i].Status != b[i].Status {
			return false
		}
		if (a[i].ActualTime == nil) != (b[i].ActualTime == nil) {
			return false
		}
		if a[i].ActualTime != nil && !a[i].ActualTime.Equal(*b[i].ActualTime) {
			return false
		}
	}
	return true
}

// sortedSet возвращает отсортированные уникальные значения list.
func sortedSet(list []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range list {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}
