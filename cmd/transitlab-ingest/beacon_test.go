package main

import (
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"transitlab/internal/bus"
	"transitlab/internal/domain"
	"transitlab/internal/engine"
)

// fakeMsg - сообщение JetStream для разбора без брокера: тема, заголовки,
// данные и метаданные; остальные методы интерфейса не вызываются.
type fakeMsg struct {
	jetstream.Msg
	subject string
	header  nats.Header
	data    []byte
}

func (m fakeMsg) Subject() string      { return m.subject }
func (m fakeMsg) Headers() nats.Header { return m.header }
func (m fakeMsg) Data() []byte         { return m.data }
func (m fakeMsg) Metadata() (*jetstream.MsgMetadata, error) {
	return &jetstream.MsgMetadata{Sequence: jetstream.SequencePair{Stream: 7}, NumDelivered: 1}, nil
}

// beaconMsg строит доставку beacon-json источника ble арендатора t1.
func beaconMsg(payload string) fakeMsg {
	h := nats.Header{}
	h.Set(bus.HeaderTenant, "t1")
	h.Set(bus.HeaderSource, "ble")
	h.Set(bus.HeaderFormat, "beacon-json")
	h.Set(bus.HeaderReceivedAt, time.Date(2026, 11, 28, 10, 0, 5, 0, time.UTC).Format(time.RFC3339Nano))
	return fakeMsg{subject: "tel.v1.live.t1.ble", header: h, data: []byte(payload)}
}

// TestWorkerDecodesBeaconVisits проверяет, что посещение маяка, принятое
// API в режиме брокера, рабочий процесс разбирает как посещение (а не как
// мёртвое письмо «unknown format»), а неразбираемое посещение и источник
// другого арендатора уходят в мёртвые письма с причиной разбора.
func TestWorkerDecodesBeaconVisits(t *testing.T) {
	w := &worker{tenant: "t1", pol: domain.DefaultPolicy("p", 100), sources: map[string]engine.SourceConfig{"ble": {TenantID: "t1"}}}
	it, reason := w.decode(beaconMsg(`{"device_id":"BUS-1","beacon_id":"b-07","event_time":"2026-11-28T10:00:00Z"}`))
	if reason != "" || !it.beacon || it.visit.Visit.DeviceID != "BUS-1" || it.visit.Visit.BeaconID != "b-07" || it.visit.Visit.TenantID != "t1" {
		t.Fatalf("valid beacon visit: reason %q item %+v", reason, it.visit)
	}
	if _, reason := w.decode(beaconMsg(`{"device_id":"BUS-1","beacon_id":"b-07"}`)); !strings.HasPrefix(reason, "parse:") {
		t.Fatalf("visit without time: reason %q", reason)
	}
	w.sources["ble"] = engine.SourceConfig{TenantID: "t2"}
	if _, reason := w.decode(beaconMsg(`{"device_id":"BUS-1","beacon_id":"b-07","event_time":"2026-11-28T10:00:00Z"}`)); !strings.Contains(reason, "another tenant") {
		t.Fatalf("source of another tenant: reason %q", reason)
	}
}
