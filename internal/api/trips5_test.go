package api

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"pgregory.net/rapid"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// TestTripViewWave5Fields проверяет карточку рейса волны 5 (product-14,
// решения заказчика 2 и 3): дата обслуживания, пояс плана, выход, корзина
// и окна пересчёта из сводки рейса; ожидающие данные - живое состояние
// сводки, без него - состояние ревизии; признак повторного решения - из
// ревизии.
func TestTripViewWave5Fields(t *testing.T) {
	eng := newFakeEngine()
	since := testNow.Add(-time.Hour)
	window := domain.RecomputeWindow{AutoUntil: testNow.Add(-2 * time.Hour), HorizonUntil: testNow.Add(7 * 24 * time.Hour)}
	eng.addVerdict(domain.Verdict{TripID: "T1", TenantID: "t1", Revision: 4, Lifecycle: domain.LifecycleFinished, Status: domain.StatusFinal, Result: domain.TriPass,
		ServiceDate: "2026-11-27", Manual: &domain.ManualDecision{Result: domain.TriPass, Reason: "объезд", DecidedBy: "disp-1"}, AutoResult: domain.TriFail,
		NeedsDecision: domain.NeedsDecision{Since: since, Events: domain.EventScope{"T1/off/1": domain.EventOffRoute}}})
	eng.addVerdict(domain.Verdict{TripID: "T2", TenantID: "t1", Revision: 2, Lifecycle: domain.LifecycleFinished, Result: domain.TriFail, ReasonCodes: []string{domain.ReasonInsufficientEvidence},
		Pending: domain.PendingData{Count: 2, Since: since, NewestEventTime: since, Reason: domain.ReasonLateDataPending}})
	eng.trips = []ports.TripSummary{
		{TripID: "T1", TenantID: "t1", ServiceDate: "2026-11-27", Timezone: "Asia/Yekaterinburg", BlockID: "B7", Bucket: ports.BucketCreditedManual, NeedsDecision: true, Window: window,
			Pending: domain.PendingData{Count: 5, Since: since, NewestEventTime: since, Reason: domain.ReasonLateDataPending}},
		{TripID: "T2", TenantID: "t1"},
	}
	h := newTestAPI(t, eng, nil)
	rec := do(t, h, http.MethodGet, "/api/v1/trips/T1", keyDispatcher, "", "")
	var v TripView
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("card: %d %s", rec.Code, rec.Body)
	}
	if v.ServiceDate != "2026-11-27" || v.Timezone != "Asia/Yekaterinburg" || v.BlockID != "B7" || v.Bucket != ports.BucketCreditedManual || v.Pending.Count != 5 ||
		!v.Window.AutoUntil.Equal(window.AutoUntil) || v.NeedsDecision.Since.IsZero() || v.NeedsDecision.Events["T1/off/1"] != domain.EventOffRoute {
		t.Fatalf("card wave 5 fields = %+v", v)
	}
	rec = do(t, h, http.MethodGet, "/api/v1/trips/T2", keyManager, "", "")
	var v2 TripView
	if err := json.Unmarshal(rec.Body.Bytes(), &v2); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("card T2: %d %s", rec.Code, rec.Body)
	}
	if v2.Pending.Count != 2 || v2.Bucket != ports.BucketFailedData || v2.Timezone != "" {
		t.Fatalf("pending from the revision and bucket from the rule: %+v", v2)
	}
	if strings.Contains(rec.Body.String(), `"needs_decision"`) || strings.Contains(rec.Body.String(), `"recompute_window"`) {
		t.Fatalf("empty wave 5 fields must be absent: %s", rec.Body)
	}
}

// TestBucketOf проверяет корзину рейса по ревизии (product-06, общее
// правило ports.BucketOf ядра и API): доказанный «Незачёт» - только когда
// итог решили доказанные критерии (объединение A и B или критерий C -
// FAIL); «Незачёт» из неизвестного (INSUFFICIENT_EVIDENCE) не доказан, даже
// если у критерия, который итог не решил, есть доказанная причина (A FAIL
// при B PASS под OR, рейс case2 2R: A UNKNOWN, B FAIL, C UNKNOWN без
// движения вдоль трассы, находка VA-5), и отделён от ошибки настройки;
// ручные решения и снятие рейса - отдельные корзины, неизвестная причина
// никогда не считается доказанной.
func TestBucketOf(t *testing.T) {
	manual := func(r domain.Tri, k domain.DecisionKind) *domain.ManualDecision {
		return &domain.ManualDecision{Result: r, Kind: k}
	}
	fin := domain.LifecycleFinished
	crit := func(state domain.Tri, reasons ...string) domain.Criterion {
		return domain.Criterion{Enabled: true, State: state, Reasons: reasons}
	}
	failed := func(combined domain.Tri, c domain.Criterion, reasons ...string) domain.Verdict {
		return domain.Verdict{Revision: 3, Lifecycle: fin, Status: domain.StatusFinal, Result: domain.TriFail, Combined: combined, C: c, ReasonCodes: reasons}
	}
	cases := []struct {
		name string
		v    domain.Verdict
		want ports.SummaryBucket
	}{
		{"no revision", domain.Verdict{}, ""},
		{"cancelled", domain.Verdict{Revision: 2, Lifecycle: fin, Result: domain.TriFail, Manual: manual(domain.TriFail, domain.DecisionCancel)}, ports.BucketCancelled},
		{"manual credit in progress", domain.Verdict{Revision: 2, Lifecycle: domain.LifecycleInProgress, Result: domain.TriPass, Manual: manual(domain.TriPass, "")}, ports.BucketCreditedManual},
		{"manual fail", domain.Verdict{Revision: 2, Lifecycle: fin, Result: domain.TriFail, Manual: manual(domain.TriFail, domain.DecisionFail)}, ports.BucketFailedManual},
		{"in progress", domain.Verdict{Revision: 1, Lifecycle: domain.LifecycleInProgress, Result: domain.TriFail, ReasonCodes: []string{domain.ReasonOffRoute}}, ports.BucketInProgress},
		{"credited", domain.Verdict{Revision: 3, Lifecycle: fin, Result: domain.TriPass}, ports.BucketCreditedAuto},
		{"proven by deviation", failed(domain.TriPass, crit(domain.TriFail, domain.ReasonOffRoute), domain.ReasonOffRoute, domain.ReasonObservationGap), ports.BucketFailedProven},
		{"proven by skipped section", failed(domain.TriPass, crit(domain.TriFail, domain.ReasonSectionSkipped), domain.ReasonSectionSkipped), ports.BucketFailedProven},
		{"proven by checkpoints and stops", failed(domain.TriFail, crit(domain.TriPass), domain.ReasonCheckpointMissed, domain.ReasonStopShareBelowMin), ports.BucketFailedProven},
		{"checkpoint miss masked by stops under OR", failed(domain.TriPass, crit(domain.TriUnknown, domain.ReasonObservationGap), domain.ReasonCheckpointMissed, domain.ReasonObservationGap, domain.ReasonInsufficientEvidence), ports.BucketFailedData},
		{"case2 2R: stops out of window, no movement along the route", failed(domain.TriUnknown, crit(domain.TriUnknown, domain.ReasonNoRouteMovement, domain.ReasonObservationGap),
			domain.ReasonStopOutOfWindow, domain.ReasonNoRouteMovement, domain.ReasonObservationGap, domain.ReasonInsufficientEvidence), ports.BucketFailedData},
		{"config error", failed(domain.TriUnknown, crit(domain.TriPass), domain.ReasonNoCheckpoints, domain.ReasonInsufficientEvidence), ports.BucketFailedConfig},
		{"masked proven reason with a config error", failed(domain.TriUnknown, crit(domain.TriUnknown), domain.ReasonStopOutOfWindow, domain.ReasonAssignmentUnresolved), ports.BucketFailedConfig},
		{"waiting for data", failed(domain.TriPass, crit(domain.TriUnknown, domain.ReasonGNSSInterference), domain.ReasonGNSSInterference, domain.ReasonInsufficientEvidence), ports.BucketFailedData},
		{"no movement along the route", failed(domain.TriPass, crit(domain.TriUnknown, domain.ReasonNoRouteMovement), domain.ReasonNoRouteMovement), ports.BucketFailedData},
		{"unknown reason", failed(domain.TriUnknown, crit(domain.TriUnknown), "SOMETHING_NEW"), ports.BucketFailedData},
	}
	for _, c := range cases {
		if got := ports.BucketOf(c.v); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	rapid.Check(t, func(rt *rapid.T) {
		codes := []string{domain.ReasonOffRoute, domain.ReasonInsufficientEvidence, domain.ReasonNoSchedule, domain.ReasonObservationGap, domain.ReasonCheckpointMissed, "X"}
		tri := []domain.Tri{domain.TriPass, domain.TriFail, domain.TriUnknown}
		v := domain.Verdict{Revision: rapid.IntRange(1, 9).Draw(rt, "rev"), Lifecycle: fin, Status: domain.StatusFinal, Result: domain.TriFail,
			Combined: rapid.SampledFrom(tri).Draw(rt, "combined"), C: crit(rapid.SampledFrom(tri).Draw(rt, "c"))}
		for range rapid.IntRange(0, 4).Draw(rt, "n") {
			v.ReasonCodes = append(v.ReasonCodes, rapid.SampledFrom(codes).Draw(rt, "code"))
		}
		got := ports.BucketOf(v)
		if got == ports.BucketCreditedAuto || got == ports.BucketCreditedManual || got == "" {
			rt.Fatalf("a finished FAIL is never credited: %q for %v", got, v.ReasonCodes)
		}
		decided := v.Combined == domain.TriFail || v.C.State == domain.TriFail
		if (got == ports.BucketFailedProven) != decided {
			rt.Fatalf("proven bucket %q for combined %s C %s reasons %v", got, v.Combined, v.C.State, v.ReasonCodes)
		}
	})
}

// TestEngineerIngestIsHistory проверяет канал приёма (telemetry-05):
// загрузка ключом инженера идёт как история (не двигает live-положение и
// потерю связи), ключ источника - живой поток без канала.
func TestEngineerIngestIsHistory(t *testing.T) {
	eng := newFakeEngine()
	h := newTestAPI(t, eng, nil)
	point := `[{"vehicle_id":"D1","timestamp":"2026-11-28T05:00:00Z","latitude":61,"longitude":69}]`
	if rec := do(t, h, http.MethodPost, "/api/v1/telemetry?source_id=hist", keyEngineer, MediaJSON, point); rec.Code != http.StatusAccepted {
		t.Fatalf("engineer: %d %s", rec.Code, rec.Body)
	}
	if rec := do(t, h, http.MethodPost, "/api/v1/telemetry", keyIngestSrc, MediaJSON, point); rec.Code != http.StatusAccepted {
		t.Fatalf("source: %d %s", rec.Code, rec.Body)
	}
	if got := eng.ingested[0][0].Channel; got != ports.ChannelHistory {
		t.Fatalf("engineer channel = %q", got)
	}
	if got := eng.ingested[1][0].Channel; got != "" {
		t.Fatalf("live source channel = %q", got)
	}
}

// TestIdempotencyStore проверяет хранилище ключей идемпотентности: ответ
// хранится idempotencyTTL и затем удаляется; ошибка не хранится; число
// записей и суммарный размер тел ограничены; ответ больше предела одного
// тела не хранится; одновременный повтор ждёт первый запрос и получает его
// ответ; другой отпечаток - отказ.
func TestIdempotencyStore(t *testing.T) {
	now := testNow
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	s := newIdempotencyStore(clock)
	ctx := context.Background()
	d1, d2 := sha256.Sum256([]byte("a")), sha256.Sum256([]byte("b"))
	e, replay, err := s.begin(ctx, "k", d1)
	if err != nil || replay {
		t.Fatal(err)
	}
	s.finish("k", e, 201, MediaJSON, []byte(`{"ok":1}`))
	if e, replay, err := s.begin(ctx, "k", d1); err != nil || !replay || e.status != 201 || string(e.body) != `{"ok":1}` {
		t.Fatalf("replay: %v %v %+v", err, replay, e)
	}
	if _, _, err := s.begin(ctx, "k", d2); err != errIdempotencyMismatch {
		t.Fatalf("other digest: %v", err)
	}
	mu.Lock()
	now = now.Add(idempotencyTTL)
	mu.Unlock()
	if _, replay, err := s.begin(ctx, "k", d2); err != nil || replay {
		t.Fatalf("expired entry must be gone: %v %v", err, replay)
	}
	f, _, _ := s.begin(ctx, "fail", d1)
	s.finish("fail", f, 409, MediaJSON, []byte(`{}`))
	if _, replay, err := s.begin(ctx, "fail", d2); err != nil || replay {
		t.Fatalf("a failed answer must not be stored: %v %v", err, replay)
	}
	big, _, _ := s.begin(ctx, "big", d1)
	s.finish("big", big, 200, MediaJSON, make([]byte, maxIdempotencyBodyBytes+1))
	if _, replay, _ := s.begin(ctx, "big", d1); replay {
		t.Fatal("a body over the limit must not be stored")
	}

	w, _, _ := s.begin(ctx, "wait", d1)
	got := make(chan *idemEntry, 1)
	go func() {
		e, _, err := s.begin(ctx, "wait", d1)
		if err != nil {
			t.Error(err)
		}
		got <- e
	}()
	time.Sleep(20 * time.Millisecond)
	s.finish("wait", w, 200, MediaJSON, []byte(`{"first":true}`))
	if e := <-got; e == nil || !e.stored || string(e.body) != `{"first":true}` {
		t.Fatalf("concurrent repeat must get the first answer: %+v", e)
	}

	capped := newIdempotencyStore(clock)
	body := make([]byte, 1<<20)
	for i := range 80 {
		id := string(rune('A'+i%26)) + strings.Repeat("x", i/26)
		e, _, _ := capped.begin(ctx, id, d1)
		capped.finish(id, e, 200, MediaJSON, body)
	}
	if capped.bytes > maxIdempotencyBytes || len(capped.order) != maxIdempotencyBytes/len(body) {
		t.Fatalf("byte cap: %d bytes in %d entries", capped.bytes, len(capped.order))
	}
	if _, replay, _ := capped.begin(ctx, "A", d1); replay {
		t.Fatal("the oldest entry must be evicted first")
	}
}
