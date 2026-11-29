package engine

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// twoDetours - прямая трасса с двумя объездами по 600 м в 250 м от линии
// на 3000-3600 м и 8000-8600 м.
var twoDetours = [][2]float64{
	{0, 0}, {3000, 0}, {3000, 250}, {3600, 250}, {3600, 0},
	{8000, 0}, {8000, 250}, {8600, 250}, {8600, 0}, {lineLenM, 0},
}

// offRouteIDs возвращает идентификаторы подтверждённых сходов вердикта.
func offRouteIDs(v domain.Verdict) []string {
	var out []string
	for _, ev := range v.Violations {
		if ev.Type == domain.EventOffRoute && ev.Confirmed {
			out = append(out, ev.ID)
		}
	}
	return out
}

// TestDecisionScopeNeedsNewDecision проверяет решение заказчика 3 (сценарии
// stream-10, product-02): ручной зачёт рейса со сходом хранит охват (сход
// базовой ревизии), базовую ревизию и автоматический итог; поздние данные
// той же даты наряда с новым сходом на другом участке не меняют ручной
// итог, но поднимают «нужно повторное решение» с этим сходом, оповещение
// NEEDS_NEW_DECISION и счётчик сводки; новое решение диспетчера снимает
// состояние и разрешает оповещение.
func TestDecisionScopeNeedsNewDecision(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	pts := drive(t1Start, twoDetours, []int{10}, 30*time.Second)
	msgs := tripMessages(pts, "T1", true)
	var first, second []ports.RawMessage
	for i, p := range pts {
		if p.offRouteM() > 100 && p.x > 7000 {
			second = append(second, msgs[i])
			continue
		}
		first = append(first, msgs[i])
	}
	h.ingest(first, t1End.Add(time.Minute))
	h.advance(afterAll())
	base := h.latest("T1")
	ids := offRouteIDs(base)
	if base.Result != domain.TriFail || len(ids) != 1 {
		t.Fatalf("fixture: %s %v", base.Result, ids)
	}
	d := domain.ManualDecision{TripID: "T1", TenantID: tenant, Result: domain.TriPass, Kind: domain.DecisionCredit,
		Reason: "объезд ДТП по указанию диспетчерской", Scope: domain.EventScope{ids[0]: ""}, BaseRevision: base.Revision}
	v, err := h.eng.Decide(ctx, d, dispatcherActor)
	if err != nil {
		t.Fatal(err)
	}
	m := v.Manual
	if v.Result != domain.TriPass || m.BaseRevision != base.Revision || m.BaseAutoResult != domain.TriFail ||
		len(m.Scope) != 1 || m.Scope[ids[0]] != domain.EventOffRoute || !v.NeedsDecision.Since.IsZero() || v.Actor != dispatcherActor.ID {
		t.Fatalf("decision %+v manual %+v", v, m)
	}
	h.ingest(second, afterAll().Add(30*time.Minute))
	after := h.latest("T1")
	now := offRouteIDs(after)
	if after.Result != domain.TriPass || after.AutoResult != domain.TriFail || len(now) != 2 || after.Revision != v.Revision+1 {
		t.Fatalf("after the second deviation: rev %d %s auto %s ids %v", after.Revision, after.Result, after.AutoResult, now)
	}
	if after.NeedsDecision.Since.IsZero() || len(after.NeedsDecision.Events) != 1 {
		t.Fatalf("needs decision %+v", after.NeedsDecision)
	}
	for id := range after.NeedsDecision.Events {
		if id == ids[0] {
			t.Fatalf("the considered deviation %s is reported as new", id)
		}
	}
	if s := h.summaryOf("T1"); !s.NeedsDecision || s.Bucket != ports.BucketCreditedManual {
		t.Fatalf("summary %+v", s)
	}
	sum, _ := h.eng.Summary(ctx, tenant, "2026-03-01")
	if sum.NeedsDecision != 1 || sum.CreditedManual != 1 {
		t.Fatalf("day summary %+v", sum.SummaryCounts)
	}
	if a := alertsOf(t, h.eng, ports.AlertNeedsDecision, "T1"); len(a) != 1 || a[0].State != ports.AlertNew || len(a[0].EventIDs) != 1 || a[0].Priority != ports.PriorityHigh {
		t.Fatalf("needs decision alert %+v", a)
	}
	d.Scope, d.BaseRevision = nil, after.Revision
	re, err := h.eng.Decide(ctx, d, dispatcherActor)
	if err != nil || re.Revision != after.Revision+1 || !re.NeedsDecision.Since.IsZero() || len(re.Manual.Scope) != 2 {
		t.Fatalf("new decision: %+v %v", re, err)
	}
	if a := alertsOf(t, h.eng, ports.AlertNeedsDecision, "T1"); len(a) != 1 || a[0].State != ports.AlertResolved {
		t.Fatalf("alert after the new decision %+v", a)
	}
}

// TestDecisionRevisionAndIdempotency проверяет защиту решения (сценарий
// product-03, бэклог 2): решение по устаревшей ревизии - ErrRevisionChanged
// без записи; событие охвата не из нарушений ревизии - ErrInvalid; вид
// решения не по итогу - ErrInvalid; повтор с тем же Idempotency-Key и тем
// же содержанием возвращает первую ревизию, с другим - ErrIdempotencyConflict.
func TestDecisionRevisionAndIdempotency(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	pts := drive(t1Start, detourFwd, randomDts(61, 64), 30*time.Second)
	for i, m := range tripMessages(pts, "T1", true) {
		h.ingest([]ports.RawMessage{m}, pts[i].t.Add(time.Second))
	}
	h.advance(afterAll())
	latest := h.latest("T1")
	if latest.Revision < 2 {
		t.Fatalf("fixture: %d revisions", latest.Revision)
	}
	ok := domain.ManualDecision{TripID: "T1", TenantID: tenant, Result: domain.TriPass, Reason: "проверено по видео"}
	cases := []struct {
		name string
		mut  func(*domain.ManualDecision)
		want error
	}{
		{"stale revision", func(d *domain.ManualDecision) { d.BaseRevision = latest.Revision - 1 }, ports.ErrRevisionChanged},
		{"unknown event", func(d *domain.ManualDecision) { d.Scope = domain.EventScope{"T1/off/never": ""} }, ports.ErrInvalid},
		{"credit with fail", func(d *domain.ManualDecision) { d.Kind, d.Result = domain.DecisionCredit, domain.TriFail }, ports.ErrInvalid},
		{"cancel with pass", func(d *domain.ManualDecision) { d.Kind = domain.DecisionCancel }, ports.ErrInvalid},
		{"unknown kind", func(d *domain.ManualDecision) { d.Kind = "TRIP_MAYBE" }, ports.ErrInvalid},
	}
	for _, c := range cases {
		d := ok
		c.mut(&d)
		if _, err := h.eng.Decide(ctx, d, dispatcherActor); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
	}
	if h.latest("T1").Revision != latest.Revision {
		t.Fatal("refused decisions wrote a revision")
	}
	keyed := ok
	keyed.IdempotencyKey, keyed.BaseRevision = "req-0001", latest.Revision
	first, err := h.eng.Decide(ctx, keyed, dispatcherActor)
	if err != nil || first.Revision != latest.Revision+1 || first.Manual.IdempotencyKey != "req-0001" {
		t.Fatalf("keyed decision %+v %v", first, err)
	}
	again, err := h.eng.Decide(ctx, keyed, dispatcherActor)
	if err != nil || again.Revision != first.Revision {
		t.Fatalf("repeat with the same key: rev %d err %v", again.Revision, err)
	}
	other := keyed
	other.Reason = "другая причина"
	if _, err := h.eng.Decide(ctx, other, dispatcherActor); !errors.Is(err, ports.ErrIdempotencyConflict) {
		t.Fatalf("same key with another body: %v", err)
	}
	if n := len(h.history("T1")); n != first.Revision {
		t.Fatalf("history %d revisions, want %d", n, first.Revision)
	}
}

// TestCancelledTripBucket проверяет снятие рейса диспетчером (сценарий
// stops-16; правило снятия - открытый вопрос заказчику, поэтому только
// действие человека): ревизия с итогом FAIL, первой причиной TRIP_CANCELLED
// вместо MANUAL_FAIL и поводом «рейс снят»; в сводке рейс в корзине
// cancelled; отмена решения возвращает автоматический итог без кода снятия.
func TestCancelledTripBucket(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	pts := drive(t1Start, straightFwd, randomDts(62, 64), 30*time.Second)
	h.ingest(tripMessages(pts, "T1", true), t1End.Add(time.Minute))
	h.advance(afterAll())
	d := domain.ManualDecision{TripID: "T1", TenantID: tenant, Result: domain.TriFail, Kind: domain.DecisionCancel, Reason: "поломка ТС, рейс снят распоряжением"}
	v, err := h.eng.Decide(ctx, d, dispatcherActor)
	if err != nil {
		t.Fatal(err)
	}
	if v.Result != domain.TriFail || len(v.ReasonCodes) == 0 || v.ReasonCodes[0] != domain.ReasonTripCancelled || hasReason(v, domain.ReasonManualFail) ||
		!strings.HasPrefix(v.ChangeReason, "рейс снят: ") || v.Manual.EffectiveKind() != domain.DecisionCancel {
		t.Fatalf("cancel revision %+v", v)
	}
	if s := h.summaryOf("T1"); s.Bucket != ports.BucketCancelled {
		t.Fatalf("bucket %s", s.Bucket)
	}
	sum, _ := h.eng.Summary(ctx, tenant, "2026-03-01")
	if sum.Cancelled != 1 || sum.Trips != 2 {
		t.Fatalf("summary %+v", sum.SummaryCounts)
	}
	r, err := h.eng.RevokeDecision(ctx, tenant, "T1", dispatcherActor)
	if err != nil || r.Result != domain.TriPass || hasReason(r, domain.ReasonTripCancelled) || r.Manual != nil {
		t.Fatalf("revoked cancel %+v %v", r, err)
	}
}
