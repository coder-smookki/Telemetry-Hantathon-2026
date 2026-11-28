package engine

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"pgregory.net/rapid"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// TestPropertyPermutationInvariance проверяет свойство L02/L03/U02: любая
// перестановка одного набора сообщений, разбитая на случайные пачки, с
// повторными доставками части сообщений и завершением рейсов в случайный
// момент даёт тот же канонический итог, что отсортированный replay.
func TestPropertyPermutationInvariance(t *testing.T) {
	for _, withIDs := range []bool{true, false} {
		pts, msgs := eventfulDay(99, withIDs)
		ref := referenceDecisions(t, msgs, pts)
		if ref["T1"].Result != domain.TriFail || ref["T2"].Result != domain.TriFail {
			t.Fatalf("fixture: reference %+v", ref)
		}
		idx := make([]int, len(msgs))
		for i := range idx {
			idx[i] = i
		}
		rapid.Check(t, func(rt *rapid.T) {
			perm := rapid.Permutation(idx).Draw(rt, "perm")
			batches := rapid.IntRange(1, 6).Draw(rt, "batches")
			dupEvery := rapid.IntRange(0, 7).Draw(rt, "dupEvery")
			finishAfter := rapid.IntRange(0, batches).Draw(rt, "finishAfter")
			var order []ports.RawMessage
			for k, i := range perm {
				order = append(order, msgs[i])
				if dupEvery > 0 && k%dupEvery == 0 {
					order = append(order, msgs[perm[(k*7)%len(perm)]])
				}
			}
			h := newHarness(rt)
			at := afterAll()
			size := (len(order) + batches - 1) / batches
			for b := 0; b < batches; b++ {
				lo, hi := b*size, min((b+1)*size, len(order))
				if lo < hi {
					h.ingest(order[lo:hi], at.Add(time.Duration(b)*time.Minute))
				}
				if b+1 == finishAfter {
					h.advance(at.Add(time.Duration(b)*time.Minute + time.Second))
				}
			}
			h.advance(at.Add(time.Hour))
			for _, trip := range []string{"T1", "T2"} {
				got := Canonical(h.latest(trip))
				if !got.Equal(ref[trip]) {
					rt.Fatalf("%s differs\n got %+v\nwant %+v", trip, got, ref[trip])
				}
			}
		})
	}
}

// eventfulDay строит день с нетривиальными итогами: T1 со сходом с трассы,
// T2 с девятиминутным разрывом наблюдений.
func eventfulDay(seed uint64, withIDs bool) ([]point, []ports.RawMessage) {
	t1 := drive(t1Start, detourFwd, randomDts(seed, 64), 30*time.Second)
	var t2 []point
	for _, p := range drive(t2Start, straightRev, randomDts(seed+1, 64), 30*time.Second) {
		if p.t.Before(t2Start.Add(4*time.Minute)) || p.t.After(t2Start.Add(13*time.Minute)) {
			t2 = append(t2, p)
		}
	}
	msgs := append(tripMessages(t1, "T1", withIDs), tripMessages(t2, "T2", withIDs)...)
	return append(t1, t2...), msgs
}

// TestNoRevisionOnWatermarkOnly проверяет, что новая точка, не меняющая
// решение, не создаёт ревизию, а событие trip.revised несёт номер ревизии.
func TestNoRevisionOnWatermarkOnly(t *testing.T) {
	h := newHarness(t)
	sub, err := h.eng.Subscribe(t.Context(), tenant)
	if err != nil {
		t.Fatal(err)
	}
	pts := drive(t1Start, straightFwd, randomDts(31, 64), 30*time.Second)
	msgs := tripMessages(pts, "T1", true)
	extra := msgs[len(msgs)-1]
	h.ingest(msgs[:len(msgs)-1], t1End.Add(time.Minute))
	h.advance(t1End.Add(16 * time.Minute))
	before := h.latest("T1")
	res := h.ingest([]ports.RawMessage{extra}, t1End.Add(20*time.Minute))
	if res.Accepted != 1 || len(res.Revised) != 0 {
		t.Fatalf("extra point: %+v", res)
	}
	if after := h.latest("T1"); after.Revision != before.Revision {
		t.Fatalf("revision created on watermark change: %d -> %d", before.Revision, after.Revision)
	}
	var revised int
	for _, n := range drain(sub) {
		if n.Kind == NotifyTripRevised {
			v, ok := n.Payload.(domain.Verdict)
			if !ok || n.Version != int64(v.Revision) || n.TripID != v.TripID {
				t.Fatalf("trip.revised payload: %+v", n)
			}
			revised++
		}
	}
	if revised != len(h.history("T1")) {
		t.Fatalf("trip.revised %d, revisions %d", revised, len(h.history("T1")))
	}
}

// TestLiveRules проверяет правила live-проекции: равное время с другим
// содержимым и будущая метка сверх FutureToleranceS не продвигают позицию;
// Stale считается по времени приёма.
func TestLiveRules(t *testing.T) {
	h := newHarness(t)
	pts := drive(t1Start, straightFwd, randomDts(32, 64), 30*time.Second)
	recv := pts[5].t.Add(time.Second)
	h.ingest([]ports.RawMessage{pointMsg(pts[5], msgOpt{id: "A"})}, recv)
	same := pts[5]
	same.x += 40
	if r := h.ingest([]ports.RawMessage{pointMsg(same, msgOpt{id: "B"})}, recv); r.Accepted != 1 || len(r.LiveAdvanced) != 0 {
		t.Fatalf("equal time: %+v", r)
	}
	future := pts[5]
	future.t = recv.Add(5 * time.Minute)
	if r := h.ingest([]ports.RawMessage{pointMsg(future, msgOpt{id: "F"})}, recv); r.Accepted != 1 || len(r.LiveAdvanced) != 0 {
		t.Fatalf("future: %+v", r)
	}
	p, _, _ := h.eng.Live(context.Background(), tenant, device)
	if p.EventID != "A" || p.Version != 1 || p.Stale {
		t.Fatalf("live: %+v", p)
	}
	h.clock.Set(recv.Add(46 * time.Second))
	if p, _, _ := h.eng.Live(context.Background(), tenant, device); !p.Stale {
		t.Fatal("live not stale after 46 s without data")
	}
	fleet, _ := h.eng.Fleet(context.Background())
	if len(fleet) != 1 || fleet[0].DeviceID != device {
		t.Fatalf("fleet: %+v", fleet)
	}
	for _, o := range h.stored() {
		if o.EventID == "F" && !o.HasFlag(domain.FlagTimeFuture) {
			t.Fatalf("future point not flagged: %+v", o)
		}
	}
}

// TestReviewAndFormats проверяет, что точки вне окон рейсов и без
// подтверждённого пояса сохраняются и попадают в разбор, строки CTRL-RZV
// принимаются с поясом источника, а повреждённые сообщения отклоняются.
func TestReviewAndFormats(t *testing.T) {
	h := newHarness(t)
	pts := drive(t1Start, straightFwd, randomDts(33, 64), 30*time.Second)
	outside := pts[0]
	outside.t = day.Add(15 * time.Hour)
	pos := ll(pts[1].x, pts[1].y)
	row := strings.Join([]string{device, ftoa(pos.Lon), ftoa(pos.Lat), "36", "90", pts[1].t.UTC().Format("2006-01-02 15:04:05")}, ",")
	msgs := []ports.RawMessage{
		pointMsg(outside, msgOpt{id: "OUT"}),
		{TenantID: tenant, SourceID: "ctrl", Format: "ctrl-csv-row", Payload: []byte(row)},
		{TenantID: tenant, SourceID: "ctrl-unknown-tz", Format: "ctrl-csv-row", Payload: []byte(row)},
		{TenantID: tenant, SourceID: source, Format: "point-json", Payload: []byte(`{"vehicle_id":`)},
		{TenantID: tenant, SourceID: source, Format: "xml", Payload: []byte(`<p/>`)},
		{TenantID: "other", SourceID: source, Format: "point-json", Payload: pointMsg(pts[2], msgOpt{id: "Z"}).Payload},
	}
	res := h.ingest(msgs, day.Add(15*time.Hour))
	if res.Accepted != 3 || res.Rejected != 3 {
		t.Fatalf("result: %+v", res)
	}
	reasons := map[string]string{}
	review, err := h.eng.Review(context.Background(), tenant)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range review {
		reasons[r.EventID+"/"+r.SourceID] = r.Reason
	}
	if reasons["OUT/"+source] == "" || len(reasons) != 2 {
		t.Fatalf("review: %+v", review)
	}
	if other, err := h.eng.Review(context.Background(), "other"); err != nil || len(other) != 0 {
		t.Fatalf("review of another tenant: %+v %v", other, err)
	}
	var ctrlOK bool
	for _, o := range h.stored() {
		if o.SourceID == "ctrl" && o.EventTime.Equal(pts[1].t) && o.UsableForGeometry() {
			ctrlOK = true
		}
	}
	if !ctrlOK {
		t.Fatalf("ctrl-csv-row not stored with source timezone: %+v", h.stored())
	}
	if _, ok, _ := h.eng.Trip(context.Background(), "T1"); !ok {
		t.Fatal("ctrl row was not assigned to T1")
	}
	sum, err := h.eng.Trips(context.Background())
	if err != nil || len(sum) != 2 || sum[0].TripID != "T1" || sum[1].Lifecycle != domain.LifecycleScheduled {
		t.Fatalf("trips: %+v %v", sum, err)
	}
}

// TestNewRejectsInvalidConfig проверяет отказ New при неизвестном варианте
// рейса и политике с выключенными критериями.
func TestNewRejectsInvalidConfig(t *testing.T) {
	bad := testPlan()
	bad.Trips[0].PatternID = "missing"
	if _, err := New(Config{Plan: bad, Policy: domain.DefaultPolicy("p", 100)}); err == nil {
		t.Fatal("unknown pattern accepted")
	}
	pol := domain.DefaultPolicy("p", 100)
	pol.CheckpointEnabled, pol.StopEnabled = false, false
	if _, err := New(Config{Plan: testPlan(), Policy: pol}); err == nil {
		t.Fatal("policy with both criteria disabled accepted")
	}
}

func ftoa(v float64) string { return strconv.FormatFloat(v, 'f', 7, 64) }

// TestConcurrentIngest проверяет под -race, что конкурентный приём пачек
// из нескольких горутин вместе с Advance и чтением сводок даёт тот же
// канонический итог, что отсортированный replay.
func TestConcurrentIngest(t *testing.T) {
	pts, msgs := eventfulDay(41, true)
	ref := referenceDecisions(t, msgs, pts)
	h := newHarness(t)
	h.clock.Set(afterAll())
	ctx := context.Background()
	var wg sync.WaitGroup
	for w := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var part []ports.RawMessage
			for i := w; i < len(msgs); i += 4 {
				part = append(part, msgs[i])
			}
			for len(part) > 0 {
				n := min(7, len(part))
				if _, err := h.eng.Ingest(ctx, part[:n], afterAll()); err != nil {
					t.Error(err)
					return
				}
				part = part[n:]
			}
		}()
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 20 {
			if _, err := h.eng.Advance(ctx, afterAll()); err != nil {
				t.Error(err)
			}
			if _, err := h.eng.Trips(ctx); err != nil {
				t.Error(err)
			}
			if _, err := h.eng.Fleet(ctx); err != nil {
				t.Error(err)
			}
		}
	}()
	wg.Wait()
	<-done
	h.advance(afterAll().Add(time.Hour))
	for _, trip := range []string{"T1", "T2"} {
		if got := Canonical(h.latest(trip)); !got.Equal(ref[trip]) {
			t.Errorf("%s differs\n got %+v\nwant %+v", trip, got, ref[trip])
		}
	}
	if n := len(h.stored()); n != len(msgs) {
		t.Fatalf("history %d, want %d", n, len(msgs))
	}
}

// TestRestartRecompute проверяет восстановление после перезапуска: новое
// ядро над теми же хранилищами после Advance и Recompute не создаёт лишних
// ревизий, а досылка после перезапуска пересчитывает рейс по полной истории.
func TestRestartRecompute(t *testing.T) {
	pts, msgs := eventfulDay(61, true)
	var first, rest []ports.RawMessage
	for i, m := range msgs {
		if pts[i].t.Before(t2Start.Add(13 * time.Minute)) {
			first = append(first, m)
		} else {
			rest = append(rest, m)
		}
	}
	ref := referenceDecisions(t, msgs, pts)
	h := newHarness(t)
	h.ingest(first, afterAll())
	h.advance(afterAll())
	revs := len(h.history("T1")) + len(h.history("T2"))
	clock := &fakeClock{t: afterAll()}
	eng, err := New(Config{
		TenantID: tenant, Plan: testPlan(), Policy: domain.DefaultPolicy("test-policy", 100),
		Sources: map[string]SourceConfig{source: {TenantID: tenant}},
		Ledger:  h.ledger, Observations: h.store, Revisions: h.revs, Clock: clock.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Advance(context.Background(), afterAll()); err != nil {
		t.Fatal(err)
	}
	if ids, err := eng.Recompute(context.Background()); err != nil || len(ids) != 0 {
		t.Fatalf("recompute after restart revised %v (%v)", ids, err)
	}
	if n := len(h.history("T1")) + len(h.history("T2")); n != revs {
		t.Fatalf("revisions %d after restart, want %d", n, revs)
	}
	if _, err := eng.Ingest(context.Background(), append(rest, first[:5]...), afterAll().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, trip := range []string{"T1", "T2"} {
		v, _, _ := eng.Trip(context.Background(), trip)
		if got := Canonical(v); !got.Equal(ref[trip]) {
			t.Errorf("%s after restart differs\n got %+v\nwant %+v", trip, got, ref[trip])
		}
	}
}
