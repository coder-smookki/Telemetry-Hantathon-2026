package api

import (
	"testing"
	"time"

	"github.com/coder/websocket"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// dialSnapshot подключается к потоку ключом key и читает начальный снимок.
func dialSnapshot(t *testing.T, env *wsEnv, key, cursor string) (*websocket.Conn, SnapshotMessage) {
	t.Helper()
	c, _, err := env.dial(t, key, cursor)
	if err != nil {
		t.Fatal(err)
	}
	var snap SnapshotMessage
	expect(t, c, MessageSnapshot, &snap)
	return c, snap
}

// pendingSummary возвращает сводку рейса T1 арендатора t1 с count
// ожидающими точками после окна автоматического пересчёта.
func pendingSummary(count int) ports.TripSummary {
	at := testNow.Add(-time.Hour)
	return ports.TripSummary{TripID: "T1", TenantID: "t1", PatternID: "P1", PlannedStart: testNow, Lifecycle: domain.LifecycleFinished, Status: domain.StatusFinal, Result: domain.TriFail, Revision: 1,
		Pending: domain.PendingData{Count: count, Since: at, NewestEventTime: at, Reason: domain.ReasonLateDataPending}}
}

// TestWSPendingAndAlerts проверяет сообщения потока волны 5: trip.pending
// (решение заказчика 2: данные после конца наряда ждут человека) получают
// все роли чтения; оповещение получает только роль адресата (диспетчер -
// оповещения диспетчера, инженер - инженера, руководитель - никакие);
// trip.revised несёт значимость пересмотра, корзину и признак повторного
// решения (stream-01, product-08, решение заказчика 3).
func TestWSPendingAndAlerts(t *testing.T) {
	eng := newFakeEngine()
	seedStream(eng)
	env := newWSEnv(t, eng, nil)
	disp, _ := dialSnapshot(t, env, keyDispatcher, "")
	engr, _ := dialSnapshot(t, env, keyEngineer, "")
	mgr, _ := dialSnapshot(t, env, keyManager, "")

	eng.notify(t, ports.Notification{Kind: ports.NotifyTripPending, TenantID: "t1", TripID: "T1", Seq: 1, Payload: pendingSummary(3)})
	for name, c := range map[string]*websocket.Conn{"dispatcher": disp, "engineer": engr, "manager": mgr} {
		var pm PendingMessage
		expect(t, c, KindTripPending, &pm)
		if pm.TripID != "T1" || pm.Trip.Pending.Count != 3 || pm.Trip.Pending.Reason != domain.ReasonLateDataPending || pm.Seq != 1 || pm.Trip.ReasonCodes == nil {
			t.Fatalf("%s pending = %+v", name, pm)
		}
	}
	forDisp := alertAt("trip-not-started/T1", ports.AlertTripNotStarted, ports.AudienceDispatcher, 5)
	forEng := alertAt("clock/D1", string(domain.FlagClockSkew), ports.AudienceEngineer, 6)
	foreign := forDisp
	foreign.TenantID = "t2"
	eng.notify(t, ports.Notification{Kind: ports.NotifyAlert, TenantID: "t1", Seq: 2, Payload: forDisp})
	eng.notify(t, ports.Notification{Kind: ports.NotifyAlert, TenantID: "t1", Seq: 3, Payload: &forEng})
	eng.notify(t, ports.Notification{Kind: ports.NotifyAlert, Seq: 4, Payload: foreign})
	v := domain.Verdict{TripID: "T1", TenantID: "t1", PatternID: "P1", Revision: 2, Lifecycle: domain.LifecycleFinished, Status: domain.StatusFinal, Result: domain.TriPass,
		Manual: &domain.ManualDecision{Result: domain.TriPass}, NeedsDecision: domain.NeedsDecision{Since: testNow}}
	eng.notify(t, ports.Notification{Kind: KindTripRevised, TenantID: "t1", TripID: "T1", Version: 2, Seq: 5, Payload: v, Significance: ports.SignificanceMajor})

	var am AlertMessage
	expect(t, disp, KindAlert, &am)
	if am.Alert.ID != forDisp.ID || am.Seq != 2 {
		t.Fatalf("dispatcher alert = %+v", am)
	}
	expect(t, engr, KindAlert, &am)
	if am.Alert.ID != forEng.ID || am.Seq != 3 {
		t.Fatalf("engineer alert = %+v", am)
	}
	for name, c := range map[string]*websocket.Conn{"dispatcher": disp, "engineer": engr, "manager": mgr} {
		var tm TripMessage
		expect(t, c, KindTripRevised, &tm)
		if tm.Trip.Significance != ports.SignificanceMajor || !tm.Trip.NeedsDecision || tm.Trip.Bucket != ports.BucketCreditedManual || tm.Seq != 5 {
			t.Fatalf("%s trip delta = %+v", name, tm.Trip)
		}
	}
}

// TestWSResumePendingAndAlerts проверяет продолжение по курсору: после
// переподключения соединение получает текущую сводку рейса с ожидающими
// данными и текущее состояние оповещения своей роли, изменённых после
// курсора, затем resumed; оповещение чужого адресата не досылается.
func TestWSResumePendingAndAlerts(t *testing.T) {
	eng := newFakeEngine()
	seedStream(eng)
	env := newWSEnv(t, eng, nil)
	c, snap := dialSnapshot(t, env, keyDispatcher, "")
	c.CloseNow()
	acked := alertAt("trip-not-started/T1", ports.AlertTripNotStarted, ports.AudienceDispatcher, 5)
	other := alertAt("clock/D1", string(domain.FlagClockSkew), ports.AudienceEngineer, 6)
	eng.notify(t, ports.Notification{Kind: ports.NotifyTripPending, TenantID: "t1", TripID: "T1", Seq: 1, Payload: pendingSummary(2)})
	eng.notify(t, ports.Notification{Kind: ports.NotifyAlert, TenantID: "t1", Seq: 2, Payload: acked})
	eng.notify(t, ports.Notification{Kind: ports.NotifyAlert, TenantID: "t1", Seq: 3, Payload: other})
	env.waitSeq(t, 3)
	acked.State, acked.AckedBy = ports.AlertAcked, "disp-2"
	eng.mu.Lock()
	eng.trips[0] = pendingSummary(4)
	eng.state5().alerts = []ports.Alert{acked, other}
	eng.mu.Unlock()

	c2, _, err := env.dial(t, keyDispatcher, snap.Cursor)
	if err != nil {
		t.Fatal(err)
	}
	var pm PendingMessage
	expect(t, c2, KindTripPending, &pm)
	if pm.Trip.Pending.Count != 4 || pm.Cursor != snap.Cursor || pm.Seq != 0 {
		t.Fatalf("resumed pending = %+v", pm)
	}
	var am AlertMessage
	expect(t, c2, KindAlert, &am)
	if am.Alert.ID != acked.ID || am.Alert.State != ports.AlertAcked {
		t.Fatalf("resumed alert = %+v", am)
	}
	var done ResumedMessage
	expect(t, c2, MessageResumed, &done)
}

// TestWSReconcilePending проверяет сверку потока: изменение ожидающих
// данных рейса без новой ревизии досылается сообщением trip.pending с
// курсором последнего уведомления; без изменения повторно не отправляется.
func TestWSReconcilePending(t *testing.T) {
	eng := newFakeEngine()
	seedStream(eng)
	env := newWSEnv(t, eng, func(o *Options) { o.WSReconcileInterval = 20 * time.Millisecond })
	c, snap := dialSnapshot(t, env, keyDispatcher, "")
	eng.mu.Lock()
	eng.trips[0].Pending = domain.PendingData{Count: 1, Since: testNow, NewestEventTime: testNow, Reason: domain.ReasonLateDataAfterHorizon}
	eng.mu.Unlock()
	var pm PendingMessage
	expect(t, c, KindTripPending, &pm)
	if pm.Trip.Pending.Reason != domain.ReasonLateDataAfterHorizon || pm.Cursor != snap.Cursor {
		t.Fatalf("reconciled pending = %+v", pm)
	}
	eng.setPosition(pos("D2", 2))
	var p PositionMessage
	expect(t, c, KindPositionDelta, &p)
	if p.DeviceID != "D2" {
		t.Fatalf("the unchanged pending state must not be sent again, got %+v", p)
	}
}
