package engine

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/memstore"
	"transitlab/internal/ports"
)

// Моменты окон пересчёта рейсов тестового плана (дата наряда 2026-03-01,
// пояс +05:00): автоматический пересчёт до 2026-03-01T19:00Z (полночь
// местного времени), горизонт исправлений 7 суток - до 2026-03-08T19:00Z.
var (
	autoUntil    = time.Date(2026, 3, 1, 19, 0, 0, 0, time.UTC)
	horizonUntil = time.Date(2026, 3, 8, 19, 0, 0, 0, time.UTC)
	nextDay      = time.Date(2026, 3, 2, 8, 0, 0, 0, time.UTC)
	afterHorizon = time.Date(2026, 3, 9, 8, 0, 0, 0, time.UTC)
)

// summaryOf возвращает сводку рейса id из Trips.
func (h *harness) summaryOf(id string) ports.TripSummary {
	h.t.Helper()
	list, err := h.eng.Trips(context.Background())
	if err != nil {
		h.t.Fatal(err)
	}
	for _, s := range list {
		if s.TripID == id {
			return s
		}
	}
	h.t.Fatalf("trip %s not in Trips", id)
	return ports.TripSummary{}
}

// restart создаёт новое ядро над хранилищами h с часами на at (перезапуск
// процесса); mutate меняет конфигурацию (nil - та же политика и план).
func (h *harness) restart(t *testing.T, at time.Time, mutate func(*Config)) *harness {
	t.Helper()
	clock := &fakeClock{t: at}
	cfg := Config{
		TenantID: tenant, Plan: testPlan(), Policy: domain.DefaultPolicy("test-policy", 100),
		Sources: map[string]SourceConfig{source: {TenantID: tenant}, "ctrl": {TenantID: tenant, Location: time.UTC}},
		Ledger:  h.ledger, Observations: h.store, Revisions: h.revs, Clock: clock.Now,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	eng, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return &harness{t: t, eng: eng, ledger: h.ledger, store: h.store, revs: h.revs, clock: clock}
}

// asVehicle возвращает копии сообщений с другим vehicle_id.
func asVehicle(msgs []ports.RawMessage, vehicle string) []ports.RawMessage {
	out := make([]ports.RawMessage, len(msgs))
	for i, m := range msgs {
		m.Payload = bytes.Replace(m.Payload, []byte(`"vehicle_id":"`+device+`"`), []byte(`"vehicle_id":"`+vehicle+`"`), 1)
		out[i] = m
	}
	return out
}

// kinds возвращает уведомления ns вида kind.
func kinds(ns []ports.Notification, kind string) []ports.Notification {
	var out []ports.Notification
	for _, n := range ns {
		if n.Kind == kind {
			out = append(out, n)
		}
	}
	return out
}

// alertsOf возвращает оповещения арендатора плана с кодом code по рейсу trip.
func alertsOf(t *testing.T, e *Engine, code, trip string) []ports.Alert {
	t.Helper()
	got, err := e.Alerts(context.Background(), tenant, ports.AlertQuery{Code: code, TripID: trip})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// lateTail возвращает ядро, в котором рейс T1 принял точки до 6-й минуты в
// пути и завершён по плану (FINAL с незакрытым хвостом), сообщения
// остальных точек рейса и последнюю ревизию.
func lateTail(t *testing.T, seed uint64) (*harness, []ports.RawMessage, domain.Verdict) {
	t.Helper()
	h := newHarness(t)
	pts := drive(t1Start, straightFwd, randomDts(seed, 64), 30*time.Second)
	live, _ := splitAt(pts, t1Start.Add(6*time.Minute))
	all := tripMessages(pts, "T1", true)
	for i := range live {
		h.ingest(all[i:i+1], live[i].t.Add(time.Second))
	}
	h.advance(afterAll())
	v := h.latest("T1")
	if v.Status != domain.StatusFinal || v.Result != domain.TriFail {
		t.Fatalf("fixture: T1 %s %s %v", v.Status, v.Result, v.ReasonCodes)
	}
	return h, all[len(live):], v
}

// TestRecomputeWindowsOfTrip проверяет окна пересчёта рейса (решение
// заказчика 2): дата наряда из плана, конец автоматического пересчёта -
// местная полночь даты наряда, горизонт исправлений - 7 суток после неё;
// сводка рейса несёт дату, пояс и окна.
func TestRecomputeWindowsOfTrip(t *testing.T) {
	h := newHarness(t)
	s := h.summaryOf("T1")
	if s.ServiceDate != "2026-03-01" || s.Timezone != "+05:00" || !s.Window.AutoUntil.Equal(autoUntil) || !s.Window.HorizonUntil.Equal(horizonUntil) {
		t.Fatalf("summary windows %+v date %s tz %s", s.Window, s.ServiceDate, s.Timezone)
	}
	if s.Bucket != ports.BucketNotStarted {
		t.Fatalf("bucket before the start %s", s.Bucket)
	}
	pol := domain.DefaultPolicy("test-policy", 100)
	pol.CorrectionHorizonDays = 32
	if _, err := New(Config{TenantID: tenant, Plan: testPlan(), Policy: pol}); !errors.Is(err, ErrConfig) {
		t.Fatalf("horizon of 32 days accepted: %v", err)
	}
}

// TestLateDataPendingAfterServiceDate проверяет решение заказчика 2
// (сценарии telemetry-04, stream-03, product-21): точки рейса, принятые
// после окончания даты суточного наряда, сохраняются, но ревизии не
// создают; рейс получает ожидающие данные (IngestResult.Pending, сводка,
// уведомление trip.pending, оповещение LATE_DATA_PENDING), автоматический
// пересчёт их не применяет; пересчёт диспетчером применяет их новой
// ревизией с поводом и исполнителем, снимает ожидание и оповещение и пишет
// аудит; повтор пересчёта ревизию не создаёт.
func TestLateDataPendingAfterServiceDate(t *testing.T) {
	ctx := context.Background()
	h, rest, before := lateTail(t, 31)
	sub, err := h.eng.Subscribe(t.Context(), tenant)
	if err != nil {
		t.Fatal(err)
	}
	res := h.ingest(rest, nextDay)
	if res.Accepted != len(rest) || len(res.Revised) != 0 || !slices.Equal(res.Pending, []string{"T1"}) {
		t.Fatalf("late batch after the service date: %+v", res)
	}
	if v := h.latest("T1"); v.Revision != before.Revision {
		t.Fatalf("late data created revision %d automatically", v.Revision)
	}
	s := h.summaryOf("T1")
	if s.Pending.Count != len(rest) || s.Pending.Reason != domain.ReasonLateDataPending || !s.Pending.Since.Equal(nextDay) {
		t.Fatalf("pending state %+v", s.Pending)
	}
	notes := drain(sub)
	if p := kinds(notes, ports.NotifyTripPending); len(p) != 1 || p[0].TripID != "T1" || p[0].Payload.(ports.TripSummary).Pending.Count != len(rest) {
		t.Fatalf("trip.pending notifications %+v", p)
	}
	if a := alertsOf(t, h.eng, domain.ReasonLateDataPending, "T1"); len(a) != 1 || a[0].State != ports.AlertNew || a[0].Audience != ports.AudienceDispatcher || a[0].Count != len(rest) {
		t.Fatalf("pending alert %+v", a)
	}
	if revised, err := h.eng.Recompute(ctx, "T1"); err != nil || len(revised) != 0 {
		t.Fatalf("automatic recompute applied pending data: %v %v", revised, err)
	}
	h.clock.Set(nextDay.Add(time.Hour))
	out, err := h.eng.RecomputeTripAs(ctx, ports.TripRecomputeRequest{TenantID: tenant, TripID: "T1"}, dispatcherActor)
	if err != nil || !out.Revised || out.Stage != domain.RecomputeManual || out.AppliedPending != len(rest) {
		t.Fatalf("dispatcher recompute: %+v %v", out, err)
	}
	v := out.Verdict
	if v.Result != domain.TriPass || v.Status != domain.StatusFinal || v.Actor != dispatcherActor.ID || !strings.Contains(v.ChangeReason, "поздние данные применены") {
		t.Fatalf("applied revision %s %s actor %q reason %q", v.Status, v.Result, v.Actor, v.ChangeReason)
	}
	if s := h.summaryOf("T1"); s.Pending.Count != 0 || s.Bucket != ports.BucketCreditedAuto {
		t.Fatalf("after the recompute: pending %+v bucket %s", s.Pending, s.Bucket)
	}
	if a := alertsOf(t, h.eng, domain.ReasonLateDataPending, "T1"); len(a) != 1 || a[0].State != ports.AlertResolved {
		t.Fatalf("pending alert after the recompute %+v", a)
	}
	again, err := h.eng.RecomputeTripAs(ctx, ports.TripRecomputeRequest{TenantID: tenant, TripID: "T1"}, dispatcherActor)
	if err != nil || again.Revised || again.AppliedPending != 0 {
		t.Fatalf("repeated recompute: %+v %v", again, err)
	}
	recs, _ := h.eng.Audit(ctx, tenant, ports.AuditQuery{Action: ports.AuditRecomputeTrip})
	if len(recs) != 2 || recs[0].Actor != dispatcherActor.ID || !strings.Contains(recs[0].Detail, "stage=MANUAL") || !strings.Contains(recs[0].Detail, "applied_pending=") {
		t.Fatalf("recompute audit %+v", recs)
	}
}

// TestRecomputeAfterHorizon проверяет этап ENGINEER (решение заказчика 2):
// данные после горизонта исправлений ждут с причиной
// LATE_DATA_AFTER_HORIZON и оповещением инженеру; диспетчер пересчитать
// рейс не может (ErrRecomputeWindowClosed), инженер без причины -
// ErrReasonRequired, инженер с причиной применяет данные.
func TestRecomputeAfterHorizon(t *testing.T) {
	ctx := context.Background()
	h, rest, _ := lateTail(t, 32)
	res := h.ingest(rest, afterHorizon)
	if !slices.Equal(res.Pending, []string{"T1"}) || len(res.Revised) != 0 {
		t.Fatalf("late batch after the horizon: %+v", res)
	}
	if s := h.summaryOf("T1"); s.Pending.Reason != domain.ReasonLateDataAfterHorizon {
		t.Fatalf("pending reason %q", s.Pending.Reason)
	}
	if a := alertsOf(t, h.eng, domain.ReasonLateDataAfterHorizon, "T1"); len(a) != 1 || a[0].Audience != ports.AudienceEngineer {
		t.Fatalf("after-horizon alert %+v", a)
	}
	req := ports.TripRecomputeRequest{TenantID: tenant, TripID: "T1"}
	if out, err := h.eng.RecomputeTripAs(ctx, req, dispatcherActor); !errors.Is(err, ports.ErrRecomputeWindowClosed) || out.Stage != domain.RecomputeEngineer {
		t.Fatalf("dispatcher after the horizon: %+v %v", out, err)
	}
	if _, err := h.eng.RecomputeTripAs(ctx, req, engineerActor); !errors.Is(err, ports.ErrReasonRequired) {
		t.Fatalf("engineer without a reason: %v", err)
	}
	req.Reason = "досылка истории после ремонта терминала"
	out, err := h.eng.RecomputeTripAs(ctx, req, engineerActor)
	if err != nil || !out.Revised || out.AppliedPending != len(rest) || out.Verdict.Result != domain.TriPass || !strings.Contains(out.Verdict.ChangeReason, req.Reason) {
		t.Fatalf("engineer with a reason: %+v %v", out, err)
	}
	if s := h.summaryOf("T1"); s.Pending.Count != 0 {
		t.Fatalf("pending left after the engineer recompute %+v", s.Pending)
	}
}

// TestPendingRestoredAfterRestart проверяет, что ожидающие данные
// переживают перезапуск: новое ядро над теми же хранилищами после Advance
// снова показывает их в сводке рейса и не создаёт ревизий.
func TestPendingRestoredAfterRestart(t *testing.T) {
	h, rest, before := lateTail(t, 33)
	h.ingest(rest, nextDay)
	revs := len(h.history("T1"))
	h2 := h.restart(t, nextDay.Add(2*time.Hour), nil)
	h2.advance(nextDay.Add(2 * time.Hour))
	if ids, err := h2.eng.Recompute(context.Background()); err != nil || len(ids) != 0 {
		t.Fatalf("recompute after restart: %v %v", ids, err)
	}
	if n := len(h2.history("T1")); n != revs || h2.latest("T1").Revision != before.Revision {
		t.Fatalf("restart created revisions: %d, want %d", n, revs)
	}
	if s := h2.summaryOf("T1"); s.Pending.Count != len(rest) || s.Pending.Reason != domain.ReasonLateDataPending || s.Lifecycle != domain.LifecycleFinished {
		t.Fatalf("pending after restart %+v lifecycle %s", s.Pending, s.Lifecycle)
	}
}

// TestRestartWithNewRulesKeepsFinal проверяет бэклог 1 (сценарии stream-05,
// stream-06, product-11): вердикт несёт хеш политики и версию алгоритма;
// перезапуск с другой политикой (порог 300 м, версия 2) не переписывает
// окончательные вердикты, а рейсы получают FINISHED из хранилища;
// переоценка инженера сначала пробная (отчёт без записи), затем с поводом
// «переоценка» меняет итог рейса, у которого правило изменило решение, и
// пишет аудит; без причины, с неверными датами и неизвестным рейсом -
// отказ.
func TestRestartWithNewRulesKeepsFinal(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	pts := drive(t1Start, detourFwd, randomDts(51, 64), 30*time.Second)
	h.ingest(tripMessages(pts, "T1", true), t1End.Add(time.Minute))
	h.advance(afterAll())
	v1 := h.latest("T1")
	sha1, _ := domain.DefaultPolicy("test-policy", 100).ContentSHA256()
	if v1.Result != domain.TriFail || !hasReason(v1, domain.ReasonOffRoute) || v1.PolicySHA256 != sha1 || v1.AlgorithmVersion != h.eng.AlgorithmVersion() ||
		v1.FinishTrigger != domain.FinishPlannedEnd || !v1.FinishedAt.Equal(t1End.Add(15*time.Minute)) || v1.Actor != domain.ActorEngine || v1.ServiceDate != "2026-03-01" {
		t.Fatalf("verdict rules fields %+v", v1)
	}
	revs := len(h.history("T1")) + len(h.history("T2"))
	pol2 := domain.DefaultPolicy("test-policy", 300)
	pol2.Version = 2
	at := afterAll().Add(time.Hour)
	h2 := h.restart(t, at, func(c *Config) { c.Policy = pol2 })
	h2.advance(at)
	if ids, err := h2.eng.Recompute(ctx); err != nil || len(ids) != 0 {
		t.Fatalf("restart with new rules revised %v (%v)", ids, err)
	}
	if n := len(h2.history("T1")) + len(h2.history("T2")); n != revs {
		t.Fatalf("revisions after restart %d, want %d", n, revs)
	}
	if s := h2.summaryOf("T1"); s.Lifecycle != domain.LifecycleFinished || s.Result != domain.TriFail {
		t.Fatalf("T1 after restart %+v", s)
	}
	req := ports.ReEvaluationRequest{TenantID: tenant, From: "2026-03-01", To: "2026-03-01", DryRun: true, Reason: "переоценка v1->v2"}
	bad := []struct {
		name string
		req  ports.ReEvaluationRequest
		want error
	}{
		{"no reason", ports.ReEvaluationRequest{TenantID: tenant, From: "2026-03-01", To: "2026-03-01"}, ports.ErrReasonRequired},
		{"reversed dates", ports.ReEvaluationRequest{TenantID: tenant, From: "2026-03-02", To: "2026-03-01", Reason: "r"}, ports.ErrInvalid},
		{"32 days", ports.ReEvaluationRequest{TenantID: tenant, From: "2026-03-01", To: "2026-04-01", Reason: "r"}, ports.ErrInvalid},
		{"empty selection", ports.ReEvaluationRequest{TenantID: tenant, Reason: "r"}, ports.ErrInvalid},
		{"unknown trip", ports.ReEvaluationRequest{TenantID: tenant, TripIDs: []string{"T9"}, Reason: "r"}, ports.ErrNotFound},
	}
	for _, c := range bad {
		if _, err := h2.eng.ReEvaluate(ctx, c.req, engineerActor); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
	}
	dry, err := h2.eng.ReEvaluate(ctx, req, engineerActor)
	if err != nil || !dry.DryRun || dry.Trips != 2 || dry.Unchanged != 1 || len(dry.Changed) != 1 {
		t.Fatalf("dry run %+v %v", dry, err)
	}
	ch := dry.Changed[0]
	if ch.TripID != "T1" || ch.FromResult != domain.TriFail || ch.ToResult != domain.TriPass || ch.ToRevision != 0 || ch.FromPolicySHA256 != sha1 || dry.PolicySHA256 == sha1 {
		t.Fatalf("dry run change %+v", ch)
	}
	if n := len(h2.history("T1")); n != len(h.history("T1")) || h2.latest("T1").Revision != v1.Revision {
		t.Fatalf("dry run wrote a revision")
	}
	req.DryRun = false
	run, err := h2.eng.ReEvaluate(ctx, req, engineerActor)
	if err != nil || len(run.Changed) != 1 || run.Changed[0].ToRevision != v1.Revision+1 {
		t.Fatalf("re-evaluation %+v %v", run, err)
	}
	v2 := h2.latest("T1")
	if v2.Result != domain.TriPass || v2.PolicyVersion != 2 || v2.PolicySHA256 != dry.PolicySHA256 || v2.Actor != engineerActor.ID ||
		!strings.HasPrefix(v2.ChangeReason, "переоценка: ") || !strings.Contains(v2.ChangeReason, "причина: переоценка v1->v2") || !strings.Contains(v2.ChangeReason, "правила: ") {
		t.Fatalf("re-evaluated revision %+v", v2)
	}
	if again, err := h2.eng.ReEvaluate(ctx, req, engineerActor); err != nil || len(again.Changed) != 0 || again.Trips != 1 {
		t.Fatalf("second re-evaluation %+v %v", again, err)
	}
	got := auditActions(t, h2.eng)
	if !slices.Contains(got, ports.AuditReEvaluateDryRun) || !slices.Contains(got, ports.AuditReEvaluate) {
		t.Fatalf("audit %v", got)
	}
}

// TestOwnLateDataUsesNewRules проверяет бэклог 1 для новых данных: после
// перезапуска с новой политикой поздние точки окончательного рейса в окне
// автоматического пересчёта дают ревизию по новым правилам, и причина
// ревизии называет смену правил.
func TestOwnLateDataUsesNewRules(t *testing.T) {
	h := newHarness(t)
	pts := drive(t1Start, detourFwd, randomDts(52, 64), 30*time.Second)
	msgs := tripMessages(pts, "T1", true)
	h.ingest(msgs[:len(msgs)-3], t1End.Add(time.Minute))
	h.advance(afterAll())
	before := h.latest("T1")
	pol2 := domain.DefaultPolicy("test-policy", 300)
	pol2.Version = 2
	at := afterAll().Add(time.Hour)
	h2 := h.restart(t, at, func(c *Config) { c.Policy = pol2 })
	h2.advance(at)
	h2.ingest(msgs[len(msgs)-3:], at)
	v := h2.latest("T1")
	if v.Revision != before.Revision+1 || v.PolicyVersion != 2 || v.Result != domain.TriPass || !strings.Contains(v.ChangeReason, "правила: ") {
		t.Fatalf("late data under new rules: rev %d v%d %s %q", v.Revision, v.PolicyVersion, v.Result, v.ChangeReason)
	}
}

// TestFinalFromStoreNotRegressed проверяет stream-08: ядро, которое не
// завершало рейс само (другой процесс над тем же хранилищем), получает
// позднюю точку окончательного рейса и пишет окончательную ревизию, а не
// предварительную; цепочка не возвращается из FINAL.
func TestFinalFromStoreNotRegressed(t *testing.T) {
	h := newHarness(t)
	pts := drive(t1Start, straightFwd, randomDts(53, 64), 30*time.Second)
	msgs := tripMessages(pts, "T1", true)
	h.ingest(msgs[:len(msgs)-5], t1End.Add(time.Minute))
	h.advance(afterAll())
	other := h.restart(t, afterAll().Add(time.Minute), nil)
	other.ingest(msgs[len(msgs)-5:], afterAll().Add(time.Minute))
	seenFinal := false
	for _, r := range other.history("T1") {
		if seenFinal && r.Status != domain.StatusFinal {
			t.Fatalf("revision %d is %s after a FINAL one", r.Revision, r.Status)
		}
		seenFinal = seenFinal || r.Status == domain.StatusFinal
	}
	if v := other.latest("T1"); v.Lifecycle != domain.LifecycleFinished || v.Status != domain.StatusFinal {
		t.Fatalf("late point in a second process: %s %s", v.Lifecycle, v.Status)
	}
}

// TestPolicyConflictRefusedStream05 проверяет отказ запуска (бэклог 1,
// сценарий stream-05): ядро с политикой test-policy v1 и порогом 100 м
// регистрирует её; второе ядро с тем же id и версией, но порогом 150 м
// получает ErrPolicyConflict, а с версией 2 регистрируется.
func TestPolicyConflictRefusedStream05(t *testing.T) {
	ctx := context.Background()
	reg := memstore.NewPolicies(nil)
	h := newHarness(t)
	rec, err := h.eng.RegisterPolicy(ctx, reg)
	if err != nil || rec.SHA256 != h.eng.PolicySHA256() {
		t.Fatalf("first registration %+v %v", rec, err)
	}
	if _, err := h.eng.RegisterPolicy(ctx, reg); err != nil {
		t.Fatalf("restart with the same policy: %v", err)
	}
	changed := h.restart(t, t1Start, func(c *Config) { c.Policy = domain.DefaultPolicy("test-policy", 150) })
	if _, err := changed.eng.RegisterPolicy(ctx, reg); !errors.Is(err, ports.ErrPolicyConflict) {
		t.Fatalf("same id and version with another threshold: %v", err)
	}
	pol := domain.DefaultPolicy("test-policy", 150)
	pol.Version = 2
	bumped := h.restart(t, t1Start, func(c *Config) { c.Policy = pol })
	if _, err := bumped.eng.RegisterPolicy(ctx, reg); err != nil {
		t.Fatalf("new version: %v", err)
	}
}
