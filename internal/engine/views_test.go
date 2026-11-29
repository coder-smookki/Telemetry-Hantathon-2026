package engine

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// TestNoShowAndBucketsProduct07 проверяет корзины сводки и оповещение
// «рейс не начат» (сценарии product-06, product-07): через NoShowAfterS
// после планового начала рейс без пригодных точек получает оповещение
// TRIP_NOT_STARTED (один раз) и корзину no_show, завершённый рейс с
// зачётом - credited_auto, сумма корзин равна числу рейсов; первая точка
// рейса разрешает оповещение; подтверждение оповещения пишет аудит, а
// повтор и чужой арендатор ничего не меняют.
func TestNoShowAndBucketsProduct07(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	pts := drive(t1Start, straightFwd, randomDts(91, 64), 30*time.Second)
	h.ingest(tripMessages(pts, "T1", true), t1End.Add(time.Minute))
	check := t2Start.Add(6 * time.Minute)
	h.advance(check)
	a := alertsOf(t, h.eng, ports.AlertTripNotStarted, "T2")
	if len(a) != 1 || a[0].State != ports.AlertNew || a[0].Priority != ports.PriorityHigh || a[0].Audience != ports.AudienceDispatcher {
		t.Fatalf("no-show alert %+v", a)
	}
	if got := alertsOf(t, h.eng, ports.AlertTripNotStarted, "T1"); len(got) != 0 {
		t.Fatalf("started trip got a no-show alert %+v", got)
	}
	h.advance(check.Add(time.Minute))
	if got := alertsOf(t, h.eng, ports.AlertTripNotStarted, "T2"); len(got) != 1 || got[0].Count != 1 {
		t.Fatalf("no-show alert repeated %+v", got)
	}
	if s := h.summaryOf("T2"); s.Bucket != ports.BucketNoShow {
		t.Fatalf("T2 bucket %s", s.Bucket)
	}
	sum, err := h.eng.Summary(ctx, tenant, "2026-03-01")
	if err != nil || sum.CreditedAuto != 1 || sum.NoShow != 1 || sum.Trips != 2 {
		t.Fatalf("summary %+v %v", sum.SummaryCounts, err)
	}
	c := sum.SummaryCounts
	if total := c.CreditedAuto + c.CreditedManual + c.FailedProven + c.FailedData + c.FailedConfig + c.FailedManual + c.Cancelled + c.InProgress + c.NoShow + c.NotStarted; total != c.Trips {
		t.Fatalf("buckets sum to %d of %d trips", total, c.Trips)
	}
	acked, err := h.eng.AckAlert(ctx, tenant, a[0].ID, dispatcherActor)
	if err != nil || acked.State != ports.AlertAcked || acked.AckedBy != dispatcherActor.ID {
		t.Fatalf("ack %+v %v", acked, err)
	}
	if again, err := h.eng.AckAlert(ctx, tenant, a[0].ID, dispatcherActor); err != nil || again.State != ports.AlertAcked {
		t.Fatalf("repeated ack %+v %v", again, err)
	}
	if _, err := h.eng.AckAlert(ctx, "t2", a[0].ID, dispatcherActor); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("foreign ack %v", err)
	}
	if recs, _ := h.eng.Audit(ctx, tenant, ports.AuditQuery{Action: ports.AuditAlertAcknowledged}); len(recs) != 1 {
		t.Fatalf("ack audit %+v", recs)
	}
	p2 := drive(t2Start, straightRev, []int{10}, 0)
	h.ingest([]ports.RawMessage{pointMsg(p2[40], msgOpt{id: "T2-41"})}, check.Add(2*time.Minute))
	if got := alertsOf(t, h.eng, ports.AlertTripNotStarted, "T2"); len(got) != 1 || got[0].State != ports.AlertResolved {
		t.Fatalf("no-show alert after the first point %+v", got)
	}
	if s := h.summaryOf("T2"); s.Bucket != ports.BucketInProgress {
		t.Fatalf("T2 bucket after the first point %s", s.Bucket)
	}
}

// TestHistoryChannelKeepsLiveTelemetry05 проверяет telemetry-05: загрузка
// истории каналом HISTORY пересчитывает рейс, но не двигает live-позицию,
// не снимает Stale и не закрывает потерю связи; следующий живой приём
// закрывает её.
func TestHistoryChannelKeepsLiveTelemetry05(t *testing.T) {
	h := newHarness(t)
	pts := drive(t1Start, straightFwd, []int{10}, 30*time.Second)
	msgs := tripMessages(pts, "T1", true)
	live, _ := splitAt(pts, t1Start.Add(5*time.Minute))
	for i := range live {
		h.ingest(msgs[i:i+1], live[i].t.Add(time.Second))
	}
	h.advance(live[len(live)-1].t.Add(2 * time.Minute))
	before, ok, _ := h.eng.Live(context.Background(), tenant, device)
	if !ok || !before.Stale {
		t.Fatalf("fixture: live %+v", before)
	}
	hist := make([]ports.RawMessage, 0, len(msgs)-len(live))
	for _, m := range msgs[len(live):] {
		m.Channel = ports.ChannelHistory
		hist = append(hist, m)
	}
	at := t1Start.Add(time.Hour)
	res := h.ingest(hist, at)
	if res.Accepted != len(hist) || len(res.LiveAdvanced) != 0 || len(res.Revised) == 0 {
		t.Fatalf("history load %+v", res)
	}
	after, _, _ := h.eng.Live(context.Background(), tenant, device)
	if after.Version != before.Version || !after.EventTime.Equal(before.EventTime) || !after.Stale {
		t.Fatalf("history moved live: before %+v after %+v", before, after)
	}
	if out := h.outages(); len(out) != 0 {
		t.Fatalf("history closed the link outage: %+v", out)
	}
	h.ingest([]ports.RawMessage{pointMsg(point{t: at, x: lineLenM}, msgOpt{id: "LIVE-1"})}, at.Add(time.Second))
	if out := h.outages(); len(out) != 1 {
		t.Fatalf("live message after the silence: outages %+v", out)
	}
}

// TestMapReaderTrack проверяет карту доказательств (запрос веб-клиента):
// вариант маршрута отдаётся только своему арендатору, трек рейса содержит
// точки окна с расстоянием и положением вдоль линии, выброс положения
// помечен Excluded и не пригоден, а рейс чужого арендатора не раскрывается.
func TestMapReaderTrack(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	pts := drive(t1Start, straightFwd, []int{10}, 30*time.Second)
	pts[30].y = 900
	h.ingest(tripMessages(pts, "T1", true), t1End.Add(time.Minute))
	if p, ok, err := h.eng.Pattern(ctx, tenant, "F"); err != nil || !ok || len(p.Stops) != 9 || len(p.Shape) == 0 {
		t.Fatalf("pattern %+v %v %v", p, ok, err)
	}
	if _, ok, _ := h.eng.Pattern(ctx, "t2", "F"); ok {
		t.Fatal("pattern of another tenant revealed")
	}
	tr, ok, err := h.eng.Track(ctx, tenant, "T1")
	if err != nil || !ok || tr.DeviceID != device || tr.Revision != h.latest("T1").Revision || len(tr.Items) < 100 {
		t.Fatalf("track %d items device %q revision %d ok %v err %v", len(tr.Items), tr.DeviceID, tr.Revision, ok, err)
	}
	spikes, usable := 0, 0
	for _, p := range tr.Items {
		switch {
		case p.Usable && p.DistanceM != nil && p.ProgressM != nil:
			usable++
		case p.Excluded == string(domain.EventPositionSpike):
			spikes++
		}
	}
	if spikes != 1 || usable < 100 {
		t.Fatalf("track: %d spikes, %d usable points", spikes, usable)
	}
	if _, ok, _ := h.eng.Track(ctx, "t2", "T1"); ok {
		t.Fatal("track of another tenant revealed")
	}
}

// TestLiveGateTelemetry13 проверяет ворота live-позиции (telemetry-13):
// точка в 25 км через 10 с после позиции A маркер не двигает (уведомление
// с Suspect, LiveAdvanced пуст), следующая точка в 80 м от A через 10 с
// переносит маркер; две согласованные далёкие точки, разнесённые на 25 с,
// переносят маркер ко второй.
func TestLiveGateTelemetry13(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	sub, err := h.eng.Subscribe(t.Context(), tenant)
	if err != nil {
		t.Fatal(err)
	}
	at := t1Start.Add(2 * time.Minute)
	a := point{t: at, x: 1200, speedKmh: 36, course: 90}
	b := point{t: at.Add(10 * time.Second), x: 1200, y: 25000, speedKmh: 36, course: 90}
	c := point{t: at.Add(20 * time.Second), x: 1280, speedKmh: 36, course: 90}
	h.ingest([]ports.RawMessage{pointMsg(a, msgOpt{id: "A"})}, a.t.Add(time.Second))
	drain(sub)
	res := h.ingest([]ports.RawMessage{pointMsg(b, msgOpt{id: "B"})}, b.t.Add(time.Second))
	live, _, _ := h.eng.Live(ctx, tenant, device)
	if len(res.LiveAdvanced) != 0 || live.EventID != "A" || !live.Suspect {
		t.Fatalf("jump moved the marker: %+v live %+v", res, live)
	}
	if n := kinds(drain(sub), NotifyPositionDelta); len(n) != 1 || !n[0].Payload.(ports.LivePosition).Suspect {
		t.Fatalf("suspect notification %+v", n)
	}
	h.ingest([]ports.RawMessage{pointMsg(c, msgOpt{id: "C"})}, c.t.Add(time.Second))
	if live, _, _ := h.eng.Live(ctx, tenant, device); live.EventID != "C" || live.Suspect {
		t.Fatalf("plausible point did not move the marker: %+v", live)
	}
	d1 := point{t: at.Add(30 * time.Second), x: 1300, y: 9000, speedKmh: 36, course: 90}
	d2 := point{t: at.Add(55 * time.Second), x: 1550, y: 9000, speedKmh: 36, course: 90}
	h.ingest([]ports.RawMessage{pointMsg(d1, msgOpt{id: "D1"})}, d1.t.Add(time.Second))
	if live, _, _ := h.eng.Live(ctx, tenant, device); live.EventID != "C" {
		t.Fatalf("first far point moved the marker: %+v", live)
	}
	h.ingest([]ports.RawMessage{pointMsg(d2, msgOpt{id: "D2"})}, d2.t.Add(time.Second))
	if live, _, _ := h.eng.Live(ctx, tenant, device); live.EventID != "D2" || live.Suspect {
		t.Fatalf("two consistent points did not move the marker: %+v", live)
	}
}

// TestPlanMissingReview проверяет PLAN_MISSING (stops-15): точка за дату
// обслуживания без опубликованного плана попадает в разбор с кодом
// PLAN_MISSING, инженер получает одно оповещение на дату, вердиктов нет.
func TestPlanMissingReview(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	other := point{t: t1Start.Add(48 * time.Hour), x: 1000}
	h.ingest([]ports.RawMessage{pointMsg(other, msgOpt{id: "X-1"})}, other.t.Add(time.Second))
	other.t = other.t.Add(10 * time.Second)
	h.ingest([]ports.RawMessage{pointMsg(other, msgOpt{id: "X-2"})}, other.t.Add(time.Second))
	items, _ := h.eng.Review(ctx, tenant)
	if len(items) != 2 || items[0].Code != domain.ReasonPlanMissing || items[1].Code != domain.ReasonPlanMissing {
		t.Fatalf("review %+v", items)
	}
	a := alertsOf(t, h.eng, domain.ReasonPlanMissing, "")
	if len(a) != 1 || a[0].Audience != ports.AudienceEngineer || a[0].Count != 2 || a[0].ServiceDate != "2026-03-03" {
		t.Fatalf("plan missing alert %+v", a)
	}
	inside := point{t: t1Start.Add(-3 * time.Hour), x: 1000}
	h.ingest([]ports.RawMessage{pointMsg(inside, msgOpt{id: "X-3"})}, inside.t.Add(time.Second))
	if items, _ := h.eng.Review(ctx, tenant); items[2].Code != "" {
		t.Fatalf("point of a planned date outside trip windows got code %q", items[2].Code)
	}
}

// TestOneVisitTimeStops11 закрепляет решение заказчика 6 (сценарий
// stops-11) в вердикте ядра: у каждой остановки одно время посещения - для
// начальной это отправление (последняя точка в радиусе перед уходом), для
// остальных - прибытие (первая точка в радиусе). Шаг 9 с при 10 м/с не
// ставит ни одну точку ровно на границу радиуса.
func TestOneVisitTimeStops11(t *testing.T) {
	h := newHarness(t)
	depart := t1Start.Add(time.Minute)
	var pts []point
	for at := t1Start.Add(-2 * time.Minute); at.Before(depart); at = at.Add(10 * time.Second) {
		pts = append(pts, point{t: at, x: 0, course: 90})
	}
	for _, p := range drive(depart, straightFwd, []int{9}, 30*time.Second) {
		pts = append(pts, p)
	}
	h.ingest(tripMessages(pts, "T1", true), t1End.Add(time.Minute))
	h.advance(afterAll())
	v := h.latest("T1")
	radius := h.eng.pol.StopRadiusM
	for _, s := range v.Stops {
		stopX := float64(s.Seq-1) * stopStepM
		var want time.Time
		for _, p := range pts {
			if math.Abs(p.x-stopX) > radius {
				continue
			}
			if s.Seq == 1 {
				want = p.t
				continue
			}
			want = p.t
			break
		}
		if s.ActualTime == nil || !s.ActualTime.Equal(want) {
			t.Fatalf("stop %d visit time %v, want %v", s.Seq, s.ActualTime, want)
		}
	}
}
