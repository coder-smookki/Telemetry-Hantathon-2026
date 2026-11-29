package engine

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// withDevice возвращает копии сообщений msgs с кодом устройства dev.
func withDevice(t *testing.T, msgs []ports.RawMessage, dev string) []ports.RawMessage {
	t.Helper()
	out := make([]ports.RawMessage, len(msgs))
	for i, m := range msgs {
		var p map[string]any
		if err := json.Unmarshal(m.Payload, &p); err != nil {
			t.Fatal(err)
		}
		p["vehicle_id"] = dev
		if id, ok := p["event_id"].(string); ok {
			p["event_id"] = dev + "-" + id
		}
		b, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		m.Payload = b
		out[i] = m
	}
	return out
}

// pendingHarness - ядро с рейсом T1 без ТС, который по вариантам заявляют
// устройства BUS1 и BUS2; BUS1 проходит рейс по расписанию, BUS2 стоит в 3 км
// от линии.
func pendingHarness(t *testing.T) (*harness, []point, []point) {
	h := newHarnessWith(t, func(c *Config) {
		c.Plan.Trips[0].VehicleID = ""
		c.DevicePatterns = map[string][]string{device: {"F"}, "BUS2": {"F"}}
	})
	run := drive(t1Start, straightFwd, randomDts(91, 64), 30*time.Second)
	var parked []point
	for at := t1Start.Add(-5 * time.Minute); at.Before(t1End.Add(10 * time.Minute)); at = at.Add(30 * time.Second) {
		parked = append(parked, point{t: at, x: 6000, y: 3000})
	}
	return h, run, parked
}

// TestUnassignedTripStops03 проверяет сценарий stops-03 и решение заказчика
// 4: рейс без наряда, заявленный двумя устройствами, в пути получает C
// UNKNOWN с причиной ASSIGNMENT_PENDING и оповещение диспетчеру, ядро
// предлагает по совпадению трека ТС BUS1 (оценка не ниже 0,8), но не
// назначает его; рейс, завершённый без ТС, получает «Незачёт» с причиной
// ASSIGNMENT_UNRESOLVED (корзина ошибки настройки), а не
// INSUFFICIENT_EVIDENCE; предложение, принятое до завершения рейса
// (плановое окончание + FinalizeGraceS), пересчитывает рейс по точкам BUS1
// автоматически и даёт «Зачёт».
func TestUnassignedTripStops03(t *testing.T) {
	ctx := context.Background()
	for _, accept := range []bool{false, true} {
		h, run, parked := pendingHarness(t)
		msgs := append(tripMessages(run, "T1", true), withDevice(t, tripMessages(parked, "P", true), "BUS2")...)
		pts := append(append([]point(nil), run...), parked...)
		for i, m := range msgs {
			h.ingest([]ports.RawMessage{m}, pts[i].t.Add(time.Second))
		}
		h.clock.Set(t1End.Add(5 * time.Minute))
		live := h.latest("T1")
		if live.C.State != domain.TriUnknown || !hasReason(live, domain.ReasonAssignmentPending) || live.Status == domain.StatusFinal {
			t.Fatalf("in progress: C %s reasons %v status %s", live.C.State, live.ReasonCodes, live.Status)
		}
		alerts, err := h.eng.Alerts(ctx, tenant, ports.AlertQuery{Code: domain.ReasonAssignmentPending})
		if err != nil || len(alerts) != 1 || alerts[0].TripID != "T1" {
			t.Fatalf("pending alert %+v %v", alerts, err)
		}
		sugg, err := h.eng.AssignmentSuggestions(ctx, tenant, "2026-03-01")
		if err != nil || len(sugg) != 1 || sugg[0].TripID != "T1" || sugg[0].VehicleID != device || sugg[0].Code != domain.ReasonAssignmentPending || sugg[0].Score < 0.8 {
			t.Fatalf("suggestions %+v %v", sugg, err)
		}
		if accept {
			a := domain.VehicleAssignment{ServiceDate: "2026-03-01", TripID: "T1", VehicleID: device, Source: domain.AssignmentSuggested, Reason: "принято предложение " + sugg[0].ID}
			if _, err := h.eng.Assign(ctx, a, dispatcherActor); err != nil {
				t.Fatal(err)
			}
		}
		h.advance(afterAll())
		final := h.latest("T1")
		if accept {
			if final.Result != domain.TriPass || final.VehicleID != device || final.AssignmentID == "" {
				t.Fatalf("accepted: %s %v vehicle %q assignment %q", final.Result, final.ReasonCodes, final.VehicleID, final.AssignmentID)
			}
			continue
		}
		if final.Result != domain.TriFail || !hasReason(final, domain.ReasonAssignmentUnresolved) || hasReason(final, domain.ReasonInsufficientEvidence) {
			t.Fatalf("unresolved: %s %v", final.Result, final.ReasonCodes)
		}
		sum, err := h.eng.Summary(ctx, tenant, "2026-03-01")
		if err != nil || sum.FailedConfig != 1 {
			t.Fatalf("summary %+v %v", sum.SummaryCounts, err)
		}
		if alerts, _ := h.eng.Alerts(ctx, tenant, ports.AlertQuery{Code: domain.ReasonAssignmentPending}); len(alerts) != 1 || alerts[0].State == ports.AlertResolved {
			t.Fatalf("the pending alert must stay open after the trip ends: %+v", alerts)
		}
	}
}

// TestSubstitutionSuggestedTelemetry17 проверяет сценарий telemetry-17:
// назначенное ТС BUS1 стоит в 1,2 км от линии, а рейс по расписанию
// проходит устройство BUS2 без своего рейса - ядро предлагает подмену
// (SUBSTITUTION_SUSPECTED, текущее ТС BUS1), вердикт не меняется, пока
// человек не запишет назначение.
func TestSubstitutionSuggestedTelemetry17(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	run := drive(t1Start, straightFwd, randomDts(93, 64), 30*time.Second)
	var parked []point
	for at := t1Start.Add(-5 * time.Minute); at.Before(t1End.Add(10 * time.Minute)); at = at.Add(30 * time.Second) {
		parked = append(parked, point{t: at, x: 6000, y: 1200})
	}
	msgs := append(withDevice(t, tripMessages(run, "T1", true), "BUS2"), tripMessages(parked, "P", true)...)
	pts := append(append([]point(nil), run...), parked...)
	for i, m := range msgs {
		h.ingest([]ports.RawMessage{m}, pts[i].t.Add(time.Second))
	}
	h.advance(t1End.Add(16 * time.Minute))
	before := h.latest("T1")
	sugg, err := h.eng.AssignmentSuggestions(ctx, tenant, "2026-03-01")
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(sugg, func(s domain.AssignmentSuggestion) bool { return s.TripID == "T1" })
	if i < 0 || sugg[i].Code != domain.ReasonSubstitutionSuspected || sugg[i].VehicleID != "BUS2" || sugg[i].CurrentVehicleID != device {
		t.Fatalf("substitution suggestion %+v", sugg)
	}
	if after := h.latest("T1"); after.Revision != before.Revision {
		t.Fatalf("a suggestion must not revise the trip: %d -> %d", before.Revision, after.Revision)
	}
}

// TestClockSkewTelemetry01 проверяет сценарий telemetry-01: часы трекера
// спешат на 88 с, все точки рейса приходят с TIME_FUTURE; устойчивая оценка
// (медиана, не меньше 20 точек) применяет поправку CLOCK_SKEW, точки
// остаются доказательством, рейс получает «Зачёт», инженер видит оценку
// (ports.ClockOffsetReader) и оповещение CLOCK_SKEW.
func TestClockSkewTelemetry01(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	pts := drive(t1Start, straightFwd, randomDts(95, 64), 30*time.Second)
	for i, m := range tripMessages(pts, "T1", true) {
		h.ingest([]ports.RawMessage{m}, pts[i].t.Add(-88*time.Second))
	}
	h.advance(t1End.Add(16 * time.Minute))
	v := h.latest("T1")
	if v.Result != domain.TriPass || v.C.State != domain.TriPass {
		t.Fatalf("skewed clock: %s C %s %v", v.Result, v.C.State, v.ReasonCodes)
	}
	est, ok, err := h.eng.ClockOffset(ctx, tenant, device)
	if err != nil || !ok || est.State != domain.ClockSkewed || est.OffsetS < 80 || est.OffsetS > 96 {
		t.Fatalf("clock estimate %+v %v %v", est, ok, err)
	}
	alerts, err := h.eng.Alerts(ctx, tenant, ports.AlertQuery{Code: string(domain.FlagClockSkew)})
	if err != nil || len(alerts) != 1 || alerts[0].Audience != ports.AudienceEngineer || alerts[0].DeviceID != device {
		t.Fatalf("clock alert %+v %v", alerts, err)
	}
}

// TestTrackAfterArrivalCode проверяет, что точки трека после прибытия на
// конечную (контроль трассы их не оценивает) получают код AFTER_ARRIVAL, а
// не пустую причину, чтобы карта объясняла, почему они не доказательство.
func TestTrackAfterArrivalCode(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	pts := drive(t1Start, straightFwd, randomDts(97, 64), 5*time.Minute)
	for i, m := range tripMessages(pts, "T1", true) {
		h.ingest([]ports.RawMessage{m}, pts[i].t.Add(time.Second))
	}
	h.advance(t1End.Add(16 * time.Minute))
	tr, ok, err := h.eng.Track(ctx, tenant, "T1")
	if err != nil || !ok {
		t.Fatalf("track %v %v", ok, err)
	}
	after := 0
	for _, p := range tr.Items {
		if !p.Usable && p.Excluded == "" {
			t.Fatalf("unusable point %s without a code", p.EventID)
		}
		if p.Excluded == AfterArrival {
			after++
		}
	}
	if after == 0 {
		t.Fatalf("no AFTER_ARRIVAL point among %d", len(tr.Items))
	}
}
