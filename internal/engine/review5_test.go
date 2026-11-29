package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/memstore"
	"transitlab/internal/ports"
)

// failCommits - хранилище ревизий, следующие fails записей в которое не
// удаются (сбой базы после сохранения наблюдения, до записи ревизии).
type failCommits struct {
	ports.RevisionStore
	fails atomic.Int32
}

func (f *failCommits) Commit(ctx context.Context, v domain.Verdict, expected int) (domain.Verdict, error) {
	if f.fails.Add(-1) >= 0 {
		return domain.Verdict{}, errors.New("connection reset")
	}
	return f.RevisionStore.Commit(ctx, v, expected)
}

// startupRecovery выполняет восстановление при запуске, как
// cmd/transitlab-api: Advance на момент at и автоматический Recompute всех
// рейсов.
func startupRecovery(t *testing.T, h *harness, at time.Time) {
	t.Helper()
	if _, err := h.eng.Advance(context.Background(), at); err != nil {
		t.Fatal(err)
	}
	if _, err := h.eng.Recompute(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// TestZoneAfterHorizonNotAppliedOnRestartStream05 проверяет stream-05 и
// решение заказчика 2: после горизонта исправлений диспетчер снимает или
// добавляет зону помех, ядро правильно не пересчитывает рейс (это может
// только инженер), а восстановление при перезапуске (Advance и
// автоматический Recompute) не переписывает окончательный вердикт по новому
// набору зон: ревизия и итог те же.
func TestZoneAfterHorizonNotAppliedOnRestartStream05(t *testing.T) {
	ctx := context.Background()
	z := domain.InterferenceZone{TenantID: tenant, Center: ll(5400, 250), RadiusM: 700, From: t1Start, To: t1End.Add(time.Hour), Reason: "глушение у аэропорта"}
	t.Run("zone removed after the horizon", func(t *testing.T) {
		zones := memstore.NewZones()
		mut := func(c *Config) { c.Zones = zones }
		h := newHarnessWith(t, mut)
		h.ingest(tripMessages(drive(t1Start, detourFwd, randomDts(21, 64), 30*time.Second), "T1", true), t1End)
		h.clock.Set(t1End)
		saved, _, err := h.eng.AddZone(ctx, z, dispatcherActor)
		if err != nil {
			t.Fatal(err)
		}
		h.advance(afterAll())
		h.clock.Set(afterHorizon)
		if _, revised, err := h.eng.RemoveZone(ctx, tenant, saved.ID, dispatcherActor); err != nil || len(revised) != 0 {
			t.Fatalf("zone removal after the horizon revised %v (%v)", revised, err)
		}
		before := h.latest("T1")
		if before.Status != domain.StatusFinal || before.Result != domain.TriPass {
			t.Fatalf("fixture: T1 %s %s %v", before.Status, before.Result, before.ReasonCodes)
		}
		r := h.restart(t, afterHorizon.Add(time.Hour), mut)
		startupRecovery(t, r, afterHorizon.Add(time.Hour))
		if after := r.latest("T1"); after.Revision != before.Revision || after.Result != before.Result {
			t.Fatalf("FINAL verdict rewritten without a person: rev %d %s -> rev %d %s actor %q %q", before.Revision, before.Result, after.Revision, after.Result, after.Actor, after.ChangeReason)
		}
	})
	t.Run("zone added after the horizon", func(t *testing.T) {
		zones := memstore.NewZones()
		mut := func(c *Config) { c.Zones = zones }
		h := newHarnessWith(t, mut)
		h.ingest(tripMessages(drive(t1Start, detourFwd, randomDts(21, 64), 30*time.Second), "T1", true), t1End)
		h.advance(afterAll())
		h.clock.Set(afterHorizon)
		if _, revised, err := h.eng.AddZone(ctx, z, dispatcherActor); err != nil || len(revised) != 0 {
			t.Fatalf("zone after the horizon revised %v (%v)", revised, err)
		}
		before := h.latest("T1")
		if before.Result != domain.TriFail || !hasReason(before, domain.ReasonOffRoute) {
			t.Fatalf("fixture: T1 %s %v", before.Result, before.ReasonCodes)
		}
		r := h.restart(t, afterHorizon.Add(time.Hour), mut)
		startupRecovery(t, r, afterHorizon.Add(time.Hour))
		if after := r.latest("T1"); after.Revision != before.Revision || after.Result != before.Result {
			t.Fatalf("FINAL verdict rewritten without a person: rev %d %s -> rev %d %s actor %q", before.Revision, before.Result, after.Revision, after.Result, after.Actor)
		}
	})
}

// TestAutoWindowDataRecoveredOnRestartStream05 проверяет, что то же правило
// не теряет данные окна автоматического пересчёта: точки, принятые в дату
// наряда, сохранены, а ревизия по ним не записана (сбой базы); перезапуск
// на следующий день (этап MANUAL) применяет их автоматически - ревизия
// автоматики с ними, ожидающих данных нет.
func TestAutoWindowDataRecoveredOnRestartStream05(t *testing.T) {
	var fc *failCommits
	h := newHarnessWith(t, func(c *Config) {
		fc = &failCommits{RevisionStore: c.Revisions}
		c.Revisions = fc
	})
	pts := drive(t1Start, straightFwd, randomDts(33, 64), 30*time.Second)
	live, _ := splitAt(pts, t1Start.Add(6*time.Minute))
	all := tripMessages(pts, "T1", true)
	for i := range live {
		h.ingest(all[i:i+1], live[i].t.Add(time.Second))
	}
	h.advance(afterAll())
	before := h.latest("T1")
	if before.Status != domain.StatusFinal || before.Result != domain.TriFail {
		t.Fatalf("fixture: T1 %s %s", before.Status, before.Result)
	}
	fc.fails.Store(commitAttempts)
	at := afterAll().Add(10 * time.Minute)
	h.clock.Set(at)
	if _, err := h.eng.Ingest(context.Background(), all[len(live):], at); err == nil {
		t.Fatal("fixture: the failed commit was not reported")
	}
	r := h.restart(t, nextDay, nil)
	startupRecovery(t, r, nextDay)
	after := r.latest("T1")
	if after.Revision != before.Revision+1 || after.Result != domain.TriPass || after.Actor != domain.ActorEngine {
		t.Fatalf("automatic-window data not recovered: rev %d %s actor %q (before rev %d)", after.Revision, after.Result, after.Actor, before.Revision)
	}
	if s := r.summaryOf("T1"); s.Pending.Count != 0 {
		t.Fatalf("data received in the automatic window is not pending: %+v", s.Pending)
	}
}

// beaconFixture возвращает ядро с маяком у остановки 3 варианта F и общим
// хранилищем маяков (опция mut), рейс T1 которого окончателен: точки с
// разрывом 200 с вокруг остановки 3 оставляют её UNKNOWN; checkpoint делает
// остановку 3 КП при объединении AND.
func beaconFixture(t *testing.T, checkpoint bool) (*harness, func(*Config)) {
	t.Helper()
	beacons := memstore.NewBeacons()
	mut := func(c *Config) {
		p := c.Plan
		p.Patterns[0].Stops[2].BeaconID = "BCN-F3"
		if checkpoint {
			p.Patterns[0].Stops[2].IsCheckpoint = true
			c.Policy.Combine = domain.CombineAND
		}
		c.Plan = p
		c.Beacons = beacons
	}
	h := newHarnessWith(t, mut)
	var pts []point
	for _, p := range drive(t1Start, straightFwd, randomDts(5, 64), 30*time.Second) {
		if p.t.After(t1Start.Add(230*time.Second)) && p.t.Before(t1Start.Add(430*time.Second)) {
			continue
		}
		pts = append(pts, p)
	}
	h.ingest(tripMessages(pts, "T1", true), t1End)
	h.advance(afterAll())
	if v := h.latest("T1"); v.Status != domain.StatusFinal || v.Stops[2].Status != domain.VisitUnknown {
		t.Fatalf("fixture: T1 %s stop 3 %s", v.Status, v.Stops[2].Status)
	}
	return h, mut
}

// beaconAt возвращает сообщение beacon-json о связи устройства рейса с
// маяком остановки 3 в момент at.
func beaconAt(at time.Time) ports.RawMessage {
	return ports.RawMessage{TenantID: tenant, SourceID: "ble", Format: "beacon-json",
		Payload: []byte(fmt.Sprintf(`{"device_id":%q,"beacon_id":"BCN-F3","event_time":%q}`, device, at.Format(time.RFC3339)))}
}

// TestLateBeaconStaysPendingAfterDecision проверяет решение заказчика 2 для
// посещений Bluetooth-маяков: посещение, принятое после даты наряда, - это
// ожидающие данные; ручное решение диспетчера (новая ревизия без пересчёта)
// не делает его учтённым, поэтому восстановление при перезапуске не
// применяет его автоматически (ревизия решения остаётся последней), а
// сводка после перезапуска снова показывает ожидающее посещение; пересчёт
// диспетчером применяет его (остановка 3 посещена по маяку), и следующий
// перезапуск ничего не меняет.
func TestLateBeaconStaysPendingAfterDecision(t *testing.T) {
	ctx := context.Background()
	h, mut := beaconFixture(t, false)
	res := h.ingest([]ports.RawMessage{beaconAt(t1Start.Add(300 * time.Second))}, nextDay)
	if len(res.Pending) != 1 || h.summaryOf("T1").Pending.Reason != domain.ReasonLateDataPending {
		t.Fatalf("late beacon: pending %v %+v", res.Pending, h.summaryOf("T1").Pending)
	}
	h.clock.Set(nextDay.Add(time.Hour))
	dec, err := h.eng.Decide(ctx, domain.ManualDecision{TenantID: tenant, TripID: "T1", Result: domain.TriPass, Reason: "проверено по журналу"}, dispatcherActor)
	if err != nil {
		t.Fatal(err)
	}
	r := h.restart(t, nextDay.Add(2*time.Hour), mut)
	startupRecovery(t, r, nextDay.Add(2*time.Hour))
	after := r.latest("T1")
	if after.Revision != dec.Revision || after.Stops[2].Status != domain.VisitUnknown {
		t.Fatalf("pending beacon applied without a person: rev %d actor %q stop 3 %s %q", after.Revision, after.Actor, after.Stops[2].Status, after.ChangeReason)
	}
	if s := r.summaryOf("T1"); s.Pending.Count != 1 || s.Pending.Reason != domain.ReasonLateDataPending {
		t.Fatalf("pending beacon after the restart: %+v", s.Pending)
	}
	out, err := r.eng.RecomputeTripAs(ctx, ports.TripRecomputeRequest{TenantID: tenant, TripID: "T1"}, dispatcherActor)
	if err != nil || !out.Revised || out.AppliedPending != 1 || out.Verdict.Stops[2].Method != domain.VisitByBeacon || out.Verdict.Result != domain.TriPass {
		t.Fatalf("dispatcher recompute: %+v %v", out, err)
	}
	r2 := r.restart(t, nextDay.Add(3*time.Hour), mut)
	startupRecovery(t, r2, nextDay.Add(3*time.Hour))
	if v := r2.latest("T1"); v.Revision != out.Verdict.Revision || r2.summaryOf("T1").Pending.Count != 0 {
		t.Fatalf("after the applied beacon: rev %d pending %+v", v.Revision, r2.summaryOf("T1").Pending)
	}
}

// TestLateBeaconDoesNotFlipFinalResult проверяет то же правило, когда
// посещение решает итог: остановка 3 - КП, объединение AND; окончательный
// «Незачёт» (КП не определён), позднее посещение маяком, ручное решение и
// его отмена (две ревизии людей без пересчёта); перезапуск не меняет итог.
func TestLateBeaconDoesNotFlipFinalResult(t *testing.T) {
	ctx := context.Background()
	h, mut := beaconFixture(t, true)
	if v := h.latest("T1"); v.Result != domain.TriFail {
		t.Fatalf("fixture: %s %v", v.Result, v.ReasonCodes)
	}
	h.ingest([]ports.RawMessage{beaconAt(t1Start.Add(300 * time.Second))}, nextDay)
	h.clock.Set(nextDay.Add(time.Hour))
	if _, err := h.eng.Decide(ctx, domain.ManualDecision{TenantID: tenant, TripID: "T1", Result: domain.TriPass, Reason: "проверено"}, dispatcherActor); err != nil {
		t.Fatal(err)
	}
	rev, err := h.eng.RevokeDecision(ctx, tenant, "T1", dispatcherActor)
	if err != nil {
		t.Fatal(err)
	}
	r := h.restart(t, nextDay.Add(2*time.Hour), mut)
	startupRecovery(t, r, nextDay.Add(2*time.Hour))
	if after := r.latest("T1"); after.Revision != rev.Revision || after.Result != domain.TriFail {
		t.Fatalf("FINAL %s -> rev %d %s by %q from a pending beacon", rev.Result, after.Revision, after.Result, after.Actor)
	}
}

// substitutionAfterTrip возвращает ядро над общими хранилищами наряда и
// зон (опция mut), в котором рейс T2 выполнило ТС BUS3 вместо планового
// BUS1 (все точки T2, кроме holdBack последних, приняты в пути), рейс
// окончательный «Незачёт», а диспетчер записал подмену после окончания
// рейса (ASSIGNMENT_AFTER_TRIP).
func substitutionAfterTrip(t *testing.T) (*harness, func(*Config), domain.VehicleAssignment) {
	t.Helper()
	asg := memstore.NewAssignments(time.Now)
	zones := memstore.NewZones()
	mut := func(c *Config) { c.Assignments = asg; c.Zones = zones }
	h := newHarnessWith(t, mut)
	p2 := drive(t2Start, straightRev, randomDts(82, 64), 30*time.Second)
	m2 := asVehicle(tripMessages(p2, "T2", true), "BUS3")
	for i := range m2 {
		h.ingest(m2[i:i+1], p2[i].t.Add(time.Second))
	}
	h.advance(afterAll())
	if v := h.latest("T2"); v.Result != domain.TriFail {
		t.Fatalf("fixture: T2 without its vehicle %s", v.Result)
	}
	h.clock.Set(afterAll().Add(10 * time.Minute))
	ch, err := h.eng.Assign(context.Background(), domain.VehicleAssignment{TripID: "T2", VehicleID: "BUS3", Reason: "подмена выяснилась после рейса"}, dispatcherActor)
	if err != nil || len(ch.Pending) != 1 {
		t.Fatalf("assignment after the trip: %+v %v", ch, err)
	}
	return h, mut, ch.Assignment
}

// TestLateSubstitutionPendingSurvivesRestartTelemetry17 проверяет
// telemetry-17 и решение заказчика 4: подмена ТС, записанная после
// окончания рейса, ждёт пересчёта человеком; после перезапуска процесса над
// теми же хранилищами рейс снова показывает ожидающие данные
// ASSIGNMENT_AFTER_TRIP и оповещение, автоматический пересчёт подмену не
// применяет, пересчёт диспетчером применяет её, а следующий перезапуск
// ожидающих данных не показывает и итог не меняет.
func TestLateSubstitutionPendingSurvivesRestartTelemetry17(t *testing.T) {
	ctx := context.Background()
	h, mut, rec := substitutionAfterTrip(t)
	before := h.latest("T2")
	at := afterAll().Add(time.Hour)
	r := h.restart(t, at, mut)
	startupRecovery(t, r, at)
	s := r.summaryOf("T2")
	if s.Pending.Count != 1 || s.Pending.Reason != domain.ReasonAssignmentAfterTrip || !s.Pending.Since.Equal(rec.CreatedAt) {
		t.Fatalf("pending after the restart: %+v", s.Pending)
	}
	if a := alertsOf(t, r.eng, domain.ReasonAssignmentAfterTrip, "T2"); len(a) != 1 || a[0].State != ports.AlertNew {
		t.Fatalf("alert after the restart: %+v", a)
	}
	if v := r.latest("T2"); v.Revision != before.Revision {
		t.Fatalf("restart applied the late substitution: rev %d -> %d", before.Revision, v.Revision)
	}
	out, err := r.eng.RecomputeTripAs(ctx, ports.TripRecomputeRequest{TenantID: tenant, TripID: "T2"}, dispatcherActor)
	if err != nil || !out.Revised || out.Verdict.Result != domain.TriPass || out.Verdict.AssignmentID != rec.ID || out.AppliedPending != 1 {
		t.Fatalf("dispatcher recompute: %+v %v", out, err)
	}
	if a := alertsOf(t, r.eng, domain.ReasonAssignmentAfterTrip, "T2"); len(a) != 1 || a[0].State != ports.AlertResolved {
		t.Fatalf("alert after the recompute: %+v", a)
	}
	r2 := r.restart(t, at.Add(time.Hour), mut)
	startupRecovery(t, r2, at.Add(time.Hour))
	if s := r2.summaryOf("T2"); s.Pending.Count != 0 || s.VehicleID != "BUS3" || r2.latest("T2").Revision != out.Verdict.Revision {
		t.Fatalf("after the applied substitution: %+v rev %d", s, r2.latest("T2").Revision)
	}
}

// TestAppliedSubstitutionSurvivesRestartTelemetry17 проверяет telemetry-17
// и решение заказчика 2 после применённой подмены: таблица назначения после
// перезапуска берёт устройство заменяющего ТС из ревизии, поэтому поздние
// точки BUS3 по рейсу T2, принятые после даты наряда, остаются ожидающими
// данными рейса (восстанавливаются при перезапуске и копятся после него), а
// не уходят в очередь разбора.
func TestAppliedSubstitutionSurvivesRestartTelemetry17(t *testing.T) {
	ctx := context.Background()
	h, mut, _ := substitutionAfterTrip(t)
	if _, err := h.eng.RecomputeTripAs(ctx, ports.TripRecomputeRequest{TenantID: tenant, TripID: "T2"}, dispatcherActor); err != nil {
		t.Fatal(err)
	}
	late := func(from int) []ports.RawMessage {
		var out []ports.RawMessage
		for k := from; k < from+3; k++ {
			p := point{t: t2Start.Add(time.Duration(100+k) * time.Second), x: lineLenM - busMps*float64(100+k), speedKmh: 36, course: 270}
			out = append(out, pointMsg(p, msgOpt{id: fmt.Sprintf("late-%d", k)}))
		}
		return asVehicle(out, "BUS3")
	}
	h.ingest(late(0), nextDay)
	if s := h.summaryOf("T2"); s.Pending.Count != 3 {
		t.Fatalf("late BUS3 data before the restart: %+v", s.Pending)
	}
	review := func(e *Engine) int {
		items, err := e.Review(ctx, tenant)
		if err != nil {
			t.Fatal(err)
		}
		return len(items)
	}
	at := nextDay.Add(time.Hour)
	r := h.restart(t, at, mut)
	startupRecovery(t, r, at)
	if s := r.summaryOf("T2"); s.Pending.Count != 3 || s.VehicleID != "BUS3" {
		t.Fatalf("pending after the restart: %+v vehicle %q", s.Pending, s.VehicleID)
	}
	queued := review(r.eng)
	r.ingest(late(10), at.Add(time.Minute))
	if s := r.summaryOf("T2"); s.Pending.Count != 6 || review(r.eng) != queued {
		t.Fatalf("late BUS3 data after the restart: pending %+v review %d -> %d", s.Pending, queued, review(r.eng))
	}
}

// commitHook - хранилище ревизий, которое перед каждой записью (номер n с
// единицы) вызывает before (ошибка - запись не выполняется), а после
// успешной записи - after.
type commitHook struct {
	ports.RevisionStore
	n      atomic.Int32
	before func(n int32) error
	after  func(n int32)
}

func (c *commitHook) Commit(ctx context.Context, v domain.Verdict, expected int) (domain.Verdict, error) {
	n := c.n.Add(1)
	if c.before != nil {
		if err := c.before(n); err != nil {
			return domain.Verdict{}, err
		}
	}
	saved, err := c.RevisionStore.Commit(ctx, v, expected)
	if err == nil && c.after != nil {
		c.after(n)
	}
	return saved, err
}

// detourRev - обратный путь с объездом 250 м в середине трассы.
var detourRev = [][2]float64{{lineLenM, 0}, {7000, 0}, {7000, 250}, {6200, 250}, {6200, 0}, {0, 0}}

// detouredDay возвращает ядро, в котором оба рейса прошли объезд 250 м и
// окончательны с OFF_ROUTE по политике с порогом 100 м, и момент после
// них; переоценка по политике с порогом 300 м меняет итог обоих рейсов.
func detouredDay(t *testing.T) (*harness, time.Time) {
	t.Helper()
	h := newHarness(t)
	h.ingest(tripMessages(drive(t1Start, detourFwd, randomDts(51, 64), 30*time.Second), "T1", true), t1End.Add(time.Minute))
	h.ingest(tripMessages(drive(t2Start, detourRev, randomDts(52, 64), 30*time.Second), "T2", true), t2End.Add(time.Minute))
	h.advance(afterAll())
	for _, id := range []string{"T1", "T2"} {
		if v := h.latest(id); v.Result != domain.TriFail || !hasReason(v, domain.ReasonOffRoute) {
			t.Fatalf("fixture: %s %s %v", id, v.Result, v.ReasonCodes)
		}
	}
	return h, afterAll().Add(time.Hour)
}

// policy300 - политика переоценки: порог схода 300 м, версия 2.
func policy300(c *Config) {
	c.Policy = domain.DefaultPolicy("test-policy", 300)
	c.Policy.Version = 2
}

// TestReEvaluationAuditedWhenInterruptedStream05 проверяет stream-05 и
// находку R5-04: переоценка инженера, оборванная ошибкой хранилища на
// втором рейсе, оставляет запись reevaluate.run с первым рейсом, ревизия
// которого уже записана, и пояснением ошибки; переоценка, запрос которой
// отменён сразу после записи первого рейса, доводит отбор до конца (срок
// запроса не обрывает запись окончательных вердиктов), и запись аудита
// называет оба рейса.
func TestReEvaluationAuditedWhenInterruptedStream05(t *testing.T) {
	req := ports.ReEvaluationRequest{TenantID: tenant, From: "2026-03-01", To: "2026-03-01", Reason: "переоценка v1->v2"}
	t.Run("store error on the second trip", func(t *testing.T) {
		h, at := detouredDay(t)
		r := h.restart(t, at, func(c *Config) {
			policy300(c)
			c.Revisions = &commitHook{RevisionStore: c.Revisions, before: func(n int32) error {
				if n == 2 {
					return errors.New("connection reset")
				}
				return nil
			}}
		})
		r.advance(at)
		if _, err := r.eng.ReEvaluate(context.Background(), req, engineerActor); err == nil {
			t.Fatal("store error not reported")
		}
		if v := r.latest("T1"); v.Result != domain.TriPass || v.Revision != h.latest("T1").Revision {
			t.Fatalf("fixture: T1 after the interrupted run %s rev %d", v.Result, v.Revision)
		}
		recs := auditOf(t, r.eng, ports.AuditReEvaluate)
		if len(recs) != 1 || len(recs[0].Revised) != 1 || recs[0].Revised[0] != "T1" || !strings.Contains(recs[0].Detail, "connection reset") {
			t.Fatalf("audit of the interrupted run: %+v", recs)
		}
	})
	t.Run("request cancelled after the first commit", func(t *testing.T) {
		h, at := detouredDay(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		r := h.restart(t, at, func(c *Config) {
			policy300(c)
			c.Revisions = &commitHook{RevisionStore: c.Revisions, after: func(int32) { cancel() }}
		})
		r.advance(at)
		res, err := r.eng.ReEvaluate(ctx, req, engineerActor)
		if err != nil || len(res.Changed) != 2 {
			t.Fatalf("cancelled request: %+v %v", res, err)
		}
		recs := auditOf(t, r.eng, ports.AuditReEvaluate)
		if len(recs) != 1 || strings.Join(recs[0].Revised, ",") != "T1,T2" {
			t.Fatalf("audit: %+v", recs)
		}
		for _, id := range []string{"T1", "T2"} {
			if v := r.latest(id); v.Result != domain.TriPass {
				t.Fatalf("%s after the run: %s", id, v.Result)
			}
		}
	})
}

// TestReEvaluationOfOtherTenantIsolated проверяет находку R5-06:
// переоценка от ключа другого арендатора не находит рейсов, не возвращает
// правила ядра (политику и её хеш) и пишет запись только в журнал своего
// арендатора, а не в журнал арендатора плана.
func TestReEvaluationOfOtherTenantIsolated(t *testing.T) {
	ctx := context.Background()
	h, at := detouredDay(t)
	r := h.restart(t, at, policy300)
	r.advance(at)
	res, err := r.eng.ReEvaluate(ctx, ports.ReEvaluationRequest{TenantID: "t2", From: "2026-03-01", To: "2026-03-01", Reason: "позвоните по номеру"}, ports.Actor{ID: "engineer-t2", Role: roleEngineer})
	if err != nil || res.Trips != 0 || len(res.Changed) != 0 || res.PolicySHA256 != "" || res.PolicyID != "" || res.AlgorithmVersion != "" {
		t.Fatalf("foreign tenant result: %+v %v", res, err)
	}
	if recs := auditOf(t, r.eng, ports.AuditReEvaluate); len(recs) != 0 {
		t.Fatalf("record in the plan tenant's audit log: %+v", recs)
	}
	own, err := r.eng.Audit(ctx, "t2", ports.AuditQuery{Action: ports.AuditReEvaluate})
	if err != nil || len(own) != 1 || own[0].TenantID != "t2" || strings.Contains(own[0].Detail, "rules=") {
		t.Fatalf("foreign tenant audit: %+v %v", own, err)
	}
	if v := r.latest("T1"); v.Result != domain.TriFail {
		t.Fatalf("plan tenant trip changed: %s", v.Result)
	}
}

// TestKeyedDecisionRetryRepairsAudit проверяет находку R5-05: веб-клиент
// передаёт Idempotency-Key с каждым решением; первая попытка сохранила
// ревизию решения, а запись аудита не удалась; повтор с тем же ключом
// возвращает ту же ревизию и дописывает запись decision.set, третий повтор
// ничего не дописывает. Повтор после более позднего решения другого
// диспетчера не создаёт второй записи о первом решении.
func TestKeyedDecisionRetryRepairsAudit(t *testing.T) {
	ctx := context.Background()
	audit := &flakyAudit{log: memstore.NewAudit()}
	h := newHarnessWith(t, func(c *Config) { c.Audit = audit })
	h.ingest(tripMessages(drive(t1Start, straightFwd, randomDts(11, 64), 30*time.Second), "T1", true), t1End)
	h.advance(afterAll())
	d := domain.ManualDecision{TripID: "T1", TenantID: tenant, Result: domain.TriFail, Reason: "водитель сошёл с маршрута по журналу", IdempotencyKey: "web-0001"}
	audit.fails.Store(1)
	if _, err := h.eng.Decide(ctx, d, dispatcherActor); err == nil {
		t.Fatal("first attempt: audit failure not reported")
	}
	first := h.latest("T1")
	for range 2 {
		v, err := h.eng.Decide(ctx, d, dispatcherActor)
		if err != nil || v.Revision != first.Revision {
			t.Fatalf("keyed retry: rev %d %v", v.Revision, err)
		}
	}
	recs := auditOf(t, h.eng, ports.AuditDecisionSet)
	if len(recs) != 1 || recs[0].Revision != first.Revision || recs[0].Actor != dispatcherActor.ID || !strings.Contains(recs[0].Detail, auditRepairNote) {
		t.Fatalf("decision.set records after keyed retries: %+v", recs)
	}
	other := ports.Actor{ID: "disp-2", Role: "dispatcher"}
	if _, err := h.eng.Decide(ctx, domain.ManualDecision{TripID: "T1", TenantID: tenant, Result: domain.TriPass, Reason: "проверено по путевому листу", IdempotencyKey: "web-0002"}, other); err != nil {
		t.Fatal(err)
	}
	if _, err := h.eng.Decide(ctx, d, dispatcherActor); err != nil {
		t.Fatal(err)
	}
	if recs := auditOf(t, h.eng, ports.AuditDecisionSet); len(recs) != 2 {
		t.Fatalf("retry after a later decision duplicated the record: %+v", recs)
	}
}

// TestAlertAckRetryRepairsAuditProduct08 проверяет product-08 и находку
// R5-05: первое подтверждение оповещения перевело его в ACK, а запись
// alert.ack не удалась; повтор того же исполнителя дописывает запись,
// следующий повтор ничего не дописывает.
func TestAlertAckRetryRepairsAuditProduct08(t *testing.T) {
	ctx := context.Background()
	audit := &flakyAudit{log: memstore.NewAudit()}
	h := newHarnessWith(t, func(c *Config) { c.Audit = audit })
	h.advance(t1Start.Add(6 * time.Minute))
	id := alertID(ports.AlertTripNotStarted, "T1")
	audit.fails.Store(1)
	if _, err := h.eng.AckAlert(ctx, tenant, id, dispatcherActor); err == nil {
		t.Fatal("first ACK: audit failure not reported")
	}
	for range 2 {
		a, err := h.eng.AckAlert(ctx, tenant, id, dispatcherActor)
		if err != nil || a.State != ports.AlertAcked || a.AckedBy != dispatcherActor.ID {
			t.Fatalf("ACK retry: %+v %v", a, err)
		}
	}
	if recs := auditOf(t, h.eng, ports.AuditAlertAcknowledged); len(recs) != 1 || !strings.Contains(recs[0].Detail, id) {
		t.Fatalf("alert.ack records after retries: %+v", recs)
	}
}

// TestDispatcherCannotAckEngineerAlert проверяет находку R5-07 в ядре:
// оповещение инженера (PLAN_MISSING) для диспетчера не существует -
// подтверждение даёт ErrNotFound и не меняет состояние; инженер
// подтверждает его.
func TestDispatcherCannotAckEngineerAlert(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	p := point{t: day.AddDate(0, 0, -30).Add(10 * time.Hour), x: 100, speedKmh: 36}
	h.ingest([]ports.RawMessage{pointMsg(p, msgOpt{id: "no-plan-1"})}, t1Start)
	id := alertID(domain.ReasonPlanMissing, "2026-01-30")
	if _, err := h.eng.AckAlert(ctx, tenant, id, dispatcherActor); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("dispatcher ACK of an engineer alert: %v", err)
	}
	got, _ := h.eng.Alerts(ctx, tenant, ports.AlertQuery{ID: id})
	if len(got) != 1 || got[0].State != ports.AlertNew {
		t.Fatalf("engineer alert after the refused ACK: %+v", got)
	}
	if a, err := h.eng.AckAlert(ctx, tenant, id, engineerActor); err != nil || a.State != ports.AlertAcked {
		t.Fatalf("engineer ACK: %+v %v", a, err)
	}
}

// TestAlertFloodKeepsOtherAlertsTelemetry03 проверяет telemetry-03 и
// находку R5-08: трекер со сбитыми часами присылает точки за десятки
// разных дат без плана, каждая дата даёт оповещение PLAN_MISSING; при
// заполненной книге оповещений (предел 50) поток вытесняет свои старые
// оповещения PLAN_MISSING, а действующее оповещение диспетчера
// TRIP_NOT_STARTED остаётся.
func TestAlertFloodKeepsOtherAlertsTelemetry03(t *testing.T) {
	ctx := context.Background()
	h := newHarnessWith(t, func(c *Config) { c.AlertLimit = 50 })
	h.advance(t1Start.Add(6 * time.Minute))
	var flood []ports.RawMessage
	for k := 1; k <= 80; k++ {
		p := point{t: day.AddDate(0, 0, -k).Add(10 * time.Hour), x: 100, speedKmh: 36}
		flood = append(flood, pointMsg(p, msgOpt{id: fmt.Sprintf("bad-clock-%d", k)}))
	}
	h.ingest(flood, t1Start.Add(7*time.Minute))
	all, _ := h.eng.Alerts(ctx, tenant, ports.AlertQuery{})
	disp, _ := h.eng.Alerts(ctx, tenant, ports.AlertQuery{Audience: ports.AudienceDispatcher})
	plan, _ := h.eng.Alerts(ctx, tenant, ports.AlertQuery{Code: domain.ReasonPlanMissing})
	if len(all) != 50 || len(disp) == 0 || len(plan) != len(all)-len(disp) {
		t.Fatalf("alerts %d, dispatcher %d, PLAN_MISSING %d", len(all), len(disp), len(plan))
	}
	if got := alertsOf(t, h.eng, ports.AlertTripNotStarted, "T1"); len(got) != 1 || got[0].State != ports.AlertNew {
		t.Fatalf("TRIP_NOT_STARTED evicted by the PLAN_MISSING flood: %+v", got)
	}
}

// TestBucketFollowsDecidingCriterionProduct06 проверяет product-06 и
// находку VA-5: окончательный «Незачёт», который решил неизвестный
// критерий C (INSUFFICIENT_EVIDENCE), попадает в корзину failed_data, даже
// если у критерия A есть доказанная причина CHECKPOINT_MISSED, а объединение
// A ИЛИ B дало «Зачёт» за счёт остановок; доказанный «Незачёт» - только при
// FAIL объединения или критерия C.
func TestBucketFollowsDecidingCriterionProduct06(t *testing.T) {
	v := domain.Verdict{
		Revision:    3,
		Lifecycle:   domain.LifecycleFinished,
		Status:      domain.StatusFinal,
		Result:      domain.TriFail,
		ReasonCodes: []string{domain.ReasonCheckpointMissed, domain.ReasonInsufficientEvidence},
		A:           domain.Criterion{Enabled: true, State: domain.TriFail},
		B:           domain.Criterion{Enabled: true, State: domain.TriPass},
		C:           domain.Criterion{Enabled: true, State: domain.TriUnknown},
		Combined:    domain.TriPass,
	}
	if b := ports.BucketOf(v); b != ports.BucketFailedData {
		t.Fatalf("C unknown, A|B pass: bucket %q, want failed_data", b)
	}
	proven := v
	proven.C.State = domain.TriFail
	if b := ports.BucketOf(proven); b != ports.BucketFailedProven {
		t.Fatalf("C fail: bucket %q, want failed_proven", b)
	}
	proven = v
	proven.Combined = domain.TriFail
	if b := ports.BucketOf(proven); b != ports.BucketFailedProven {
		t.Fatalf("A|B fail: bucket %q, want failed_proven", b)
	}
}

// TestTemporarySchemeRoute06 проверяет route-06: рейс варианта F с плановым
// началом в интервале временной схемы F-tmp (объезд 250 м) оценивается по
// линии схемы, поэтому автобус, прошедший по схеме, получает «Зачёт»; тот
// же трек без схемы - «Незачёт» OFF_ROUTE (detouredDay).
func TestTemporarySchemeRoute06(t *testing.T) {
	h := newHarnessWith(t, func(c *Config) {
		base, _ := c.Plan.Pattern("F")
		tmp := clonePattern(base)
		tmp.PatternID, tmp.ReplacesPatternID = "F-tmp", "F"
		tmp.ValidFrom, tmp.ValidTo = t1Start.Add(-time.Hour), t1Start.Add(2*time.Hour)
		tmp.Shape = nil
		for _, p := range detourFwd {
			tmp.Shape = append(tmp.Shape, ll(p[0], p[1]))
		}
		c.Plan.Patterns = append(c.Plan.Patterns, tmp)
	})
	h.ingest(tripMessages(drive(t1Start, detourFwd, randomDts(51, 64), 30*time.Second), "T1", true), t1End.Add(time.Minute))
	h.ingest(tripMessages(drive(t2Start, detourRev, randomDts(52, 64), 30*time.Second), "T2", true), t2End.Add(time.Minute))
	h.advance(afterAll())
	if v := h.latest("T1"); v.Result != domain.TriPass || hasReason(v, domain.ReasonOffRoute) {
		t.Fatalf("T1 on the temporary scheme: %s %v", v.Result, v.ReasonCodes)
	}
	if v := h.latest("T2"); v.Result != domain.TriFail || !hasReason(v, domain.ReasonOffRoute) {
		t.Fatalf("T2 outside the scheme: %s %v", v.Result, v.ReasonCodes)
	}
}

// TestStaleRevokeRefusedR509 проверяет находку R5-09: диспетчер 1 засчитал
// рейс (ревизия r1), диспетчер 2 заменил решение на «Незачёт» (ревизия r2);
// отмена с устаревшей карточки (ожидаемая ревизия r1) не снимает решение
// коллеги - ErrRevisionChanged, ревизия и итог те же; отмена по текущей
// ревизии r2 снимает его.
func TestStaleRevokeRefusedR509(t *testing.T) {
	ctx := context.Background()
	h, _ := detouredDay(t)
	first, err := h.eng.Decide(ctx, domain.ManualDecision{TenantID: tenant, TripID: "T1", Result: domain.TriPass, Reason: "объезд согласован"}, dispatcherActor)
	if err != nil {
		t.Fatal(err)
	}
	other := ports.Actor{ID: "disp-2", Role: dispatcherActor.Role}
	second, err := h.eng.Decide(ctx, domain.ManualDecision{TenantID: tenant, TripID: "T1", Result: domain.TriFail, Reason: "объезд не согласован", BaseRevision: first.Revision}, other)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.eng.RevokeDecisionAt(ctx, tenant, "T1", first.Revision, dispatcherActor); !errors.Is(err, ports.ErrRevisionChanged) {
		t.Fatalf("stale revocation: %v", err)
	}
	if v := h.latest("T1"); v.Revision != second.Revision || v.Manual == nil || v.Manual.Result != domain.TriFail {
		t.Fatalf("colleague's decision revoked from a stale card: rev %d %+v", v.Revision, v.Manual)
	}
	v, err := h.eng.RevokeDecisionAt(ctx, tenant, "T1", second.Revision, dispatcherActor)
	if err != nil || v.Manual != nil || v.Revision != second.Revision+1 {
		t.Fatalf("revocation on the current revision: rev %d %+v %v", v.Revision, v.Manual, err)
	}
}
