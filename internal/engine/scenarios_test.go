package engine

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
	"transitlab/internal/ports"
)

func shuffle(msgs []ports.RawMessage, seed uint64) []ports.RawMessage {
	out := append([]ports.RawMessage(nil), msgs...)
	r := rand.New(rand.NewPCG(seed, seed+17))
	r.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out
}

func drain(ch <-chan ports.Notification) []ports.Notification {
	var out []ports.Notification
	for {
		select {
		case n := <-ch:
			out = append(out, n)
		default:
			return out
		}
	}
}

func (h *harness) liveTime() time.Time {
	h.t.Helper()
	p, ok, err := h.eng.Live(context.Background(), tenant, device)
	if err != nil {
		h.t.Fatal(err)
	}
	if !ok {
		return time.Time{}
	}
	return p.EventTime
}

func (h *harness) stored() []domain.Observation {
	h.t.Helper()
	obs, err := h.store.Range(context.Background(), tenant, device, day, day.Add(48*time.Hour))
	if err != nil {
		h.t.Fatal(err)
	}
	return obs
}

// TestL01CurrentOldCurrent проверяет L01: старая точка между текущими не
// откатывает live-позицию, версии position.delta растут, история содержит
// все уникальные точки.
func TestL01CurrentOldCurrent(t *testing.T) {
	h := newHarness(t)
	sub, err := h.eng.Subscribe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	pts := drive(t1Start, straightFwd, randomDts(1, 64), 30*time.Second)
	msgs := tripMessages(pts, "T1", true)
	var held []int
	var last time.Time
	for i := range msgs {
		if i%4 == 1 {
			held = append(held, i)
			continue
		}
		recv := pts[i].t.Add(2 * time.Second)
		res := h.ingest(msgs[i:i+1], recv)
		if len(res.LiveAdvanced) != 1 || !h.liveTime().Equal(pts[i].t) {
			t.Fatalf("current point %d did not advance live: %+v", i, res)
		}
		if len(held) > 0 {
			j := held[0]
			held = held[1:]
			res := h.ingest(msgs[j:j+1], recv.Add(time.Second))
			if res.Accepted != 1 || len(res.LiveAdvanced) != 0 {
				t.Fatalf("old point %d: %+v", j, res)
			}
			if !h.liveTime().Equal(pts[i].t) {
				t.Fatalf("live regressed to %v after old point %d", h.liveTime(), j)
			}
		}
		if lt := h.liveTime(); lt.Before(last) {
			t.Fatalf("live timestamp regressed: %v < %v", lt, last)
		}
		last = h.liveTime()
	}
	for _, j := range held {
		h.ingest(msgs[j:j+1], pts[len(pts)-1].t.Add(time.Minute))
	}
	if got := len(h.stored()); got != len(msgs) {
		t.Fatalf("history has %d points, want %d", got, len(msgs))
	}
	var version int64
	for _, n := range drain(sub) {
		if n.Kind != NotifyPositionDelta {
			continue
		}
		if n.Version != version+1 {
			t.Fatalf("position.delta version %d after %d", n.Version, version)
		}
		version = n.Version
	}
	if version == 0 {
		t.Fatal("no position.delta notifications")
	}
}

// TestL02BatchPermutations проверяет L02: одна история тремя пачками во
// всех шести порядках (с перемешиванием внутри пачек и завершением рейсов
// между пачками) даёт тот же канонический итог, что однократный
// отсортированный replay; число ревизий может отличаться.
func TestL02BatchPermutations(t *testing.T) {
	t1, t2, msgs := fullDay(7, true)
	pts := append(append([]point(nil), t1...), t2...)
	ref := referenceDecisions(t, msgs, pts)
	var batches [3][]ports.RawMessage
	for i, m := range msgs {
		batches[i%3] = append(batches[i%3], m)
	}
	perms := [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}
	for pi, p := range perms {
		t.Run(fmt.Sprint(p), func(t *testing.T) {
			h := newHarness(t)
			at := afterAll()
			for k, bi := range p {
				h.ingest(shuffle(batches[bi], uint64(10*pi+k)), at.Add(time.Duration(k)*time.Minute))
				if k == pi%3 {
					h.advance(at.Add(time.Duration(k)*time.Minute + time.Second))
				}
			}
			h.advance(at.Add(10 * time.Minute))
			for _, trip := range []string{"T1", "T2"} {
				got := Canonical(h.latest(trip))
				if !got.Equal(ref[trip]) {
					t.Errorf("%s: canonical verdict differs\n got %+v\nwant %+v", trip, got, ref[trip])
				}
			}
		})
	}
}

// TestL03DuplicateAfterDelay проверяет L03: полный повтор истории спустя
// двое суток даёт только DUPLICATE, не создаёт ревизий и не удваивает
// счётчики остановок и нарушений; время первого приёма не меняется.
func TestL03DuplicateAfterDelay(t *testing.T) {
	h := newHarness(t)
	_, _, msgs := fullDay(11, true)
	first := afterAll()
	h.ingest(msgs, first)
	h.advance(first)
	before := map[string]domain.Verdict{"T1": h.latest("T1"), "T2": h.latest("T2")}
	res := h.ingest(shuffle(msgs, 3), first.Add(48*time.Hour))
	if res.Duplicates != len(msgs) || res.Accepted != 0 || res.Conflicts != 0 || len(res.Revised) != 0 {
		t.Fatalf("redelivery result: %+v", res)
	}
	if ids := h.advance(first.Add(48 * time.Hour)); len(ids) != 0 {
		t.Fatalf("advance after duplicates revised %v", ids)
	}
	for trip, b := range before {
		a := h.latest(trip)
		if a.Revision != b.Revision || a.StopCounts != b.StopCounts || a.InputRevision != b.InputRevision || len(a.Violations) != len(b.Violations) {
			t.Fatalf("%s changed after duplicates: before %+v after %+v", trip, b.StopCounts, a.StopCounts)
		}
	}
	if got := len(h.stored()); got != len(msgs) {
		t.Fatalf("history has %d points, want %d", got, len(msgs))
	}
	e, ok := h.ledger.Entry(tenant, source, "T1-1")
	if !ok || !e.FirstReceivedAt.Equal(first) {
		t.Fatalf("first received at changed: %+v", e)
	}
}

// TestL04SameIDDifferentPayload проверяет L04: тот же event_id с другим
// содержимым попадает в карантин конфликтов, исходные сырьё, наблюдение и
// live-позиция не заменяются.
func TestL04SameIDDifferentPayload(t *testing.T) {
	h := newHarness(t)
	pts := drive(t1Start, straightFwd, randomDts(4, 64), 30*time.Second)
	orig := pointMsg(pts[3], msgOpt{id: "E-42"})
	moved := pts[3]
	moved.y = 500
	alt := pointMsg(moved, msgOpt{id: "E-42"})
	if r := h.ingest([]ports.RawMessage{orig}, pts[3].t.Add(time.Second)); r.Accepted != 1 {
		t.Fatalf("original: %+v", r)
	}
	if r := h.ingest([]ports.RawMessage{alt}, pts[3].t.Add(time.Minute)); r.Conflicts != 1 || r.Accepted != 0 || len(r.LiveAdvanced) != 0 {
		t.Fatalf("conflicting: %+v", r)
	}
	cs := h.ledger.Conflicts()
	if len(cs) != 1 || cs[0].Original.EventID != "E-42" || string(cs[0].Raw) != string(alt.Payload) || cs[0].PayloadSHA256 == cs[0].Original.PayloadSHA256 {
		t.Fatalf("quarantine: %+v", cs)
	}
	raw, _ := h.ledger.Raw(tenant, source, "E-42")
	if string(raw) != string(orig.Payload) {
		t.Fatalf("raw replaced: %s", raw)
	}
	obs := h.stored()
	want := ll(pts[3].x, pts[3].y)
	if len(obs) != 1 || geo.DistanceM(*obs[0].Pos, want) > 1 {
		t.Fatalf("history replaced: %+v", obs)
	}
	p, _, _ := h.eng.Live(context.Background(), tenant, device)
	if geo.DistanceM(p.Pos, want) > 1 {
		t.Fatalf("live replaced: %+v", p)
	}
}

// TestL05LateBatchFillsGap проверяет L05: поздняя пачка закрывает разрыв
// наблюдений, вердикт пересчитывается (FAIL/INSUFFICIENT_EVIDENCE ->
// PASS), а интервал потери связи по времени приёма остаётся записанным.
func TestL05LateBatchFillsGap(t *testing.T) {
	h := newHarness(t)
	pts := drive(t1Start, straightFwd, randomDts(5, 64), 30*time.Second)
	msgs := tripMessages(pts, "T1", true)
	gapFrom, gapTo := t1Start.Add(4*time.Minute), t1Start.Add(11*time.Minute)
	var late []ports.RawMessage
	for i, p := range pts {
		if !p.t.Before(gapFrom) && p.t.Before(gapTo) {
			late = append(late, msgs[i])
			continue
		}
		h.ingest(msgs[i:i+1], p.t.Add(time.Second))
	}
	h.advance(t1End.Add(15 * time.Minute))
	prev := h.latest("T1")
	if prev.Result != domain.TriFail || !hasReason(prev, domain.ReasonInsufficientEvidence) || prev.C.State != domain.TriUnknown || prev.Coverage.GapCount == 0 {
		t.Fatalf("before late batch: %+v", Canonical(prev))
	}
	if hasViolation(prev, domain.EventOffRoute) {
		t.Fatal("gap produced a fake OFF_ROUTE")
	}
	outages := h.eng.LinkOutages(tenant, device)
	if len(outages) == 0 || outages[0].Start.Earliest.After(gapFrom.Add(time.Minute)) {
		t.Fatalf("link outage not recorded: %+v", outages)
	}
	h.ingest(shuffle(late, 5), t1End.Add(20*time.Minute))
	v := h.latest("T1")
	if v.Result != domain.TriPass || v.Status != domain.StatusFinal || v.Coverage.GapCount != 0 || v.C.State != domain.TriPass || !v.EvidenceComplete {
		t.Fatalf("after late batch: %+v coverage %+v", Canonical(v), v.Coverage)
	}
	if v.Revision != prev.Revision+1 || v.Supersedes == nil || *v.Supersedes != prev.Revision {
		t.Fatalf("revision chain: %d supersedes %v, prev %d", v.Revision, v.Supersedes, prev.Revision)
	}
	if !strings.Contains(v.ChangeReason, "late data") || !strings.Contains(v.ChangeReason, "FAIL->PASS") {
		t.Fatalf("change reason %q", v.ChangeReason)
	}
	after := h.eng.LinkOutages(tenant, device)
	if len(after) < len(outages) || after[0].Start != outages[0].Start || after[0].End != outages[0].End {
		t.Fatalf("link outage lost: before %+v after %+v", outages, after)
	}
	old := h.history("T1")[prev.Revision-1]
	if !Canonical(old).Equal(Canonical(prev)) {
		t.Fatal("previous revision was modified")
	}
}

// TestL06DeviationOnlyInLateHistory проверяет L06: сход, точки которого
// пришли только досылкой во время рейса, создаёт новую провизорную ревизию
// с OFF_ROUTE и корректным интервалом; прежняя ревизия доступна без
// изменений.
func TestL06DeviationOnlyInLateHistory(t *testing.T) {
	h := newHarness(t)
	pts := drive(t1Start, detourFwd, randomDts(6, 64), 30*time.Second)
	msgs := tripMessages(pts, "T1", true)
	var held []ports.RawMessage
	var firstOff, lastOff time.Time
	cut := t1Start.Add(16 * time.Minute)
	for i, p := range pts {
		if !p.t.Before(cut) {
			break
		}
		if p.offRouteM() > 150 {
			if firstOff.IsZero() {
				firstOff = p.t
			}
			lastOff = p.t
			held = append(held, msgs[i])
			continue
		}
		h.ingest(msgs[i:i+1], p.t.Add(time.Second))
	}
	if len(held) < 3 {
		t.Fatalf("fixture: only %d off-route points", len(held))
	}
	prev := h.latest("T1")
	if hasViolation(prev, domain.EventOffRoute) || prev.Status != domain.StatusProvisional {
		t.Fatalf("before late history: %+v", Canonical(prev))
	}
	prevCanon := Canonical(prev)
	h.ingest(held, cut.Add(30*time.Second))
	v := h.latest("T1")
	if !hasViolation(v, domain.EventOffRoute) || v.C.State != domain.TriFail || v.Result != domain.TriFail || v.Status != domain.StatusProvisional {
		t.Fatalf("after late history: %+v", Canonical(v))
	}
	if v.Revision != prev.Revision+1 || !strings.Contains(v.ChangeReason, "OFF_ROUTE added") {
		t.Fatalf("revision %d (prev %d), reason %q", v.Revision, prev.Revision, v.ChangeReason)
	}
	for _, ev := range v.Violations {
		if ev.Type != domain.EventOffRoute {
			continue
		}
		if ev.Start.Latest.After(firstOff) || ev.End.Earliest.Before(lastOff) || firstOff.Sub(ev.Start.Earliest) > 31*time.Second {
			t.Fatalf("deviation bounds %+v vs observed %v..%v", ev, firstOff, lastOff)
		}
	}
	hist := h.history("T1")
	if !Canonical(hist[prev.Revision-1]).Equal(prevCanon) {
		t.Fatal("previous revision changed")
	}
}

// TestL07StopVisitTimeFromEventTime проверяет L07: при досылке всей истории
// через три часа время посещения остановок и КП берётся из event_time, а
// не из received_at.
func TestL07StopVisitTimeFromEventTime(t *testing.T) {
	h := newHarness(t)
	pts := drive(t1Start, straightFwd, randomDts(8, 64), 30*time.Second)
	late := t1End.Add(3 * time.Hour)
	h.ingest(tripMessages(pts, "T1", true), late)
	h.advance(late)
	v := h.latest("T1")
	times := map[string]time.Time{}
	for _, o := range h.stored() {
		times[o.EventID] = o.EventTime
	}
	if v.A.State != domain.TriPass || v.Result != domain.TriPass {
		t.Fatalf("verdict %+v", Canonical(v))
	}
	for _, s := range v.Stops {
		if s.Status != domain.VisitOnTime || s.ActualTime == nil || len(s.Evidence) != 1 {
			t.Fatalf("stop %d: %+v", s.Seq, s)
		}
		if !s.ActualTime.Equal(times[s.Evidence[0]]) || s.ActualTime.Equal(late) {
			t.Fatalf("stop %d actual %v, evidence time %v", s.Seq, s.ActualTime, times[s.Evidence[0]])
		}
		if d := s.ActualTime.Sub(*s.PlannedTime); d < -time.Minute || d > time.Minute {
			t.Fatalf("stop %d delta %v", s.Seq, d)
		}
	}
}

// TestL10InvalidSpeedKeepsCoordinates проверяет L10/U07: скорость 500 км/ч
// невалидна, но координаты продвигают live и используются в рейсе; NaN в
// координатах даёт COORD_INVALID без продвижения live; отсутствие высоты
// отмечено ALTITUDE_NOT_AVAILABLE.
func TestL10InvalidSpeedKeepsCoordinates(t *testing.T) {
	h := newHarness(t)
	pts := drive(t1Start, straightFwd, randomDts(10, 64), 30*time.Second)
	speed := 500.0
	nan := "NaN"
	res := h.ingest([]ports.RawMessage{pointMsg(pts[2], msgOpt{id: "S500", speed: &speed}), pointMsg(pts[3], msgOpt{id: "NAN", lat: &nan})}, pts[3].t.Add(time.Second))
	if res.Accepted != 2 || len(res.LiveAdvanced) != 1 {
		t.Fatalf("ingest: %+v", res)
	}
	p, _, _ := h.eng.Live(context.Background(), tenant, device)
	if p.EventID != "S500" || p.SpeedMps != nil {
		t.Fatalf("live: %+v", p)
	}
	for _, o := range h.stored() {
		switch o.EventID {
		case "S500":
			if !o.HasFlag(domain.FlagSpeedInvalid) || o.Pos == nil || !o.UsableForGeometry() {
				t.Fatalf("speed 500: %+v", o)
			}
		case "NAN":
			if !o.HasFlag(domain.FlagCoordInvalid) || o.Pos != nil || !o.HasFlag(domain.FlagAltitudeUnavailable) {
				t.Fatalf("NaN: %+v", o)
			}
		}
	}
	h2 := newHarness(t)
	var msgs []ports.RawMessage
	for i, pt := range pts {
		o := msgOpt{id: fmt.Sprintf("P-%d", i)}
		if i%5 == 0 {
			o.speed = &speed
		}
		msgs = append(msgs, pointMsg(pt, o))
	}
	h2.ingest(msgs, t1End.Add(time.Hour))
	h2.advance(t1End.Add(time.Hour))
	if v := h2.latest("T1"); v.Result != domain.TriPass || v.InputRevision != int64(len(pts)) || v.Coverage.UsablePoints == 0 {
		t.Fatalf("trip with invalid speeds: %+v input %d", Canonical(v), v.InputRevision)
	}
}

// TestL12LatePacketAfterFinal проверяет L12 и сторону PASS->FAIL из U04:
// поздний пакет после FINAL создаёт новую ревизию со сходом, прежняя
// FINAL-ревизия PASS сохраняется без изменений.
func TestL12LatePacketAfterFinal(t *testing.T) {
	h := newHarness(t)
	pts := drive(t1Start, detourFwd, randomDts(12, 64), 30*time.Second)
	msgs := tripMessages(pts, "T1", true)
	var onRoute, offRoute []ports.RawMessage
	for i, p := range pts {
		if p.offRouteM() > 100 {
			offRoute = append(offRoute, msgs[i])
		} else {
			onRoute = append(onRoute, msgs[i])
		}
	}
	h.ingest(onRoute, t1End.Add(time.Minute))
	h.advance(t1End.Add(16 * time.Minute))
	prev := h.latest("T1")
	if prev.Status != domain.StatusFinal || prev.Result != domain.TriPass {
		t.Fatalf("final before late packet: %+v coverage %+v", Canonical(prev), prev.Coverage)
	}
	res := h.ingest(offRoute, t1End.Add(2*time.Hour))
	if len(res.Revised) != 1 || res.Revised[0] != "T1" {
		t.Fatalf("late packet result: %+v", res)
	}
	v := h.latest("T1")
	if v.Status != domain.StatusFinal || v.Result != domain.TriFail || !hasViolation(v, domain.EventOffRoute) || !hasReason(v, domain.ReasonOffRoute) {
		t.Fatalf("after late packet: %+v", Canonical(v))
	}
	if v.Revision != prev.Revision+1 || *v.Supersedes != prev.Revision || !strings.Contains(v.ChangeReason, "PASS->FAIL") || !strings.Contains(v.ChangeReason, "late data") {
		t.Fatalf("revision %d supersedes %v reason %q", v.Revision, v.Supersedes, v.ChangeReason)
	}
	hist := h.history("T1")
	if hist[prev.Revision-1].Result != domain.TriPass || !Canonical(hist[prev.Revision-1]).Equal(Canonical(prev)) {
		t.Fatal("previous FINAL revision changed")
	}
}

// TestU01IrregularIntervals проверяет U01: шаги 5, 30, 5, 29, 17 с - штатный
// режим без искусственных разрывов, рейс засчитывается.
func TestU01IrregularIntervals(t *testing.T) {
	h := newHarness(t)
	dts := []int{5, 30, 5, 29, 17}
	pts := drive(t1Start, straightFwd, dts, 30*time.Second)
	for i := 1; i < len(pts); i++ {
		if got := int(pts[i].t.Sub(pts[i-1].t).Seconds()); got != dts[(i-1)%len(dts)] {
			t.Fatalf("fixture step %d = %d", i, got)
		}
	}
	for i, m := range tripMessages(pts, "T1", true) {
		h.ingest([]ports.RawMessage{m}, pts[i].t.Add(time.Second))
	}
	h.advance(t1End.Add(15 * time.Minute))
	v := h.latest("T1")
	if v.Coverage.GapCount != 0 || v.Coverage.UnknownS != 0 || v.C.State != domain.TriPass || v.Result != domain.TriPass {
		t.Fatalf("verdict %+v coverage %+v", Canonical(v), v.Coverage)
	}
}

// TestU02TimestampOnlyCurrentHistoryCurrent проверяет U02: источник без
// event_id и sequence; текущие точки, затем пачка истории, затем снова
// текущие. Live не откатывается, итог совпадает с отсортированным эталоном.
func TestU02TimestampOnlyCurrentHistoryCurrent(t *testing.T) {
	t1, t2, msgs := fullDay(21, false)
	pts := append(append([]point(nil), t1...), t2...)
	ref := referenceDecisions(t, msgs, pts)
	h := newHarness(t)
	holdFrom, holdTo := t1Start.Add(2*time.Minute), t1Start.Add(8*time.Minute)
	reconnect := t1Start.Add(9 * time.Minute)
	var history []ports.RawMessage
	flushed := false
	var last time.Time
	for i, p := range pts {
		if !p.t.Before(holdFrom) && p.t.Before(holdTo) {
			history = append(history, msgs[i])
			continue
		}
		h.ingest(msgs[i:i+1], p.t.Add(time.Second))
		if !flushed && !p.t.Before(reconnect) {
			h.ingest(shuffle(history, 2), p.t.Add(2*time.Second))
			flushed = true
		}
		if lt := h.liveTime(); lt.Before(last) {
			t.Fatalf("live regressed: %v < %v", lt, last)
		}
		last = h.liveTime()
	}
	if !flushed {
		t.Fatal("fixture: history was not delivered")
	}
	h.advance(afterAll())
	for _, trip := range []string{"T1", "T2"} {
		if got := Canonical(h.latest(trip)); !got.Equal(ref[trip]) {
			t.Errorf("%s differs from sorted reference\n got %+v\nwant %+v", trip, got, ref[trip])
		}
	}
	for _, o := range h.stored() {
		if o.EventIDKind != domain.EventIDFingerprint {
			t.Fatalf("expected fingerprint ids, got %+v", o)
		}
	}
}

// TestU03FinishedWithOpenGap проверяет U03: рейс завершён по плановому
// окончанию при незакрытом разрыве - FINAL FAIL с INSUFFICIENT_EVIDENCE без
// ложного OFF_ROUTE; непосещённые остановки после разрыва UNKNOWN, а не MISSED.
func TestU03FinishedWithOpenGap(t *testing.T) {
	h := newHarness(t)
	pts := drive(t1Start, straightFwd, randomDts(13, 64), 30*time.Second)
	msgs := tripMessages(pts, "T1", true)
	for i, p := range pts {
		if p.t.After(t1Start.Add(9 * time.Minute)) {
			break
		}
		h.ingest(msgs[i:i+1], p.t.Add(time.Second))
	}
	if ids := h.advance(t1End.Add(15 * time.Minute)); len(ids) == 0 || ids[0] != "T1" {
		t.Fatalf("advance revised %v", ids)
	}
	v := h.latest("T1")
	if v.Lifecycle != domain.LifecycleFinished || v.Status != domain.StatusFinal || v.Result != domain.TriFail || !hasReason(v, domain.ReasonInsufficientEvidence) || v.EvidenceComplete {
		t.Fatalf("verdict %+v", Canonical(v))
	}
	if hasReason(v, domain.ReasonOffRoute) || hasViolation(v, domain.EventOffRoute) {
		t.Fatal("fake OFF_ROUTE")
	}
	for _, s := range v.Stops {
		if s.Status == domain.VisitMissed {
			t.Fatalf("stop %d marked MISSED without coverage", s.Seq)
		}
	}
	if !strings.Contains(v.ChangeReason, "trip finished") {
		t.Fatalf("change reason %q", v.ChangeReason)
	}
}

// TestU04RevisionBothDirections проверяет U04: в одном ядре поздние данные
// переводят T1 из PASS в FAIL (сход) и T2 из FAIL в PASS (закрытый разрыв);
// версия политики и все прежние ревизии сохранены.
func TestU04RevisionBothDirections(t *testing.T) {
	h := newHarness(t)
	p1 := drive(t1Start, detourFwd, randomDts(14, 64), 30*time.Second)
	p2 := drive(t2Start, straightRev, randomDts(15, 64), 30*time.Second)
	m1, m2 := tripMessages(p1, "T1", true), tripMessages(p2, "T2", true)
	var now, late []ports.RawMessage
	for i, p := range p1 {
		if p.offRouteM() > 100 {
			late = append(late, m1[i])
		} else {
			now = append(now, m1[i])
		}
	}
	for i, p := range p2 {
		if p.t.After(t2Start.Add(3*time.Minute)) && p.t.Before(t2Start.Add(12*time.Minute)) {
			late = append(late, m2[i])
		} else {
			now = append(now, m2[i])
		}
	}
	h.ingest(now, afterAll())
	h.advance(afterAll())
	b1, b2 := h.latest("T1"), h.latest("T2")
	if b1.Result != domain.TriPass || b2.Result != domain.TriFail || !hasReason(b2, domain.ReasonInsufficientEvidence) {
		t.Fatalf("before: T1 %+v T2 %+v", Canonical(b1), Canonical(b2))
	}
	h.ingest(shuffle(late, 4), afterAll().Add(time.Hour))
	a1, a2 := h.latest("T1"), h.latest("T2")
	if a1.Result != domain.TriFail || !strings.Contains(a1.ChangeReason, "PASS->FAIL") {
		t.Fatalf("T1 after: %+v %q", Canonical(a1), a1.ChangeReason)
	}
	if a2.Result != domain.TriPass || !strings.Contains(a2.ChangeReason, "FAIL->PASS") {
		t.Fatalf("T2 after: %+v %q", Canonical(a2), a2.ChangeReason)
	}
	for _, trip := range []string{"T1", "T2"} {
		hist := h.history(trip)
		for i, r := range hist {
			if r.Revision != i+1 || r.PolicyID != "test-policy" || r.PolicyVersion != 1 {
				t.Fatalf("%s revision %d: %+v", trip, i+1, r)
			}
			if i > 0 && (r.Supersedes == nil || *r.Supersedes != i) {
				t.Fatalf("%s revision %d supersedes %v", trip, r.Revision, r.Supersedes)
			}
		}
	}
}

// TestU05NoIDDedupAndConflict проверяет U05: точный повтор без ID (в том
// числе с другим порядком полей, записью чисел и смещением времени)
// дедуплицируется по fingerprint; другой payload под тем же явным ID -
// конфликт, исходная запись сохранена.
func TestU05NoIDDedupAndConflict(t *testing.T) {
	h := newHarness(t)
	pts := drive(t1Start, straightFwd, randomDts(16, 64), 30*time.Second)
	a := pointMsg(pts[1], msgOpt{})
	pos := ll(pts[1].x, pts[1].y)
	reordered := fmt.Sprintf(`{"course": %s.00, "speed_kmh": "%s", "longitude": %s000, "latitude": %s00, "timestamp": "%s", "vehicle_id": "%s"}`,
		strconv.FormatFloat(pts[1].course, 'f', -1, 64), strconv.FormatFloat(pts[1].speedKmh, 'f', -1, 64),
		strconv.FormatFloat(pos.Lon, 'f', 7, 64), strconv.FormatFloat(pos.Lat, 'f', 7, 64), pts[1].t.UTC().Format(time.RFC3339), device)
	b := ports.RawMessage{TenantID: tenant, SourceID: source, Format: "point-json", Payload: []byte(reordered)}
	if r := h.ingest([]ports.RawMessage{a}, pts[1].t.Add(time.Second)); r.Accepted != 1 {
		t.Fatalf("first: %+v", r)
	}
	if r := h.ingest([]ports.RawMessage{a, b}, pts[1].t.Add(time.Hour)); r.Duplicates != 2 || r.Accepted != 0 {
		t.Fatalf("repeats: %+v", r)
	}
	if n := len(h.stored()); n != 1 || h.ledger.Len() != 1 {
		t.Fatalf("history %d, ledger %d", n, h.ledger.Len())
	}
	c := pointMsg(pts[2], msgOpt{id: "X-1"})
	d := pointMsg(pts[3], msgOpt{id: "X-1"})
	if r := h.ingest([]ports.RawMessage{c, d}, pts[3].t.Add(time.Second)); r.Accepted != 1 || r.Conflicts != 1 {
		t.Fatalf("explicit id: %+v", r)
	}
	if cs := h.ledger.Conflicts(); len(cs) != 1 || cs[0].Original.EventID != "X-1" {
		t.Fatalf("quarantine: %+v", cs)
	}
	for _, o := range h.stored() {
		if o.EventID == "X-1" && !o.EventTime.Equal(pts[2].t) {
			t.Fatalf("explicit id replaced: %+v", o)
		}
	}
}
