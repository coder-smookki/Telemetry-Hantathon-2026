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
// InputRevision, InputWatermark и покрытие, поэтому одна лишь новая точка
// без изменения решения ревизию не создаёт. Stops - "seq:status" по порядку
// вхождений; Violations - отсортированные ключи нарушений с границами,
// округлёнными до секунды.
//
// Evidence - отсортированные ключи событий контроля, на которые
// диспетчер опирается при разборе рейса, хотя они сами не причина
// незачёта: разрыв наблюдений (OBSERVATION_GAP) с границами начала и конца
// и критическая стоянка (LONG_DWELL) с границами начала. Появление,
// исчезновение или сдвиг такого события создаёт ревизию: закрытый
// досылкой разрыв не остаётся в карточке. Конец стоянки в ключ не входит,
// иначе каждая точка стоящего ТС создавала бы ревизию; итоговую
// длительность фиксирует ревизия завершения рейса. События качества ГЛОНАСС/GPS
// (QualityEvents) в ключ не входят: на решение они влияют только через
// критерии, остановки и нарушения, а их изменение без изменения решения
// не существенно; ревизия несёт их состояние на момент записи.
//
// Manual - ручное решение диспетчера (итог, причина, автор; без момента
// решения, поэтому повтор того же решения ревизию не создаёт), AutoResult -
// автоматический итог при ручном решении: смена любого из них создаёт
// ревизию.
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
	Evidence         []string             `json:"evidence"`
	EvidenceComplete bool                 `json:"evidence_complete"`
	Manual           string               `json:"manual"`
	AutoResult       domain.Tri           `json:"auto_result"`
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
		Evidence:         make([]string, 0, len(v.Gaps)+len(v.Dwells)),
		EvidenceComplete: v.EvidenceComplete,
		Manual:           manualKey(v.Manual),
		AutoResult:       v.AutoResult,
	}
	for _, s := range v.Stops {
		d.Stops = append(d.Stops, fmt.Sprintf("%d:%s", s.Seq, s.Status))
	}
	for _, ev := range v.Violations {
		d.Violations = append(d.Violations, violationKey(ev))
	}
	for _, ev := range v.Gaps {
		d.Evidence = append(d.Evidence, violationKey(ev))
	}
	for _, ev := range v.Dwells {
		d.Evidence = append(d.Evidence, startKey(ev))
	}
	sort.Strings(d.Violations)
	sort.Strings(d.Evidence)
	return d
}

// Equal сообщает, совпадают ли канонические содержания решений.
func (d Decision) Equal(o Decision) bool {
	return d.Lifecycle == o.Lifecycle && d.Status == o.Status && d.Result == o.Result &&
		d.A == o.A && d.B == o.B && d.C == o.C && d.EvidenceComplete == o.EvidenceComplete &&
		d.Manual == o.Manual && d.AutoResult == o.AutoResult &&
		slices.Equal(d.ReasonCodes, o.ReasonCodes) && slices.Equal(d.Stops, o.Stops) &&
		slices.Equal(d.Violations, o.Violations) && slices.Equal(d.Evidence, o.Evidence)
}

// violationKey - ключ нарушения: тип, вхождение остановки и границы начала
// и конца, округлённые до секунды.
func violationKey(ev domain.Event) string {
	return strings.Join([]string{startKey(ev), roundTime(ev.End.Earliest), roundTime(ev.End.Latest)}, "|")
}

// startKey - ключ события по типу, вхождению остановки и границам начала,
// округлённым до секунды.
func startKey(ev domain.Event) string {
	seq := "-"
	if ev.StopSeq != nil {
		seq = fmt.Sprint(*ev.StopSeq)
	}
	return strings.Join([]string{string(ev.Type), seq, roundTime(ev.Start.Earliest), roundTime(ev.Start.Latest)}, "|")
}

// roundTime возвращает момент t, округлённый до секунды, в RFC 3339 UTC.
func roundTime(t time.Time) string {
	return t.Round(time.Second).UTC().Format(time.RFC3339)
}

// changeReason описывает причину новой ревизии v относительно предыдущей
// prev (had = false - ревизий не было): источник изменения (новые или
// поздние данные, данные в запасе окна рейса, завершение рейса, пересчёт
// по запросу, изменение зон помех) и список изменений changeList.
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
	case m.context:
		trigger = append(trigger, "data near the trip window")
	}
	if m.zone {
		trigger = append(trigger, "interference zone changed")
	}
	if len(trigger) == 0 {
		trigger = append(trigger, "recompute")
	}
	head := strings.Join(trigger, ", ")
	if !had {
		return head + ": initial evaluation"
	}
	return head + ": " + strings.Join(changeList(prev, v), "; ")
}

// changeList возвращает изменения решения v относительно prev вида
// "OFF_ROUTE added", "OBSERVATION_GAP removed", "PASS->FAIL",
// "PROVISIONAL->FINAL", "C PASS->FAIL". При действующем ручном решении
// смена автоматического итога записывается как "auto FAIL->PASS", а в
// конце списка стоит "manual PASS kept": итог остаётся решением
// диспетчера. Список не пуст.
func changeList(prev, v domain.Verdict) []string {
	p, n := Canonical(prev), Canonical(v)
	var changes []string
	for _, keys := range [][2][]string{{p.Violations, n.Violations}, {p.Evidence, n.Evidence}} {
		added, removed := diffTypes(keys[0], keys[1])
		for _, t := range added {
			changes = append(changes, t+" added")
		}
		for _, t := range removed {
			changes = append(changes, t+" removed")
		}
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
	if pa, na := autoResult(prev), autoResult(v); v.Manual != nil && pa != na {
		changes = append(changes, fmt.Sprintf("auto %s->%s", pa, na))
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
	if len(changes) == 0 && !slices.Equal(p.Violations, n.Violations) {
		changes = append(changes, "violation bounds changed")
	}
	if len(changes) == 0 && p.Manual == n.Manual {
		changes = append(changes, "evidence bounds changed")
	}
	if v.Manual != nil && prev.Manual != nil && p.Manual == n.Manual {
		changes = append(changes, fmt.Sprintf("manual %s kept", v.Manual.Result))
	}
	if len(changes) == 0 {
		changes = append(changes, "manual decision changed")
	}
	return changes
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
