package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// Исполнители операций в тестах.
var (
	dispatcherActor = ports.Actor{ID: "disp-1", Role: "dispatcher"}
	engineerActor   = ports.Actor{ID: "eng-1", Role: "engineer"}
)

// splitAt делит точки на доставленные до момента at и остальные.
func splitAt(pts []point, at time.Time) (before, after []point) {
	for _, p := range pts {
		if p.t.Before(at) {
			before = append(before, p)
		} else {
			after = append(after, p)
		}
	}
	return before, after
}

// auditActions возвращает действия журнала аудита арендатора по порядку.
func auditActions(t *testing.T, e *Engine) []string {
	t.Helper()
	recs, err := e.Audit(context.Background(), tenant, ports.AuditQuery{})
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(recs))
	for i, r := range recs {
		out[i] = r.Action
	}
	return out
}

// TestManualDecisionSticky проверяет ручной зачёт: новая ревизия с итогом
// диспетчера, автоматическим итогом и кодом MANUAL_CREDIT; повтор того же
// решения ревизию не создаёт; поздние данные в пределах даты суточного
// наряда меняют автоматический итог, но не итог диспетчера (решение
// заказчика 3), причина ревизии это отмечает и поднимается «нужно повторное
// решение»; отмена возвращает автоматический итог; каждое действие записано
// в аудит.
func TestManualDecisionSticky(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	pts := drive(t1Start, straightFwd, randomDts(11, 64), 30*time.Second)
	live, late := splitAt(pts, t1Start.Add(6*time.Minute))
	for _, m := range tripMessages(live, "T1", true) {
		h.ingest([]ports.RawMessage{m}, t1Start.Add(6*time.Minute))
	}
	h.advance(afterAll())
	before := h.latest("T1")
	if before.Status != domain.StatusFinal || before.Result != domain.TriFail || !hasReason(before, domain.ReasonInsufficientEvidence) {
		t.Fatalf("before decision: %s %s %v", before.Status, before.Result, before.ReasonCodes)
	}
	d := domain.ManualDecision{TripID: "T1", TenantID: tenant, Result: domain.TriPass, Reason: "  связь пропала, рейс выполнен по путевому листу  "}
	v, err := h.eng.Decide(ctx, d, dispatcherActor)
	if err != nil {
		t.Fatal(err)
	}
	if v.Revision != before.Revision+1 || v.Result != domain.TriPass || v.AutoResult != domain.TriFail || v.Manual == nil ||
		v.Manual.DecidedBy != "disp-1" || v.Manual.Reason != "связь пропала, рейс выполнен по путевому листу" ||
		!hasReason(v, domain.ReasonManualCredit) || !hasReason(v, domain.ReasonInsufficientEvidence) ||
		v.ChangeReason != "ручной зачёт: связь пропала, рейс выполнен по путевому листу" {
		t.Fatalf("decision revision: %+v", v)
	}
	if v.C.State != before.C.State || len(v.Stops) != len(before.Stops) {
		t.Fatal("automatic content changed by the decision")
	}
	again, err := h.eng.Decide(ctx, d, dispatcherActor)
	if err != nil || again.Revision != v.Revision {
		t.Fatalf("repeated decision: rev %d err %v", again.Revision, err)
	}
	if revised, _ := h.eng.Recompute(ctx, "T1"); len(revised) != 0 {
		t.Fatalf("recompute without new data created a revision: %v", revised)
	}
	sameDay := afterAll().Add(time.Hour)
	all := tripMessages(pts, "T1", true)
	h.ingest(all[len(live):], sameDay)
	if len(late) != len(all)-len(live) {
		t.Fatalf("split mismatch: %d late of %d", len(late), len(all))
	}
	after := h.latest("T1")
	if after.Revision != v.Revision+1 || after.Result != domain.TriPass || after.AutoResult != domain.TriPass || after.Manual == nil {
		t.Fatalf("after late data: rev %d result %s auto %s manual %v", after.Revision, after.Result, after.AutoResult, after.Manual)
	}
	if after.NeedsDecision.Since.IsZero() || !strings.Contains(after.ChangeReason, "нужно повторное решение") {
		t.Fatalf("auto result changed under a manual decision without needs_decision: %+v %q", after.NeedsDecision, after.ChangeReason)
	}
	if !strings.HasPrefix(after.ChangeReason, "new data: ") || !strings.Contains(after.ChangeReason, "auto FAIL->PASS") || !strings.HasSuffix(after.ChangeReason, "manual PASS kept") {
		t.Fatalf("change reason = %q", after.ChangeReason)
	}
	revoked, err := h.eng.RevokeDecision(ctx, tenant, "T1", dispatcherActor)
	if err != nil {
		t.Fatal(err)
	}
	if revoked.Manual != nil || revoked.AutoResult != "" || revoked.Result != domain.TriPass || hasReason(revoked, domain.ReasonManualCredit) ||
		!strings.HasPrefix(revoked.ChangeReason, "ручное решение отменено: ") {
		t.Fatalf("revoked: %+v", revoked)
	}
	if _, err := h.eng.RevokeDecision(ctx, tenant, "T1", dispatcherActor); !errors.Is(err, ports.ErrNoDecision) {
		t.Fatalf("second revoke: %v", err)
	}
	if revised, _ := h.eng.Recompute(ctx, "T1"); len(revised) != 0 {
		t.Fatalf("recompute after revoke created a revision: %v", revised)
	}
	if got := auditActions(t, h.eng); !slices.Equal(got, []string{ports.AuditDecisionSet, ports.AuditDecisionRevoke}) {
		t.Fatalf("audit = %v", got)
	}
	recs, _ := h.eng.Audit(ctx, tenant, ports.AuditQuery{Action: ports.AuditDecisionSet})
	if recs[0].Actor != "disp-1" || recs[0].Role != "dispatcher" || recs[0].TripID != "T1" || recs[0].Result != "PASS" || recs[0].Revision != v.Revision {
		t.Fatalf("audit record = %+v", recs[0])
	}
	hist := h.history("T1")
	for i, r := range hist {
		if r.Revision != i+1 {
			t.Fatalf("revision chain broken at %d: %d", i, r.Revision)
		}
	}
}

// TestManualFailOverPass проверяет ручной незачёт поверх автоматического
// зачёта: код MANUAL_FAIL, причина «ручной незачёт» и сохранение решения
// при завершении рейса.
func TestManualFailOverPass(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	pts := drive(t1Start, straightFwd, randomDts(5, 64), 30*time.Second)
	h.ingest(tripMessages(pts, "T1", true), t1End)
	if v := h.latest("T1"); v.Result == domain.TriFail {
		t.Fatalf("auto result = %s", v.Result)
	}
	v, err := h.eng.Decide(ctx, domain.ManualDecision{TripID: "T1", TenantID: tenant, Result: domain.TriFail, Reason: "жалоба пассажиров подтверждена"}, dispatcherActor)
	if err != nil {
		t.Fatal(err)
	}
	if v.Result != domain.TriFail || !hasReason(v, domain.ReasonManualFail) || v.ChangeReason != "ручной незачёт: жалоба пассажиров подтверждена" {
		t.Fatalf("manual fail: %+v", v)
	}
	h.advance(afterAll())
	f := h.latest("T1")
	if f.Status != domain.StatusFinal || f.Result != domain.TriFail || f.AutoResult != domain.TriPass || f.Manual == nil || !strings.Contains(f.ChangeReason, "trip finished") {
		t.Fatalf("finished: %s %s auto %s %q", f.Status, f.Result, f.AutoResult, f.ChangeReason)
	}
}

// TestDecisionErrors проверяет отказы ручного решения: рейс другого
// арендатора и неизвестный рейс - ErrNotFound, рейс без ревизии -
// ErrNotEvaluated, итог UNKNOWN, пустая или непечатная причина и пустой
// исполнитель - ErrInvalid.
func TestDecisionErrors(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	ok := domain.ManualDecision{TripID: "T1", TenantID: tenant, Result: domain.TriPass, Reason: "r"}
	cases := []struct {
		name  string
		d     domain.ManualDecision
		actor ports.Actor
		want  error
	}{
		{"foreign tenant", domain.ManualDecision{TripID: "T1", TenantID: "t2", Result: domain.TriPass, Reason: "r"}, dispatcherActor, ports.ErrNotFound},
		{"unknown trip", domain.ManualDecision{TripID: "T9", TenantID: tenant, Result: domain.TriPass, Reason: "r"}, dispatcherActor, ports.ErrNotFound},
		{"not evaluated", ok, dispatcherActor, ports.ErrNotEvaluated},
		{"unknown result", domain.ManualDecision{TripID: "T1", TenantID: tenant, Result: domain.TriUnknown, Reason: "r"}, dispatcherActor, ports.ErrInvalid},
		{"blank reason", domain.ManualDecision{TripID: "T1", TenantID: tenant, Result: domain.TriPass, Reason: " \t "}, dispatcherActor, ports.ErrInvalid},
		{"control char", domain.ManualDecision{TripID: "T1", TenantID: tenant, Result: domain.TriPass, Reason: "a\x00b"}, dispatcherActor, ports.ErrInvalid},
		{"long reason", domain.ManualDecision{TripID: "T1", TenantID: tenant, Result: domain.TriPass, Reason: strings.Repeat("я", maxReasonRunes+1)}, dispatcherActor, ports.ErrInvalid},
		{"no actor", ok, ports.Actor{}, ports.ErrInvalid},
	}
	for _, c := range cases {
		if _, err := h.eng.Decide(ctx, c.d, c.actor); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
	}
	if _, err := h.eng.RevokeDecision(ctx, "t2", "T1", dispatcherActor); !errors.Is(err, ports.ErrNotFound) {
		t.Errorf("revoke foreign: %v", err)
	}
	if _, err := h.eng.RevokeDecision(ctx, tenant, "T1", dispatcherActor); !errors.Is(err, ports.ErrNoDecision) {
		t.Errorf("revoke without revision: %v", err)
	}
	if got := auditActions(t, h.eng); len(got) != 0 {
		t.Errorf("failed operations were audited: %v", got)
	}
}

// TestDecisionConcurrentWithIngest проверяет, что ручное решение и
// одновременный приём точек того же рейса дают непрерывную цепочку ревизий,
// а решение сохраняется в последней ревизии.
func TestDecisionConcurrentWithIngest(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	pts := drive(t1Start, straightFwd, randomDts(3, 64), 30*time.Second)
	msgs := tripMessages(pts, "T1", true)
	h.ingest(msgs[:5], t1Start.Add(time.Minute))
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 5; i < len(msgs); i++ {
			if _, err := h.eng.Ingest(ctx, msgs[i:i+1], t1Start.Add(time.Minute)); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		if _, err := h.eng.Decide(ctx, domain.ManualDecision{TripID: "T1", TenantID: tenant, Result: domain.TriFail, Reason: "проверка"}, dispatcherActor); err != nil {
			t.Error(err)
		}
	}()
	wg.Wait()
	last := h.latest("T1")
	if last.Manual == nil || last.Result != domain.TriFail {
		t.Fatalf("decision lost: %+v", last.Manual)
	}
	for i, r := range h.history("T1") {
		if r.Revision != i+1 {
			t.Fatalf("revision chain broken at %d", i)
		}
	}
}

// TestRecomputeRequests проверяет пересчёт по запросу инженера: рейс без
// данных и без завершения ревизию не получает, рассчитанный рейс без
// изменений - тоже; интервал отбирает рейсы по окнам и проверяет границы;
// оба действия записаны в аудит с исполнителем.
func TestRecomputeRequests(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	if v, changed, err := h.eng.RecomputeTrip(ctx, tenant, "T2", engineerActor); err != nil || changed || v.Revision != 0 {
		t.Fatalf("empty trip: rev %d changed %t err %v", v.Revision, changed, err)
	}
	pts := drive(t1Start, straightFwd, randomDts(8, 64), 30*time.Second)
	h.ingest(tripMessages(pts, "T1", true), t1End)
	rev := h.latest("T1").Revision
	if v, changed, err := h.eng.RecomputeTrip(ctx, tenant, "T1", engineerActor); err != nil || changed || v.Revision != rev {
		t.Fatalf("up-to-date trip: rev %d changed %t err %v", v.Revision, changed, err)
	}
	if _, _, err := h.eng.RecomputeTrip(ctx, "t2", "T1", engineerActor); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("foreign tenant: %v", err)
	}
	res, err := h.eng.RecomputeRange(ctx, tenant, t1Start, t1End, engineerActor)
	if err != nil || !slices.Equal(res.Trips, []string{"T1"}) || len(res.Revised) != 0 {
		t.Fatalf("range: %+v %v", res, err)
	}
	res, err = h.eng.RecomputeRange(ctx, tenant, day, day.Add(24*time.Hour), engineerActor)
	if err != nil || !slices.Equal(res.Trips, []string{"T1", "T2"}) {
		t.Fatalf("whole day: %+v %v", res, err)
	}
	if _, ok, _ := h.eng.Trip(ctx, "T2"); ok {
		t.Fatal("range recompute started a trip without data")
	}
	for _, r := range [][2]time.Time{{t1End, t1Start}, {t1Start, t1Start}, {day, day.Add(32 * 24 * time.Hour)}, {time.Time{}, t1End}} {
		if _, err := h.eng.RecomputeRange(ctx, tenant, r[0], r[1], engineerActor); !errors.Is(err, ports.ErrInvalid) {
			t.Errorf("range %v: err = %v", r, err)
		}
	}
	if other, err := h.eng.RecomputeRange(ctx, "t2", day, day.Add(time.Hour*24), engineerActor); err != nil || len(other.Trips) != 0 {
		t.Fatalf("foreign tenant range: %+v %v", other, err)
	}
	got := auditActions(t, h.eng)
	want := []string{ports.AuditRecomputeTrip, ports.AuditRecomputeTrip, ports.AuditRecomputeRange, ports.AuditRecomputeRange}
	if !slices.Equal(got, want) {
		t.Fatalf("audit = %v", got)
	}
}

// TestInterferenceZone проверяет зону помех: точки в зоне не доказывают
// сход, рейс пересчитывается сразу с поводом изменения зоны, снятие зоны
// возвращает сход; неверные зоны отклоняются; действия записаны в аудит.
func TestInterferenceZone(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	pts := drive(t1Start, detourFwd, randomDts(21, 64), 30*time.Second)
	h.ingest(tripMessages(pts, "T1", true), t1End)
	if v := h.latest("T1"); !hasViolation(v, domain.EventOffRoute) {
		t.Fatalf("no deviation before the zone: %v", v.ReasonCodes)
	}
	z := domain.InterferenceZone{TenantID: tenant, Center: ll(5400, 250), RadiusM: 700, From: t1Start, To: t1End.Add(time.Hour), Reason: "глушение у аэропорта"}
	saved, revised, err := h.eng.AddZone(ctx, z, dispatcherActor)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(saved.ID, "zone-") || saved.CreatedBy != "disp-1" || saved.CreatedAt.IsZero() || !slices.Equal(revised, []string{"T1"}) {
		t.Fatalf("zone %+v revised %v", saved, revised)
	}
	in := h.latest("T1")
	if hasViolation(in, domain.EventOffRoute) || !strings.HasPrefix(in.ChangeReason, "interference zone changed") || saved.Kind != domain.ZoneKindInterference {
		t.Fatalf("inside zone: reasons %v change %q kind %q", in.ReasonCodes, in.ChangeReason, saved.Kind)
	}
	zoneGap := false
	for _, g := range in.Gaps {
		zoneGap = zoneGap || strings.Contains(g.Note, "зоне помех")
	}
	if !zoneGap || in.C.State == domain.TriFail {
		t.Fatalf("zone section is not an interference gap: C %s %v gaps %+v", in.C.State, in.C.Reasons, in.Gaps)
	}
	zones, _ := h.eng.Zones(ctx, tenant)
	if len(zones) != 1 || zones[0].ID != saved.ID {
		t.Fatalf("zones = %+v", zones)
	}
	if _, revised, err := h.eng.RemoveZone(ctx, tenant, saved.ID, dispatcherActor); err != nil || !slices.Equal(revised, []string{"T1"}) {
		t.Fatalf("remove: %v %v", revised, err)
	}
	if v := h.latest("T1"); !hasViolation(v, domain.EventOffRoute) {
		t.Fatal("deviation not restored after removing the zone")
	}
	if _, _, err := h.eng.RemoveZone(ctx, tenant, saved.ID, dispatcherActor); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("second remove: %v", err)
	}
	bad := []domain.InterferenceZone{
		{TenantID: tenant, Center: ll(0, 0), RadiusM: 5, From: t1Start, To: t1End, Reason: "r"},
		{TenantID: tenant, Center: ll(0, 0), RadiusM: 500, From: t1End, To: t1Start, Reason: "r"},
		{TenantID: tenant, Center: ll(0, 0), RadiusM: 500, From: t1Start, To: t1End, Reason: " "},
		{TenantID: tenant, Center: domain.LatLon{}, RadiusM: 500, From: t1Start, To: t1End, Reason: "r"},
		{TenantID: tenant, Center: ll(0, 0), RadiusM: 500, From: t1Start, To: t1Start.Add(40 * 24 * time.Hour), Reason: "r"},
		{TenantID: tenant, Center: ll(0, 0), RadiusM: 500, From: t1Start, To: t1End, Reason: "r", Kind: "spoof"},
	}
	for i, b := range bad {
		if _, _, err := h.eng.AddZone(ctx, b, dispatcherActor); !errors.Is(err, ports.ErrInvalid) {
			t.Errorf("bad zone %d: err = %v", i, err)
		}
	}
	if got := auditActions(t, h.eng); !slices.Equal(got, []string{ports.AuditZoneAdd, ports.AuditZoneRemove}) {
		t.Fatalf("audit = %v", got)
	}
}

// TestBeaconVisits проверяет приём посещений Bluetooth-маяков: новое
// посещение доказывает остановку без спутниковых точек, повтор - Duplicate,
// неразборное сообщение - Rejected, маяк вне плана и посещение вне окон
// рейсов попадают в очередь разбора.
func TestBeaconVisits(t *testing.T) {
	ctx := context.Background()
	h := newHarnessWith(t, func(c *Config) {
		p := c.Plan
		p.Patterns[0].Stops[2].BeaconID = "BCN-F3"
		c.Plan = p
	})
	at := t1Start.Add(300 * time.Second)
	msg := func(beacon string, when time.Time) ports.RawMessage {
		return ports.RawMessage{TenantID: tenant, SourceID: "ble", Format: "beacon-json",
			Payload: []byte(fmt.Sprintf(`{"device_id":%q,"beacon_id":%q,"event_time":%q}`, device, beacon, when.Format(time.RFC3339)))}
	}
	res := h.ingest([]ports.RawMessage{msg("BCN-F3", at)}, at.Add(time.Second))
	if res.Accepted != 1 || !slices.Equal(res.Revised, []string{"T1"}) {
		t.Fatalf("first: %+v", res)
	}
	v := h.latest("T1")
	if s := v.Stops[2]; s.Method != domain.VisitByBeacon || s.ActualTime == nil || !s.ActualTime.Equal(at) {
		t.Fatalf("stop 3 = %+v", s)
	}
	res = h.ingest([]ports.RawMessage{msg("BCN-F3", at), msg("BCN-X", at), msg("BCN-F3", day.Add(3*time.Hour)), {TenantID: tenant, SourceID: "ble", Format: "beacon-json", Payload: []byte(`{"device_id":""}`)}}, at.Add(2*time.Second))
	if res.Duplicates != 1 || res.Accepted != 2 || res.Rejected != 1 {
		t.Fatalf("second: %+v", res)
	}
	items, err := h.eng.Review(ctx, tenant)
	if err != nil || len(items) != 2 || !strings.Contains(items[0].Reason, "beacon is not bound") || !strings.Contains(items[1].Reason, "outside planned trip windows") {
		t.Fatalf("review = %+v %v", items, err)
	}
	if !strings.HasPrefix(items[0].EventID, "bv:") {
		t.Fatalf("review event id = %q", items[0].EventID)
	}
}

// TestDaySummary проверяет сводку руководителя: счётчики по последним
// ревизиям, сходы, ручные решения и маршруты; дата по умолчанию - текущая в
// поясе плана; неизвестная дата - пустая сводка; неверная дата - ErrInvalid;
// другой арендатор - пустая сводка.
func TestDaySummary(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	pts := drive(t1Start, detourFwd, randomDts(2, 64), 30*time.Second)
	h.ingest(tripMessages(pts, "T1", true), t1End)
	sum, err := h.eng.Summary(ctx, tenant, "")
	if err != nil || sum.Date != "2026-03-01" || sum.Trips != 2 || sum.Scheduled != 1 || sum.Provisional != 1 || sum.Deviations < 1 || len(sum.Routes) != 1 || sum.Routes[0].RouteNumber != "1" {
		t.Fatalf("summary = %+v %v", sum, err)
	}
	h.advance(afterAll())
	if _, err := h.eng.Decide(ctx, domain.ManualDecision{TripID: "T1", TenantID: tenant, Result: domain.TriPass, Reason: "объезд согласован"}, dispatcherActor); err != nil {
		t.Fatal(err)
	}
	sum, _ = h.eng.Summary(ctx, tenant, "2026-03-01")
	if sum.Final != 2 || sum.Passed != 1 || sum.Failed != 1 || sum.ManualDecisions != 1 || sum.Routes[0].ManualDecisions != 1 || sum.Scheduled != 0 {
		t.Fatalf("after finish: %+v", sum)
	}
	if empty, _ := h.eng.Summary(ctx, tenant, "2026-03-02"); empty.Trips != 0 {
		t.Fatalf("other date: %+v", empty)
	}
	if _, err := h.eng.Summary(ctx, tenant, "01.03.2026"); !errors.Is(err, ports.ErrInvalid) {
		t.Fatalf("bad date: %v", err)
	}
	if foreign, _ := h.eng.Summary(ctx, "t2", "2026-03-01"); foreign.Trips != 0 {
		t.Fatalf("foreign tenant: %+v", foreign)
	}
}

// TestZoneSuggestionsGroupSpoof проверяет предложение зоны групповой
// подмены: три ТС разных рейсов одновременно в одной точке вдали от трассы
// дают предложение; после создания зоны в этом месте оно не повторяется.
func TestZoneSuggestionsGroupSpoof(t *testing.T) {
	ctx := context.Background()
	h := newHarnessWith(t, func(c *Config) {
		p := c.Plan
		p.Trips = nil
		for i := 1; i <= 3; i++ {
			p.Trips = append(p.Trips, domain.TripInstance{TripID: fmt.Sprintf("G%d", i), PatternID: "F", VehicleID: fmt.Sprintf("BUS%d", i), ServiceDate: "2026-03-01", PlannedStart: t1Start, PlannedEnd: t1End})
		}
		c.Plan = p
	})
	at := t1Start.Add(5 * time.Minute)
	var msgs []ports.RawMessage
	for i := 1; i <= 3; i++ {
		road := ll(3000+float64(i*10), 0)
		msgs = append(msgs, ports.RawMessage{TenantID: tenant, SourceID: source, Format: "point-json", Payload: []byte(fmt.Sprintf(
			`{"vehicle_id":"BUS%d","timestamp":%q,"latitude":%.7f,"longitude":%.7f,"speed_kmh":30,"course":0}`, i, at.Add(-time.Minute).Format(time.RFC3339), road.Lat, road.Lon))})
		for k := 0; k < 3; k++ {
			pos := ll(3000+float64(i*10), 8000+float64(k*5))
			msgs = append(msgs, ports.RawMessage{TenantID: tenant, SourceID: source, Format: "point-json", Payload: []byte(fmt.Sprintf(
				`{"vehicle_id":"BUS%d","timestamp":%q,"latitude":%.7f,"longitude":%.7f,"speed_kmh":30,"course":0}`, i, at.Add(time.Duration(k*10)*time.Second).Format(time.RFC3339), pos.Lat, pos.Lon))})
		}
	}
	h.ingest(msgs, at.Add(time.Minute))
	sugg, err := h.eng.ZoneSuggestions(ctx, tenant)
	if err != nil || len(sugg) != 1 {
		t.Fatalf("suggestions = %+v %v", sugg, err)
	}
	s := sugg[0]
	if len(s.Devices) != 3 || len(s.TripIDs) != 3 || s.Points != 9 || s.Zone.Kind != domain.ZoneKindGroupSpoof || s.Note == "" {
		t.Fatalf("suggestion = %+v", s)
	}
	if other, _ := h.eng.ZoneSuggestions(ctx, "t2"); len(other) != 0 {
		t.Fatalf("foreign tenant: %+v", other)
	}
	z := domain.InterferenceZone{TenantID: tenant, Kind: domain.ZoneKindGroupSpoof, Center: s.Zone.Center, RadiusM: s.Zone.RadiusM + 100, From: s.Zone.From.Add(-time.Minute), To: s.Zone.To.Add(time.Hour), Reason: "подтверждённая подмена"}
	if _, _, err := h.eng.AddZone(ctx, z, dispatcherActor); err != nil {
		t.Fatal(err)
	}
	if again, _ := h.eng.ZoneSuggestions(ctx, tenant); len(again) != 0 {
		t.Fatalf("suggestion repeated inside a zone: %+v", again)
	}
}

// TestActiveZoneLimit проверяет предел действующих зон помех арендатора:
// зона сверх maxActiveZones отклоняется с ErrInvalid, а после снятия одной
// зоны новая снова принимается.
func TestActiveZoneLimit(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	far := t1Start.Add(400 * 24 * time.Hour)
	zone := domain.InterferenceZone{TenantID: tenant, Center: ll(5400, 250), RadiusM: 300, From: far, To: far.Add(time.Hour), Reason: "учения"}
	var first domain.InterferenceZone
	for i := range maxActiveZones {
		z := zone
		z.Reason = fmt.Sprintf("учения %d", i)
		saved, _, err := h.eng.AddZone(ctx, z, dispatcherActor)
		if err != nil {
			t.Fatalf("zone %d: %v", i, err)
		}
		if i == 0 {
			first = saved
		}
	}
	if _, _, err := h.eng.AddZone(ctx, zone, dispatcherActor); !errors.Is(err, ports.ErrInvalid) {
		t.Fatalf("zone over the limit: %v", err)
	}
	if _, _, err := h.eng.RemoveZone(ctx, tenant, first.ID, dispatcherActor); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.eng.AddZone(ctx, zone, dispatcherActor); err != nil {
		t.Fatalf("zone after a removal: %v", err)
	}
}
