package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// TestSubstitutionBeforeAndAfterTrip проверяет решение заказчика 4
// (сценарии telemetry-17, stops-04): рейс T1 по плану ведёт BUS1, а
// фактически едет BUS2. Назначение BUS2 до окончания рейса пересчитывает
// рейс автоматически с новым ТС (ТС и запись наряда в вердикте, исполнитель
// - диспетчер). Рейс T2 выполнил BUS3, а назначение записано после
// окончания рейса: ревизии нет, рейс получает ожидающие данные
// ASSIGNMENT_AFTER_TRIP с оповещением, автоматический пересчёт подмену не
// применяет, пересчёт диспетчером применяет её, и дальнейший
// автоматический пересчёт её не отменяет.
func TestSubstitutionBeforeAndAfterTrip(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	p1 := drive(t1Start, straightFwd, randomDts(81, 64), 30*time.Second)
	m1 := asVehicle(tripMessages(p1, "T1", true), "BUS2")
	during, _ := splitAt(p1, t1Start.Add(8*time.Minute))
	for i := range during {
		h.ingest(m1[i:i+1], during[i].t.Add(time.Second))
	}
	if _, ok, _ := h.eng.Trip(ctx, "T1"); ok {
		t.Fatal("points of an unassigned vehicle created a revision of T1")
	}
	ch, err := h.eng.Assign(ctx, domain.VehicleAssignment{TripID: "T1", VehicleID: "BUS2", Reason: "BUS1 сломался на линии, замена"}, dispatcherActor)
	if err != nil || !slices.Equal(ch.Revised, []string{"T1"}) || len(ch.Pending) != 0 || ch.Assignment.ID == "" || ch.Assignment.Source != domain.AssignmentDispatcher {
		t.Fatalf("assignment during the trip: %+v %v", ch, err)
	}
	v := h.latest("T1")
	if v.VehicleID != "BUS2" || v.AssignmentID != ch.Assignment.ID || v.Actor != dispatcherActor.ID || !strings.Contains(v.ChangeReason, changeAssignment) {
		t.Fatalf("revision after the assignment: vehicle %q assignment %q actor %q reason %q", v.VehicleID, v.AssignmentID, v.Actor, v.ChangeReason)
	}
	for i := len(during); i < len(m1); i++ {
		h.ingest(m1[i:i+1], p1[i].t.Add(time.Second))
	}
	p2 := drive(t2Start, straightRev, randomDts(82, 64), 30*time.Second)
	m2 := asVehicle(tripMessages(p2, "T2", true), "BUS3")
	for i := range m2 {
		h.ingest(m2[i:i+1], p2[i].t.Add(time.Second))
	}
	h.advance(afterAll())
	if v := h.latest("T1"); v.Result != domain.TriPass || v.VehicleID != "BUS2" {
		t.Fatalf("T1 final %s vehicle %q", v.Result, v.VehicleID)
	}
	before := h.latest("T2")
	if before.Result != domain.TriFail {
		t.Fatalf("fixture: T2 without its vehicle %s", before.Result)
	}
	h.clock.Set(afterAll().Add(10 * time.Minute))
	ch, err = h.eng.Assign(ctx, domain.VehicleAssignment{TripID: "T2", VehicleID: "BUS3", Reason: "подмена выяснилась после рейса"}, dispatcherActor)
	if err != nil || len(ch.Revised) != 0 || !slices.Equal(ch.Pending, []string{"T2"}) {
		t.Fatalf("assignment after the trip: %+v %v", ch, err)
	}
	if v := h.latest("T2"); v.Revision != before.Revision {
		t.Fatal("substitution after the trip was applied automatically")
	}
	if s := h.summaryOf("T2"); s.Pending.Reason != domain.ReasonAssignmentAfterTrip {
		t.Fatalf("pending %+v", s.Pending)
	}
	if a := alertsOf(t, h.eng, domain.ReasonAssignmentAfterTrip, "T2"); len(a) != 1 {
		t.Fatalf("assignment alert %+v", a)
	}
	if ids, err := h.eng.Recompute(ctx, "T2"); err != nil || len(ids) != 0 {
		t.Fatalf("automatic recompute applied the late substitution: %v %v", ids, err)
	}
	out, err := h.eng.RecomputeTripAs(ctx, ports.TripRecomputeRequest{TenantID: tenant, TripID: "T2"}, dispatcherActor)
	if err != nil || !out.Revised || out.Verdict.Result != domain.TriPass || out.Verdict.VehicleID != "BUS3" || out.Verdict.AssignmentID != ch.Assignment.ID {
		t.Fatalf("dispatcher recompute with the late substitution: %+v %v", out, err)
	}
	if ids, err := h.eng.Recompute(ctx, "T2"); err != nil || len(ids) != 0 {
		t.Fatalf("automatic recompute reverted the applied substitution: %v %v", ids, err)
	}
	if s := h.summaryOf("T2"); s.Pending.Count != 0 || s.VehicleID != "BUS3" {
		t.Fatalf("T2 summary %+v", s)
	}
	recs, _ := h.eng.Audit(ctx, tenant, ports.AuditQuery{Action: ports.AuditAssignmentSet})
	if len(recs) != 2 || recs[0].TripID != "T1" || recs[1].TripID != "T2" {
		t.Fatalf("assignment audit %+v", recs)
	}
	list, err := h.eng.Assignments(ctx, tenant, "2026-03-01")
	if err != nil || len(list.Items) != 2 {
		t.Fatalf("assignments of the day %+v %v", list, err)
	}
}

// TestAssignmentErrors проверяет отказы назначения ТС: без причины -
// ErrReasonRequired, без ТС или с рейсом и выходом сразу - ErrInvalid,
// неизвестный рейс или чужая дата - ErrNotFound.
func TestAssignmentErrors(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	cases := []struct {
		name string
		a    domain.VehicleAssignment
		want error
	}{
		{"no reason", domain.VehicleAssignment{TripID: "T1", VehicleID: "BUS2"}, ports.ErrReasonRequired},
		{"no vehicle", domain.VehicleAssignment{TripID: "T1", Reason: "r"}, ports.ErrInvalid},
		{"trip and block", domain.VehicleAssignment{TripID: "T1", BlockID: "B1", VehicleID: "BUS2", Reason: "r"}, ports.ErrInvalid},
		{"unknown trip", domain.VehicleAssignment{TripID: "T9", VehicleID: "BUS2", Reason: "r"}, ports.ErrNotFound},
		{"other date", domain.VehicleAssignment{TripID: "T1", ServiceDate: "2026-03-02", VehicleID: "BUS2", Reason: "r"}, ports.ErrNotFound},
		{"unknown block", domain.VehicleAssignment{BlockID: "B9", VehicleID: "BUS2", Reason: "r"}, ports.ErrNotFound},
	}
	for _, c := range cases {
		if _, err := h.eng.Assign(ctx, c.a, dispatcherActor); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
	}
	if _, err := h.eng.Bind(ctx, domain.DeviceBinding{DeviceID: "D1", VehicleID: "BUS1", ValidFrom: t1Start}, engineerActor); !errors.Is(err, ports.ErrReasonRequired) {
		t.Errorf("binding without a reason: %v", err)
	}
	if got, err := h.eng.AssignmentSuggestions(ctx, tenant, "2026-03-01"); err != nil || len(got) != 0 {
		t.Errorf("suggestions %v %v", got, err)
	}
}

// TestBindingMovesTrackerTelemetry17 проверяет привязку устройства
// (сценарий telemetry-17): трекер D7 перенесён на BUS1; до привязки его
// точки уходят в разбор, после привязки инженером рейс BUS1 пересчитан по
// точкам D7, а запись аудита binding.set называет устройство и ТС.
func TestBindingMovesTrackerTelemetry17(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	pts := drive(t1Start, straightFwd, randomDts(83, 64), 30*time.Second)
	msgs := asVehicle(tripMessages(pts, "T1", true), "D7")
	h.ingest(msgs, t1End.Add(time.Minute))
	if _, ok, _ := h.eng.Trip(ctx, "T1"); ok {
		t.Fatal("points of an unbound device created a revision")
	}
	ch, err := h.eng.Bind(ctx, domain.DeviceBinding{DeviceID: "D7", VehicleID: device, ValidFrom: day, Reason: "трекер перенесён на BUS1"}, engineerActor)
	if err != nil || !slices.Equal(ch.Revised, []string{"T1"}) || ch.Binding.Role != domain.DevicePrimary {
		t.Fatalf("binding: %+v %v", ch, err)
	}
	h.advance(afterAll())
	if v := h.latest("T1"); v.Result != domain.TriPass || v.VehicleID != device {
		t.Fatalf("T1 after the binding %s vehicle %q", v.Result, v.VehicleID)
	}
	recs, _ := h.eng.Audit(ctx, tenant, ports.AuditQuery{Action: ports.AuditBindingSet})
	if len(recs) != 1 || !strings.Contains(recs[0].Detail, "device=D7") || recs[0].Actor != engineerActor.ID {
		t.Fatalf("binding audit %+v", recs)
	}
}

// TestBlockSubstitutionEffectiveFrom проверяет подмену на выходе во время
// смены (решение заказчика 4): назначение выхода с EffectiveFrom между
// рейсами затрагивает только рейсы, которые кончаются не раньше
// EffectiveFrom; закончившийся до подмены рейс остаётся за прежним ТС без
// ожидающих данных.
func TestBlockSubstitutionEffectiveFrom(t *testing.T) {
	ctx := context.Background()
	h := newHarnessWith(t, func(c *Config) {
		for i := range c.Plan.Trips {
			c.Plan.Trips[i].BlockID = "B1"
		}
	})
	p1 := drive(t1Start, straightFwd, randomDts(84, 64), 30*time.Second)
	h.ingest(tripMessages(p1, "T1", true), t1End.Add(time.Minute))
	h.advance(t1End.Add(16 * time.Minute))
	h.clock.Set(t2Start.Add(-5 * time.Minute))
	ch, err := h.eng.Assign(ctx, domain.VehicleAssignment{BlockID: "B1", VehicleID: "BUS2", EffectiveFrom: t2Start.Add(-10 * time.Minute), Reason: "замена на выходе после первого рейса"}, dispatcherActor)
	if err != nil || len(ch.Pending) != 0 {
		t.Fatalf("block substitution: %+v %v", ch, err)
	}
	if v := h.latest("T1"); v.VehicleID != device || v.AssignmentID != "" {
		t.Fatalf("T1 finished before the substitution changed: vehicle %q assignment %q", v.VehicleID, v.AssignmentID)
	}
	p2 := drive(t2Start, straightRev, randomDts(85, 64), 30*time.Second)
	h.ingest(asVehicle(tripMessages(p2, "T2", true), "BUS2"), t2End.Add(time.Minute))
	h.advance(afterAll())
	if v := h.latest("T2"); v.VehicleID != "BUS2" || v.Result != domain.TriPass || v.AssignmentID != ch.Assignment.ID {
		t.Fatalf("T2 after the substitution: vehicle %q %s assignment %q", v.VehicleID, v.Result, v.AssignmentID)
	}
}
