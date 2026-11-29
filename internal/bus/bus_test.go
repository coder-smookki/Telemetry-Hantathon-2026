package bus

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"pgregory.net/rapid"

	"transitlab/internal/ports"
)

// TestEncodeTokenRejectsInjection проверяет, что идентификатор не может
// добавить токен или шаблон в тему: точки, звёздочки, знак больше и пробелы
// кодируются, управляющие символы, пустые и слишком длинные значения
// отклоняются.
func TestEncodeTokenRejectsInjection(t *testing.T) {
	cases := map[string]string{
		"ctrl-rzv":   "ctrl-rzv",
		"sim.rnis":   "sim_2Ernis",
		"a.>":        "a_2E_3E",
		"*":          "_2A",
		"x y":        "x_20y",
		"t_1":        "t_5F1",
		"ХМ":         "_D0_A5_D0_9C",
		"src:2026":   "src_3A2026",
		"Bus-01.Raw": "Bus-01_2ERaw",
	}
	for id, want := range cases {
		got, err := EncodeToken(id)
		if err != nil || got != want {
			t.Fatalf("EncodeToken(%q) = %q, %v; want %q", id, got, err, want)
		}
		if back, err := DecodeToken(got); err != nil || back != id {
			t.Fatalf("DecodeToken(%q) = %q, %v; want %q", got, back, err, id)
		}
	}
	for _, bad := range []string{"", strings.Repeat("a", MaxIDLength+1), "a\nb", "a\x00", "\x7f", string([]byte{0xff, 0xfe})} {
		if _, err := EncodeToken(bad); !errors.Is(err, ErrSubject) {
			t.Fatalf("EncodeToken(%q) = %v, want ErrSubject", bad, err)
		}
	}
	for _, bad := range []string{"_41", "_2e", "a.b", "a*", "_2", "_", "_ZZ", "a b"} {
		if _, err := DecodeToken(bad); !errors.Is(err, ErrSubject) {
			t.Fatalf("DecodeToken(%q) = %v, want ErrSubject", bad, err)
		}
	}
}

// TestEncodeTokenProperty проверяет на случайных строках: токен состоит
// только из [A-Za-z0-9_-], декодируется обратно в исходный идентификатор, а
// разные идентификаторы дают разные токены.
func TestEncodeTokenProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		id := rapid.StringMatching(`[ -~А-я]{1,40}`).Draw(t, "id")
		other := rapid.StringMatching(`[ -~А-я]{1,40}`).Draw(t, "other")
		if len(id) > MaxIDLength || len(other) > MaxIDLength {
			t.Skip("longer than MaxIDLength")
		}
		tok, err := EncodeToken(id)
		if err != nil {
			t.Fatalf("EncodeToken(%q): %v", id, err)
		}
		for i := 0; i < len(tok); i++ {
			if c := tok[i]; !plainByte(c) && c != '_' {
				t.Fatalf("token %q has byte %q", tok, c)
			}
		}
		back, err := DecodeToken(tok)
		if err != nil || back != id {
			t.Fatalf("round trip %q -> %q -> %q, %v", id, tok, back, err)
		}
		if tok2, _ := EncodeToken(other); other != id && tok2 == tok {
			t.Fatalf("ids %q and %q share token %q", id, other, tok)
		}
	})
}

// TestSubjects проверяет темы телематики, мёртвых писем и событий и разбор
// темы телематики, включая неизвестную полосу и чужой префикс.
func TestSubjects(t *testing.T) {
	s, err := TelemetrySubject(LaneLate, "t.1", "sim.rnis")
	if err != nil || s != "tel.v1.late.t_2E1.sim_2Ernis" {
		t.Fatalf("TelemetrySubject = %q, %v", s, err)
	}
	lane, tenant, source, err := ParseTelemetrySubject(s)
	if err != nil || lane != LaneLate || tenant != "t.1" || source != "sim.rnis" {
		t.Fatalf("ParseTelemetrySubject = %q %q %q %v", lane, tenant, source, err)
	}
	if d, err := DeadSubject(LaneLive, "t1", "src"); err != nil || d != "dlq.v1.live.t1.src" {
		t.Fatalf("DeadSubject = %q, %v", d, err)
	}
	if _, err := TelemetrySubject("bulk", "t1", "src"); !errors.Is(err, ErrSubject) {
		t.Fatalf("unknown lane: %v", err)
	}
	for _, bad := range []string{"tel.v1.live.t1", "tel.v2.live.t1.src", "tel.v1.bulk.t1.src", "tel.v1.live.t1.s_2e", "evt.v1.t1.trip.revised"} {
		if _, _, _, err := ParseTelemetrySubject(bad); !errors.Is(err, ErrSubject) {
			t.Fatalf("ParseTelemetrySubject(%q) = %v, want ErrSubject", bad, err)
		}
	}
	if f := LaneFilter(LaneLive); f != "tel.v1.live.>" {
		t.Fatalf("LaneFilter = %q", f)
	}
	if e, err := EventSubject("t1", KindTripRevised); err != nil || e != "evt.v1.t1.trip.revised" {
		t.Fatalf("EventSubject = %q, %v", e, err)
	}
	if e, err := EventSubject("", KindTripRevised); err != nil || e != "evt.v1._.trip.revised" {
		t.Fatalf("EventSubject without tenant = %q, %v", e, err)
	}
	if f, err := EventFilter("", KindTripRevised); err != nil || f != "evt.v1.*.trip.revised" {
		t.Fatalf("EventFilter = %q, %v", f, err)
	}
	if _, err := EventSubject("t1", "position.delta"); !errors.Is(err, ErrSubject) {
		t.Fatalf("unknown event kind: %v", err)
	}
}

// TestDecodeDelivery проверяет разбор доставки и отказ при расхождении
// заголовков с темой, недопустимом формате и времени приёма.
func TestDecodeDelivery(t *testing.T) {
	recv := time.Date(2026, 11, 28, 10, 0, 0, 123456789, time.UTC)
	p := NewPublisher(nil, func(ports.RawMessage, time.Time) Lane { return LaneLive })
	raw := ports.RawMessage{TenantID: "t.1", SourceID: "sim", Format: "point-json", Payload: []byte(`{"vehicle_id":"B1"}`)}
	m, err := p.message(raw, recv)
	if err != nil {
		t.Fatal(err)
	}
	d, err := DecodeDelivery(m.Subject, m.Header, m.Data)
	if err != nil {
		t.Fatal(err)
	}
	if d.Lane != LaneLive || !d.ReceivedAt.Equal(recv) || d.Message.TenantID != "t.1" || d.Message.SourceID != "sim" || d.Message.Format != "point-json" || string(d.Message.Payload) != string(raw.Payload) {
		t.Fatalf("DecodeDelivery = %+v", d)
	}
	mutate := func(f func(h nats.Header)) error {
		h := nats.Header{}
		for k, v := range m.Header {
			h[k] = append([]string(nil), v...)
		}
		f(h)
		_, err := DecodeDelivery(m.Subject, h, m.Data)
		return err
	}
	if err := mutate(func(h nats.Header) { h.Set(HeaderTenant, "t2") }); !errors.Is(err, ErrMessage) {
		t.Fatalf("tenant mismatch: %v", err)
	}
	if err := mutate(func(h nats.Header) { h.Set(HeaderFormat, "Point JSON") }); !errors.Is(err, ErrMessage) {
		t.Fatalf("bad format: %v", err)
	}
	if err := mutate(func(h nats.Header) { h.Del(HeaderReceivedAt) }); !errors.Is(err, ErrMessage) {
		t.Fatalf("missing received_at: %v", err)
	}
	if _, err := DecodeDelivery("tel.v1.live.t1", m.Header, m.Data); !errors.Is(err, ErrSubject) {
		t.Fatalf("bad subject: %v", err)
	}
	for _, bad := range []ports.RawMessage{{SourceID: "s", Format: "point-json"}, {TenantID: "t", Format: "point-json"}, {TenantID: "t", SourceID: "s", Format: ""},
		{TenantID: "t", SourceID: "s", Format: "point-json", Channel: "ARCHIVE"}} {
		if _, err := p.message(bad, recv); !errors.Is(err, ErrMessage) {
			t.Fatalf("message(%+v) = %v, want ErrMessage", bad, err)
		}
	}
}

// TestDeliveryKeepsChannelTelemetry05 проверяет сценарий telemetry-05 в
// режиме шины: загрузка истории инженером (канал HISTORY) доходит до
// воркера с тем же каналом, сообщение живого потока не получает заголовка
// канала и разбирается как живой поток, неизвестный канал - мёртвое
// письмо.
func TestDeliveryKeepsChannelTelemetry05(t *testing.T) {
	recv := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	p := NewPublisher(nil, func(ports.RawMessage, time.Time) Lane { return LaneLate })
	raw := ports.RawMessage{TenantID: "t1", SourceID: "sim", Format: "point-json", Payload: []byte(`{"vehicle_id":"B1"}`)}
	for _, ch := range []string{"", ports.ChannelLive, ports.ChannelHistory} {
		in := raw
		in.Channel = ch
		m, err := p.message(in, recv)
		if err != nil {
			t.Fatal(err)
		}
		if _, set := m.Header[HeaderChannel]; set != (ch != "") {
			t.Fatalf("channel %q: header set %v", ch, set)
		}
		d, err := DecodeDelivery(m.Subject, m.Header, m.Data)
		if err != nil || d.Message.Channel != ch {
			t.Fatalf("channel %q: decoded %q, %v", ch, d.Message.Channel, err)
		}
	}
	m, err := p.message(raw, recv)
	if err != nil {
		t.Fatal(err)
	}
	m.Header.Set(HeaderChannel, "ARCHIVE")
	if _, err := DecodeDelivery(m.Subject, m.Header, m.Data); !errors.Is(err, ErrMessage) {
		t.Fatalf("unknown channel: %v, want ErrMessage", err)
	}
}

// TestClassifyAndMessageID проверяет выбор полосы по времени измерения и
// устойчивость идентификатора сообщения.
func TestClassifyAndMessageID(t *testing.T) {
	recv := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	c := ClassifyByEventTime(time.Minute)
	point := func(ts string) ports.RawMessage {
		return ports.RawMessage{TenantID: "t", SourceID: "s", Format: "point-json", Payload: []byte(`{"timestamp":"` + ts + `"}`)}
	}
	if l := c(point("2026-11-28T14:59:30+05:00"), recv); l != LaneLive {
		t.Fatalf("30 s old point -> %s", l)
	}
	if l := c(point("2026-11-28T09:58:59Z"), recv); l != LaneLate {
		t.Fatalf("61 s old point -> %s", l)
	}
	if l := c(point("not a time"), recv); l != LaneLive {
		t.Fatalf("unparsable time -> %s", l)
	}
	if l := c(ports.RawMessage{Format: "ctrl-csv-row"}, recv); l != LaneLate {
		t.Fatalf("csv row -> %s", l)
	}
	a := point("2026-11-28T10:00:00Z")
	b := a
	b.SourceID = "s2"
	if MessageID(a) != MessageID(a) || MessageID(a) == MessageID(b) || len(MessageID(a)) != 64 {
		t.Fatalf("MessageID not stable or not distinct: %s %s", MessageID(a), MessageID(b))
	}
	shifted := ports.RawMessage{TenantID: "t\x00s", SourceID: "", Format: a.Format, Payload: a.Payload}
	if MessageID(shifted) == MessageID(a) {
		t.Fatal("MessageID does not separate fields")
	}
}

// TestTopology проверяет настройки потоков и потребителей по умолчанию:
// очередь работ с DiscardNew для сырья (обработанные сообщения удаляются),
// явное подтверждение, неограниченное число доставок и фильтр полосы.
func TestTopology(t *testing.T) {
	topo := DefaultTopology()
	cfgs := topo.StreamConfigs()
	if len(cfgs) != 3 || cfgs[0].Name != "TRANSIT_RAW" || cfgs[0].Retention != jetstream.WorkQueuePolicy || cfgs[0].Discard != jetstream.DiscardNew || cfgs[0].Storage != jetstream.FileStorage || cfgs[0].Subjects[0] != "tel.v1.>" {
		t.Fatalf("raw stream config = %+v", cfgs[0])
	}
	if cfgs[2].Discard != jetstream.DiscardOld || cfgs[2].Subjects[0] != "evt.v1.>" {
		t.Fatalf("event stream config = %+v", cfgs[2])
	}
	cc := topo.ConsumerConfig(LaneLate)
	if cc.Durable != "transit-ingest-late" || cc.AckPolicy != jetstream.AckExplicitPolicy || cc.MaxDeliver != -1 || cc.FilterSubject != "tel.v1.late.>" || cc.AckWait != 30*time.Second {
		t.Fatalf("consumer config = %+v", cc)
	}
}

// TestFeedAdmit проверяет устранение повторов ленты: повтор и более старая
// ревизия рейса не проходят, рейсы разных арендаторов независимы.
func TestFeedAdmit(t *testing.T) {
	f := &Feed{latest: map[string]int64{}}
	steps := []struct {
		n    ports.Notification
		want bool
	}{
		{ports.Notification{TenantID: "t1", TripID: "A", Version: 1}, true},
		{ports.Notification{TenantID: "t1", TripID: "A", Version: 1}, false},
		{ports.Notification{TenantID: "t1", TripID: "A", Version: 3}, true},
		{ports.Notification{TenantID: "t1", TripID: "A", Version: 2}, false},
		{ports.Notification{TenantID: "t2", TripID: "A", Version: 1}, true},
		{ports.Notification{TenantID: "t1", TripID: "B", Version: 1}, true},
	}
	for i, s := range steps {
		if got := f.admit(s.n); got != s.want {
			t.Fatalf("step %d admit(%+v) = %v, want %v", i, s.n, got, s.want)
		}
	}
	if id := EventID(ports.Notification{Kind: KindTripRevised, TenantID: "t1", TripID: "R/1", Version: 4}); id != "trip.revised:t1:R/1:4" {
		t.Fatalf("EventID = %q", id)
	}
	if EventID(ports.Notification{Kind: KindTripRevised, TenantID: "t1", TripID: "T1", Version: 1}) == EventID(ports.Notification{Kind: KindTripRevised, TenantID: "t2", TripID: "T1", Version: 1}) {
		t.Fatal("same trip and revision of two tenants must not share a broker message id")
	}
}

// TestFeedNumbersNotificationsAndSignalsDrops проверяет нумерацию ленты:
// принятые уведомления получают номера 1, 2, 3; уведомление, отброшенное
// из-за заполненного канала, занимает номер, и получатель видит пропуск
// (1, затем 3); повтор номера не получает.
func TestFeedNumbersNotificationsAndSignalsDrops(t *testing.T) {
	f := &Feed{latest: map[string]int64{}}
	ch := make(chan ports.Notification, 1)
	f.offer(ch, ports.Notification{TenantID: "t1", TripID: "A", Version: 1})
	f.offer(ch, ports.Notification{TenantID: "t1", TripID: "B", Version: 1})
	f.offer(ch, ports.Notification{TenantID: "t1", TripID: "A", Version: 1})
	first := <-ch
	f.offer(ch, ports.Notification{TenantID: "t1", TripID: "C", Version: 1})
	third := <-ch
	if first.Seq != 1 || third.Seq != 3 || third.TripID != "C" {
		t.Fatalf("seq %d then %d (%s), want 1 then 3", first.Seq, third.Seq, third.TripID)
	}
	if f.Dropped() != 1 || f.Duplicates() != 1 {
		t.Fatalf("dropped %d duplicates %d, want 1 and 1", f.Dropped(), f.Duplicates())
	}
}

// TestPublishNotificationsEachClassifiesPoison проверяет классификацию
// ошибок ретрансляции outbox (stream-20): payload без разбора, без рейса и
// с видом, для которого нет темы, отклоняются навсегда (ErrRejected) без
// обращения к брокеру; превышение предела сообщения - тоже навсегда, а
// истёкший срок ожидания подтверждения - временная ошибка.
func TestPublishNotificationsEachClassifiesPoison(t *testing.T) {
	payloads := [][]byte{
		[]byte("{not json"),
		[]byte(`{"kind":"trip.revised","tenant_id":"t1","version":1}`),
		[]byte(`{"kind":"trip.unknown","tenant_id":"t1","trip_id":"x","version":1}`),
	}
	errs := PublishNotificationsEach(context.Background(), nil, payloads)
	if len(errs) != len(payloads) {
		t.Fatalf("got %d results for %d payloads", len(errs), len(payloads))
	}
	for i, err := range errs {
		if !errors.Is(err, ErrRejected) {
			t.Errorf("payload %d: %v, want ErrRejected", i, err)
		}
	}
	if !errors.Is(errs[0], ErrMessage) || !errors.Is(errs[1], ErrMessage) || !errors.Is(errs[2], ErrSubject) {
		t.Errorf("causes not kept: %v", errs)
	}
	if err := publishError(nats.ErrMaxPayload); !errors.Is(err, ErrRejected) || !errors.Is(err, nats.ErrMaxPayload) {
		t.Errorf("max payload = %v, want ErrRejected", err)
	}
	if err := publishError(context.DeadlineExceeded); errors.Is(err, ErrRejected) || !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("ack timeout = %v, want a temporary error", err)
	}
	if err := PublishNotifications(context.Background(), nil, payloads[:1]); !errors.Is(err, ErrRejected) {
		t.Errorf("PublishNotifications = %v, want the first error", err)
	}
}

// TestDefaultTopologyRetention проверяет настройки хранения по умолчанию
// (stream-20, решение заказчика 7): необработанное сырьё не удаляется по
// возрасту, мёртвые письма хранятся не меньше года.
func TestDefaultTopologyRetention(t *testing.T) {
	topo := DefaultTopology()
	if topo.RawMaxAge != 0 || topo.RawMaxBytes <= 0 {
		t.Fatalf("raw stream max age %v, max bytes %d; want no age limit and a byte limit", topo.RawMaxAge, topo.RawMaxBytes)
	}
	if topo.DeadMaxAge < 365*24*time.Hour {
		t.Fatalf("dead letters kept %v, want at least a year", topo.DeadMaxAge)
	}
	for _, cfg := range topo.StreamConfigs() {
		if cfg.Name == topo.RawStream && (cfg.MaxAge != 0 || cfg.Discard != jetstream.DiscardNew) {
			t.Fatalf("raw stream config %+v", cfg)
		}
	}
}
