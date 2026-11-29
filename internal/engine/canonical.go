package engine

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// Decision - каноническое содержание решения по рейсу: то, изменение чего
// создаёт новую ревизию. Не включает номер ревизии, время оценки,
// InputRevision, InputWatermark, покрытие, отпечаток входа, версии правил и
// повод завершения, поэтому одна лишь новая точка без изменения решения
// ревизию не создаёт. Stops - "seq:status" по порядку вхождений; Violations
// - отсортированные ключи нарушений с границами, округлёнными до секунды.
// У схода OFF_ROUTE, возврат из которого ещё не наблюдался (открытый
// эпизод: поздняя граница конца равна ранней), ключ не содержит границ
// конца: каждая следующая точка того же схода ревизию не создаёт, а
// закрытие эпизода создаёт (бэклог 19, telemetry-06).
//
// Evidence - отсортированные ключи событий контроля, на которые
// диспетчер опирается при разборе рейса, хотя они сами не причина
// незачёта: разрыв наблюдений (OBSERVATION_GAP) с границами начала и конца
// и критическая стоянка (LONG_DWELL) с границами начала. Появление,
// исчезновение или сдвиг такого события создаёт ревизию: закрытый
// досылкой разрыв не остаётся в карточке. Открытые разрывы завершённого
// рейса (от начала окна до первой точки и от последней точки до конца
// окна, одно доказательство) входят в ключ без границ: поздняя точка,
// которая только сдвигает край открытого разрыва, ревизию не создаёт, а
// исчезновение разрыва создаёт (stream-12). Конец стоянки в ключ не входит,
// иначе каждая точка стоящего ТС создавала бы ревизию; итоговую
// длительность фиксирует ревизия завершения рейса. События качества
// ГЛОНАСС/GPS (QualityEvents) в ключ не входят: на решение они влияют
// только через критерии, остановки и нарушения, а их изменение без
// изменения решения не существенно; ревизия несёт их состояние на момент
// записи.
//
// Manual - ручное решение диспетчера (вид, итог, причина, автор и охват;
// без момента решения, поэтому повтор того же решения ревизию не создаёт),
// AutoResult - автоматический итог при ручном решении, NeedsDecision -
// события состояния «нужно повторное решение», NeedsDecisionRaised - это
// состояние поднято: смена любого из них создаёт ревизию.
type Decision struct {
	Lifecycle           domain.Lifecycle     `json:"lifecycle"`
	Status              domain.VerdictStatus `json:"status"`
	Result              domain.Tri           `json:"result"`
	ReasonCodes         []string             `json:"reason_codes"`
	A                   domain.Tri           `json:"a"`
	B                   domain.Tri           `json:"b"`
	C                   domain.Tri           `json:"c"`
	Stops               []string             `json:"stops"`
	Violations          []string             `json:"violations"`
	Evidence            []string             `json:"evidence"`
	EvidenceComplete    bool                 `json:"evidence_complete"`
	Manual              string               `json:"manual"`
	AutoResult          domain.Tri           `json:"auto_result"`
	NeedsDecision       []string             `json:"needs_decision"`
	NeedsDecisionRaised bool                 `json:"needs_decision_raised"`
}

// Canonical возвращает каноническое содержание решения вердикта v.
func Canonical(v domain.Verdict) Decision {
	d := Decision{
		Lifecycle:           v.Lifecycle,
		Status:              v.Status,
		Result:              v.Result,
		ReasonCodes:         append([]string{}, v.ReasonCodes...),
		A:                   v.A.State,
		B:                   v.B.State,
		C:                   v.C.State,
		Stops:               make([]string, 0, len(v.Stops)),
		Violations:          make([]string, 0, len(v.Violations)),
		Evidence:            make([]string, 0, len(v.Gaps)+len(v.Dwells)),
		EvidenceComplete:    v.EvidenceComplete,
		Manual:              manualKey(v.Manual),
		AutoResult:          v.AutoResult,
		NeedsDecision:       scopeIDs(v.NeedsDecision.Events),
		NeedsDecisionRaised: !v.NeedsDecision.Since.IsZero(),
	}
	for _, s := range v.Stops {
		d.Stops = append(d.Stops, fmt.Sprintf("%d:%s", s.Seq, s.Status))
	}
	for _, ev := range v.Violations {
		d.Violations = append(d.Violations, violationKey(ev))
	}
	for _, ev := range v.Gaps {
		d.Evidence = append(d.Evidence, gapKey(ev, v.Coverage))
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
		d.Manual == o.Manual && d.AutoResult == o.AutoResult && d.NeedsDecisionRaised == o.NeedsDecisionRaised &&
		slices.Equal(d.ReasonCodes, o.ReasonCodes) && slices.Equal(d.Stops, o.Stops) &&
		slices.Equal(d.Violations, o.Violations) && slices.Equal(d.Evidence, o.Evidence) &&
		slices.Equal(d.NeedsDecision, o.NeedsDecision)
}

// violationKey - ключ нарушения: тип, вхождение остановки и границы начала
// и конца, округлённые до секунды; у открытого эпизода схода вместо границ
// конца - признак "open".
func violationKey(ev domain.Event) string {
	if openEpisode(ev) {
		return startKey(ev) + "|open"
	}
	return boundsKey(ev)
}

// boundsKey - ключ события по типу, вхождению остановки и границам начала
// и конца, округлённым до секунды.
func boundsKey(ev domain.Event) string {
	return strings.Join([]string{startKey(ev), roundTime(ev.End.Earliest), roundTime(ev.End.Latest)}, "|")
}

// openEpisode сообщает, что ev - сход OFF_ROUTE без наблюдённого возврата на
// трассу: поздняя граница конца совпадает с ранней (после последней точки
// за порогом нет точки на трассе).
func openEpisode(ev domain.Event) bool {
	return ev.Type == domain.EventOffRoute && ev.End.Latest.Equal(ev.End.Earliest)
}

// Ключи открытых разрывов завершённого рейса без границ.
const (
	openHeadKey = "OBSERVATION_GAP|-|open-head"
	openTailKey = "OBSERVATION_GAP|-|open-tail"
)

// gapKey - ключ разрыва наблюдений: открытый разрыв с одним доказательством,
// который заканчивается первой пригодной точкой рейса или начинается
// последней (cov - покрытие вердикта), - ключ без границ; остальные
// разрывы - тип и границы начала и конца.
func gapKey(ev domain.Event, cov domain.Coverage) string {
	if ev.Type == domain.EventObservationGap && len(ev.Evidence) == 1 {
		switch {
		case !cov.FirstEventTime.IsZero() && ev.End.Earliest.Equal(cov.FirstEventTime):
			return openHeadKey
		case !cov.LastEventTime.IsZero() && ev.Start.Earliest.Equal(cov.LastEventTime):
			return openTailKey
		}
	}
	return boundsKey(ev)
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

// scopeIDs возвращает идентификаторы событий множества s по возрастанию.
func scopeIDs(s domain.EventScope) []string {
	out := make([]string, 0, len(s))
	for id := range s {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// Новые элементы причины пересмотра (по-русски: клиент показывает их как
// есть).
const (
	changeNeedsDecision = "нужно повторное решение"
	changeAssignment    = "назначение ТС изменено"
)

// changeReason описывает причину новой ревизии v относительно предыдущей
// prev (had = false - ревизий не было): источник изменения (новые или
// поздние данные, данные в запасе окна рейса, завершение рейса, пересчёт
// по запросу, изменение зон помех или назначения ТС), список изменений
// changeList, применённые ожидающие данные, смена правил расчёта
// (rulesNote, пусто - правила те же) и причина человека.
func changeReason(prev domain.Verdict, had bool, v domain.Verdict, m dirtyMark, rulesNote string) string {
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
	if m.assignment {
		trigger = append(trigger, changeAssignment)
	}
	if len(trigger) == 0 {
		trigger = append(trigger, "recompute")
	}
	head := strings.Join(trigger, ", ")
	var changes []string
	switch {
	case !had:
		changes = []string{"initial evaluation"}
	case Canonical(prev).Equal(Canonical(v)):
		changes = []string{"решение не изменилось"}
	default:
		changes = changeList(prev, v)
	}
	if m.applied > 0 {
		changes = append(changes, fmt.Sprintf("поздние данные применены: %d", m.applied))
	}
	if rulesNote != "" {
		changes = append(changes, rulesNote)
	}
	if m.reason != "" {
		changes = append(changes, "причина: "+m.reason)
	}
	return head + ": " + strings.Join(changes, "; ")
}

// changeList возвращает изменения решения v относительно prev вида
// "OFF_ROUTE added", "OBSERVATION_GAP removed", "PASS->FAIL",
// "PROVISIONAL->FINAL", "C PASS->FAIL". При действующем ручном решении
// смена автоматического итога записывается как "auto FAIL->PASS", а в
// конце списка стоит "manual PASS kept": итог остаётся решением
// диспетчера; новое состояние «нужно повторное решение» записывается
// отдельным элементом. Список не пуст.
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
	if n.NeedsDecisionRaised && (!p.NeedsDecisionRaised || !slices.Equal(p.NeedsDecision, n.NeedsDecision)) {
		changes = append(changes, changeNeedsDecision)
	}
	if len(changes) == 0 && !slices.Equal(p.Violations, n.Violations) {
		changes = append(changes, "violation bounds changed")
	}
	if len(changes) == 0 && p.Manual == n.Manual && !(p.NeedsDecisionRaised && !n.NeedsDecisionRaised) {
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

// significance возвращает значимость новой ревизии v относительно
// предыдущей prev (had = false - ревизий не было) для уведомления
// trip.revised (stream-01, product-08): SignificanceMajor - первая ревизия,
// смена жизненного цикла, статуса, итога, автоматического итога при ручном
// решении, критериев, причин, ручного решения, состояния «нужно повторное
// решение» или набора нарушений по видам; иначе SignificanceMinor
// (прогресс по остановкам, уточнение границ и доказательств).
func significance(prev domain.Verdict, had bool, v domain.Verdict) string {
	if !had {
		return ports.SignificanceMajor
	}
	p, n := Canonical(prev), Canonical(v)
	major := p.Lifecycle != n.Lifecycle || p.Status != n.Status || p.Result != n.Result || p.AutoResult != n.AutoResult ||
		p.A != n.A || p.B != n.B || p.C != n.C || p.Manual != n.Manual || p.NeedsDecisionRaised != n.NeedsDecisionRaised ||
		!slices.Equal(p.ReasonCodes, n.ReasonCodes) || !slices.Equal(p.NeedsDecision, n.NeedsDecision) ||
		!slices.Equal(violationKinds(prev), violationKinds(v))
	if major {
		return ports.SignificanceMajor
	}
	return ports.SignificanceMinor
}

// violationKinds возвращает виды нарушений вердикта v (тип и вхождение
// остановки) по возрастанию, с повторами: набор нарушений без границ.
func violationKinds(v domain.Verdict) []string {
	out := make([]string, 0, len(v.Violations))
	for _, ev := range v.Violations {
		seq := "-"
		if ev.StopSeq != nil {
			seq = fmt.Sprint(*ev.StopSeq)
		}
		out = append(out, string(ev.Type)+"|"+seq)
	}
	sort.Strings(out)
	return out
}
