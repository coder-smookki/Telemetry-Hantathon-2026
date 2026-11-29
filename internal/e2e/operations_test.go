package e2e

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
	"transitlab/internal/sim"
)

// TestLateHistoryAndManualDecision проходит через HTTP API сценарий
// заказчика «кончились деньги на SIM» по правилам волны 5 (решения
// заказчика 2 и 3): устройство передаёт первую половину рейса и пропадает;
// после завершения рейс - окончательный незачёт по недостатку данных;
// диспетчер ставит ручной зачёт; на следующий день (дата суточного наряда
// закончилась, горизонт исправлений не прошёл) инженер загружает историю
// устройства - данные сохраняются как ожидающие (LATE_DATA_PENDING) без
// новой ревизии; пересчёт рейса человеком применяет их: новая ревизия с
// автоматическим зачётом, ручное решение сохраняется; повторный пересчёт
// ничего не меняет; отмена ручного решения оставляет автоматический зачёт;
// журнал аудита фиксирует всех исполнителей; руководитель видит итог в
// сводке, но не может вмешаться.
func TestLateHistoryAndManualDecision(t *testing.T) {
	ctx := context.Background()
	p, err := BuiltinPlan(1, 1)
	if err != nil {
		t.Fatal(err)
	}
	pol := domain.DefaultPolicy("e2e", 100)
	st := standFor(t, p, pol)
	run, err := BuildScenario(ScenarioNormal, p, 7, "sim")
	if err != nil {
		t.Fatal(err)
	}
	out, err := sim.Run(run.Scenario, p, sim.PlanSourceFile)
	if err != nil {
		t.Fatal(err)
	}
	trip := p.Trips[0]
	for _, tr := range p.Trips {
		if tr.PlannedStart.Before(trip.PlannedStart) {
			trip = tr
		}
	}
	cut := trip.PlannedStart.Add(trip.PlannedEnd.Sub(trip.PlannedStart) / 2)
	var live, offline []sim.Delivery
	for _, d := range out.Deliveries {
		if d.EventTime.Before(cut) {
			live = append(live, d)
		} else if d.EventTime.Before(trip.PlannedEnd.Add(15 * time.Minute)) {
			offline = append(offline, d)
		}
	}
	if len(offline) == 0 || len(live) == 0 {
		t.Fatalf("scenario split: %d live, %d offline", len(live), len(offline))
	}
	c := st.Client()
	liveBatches, err := FromDeliveries(live, DefaultBatchWindow, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Deliver(ctx, c, "sim", liveBatches, st.Before); err != nil {
		t.Fatal(err)
	}
	st.Clock.Set(FinishAfter(p, pol))
	if _, err := c.Advance(ctx, time.Time{}); err != nil {
		t.Fatal(err)
	}
	failed, err := c.Trip(ctx, trip.TripID)
	if err != nil {
		t.Fatal(err)
	}
	if failed.Status != domain.StatusFinal || failed.Result != domain.TriFail || !slices.Contains(failed.ReasonCodes, domain.ReasonInsufficientEvidence) {
		t.Fatalf("after outage: %s %s %v", failed.Status, failed.Result, failed.ReasonCodes)
	}
	viewer := NewClient(st.Server.URL, StandViewerKey)
	var se *StatusError
	if _, err := viewer.Decide(ctx, trip.TripID, domain.TriPass, "x"); !errors.As(err, &se) || se.Status != 403 {
		t.Fatalf("manager decision: %v, want 403", err)
	}
	credited, err := c.Decide(ctx, trip.TripID, domain.TriPass, "устройство без связи, рейс выполнен по путевому листу")
	if err != nil {
		t.Fatal(err)
	}
	if credited.Result != domain.TriPass || credited.Verdict.AutoResult != domain.TriFail || credited.Revision != failed.Revision+1 ||
		!strings.HasPrefix(credited.ChangeReason, "ручной зачёт: ") {
		t.Fatalf("manual credit: %s auto %s rev %d %q", credited.Result, credited.Verdict.AutoResult, credited.Revision, credited.ChangeReason)
	}
	nextDay := FinishAfter(p, pol).Add(24 * time.Hour)
	st.Clock.Set(nextDay)
	history, err := FromDeliveries(offline, DefaultBatchWindow, 0)
	if err != nil {
		t.Fatal(err)
	}
	engineer := st.Client()
	engineer.IngestKey = StandEngineerKey
	stats, err := Deliver(ctx, engineer, "sim", history, nil)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Accepted == 0 || stats.Rejected != 0 {
		t.Fatalf("history reload: %+v", stats)
	}
	held, err := c.Trip(ctx, trip.TripID)
	if err != nil {
		t.Fatal(err)
	}
	if held.Revision != credited.Revision || held.Result != domain.TriPass || held.Pending.Count == 0 || held.Pending.Reason != domain.ReasonLateDataPending {
		t.Fatalf("after reload: rev %d (credited %d) %s pending %+v; want the data held for a person's recompute", held.Revision, credited.Revision, held.Result, held.Pending)
	}
	applied, err := c.RecomputeTrip(ctx, trip.TripID)
	if err != nil || !applied.Revised || applied.Trip == nil || applied.AppliedPending == 0 || applied.Stage != domain.RecomputeManual {
		t.Fatalf("recompute with pending data: %+v %v", applied, err)
	}
	reloaded := *applied.Trip
	if reloaded.Revision <= credited.Revision || reloaded.Result != domain.TriPass || reloaded.Verdict.AutoResult != domain.TriPass ||
		reloaded.Verdict.Manual == nil || !strings.Contains(reloaded.ChangeReason, "auto FAIL->PASS") || slices.Contains(reloaded.ReasonCodes, domain.ReasonInsufficientEvidence) ||
		reloaded.Pending.Count != 0 {
		t.Fatalf("after the recompute: rev %d %s auto %s %q %v pending %+v", reloaded.Revision, reloaded.Result, reloaded.Verdict.AutoResult, reloaded.ChangeReason, reloaded.ReasonCodes, reloaded.Pending)
	}
	rec, err := c.RecomputeTrip(ctx, trip.TripID)
	if err != nil || rec.Revised || rec.Trip == nil || rec.Trip.Revision != reloaded.Revision {
		t.Fatalf("repeat recompute: %+v %v", rec, err)
	}
	rng, err := c.RecomputeRange(ctx, trip.PlannedStart.Add(-time.Hour), trip.PlannedEnd.Add(time.Hour), "")
	if err != nil || !slices.Contains(rng.Trips, trip.TripID) || slices.Contains(rng.Revised, trip.TripID) {
		t.Fatalf("range recompute: %+v %v; the recomputed trip must not change, other trips may apply their pending history", rng, err)
	}
	revoked, err := c.RevokeDecision(ctx, trip.TripID)
	if err != nil || revoked.Result != domain.TriPass || revoked.Verdict.Manual != nil || !strings.HasPrefix(revoked.ChangeReason, "ручное решение отменено") {
		t.Fatalf("revoke: %+v %v", revoked.Verdict.Manual, err)
	}
	revs, err := c.Revisions(ctx, trip.TripID)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range revs {
		if r.Revision != i+1 || (i > 0 && (r.Supersedes == nil || *r.Supersedes != i)) {
			t.Fatalf("revision chain broken at %d", i)
		}
	}
	audit, err := c.Audit(ctx)
	if err != nil {
		t.Fatal(err)
	}
	actors := map[string]string{}
	for _, r := range audit {
		actors[r.Action] = r.Actor
	}
	want := map[string]string{
		ports.AuditDecisionSet: "e2e-dispatcher", ports.AuditDecisionRevoke: "e2e-dispatcher",
		ports.AuditHistoryReload: "e2e-engineer", ports.AuditRecomputeTrip: "e2e-engineer", ports.AuditRecomputeRange: "e2e-engineer",
	}
	for action, actor := range want {
		if actors[action] != actor {
			t.Errorf("audit %s by %q, want %q (log %+v)", action, actors[action], actor, actors)
		}
	}
	sum, err := viewer.Summary(ctx, trip.ServiceDate)
	if err != nil || sum.Trips == 0 || sum.Passed == 0 {
		t.Fatalf("summary: %+v %v", sum, err)
	}
}
