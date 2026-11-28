package engine

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"transitlab/internal/domain"
)

// Decision - каноническое содержание решения по рейсу: то, изменение чего
// создаёт новую ревизию. Не включает номер ревизии, время оценки,
// InputRevision и InputWatermark, поэтому одна лишь новая точка без
// изменения решения ревизию не создаёт. Stops - "seq:status" по порядку
// вхождений; Violations - отсортированные ключи нарушений с границами,
// округлёнными до секунды.
type Decision struct {
	Lifecycle        domain.Lifecycle     `json:"lifecycle"`
	Status           domain.VerdictStatus `json:"status"`
	Result           domain.Tri           `json:"result"`
	ReasonCodes      []string             `json:"reason_codes"`
	A                domain.Tri           `json:"a"`
	B                domain.Tri           `json:"b"`
	C                domain.Tri           `json:"c"`
	Stops            []string             `json:"stops"`
	Violations       []string             `json:"violations"`
	EvidenceComplete bool                 `json:"evidence_complete"`
}

// Canonical возвращает каноническое содержание решения вердикта v.
func Canonical(v domain.Verdict) Decision {
	d := Decision{
		Lifecycle:        v.Lifecycle,
		Status:           v.Status,
		Result:           v.Result,
		ReasonCodes:      append([]string{}, v.ReasonCodes...),
		A:                v.A.State,
		B:                v.B.State,
		C:                v.C.State,
		Stops:            make([]string, 0, len(v.Stops)),
		Violations:       make([]string, 0, len(v.Violations)),
		EvidenceComplete: v.EvidenceComplete,
	}
	for _, s := range v.Stops {
		d.Stops = append(d.Stops, fmt.Sprintf("%d:%s", s.Seq, s.Status))
	}
	for _, ev := range v.Violations {
		d.Violations = append(d.Violations, violationKey(ev))
	}
	sort.Strings(d.Violations)
	return d
}

// Equal сообщает, совпадают ли канонические содержания решений.
func (d Decision) Equal(o Decision) bool {
	return d.Lifecycle == o.Lifecycle && d.Status == o.Status && d.Result == o.Result &&
		d.A == o.A && d.B == o.B && d.C == o.C && d.EvidenceComplete == o.EvidenceComplete &&
		slices.Equal(d.ReasonCodes, o.ReasonCodes) && slices.Equal(d.Stops, o.Stops) &&
		slices.Equal(d.Violations, o.Violations)
}

// violationKey - ключ нарушения: тип, вхождение остановки и границы начала
// и конца, округлённые до секунды.
func violationKey(ev domain.Event) string {
	seq := "-"
	if ev.StopSeq != nil {
		seq = fmt.Sprint(*ev.StopSeq)
	}
	r := func(t time.Time) string { return t.Round(time.Second).UTC().Format(time.RFC3339) }
	return strings.Join([]string{string(ev.Type), seq, r(ev.Start.Earliest), r(ev.Start.Latest), r(ev.End.Earliest), r(ev.End.Latest)}, "|")
}

// changeReason описывает причину новой ревизии v относительно предыдущей
// prev (had = false - ревизий не было): источник изменения (новые или
// поздние данные, завершение рейса) и список изменений вида
// "OFF_ROUTE added", "PASS->FAIL", "PROVISIONAL->FINAL".
func changeReason(prev domain.Verdict, had bool, v domain.Verdict, m dirtyMark) string {
	var trigger []string
	if m.finish {
		trigger = append(trigger, "trip finished")
	}
	switch {
	case m.late:
		trigger = append(trigger, "late data")
	case m.data:
		trigger = append(trigger, "new data")
	}
	if len(trigger) == 0 {
		trigger = append(trigger, "recompute")
	}
	head := strings.Join(trigger, ", ")
	if !had {
		return head + ": initial evaluation"
	}
	p, n := Canonical(prev), Canonical(v)
	var changes []string
	added, removed := diffTypes(p.Violations, n.Violations)
	for _, t := range added {
		changes = append(changes, t+" added")
	}
	for _, t := range removed {
		changes = append(changes, t+" removed")
	}
	if p.Lifecycle != n.Lifecycle {
		changes = append(changes, fmt.Sprintf("%s->%s", p.Lifecycle, n.Lifecycle))
	}
	if p.Status != n.Status {
		changes = append(changes, fmt.Sprintf("%s->%s", p.Status, n.Status))
	}
	if p.Result != n.Result {
		changes = append(changes, fmt.Sprintf("%s->%s", p.Result, n.Result))
	}
	for _, c := range []struct {
		name     string
		old, new domain.Tri
	}{{"A", p.A, n.A}, {"B", p.B, n.B}, {"C", p.C, n.C}} {
		if c.old != c.new {
			changes = append(changes, fmt.Sprintf("%s %s->%s", c.name, c.old, c.new))
		}
	}
	if !slices.Equal(p.ReasonCodes, n.ReasonCodes) {
		changes = append(changes, "reasons ["+strings.Join(p.ReasonCodes, ",")+"]->["+strings.Join(n.ReasonCodes, ",")+"]")
	}
	if !slices.Equal(p.Stops, n.Stops) {
		changes = append(changes, "stop statuses changed")
	}
	if p.EvidenceComplete != n.EvidenceComplete {
		changes = append(changes, fmt.Sprintf("evidence complete %t->%t", p.EvidenceComplete, n.EvidenceComplete))
	}
	if len(changes) == 0 {
		changes = append(changes, "violation bounds changed")
	}
	return head + ": " + strings.Join(changes, "; ")
}

// diffTypes возвращает типы нарушений, число которых выросло (added) или
// уменьшилось (removed) между наборами ключей old и new, по возрастанию.
func diffTypes(old, new []string) (added, removed []string) {
	count := func(keys []string) map[string]int {
		m := map[string]int{}
		for _, k := range keys {
			m[strings.SplitN(k, "|", 2)[0]]++
		}
		return m
	}
	o, n := count(old), count(new)
	for t, c := range n {
		if c > o[t] {
			added = append(added, t)
		}
	}
	for t, c := range o {
		if c > n[t] {
			removed = append(removed, t)
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	return added, removed
}
