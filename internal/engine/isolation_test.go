package engine

import (
	"context"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/memstore"
	"transitlab/internal/ports"
)

// otherTenant и otherSource - арендатор без плана и его источник в тестах
// изоляции арендаторов.
const (
	otherTenant = "t2"
	otherSource = "sim-t2"
)

// newTenantHarness создаёт ядро с источником арендатора без плана и
// ёмкостью канала подписчика notifyBuf (0 - по умолчанию).
func newTenantHarness(t *testing.T, notifyBuf int) *harness {
	t.Helper()
	h := &harness{t: t, ledger: memstore.NewLedger(), store: memstore.NewObservations(), revs: memstore.NewRevisions(), clock: &fakeClock{t: t1Start}}
	eng, err := New(Config{
		TenantID: tenant, Plan: testPlan(), Policy: domain.DefaultPolicy("test-policy", 100),
		Sources: map[string]SourceConfig{source: {TenantID: tenant}, otherSource: {TenantID: otherTenant}},
		Ledger:  h.ledger, Observations: h.store, Revisions: h.revs, Clock: h.clock.Now,
		NotifyBuffer: notifyBuf,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.eng = eng
	return h
}

// asTenant возвращает копии сообщений m от источника и арендатора без
// плана с теми же точками.
func asTenant(msgs []ports.RawMessage) []ports.RawMessage {
	out := make([]ports.RawMessage, len(msgs))
	for i, m := range msgs {
		m.TenantID, m.SourceID = otherTenant, otherSource
		out[i] = m
	}
	return out
}

// TestTenantInVerdictAndNotifications проверяет, что вердикт, сводка и
// уведомления несут арендатора плана и ТС рейса, точки другого арендатора с
// тем же device_id не попадают в рейсы плана и уходят в его очередь
// разбора, а уведомления помечены арендатором владельца.
func TestTenantInVerdictAndNotifications(t *testing.T) {
	h := newTenantHarness(t, 0)
	sub, err := h.eng.Subscribe(t.Context(), tenant)
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := h.eng.Subscribe(t.Context(), otherTenant)
	if err != nil {
		t.Fatal(err)
	}
	pts := drive(t1Start, straightFwd, randomDts(71, 64), 30*time.Second)
	msgs := tripMessages(pts, "T1", true)
	h.ingest(msgs[:20], pts[19].t.Add(time.Second))
	res := h.ingest(asTenant(msgs[:20]), pts[19].t.Add(2*time.Second))
	if res.Accepted != 20 || len(res.Revised) != 0 {
		t.Fatalf("foreign batch: %+v", res)
	}
	v := h.latest("T1")
	if v.TenantID != tenant || v.VehicleID != device || v.InputRevision != 20 {
		t.Fatalf("verdict tenant %q vehicle %q input %d", v.TenantID, v.VehicleID, v.InputRevision)
	}
	sum, err := h.eng.Trips(context.Background())
	if err != nil || len(sum) != 2 || sum[0].TenantID != tenant || sum[1].TenantID != tenant {
		t.Fatalf("summaries %+v %v", sum, err)
	}
	seen := map[string]bool{}
	for _, n := range append(drain(sub), drain(foreign)...) {
		switch n.Kind {
		case NotifyPositionDelta:
			p := n.Payload.(ports.LivePosition)
			if n.TenantID != p.TenantID || n.TenantID == "" {
				t.Fatalf("position.delta tenant %q payload %q", n.TenantID, p.TenantID)
			}
			seen["pos/"+n.TenantID] = true
		case NotifyTripRevised:
			if n.TenantID != tenant || n.Payload.(domain.Verdict).TenantID != tenant {
				t.Fatalf("trip.revised tenant %q", n.TenantID)
			}
			seen["trip/"+n.TenantID] = true
		}
	}
	if !seen["pos/"+tenant] || !seen["pos/"+otherTenant] || !seen["trip/"+tenant] || seen["trip/"+otherTenant] {
		t.Fatalf("notification tenants: %v", seen)
	}
	for _, n := range drain(sub) {
		t.Fatalf("late notification %+v", n)
	}
	mine, _ := h.eng.Review(context.Background(), tenant)
	theirs, _ := h.eng.Review(context.Background(), otherTenant)
	if len(mine) != 0 || len(theirs) != 20 || theirs[0].Outcome != ports.ReviewUnassigned || theirs[0].TenantID != otherTenant {
		t.Fatalf("review: mine %d theirs %d %+v", len(mine), len(theirs), theirs)
	}
	if p, ok, _ := h.eng.Live(context.Background(), otherTenant, device); !ok || p.TenantID != otherTenant {
		t.Fatalf("foreign live %+v %v", p, ok)
	}
}

// TestForeignBatchHidesRevisedTrips проверяет, что пачка арендатора без
// плана не получает в Revised рейсы плана, пересчитанные во время её
// приёма по чужой отметке, а пачка арендатора плана получает.
func TestForeignBatchHidesRevisedTrips(t *testing.T) {
	h := newTenantHarness(t, 0)
	pts := drive(t1Start, straightFwd, randomDts(72, 64), 30*time.Second)
	msgs := tripMessages(pts, "T1", true)
	h.eng.mu.Lock()
	h.eng.dirty["T2"] = dirtyMark{data: true}
	h.eng.mu.Unlock()
	res := h.ingest(asTenant(msgs[:1]), pts[0].t.Add(time.Second))
	if len(res.Revised) != 0 {
		t.Fatalf("foreign batch saw plan trips: %+v", res.Revised)
	}
	if _, ok, _ := h.eng.Trip(context.Background(), "T2"); !ok {
		t.Fatal("dirty trip was not recomputed")
	}
	h.eng.mu.Lock()
	h.eng.dirty["T2"] = dirtyMark{finish: true}
	h.eng.finished["T2"] = true
	h.eng.mu.Unlock()
	res = h.ingest(msgs[:1], pts[0].t.Add(2*time.Second))
	if len(res.Revised) != 2 {
		t.Fatalf("plan batch revised %v, want T1 and T2", res.Revised)
	}
}

// TestStampLegacyRevision проверяет, что ревизия арендатора плана,
// сохранённая без ТС, читается с ТС рейса, а рейс без VehicleID получает ТС
// из DevicePatterns.
func TestStampLegacyRevision(t *testing.T) {
	p := testPlan()
	p.Trips[1].VehicleID = ""
	revs := memstore.NewRevisions()
	if _, err := revs.Commit(context.Background(), domain.Verdict{TripID: "T1", TenantID: tenant, Lifecycle: domain.LifecycleInProgress}, 0); err != nil {
		t.Fatal(err)
	}
	clock := &fakeClock{t: afterAll()}
	eng, err := New(Config{TenantID: tenant, Plan: p, Policy: domain.DefaultPolicy("test-policy", 100), Revisions: revs,
		DevicePatterns: map[string][]string{"BUS9": {"R"}}, Clock: clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	v, ok, err := eng.Trip(context.Background(), "T1")
	if err != nil || !ok || v.TenantID != tenant || v.VehicleID != device {
		t.Fatalf("legacy revision read as tenant %q vehicle %q (%v %v)", v.TenantID, v.VehicleID, ok, err)
	}
	if hist, _ := eng.Revisions(context.Background(), "T1"); len(hist) != 1 || hist[0].TenantID != tenant {
		t.Fatalf("legacy history %+v", hist)
	}
	if _, err := eng.Advance(context.Background(), afterAll()); err != nil {
		t.Fatal(err)
	}
	v2, ok, _ := eng.Trip(context.Background(), "T2")
	if !ok || v2.VehicleID != "BUS9" || v2.TenantID != tenant {
		t.Fatalf("pattern-served trip: vehicle %q tenant %q", v2.VehicleID, v2.TenantID)
	}
}

// TestNotificationSeq проверяет номер уведомлений: он растёт на 1 с каждым
// уведомлением независимо от вида и подписчика, а подписчик с
// переполненным каналом видит пропуск номера и потерю в
// DroppedNotifications.
func TestNotificationSeq(t *testing.T) {
	h := newTenantHarness(t, 4)
	fast, err := h.eng.Subscribe(t.Context(), tenant)
	if err != nil {
		t.Fatal(err)
	}
	slow, err := h.eng.Subscribe(t.Context(), tenant)
	if err != nil {
		t.Fatal(err)
	}
	pts := drive(t1Start, straightFwd, randomDts(73, 64), 30*time.Second)
	msgs := tripMessages(pts, "T1", true)
	var fastSeen []ports.Notification
	for i, m := range msgs[:30] {
		h.ingest([]ports.RawMessage{m}, pts[i].t.Add(time.Second))
		fastSeen = append(fastSeen, drain(fast)...)
	}
	kinds := map[string]bool{}
	for i, n := range fastSeen {
		if n.Seq != uint64(i+1) {
			t.Fatalf("fast subscriber: notification %d has seq %d", i, n.Seq)
		}
		kinds[n.Kind] = true
	}
	if !kinds[NotifyPositionDelta] || !kinds[NotifyTripRevised] || h.eng.LastSeq(tenant) != uint64(len(fastSeen)) {
		t.Fatalf("kinds %v last seq %d seen %d", kinds, h.eng.LastSeq(tenant), len(fastSeen))
	}
	got := drain(slow)
	if len(got) != 4 || got[3].Seq != 4 || h.eng.DroppedNotifications() != int64(len(fastSeen)-4) {
		t.Fatalf("slow subscriber got %d (last seq %d), dropped %d", len(got), got[len(got)-1].Seq, h.eng.DroppedNotifications())
	}
	h.ingest(msgs[30:31], pts[30].t.Add(time.Second))
	next := drain(slow)
	if len(next) == 0 || next[0].Seq <= got[3].Seq+1 {
		t.Fatalf("slow subscriber must see a seq gap: after %d got %+v", got[3].Seq, next)
	}
}

// TestNotificationSeqPerTenant проверяет изоляцию потоков уведомлений
// арендаторов: всплеск уведомлений другого арендатора не занимает канал
// подписчика с малой ёмкостью, не учитывается как его потеря и не
// сдвигает номера, поэтому первое уведомление своего арендатора приходит с
// Seq = 1 без пропуска.
func TestNotificationSeqPerTenant(t *testing.T) {
	h := newTenantHarness(t, 2)
	mine, err := h.eng.Subscribe(t.Context(), tenant)
	if err != nil {
		t.Fatal(err)
	}
	pts := drive(t1Start, straightFwd, randomDts(75, 64), 30*time.Second)
	msgs := tripMessages(pts, "T1", true)
	foreign := asTenant(msgs[:30])
	for i, m := range foreign {
		h.ingest([]ports.RawMessage{m}, pts[i].t.Add(time.Second))
	}
	if got := drain(mine); len(got) != 0 || h.eng.DroppedNotifications() != 0 || h.eng.LastSeq(tenant) != 0 || h.eng.LastSeq(otherTenant) == 0 {
		t.Fatalf("foreign burst reached the subscriber: %d notes, dropped %d, seq %d/%d", len(got), h.eng.DroppedNotifications(), h.eng.LastSeq(tenant), h.eng.LastSeq(otherTenant))
	}
	h.ingest(msgs[:1], pts[0].t.Add(time.Second))
	got := drain(mine)
	if len(got) == 0 || got[0].Seq != 1 || got[0].TenantID != tenant {
		t.Fatalf("own notifications after the foreign burst: %+v", got)
	}
}

// TestStaleNotification проверяет переход в Stale: Advance после
// StaleAfterS без приёма публикует position.delta со Stale = true и новой
// версией один раз; приём любого разобранного сообщения (здесь повтор)
// снимает признак новой версией без продвижения позиции; Advance с
// моментом в прошлом признак не снимает.
func TestStaleNotification(t *testing.T) {
	h := newTenantHarness(t, 0)
	sub, err := h.eng.Subscribe(t.Context(), tenant)
	if err != nil {
		t.Fatal(err)
	}
	pts := drive(t1Start, straightFwd, randomDts(74, 64), 30*time.Second)
	msgs := tripMessages(pts, "T1", true)
	recv := pts[3].t.Add(time.Second)
	h.ingest(msgs[:4], recv)
	positions := func() []ports.LivePosition {
		var out []ports.LivePosition
		for _, n := range drain(sub) {
			if n.Kind == NotifyPositionDelta && n.DeviceID == device {
				out = append(out, n.Payload.(ports.LivePosition))
			}
		}
		return out
	}
	start := positions()
	if len(start) == 0 || start[len(start)-1].Stale {
		t.Fatalf("initial positions %+v", start)
	}
	v0 := start[len(start)-1].Version
	h.advance(recv.Add(45 * time.Second))
	if got := positions(); len(got) != 0 {
		t.Fatalf("stale reported at exactly StaleAfterS: %+v", got)
	}
	h.advance(recv.Add(46 * time.Second))
	got := positions()
	if len(got) != 1 || !got[0].Stale || got[0].Version != v0+1 || got[0].EventTime != start[len(start)-1].EventTime {
		t.Fatalf("stale notification %+v (v0 %d)", got, v0)
	}
	if p, _, _ := h.eng.Live(context.Background(), tenant, device); !p.Stale || p.Version != v0+1 {
		t.Fatalf("live after stale %+v", p)
	}
	h.advance(recv.Add(90 * time.Second))
	h.advance(recv.Add(10 * time.Second))
	if got := positions(); len(got) != 0 {
		t.Fatalf("repeated or reverted stale: %+v", got)
	}
	res := h.ingest(msgs[:1], recv.Add(100*time.Second))
	got = positions()
	if res.Duplicates != 1 || len(res.LiveAdvanced) != 0 || len(got) != 1 || got[0].Stale || got[0].Version != v0+2 {
		t.Fatalf("fresh again: result %+v notifications %+v", res, got)
	}
	h.ingest(msgs[4:5], recv.Add(101*time.Second))
	got = positions()
	if len(got) != 1 || got[0].Stale || got[0].Version != v0+3 {
		t.Fatalf("advance after fresh: %+v", got)
	}
}

// TestLinkOutagesAndReviewByTenant проверяет, что LinkOutages и Review
// отдают данные только запрошенного арендатора.
func TestLinkOutagesAndReviewByTenant(t *testing.T) {
	h := newTenantHarness(t, 0)
	pts := drive(t1Start, straightFwd, randomDts(75, 64), 30*time.Second)
	msgs := tripMessages(pts, "T1", true)
	h.ingest(msgs[:2], pts[1].t)
	h.ingest(msgs[2:4], pts[1].t.Add(3*time.Minute))
	outside := pts[0]
	outside.t = day.Add(15 * time.Hour)
	h.ingest([]ports.RawMessage{pointMsg(outside, msgOpt{id: "OUT"})}, day.Add(15*time.Hour))
	own, err := h.eng.LinkOutages(context.Background(), tenant, device)
	if err != nil || len(own) != 2 || own[0].Type != domain.EventLinkOutage {
		t.Fatalf("own outages %+v %v", own, err)
	}
	if foreign, _ := h.eng.LinkOutages(context.Background(), otherTenant, device); len(foreign) != 0 {
		t.Fatalf("foreign outages %+v", foreign)
	}
	review, _ := h.eng.Review(context.Background(), tenant)
	if len(review) != 1 || review[0].EventID != "OUT" || review[0].Outcome != ports.ReviewUnassigned {
		t.Fatalf("review %+v", review)
	}
	if other, _ := h.eng.Review(context.Background(), otherTenant); len(other) != 0 {
		t.Fatalf("foreign review %+v", other)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := h.eng.LinkOutages(ctx, tenant, device); err == nil {
		t.Fatal("cancelled context accepted by LinkOutages")
	}
	if _, err := h.eng.Review(ctx, tenant); err == nil {
		t.Fatal("cancelled context accepted by Review")
	}
}
