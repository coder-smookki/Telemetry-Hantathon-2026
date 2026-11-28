//go:build integration

package bus

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

var natsURL string

// TestMain запускает интеграционные тесты потоков: они работают с потоками
// топологии по умолчанию на сервере NATS_URL и пересоздают их, поэтому
// пакеты, использующие тот же сервер (cmd/transitlab-api,
// cmd/transitlab-ingest), запускаются с -p 1.
func TestMain(m *testing.M) {
	natsURL = os.Getenv("NATS_URL")
	if natsURL == "" {
		fmt.Fprintln(os.Stderr, "integration tests need NATS_URL")
		os.Exit(1)
	}
	os.Exit(m.Run())
}

func connectIT(t *testing.T) jetstream.JetStream {
	t.Helper()
	auth, err := AuthOptions(natsURL, os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	nc, err := nats.Connect(natsURL, auth...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nc.Close)
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}
	return js
}

// resetStreams удаляет потоки топологии t.
func resetStreams(t *testing.T, js jetstream.JetStream, topo Topology) {
	t.Helper()
	for _, s := range []string{topo.RawStream, topo.DeadStream, topo.EventStream} {
		if err := js.DeleteStream(context.Background(), s); err != nil && !errors.Is(err, jetstream.ErrStreamNotFound) {
			t.Fatalf("delete stream %s: %v", s, err)
		}
	}
}

func rawInfo(t *testing.T, js jetstream.JetStream, topo Topology) *jetstream.StreamInfo {
	t.Helper()
	s, err := js.Stream(context.Background(), topo.RawStream)
	if err != nil {
		t.Fatal(err)
	}
	info, err := s.Info(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func publishRaw(t *testing.T, js jetstream.JetStream, n int) {
	t.Helper()
	subject, err := TelemetrySubject(LaneLate, "t1", "sim")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		if _, err := js.Publish(context.Background(), subject, []byte(fmt.Sprintf(`{"n":%d}`, i))); err != nil {
			t.Fatalf("publish %d: %v", i, err)
		}
	}
}

// TestRawStreamRemovesProcessedMessages проверяет, что поток сырья хранит
// только необработанные сообщения: после подтверждения или завершения
// (Term) всех сообщений поток пуст, и новая публикация принимается даже
// при маленьком пределе MaxBytes.
func TestRawStreamRemovesProcessedMessages(t *testing.T) {
	js := connectIT(t)
	topo := DefaultTopology()
	topo.RawMaxBytes = 64 << 10
	resetStreams(t, js, topo)
	if err := Setup(context.Background(), js, topo); err != nil {
		t.Fatal(err)
	}
	cons, err := Consumer(context.Background(), js, topo, LaneLate)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Consumer(context.Background(), js, topo, LaneLive); err != nil {
		t.Fatalf("live and late consumers must coexist on a work-queue stream: %v", err)
	}
	for round := 0; round < 3; round++ {
		publishRaw(t, js, 200)
		got := 0
		for got < 200 {
			batch, err := cons.Fetch(100, jetstream.FetchMaxWait(2*time.Second))
			if err != nil {
				t.Fatal(err)
			}
			for m := range batch.Messages() {
				if got%10 == 0 {
					err = m.Term()
				} else {
					err = m.DoubleAck(context.Background())
				}
				if err != nil {
					t.Fatal(err)
				}
				got++
			}
		}
		deadline := time.Now().Add(5 * time.Second)
		for rawInfo(t, js, topo).State.Msgs != 0 && time.Now().Before(deadline) {
			time.Sleep(50 * time.Millisecond)
		}
		if info := rawInfo(t, js, topo); info.State.Msgs != 0 {
			t.Fatalf("round %d: %d processed messages stay in the raw stream", round, info.State.Msgs)
		}
	}
	if info := rawInfo(t, js, topo); info.Config.Retention != jetstream.WorkQueuePolicy || info.Config.Discard != jetstream.DiscardNew {
		t.Fatalf("raw stream config %+v", info.Config)
	}
}

// TestEnsureKeepsWorkerLimits проверяет, что Ensure (вызывается API) не
// откатывает пределы потока сырья, заданные рабочим процессом через Setup.
func TestEnsureKeepsWorkerLimits(t *testing.T) {
	js := connectIT(t)
	topo := DefaultTopology()
	resetStreams(t, js, topo)
	worker := topo
	worker.RawMaxBytes, worker.RawMaxAge = 64<<20, 720*time.Hour
	if err := Setup(context.Background(), js, worker); err != nil {
		t.Fatal(err)
	}
	if err := Ensure(context.Background(), js, topo); err != nil {
		t.Fatal(err)
	}
	if info := rawInfo(t, js, topo); info.Config.MaxBytes != 64<<20 || info.Config.MaxAge != 720*time.Hour {
		t.Fatalf("Ensure changed worker limits: max bytes %d, max age %v", info.Config.MaxBytes, info.Config.MaxAge)
	}
	resetStreams(t, js, topo)
	if err := Ensure(context.Background(), js, topo); err != nil {
		t.Fatal(err)
	}
	if info := rawInfo(t, js, topo); info.Config.MaxBytes != topo.RawMaxBytes || info.Config.Retention != jetstream.WorkQueuePolicy {
		t.Fatalf("Ensure must create a missing stream from the topology: %+v", info.Config)
	}
	used, limit, fill, err := RawFill(context.Background(), js, topo)
	if err != nil || used != 0 || limit != topo.RawMaxBytes || fill != 0 {
		t.Fatalf("RawFill = %d %d %v %v", used, limit, fill, err)
	}
}

// TestSetupMigratesLimitsRawStream проверяет переход потока сырья прежних
// версий (LimitsPolicy) на WorkQueuePolicy: при необработанном сообщении
// Setup отказывает с ErrRetention и ничего не удаляет; после обработки всех
// сообщений поток пересоздаётся с новым режимом.
func TestSetupMigratesLimitsRawStream(t *testing.T) {
	js := connectIT(t)
	topo := DefaultTopology()
	resetStreams(t, js, topo)
	old := topo.StreamConfigs()[0]
	old.Retention = jetstream.LimitsPolicy
	if _, err := js.CreateStream(context.Background(), old); err != nil {
		t.Fatal(err)
	}
	cons, err := js.CreateOrUpdateConsumer(context.Background(), topo.RawStream, topo.ConsumerConfig(LaneLate))
	if err != nil {
		t.Fatal(err)
	}
	publishRaw(t, js, 3)
	if err := Setup(context.Background(), js, topo); !errors.Is(err, ErrRetention) {
		t.Fatalf("Setup with unprocessed messages = %v, want ErrRetention", err)
	}
	if info := rawInfo(t, js, topo); info.State.Msgs != 3 || info.Config.Retention != jetstream.LimitsPolicy {
		t.Fatalf("refused migration changed the stream: %+v", info.State)
	}
	batch, err := cons.Fetch(3, jetstream.FetchMaxWait(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	for m := range batch.Messages() {
		if err := m.DoubleAck(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if err := Setup(context.Background(), js, topo); err != nil {
		t.Fatalf("Setup after processing: %v", err)
	}
	if info := rawInfo(t, js, topo); info.Config.Retention != jetstream.WorkQueuePolicy || info.State.Msgs != 0 {
		t.Fatalf("raw stream after migration: retention %v msgs %d", info.Config.Retention, info.State.Msgs)
	}
}

// fetchOne возвращает одно сообщение потребителя полосы late.
func fetchOne(t *testing.T, cons jetstream.Consumer) jetstream.Msg {
	t.Helper()
	batch, err := cons.Fetch(1, jetstream.FetchMaxWait(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	for m := range batch.Messages() {
		return m
	}
	t.Fatal("no message fetched")
	return nil
}

// TestDeadLetterWritesEveryPoisonMessage проверяет мёртвые письма для
// сообщений, которые раньше нельзя было записать: сообщение с поддельным
// служебным заголовком Nats-Expected-Stream и сообщение у предела размера
// сервера. Оба попадают в поток мёртвых писем (второе с обрезанным телом,
// исходным размером и SHA-256), исходные сообщения завершены, поток сырья
// пуст.
func TestDeadLetterWritesEveryPoisonMessage(t *testing.T) {
	js := connectIT(t)
	topo := DefaultTopology()
	resetStreams(t, js, topo)
	if err := Setup(context.Background(), js, topo); err != nil {
		t.Fatal(err)
	}
	cons, err := Consumer(context.Background(), js, topo, LaneLate)
	if err != nil {
		t.Fatal(err)
	}
	subject, err := TelemetrySubject(LaneLate, "t1", "sim")
	if err != nil {
		t.Fatal(err)
	}
	forged := nats.NewMsg(subject)
	forged.Data = []byte(`{"vehicle_id":""}`)
	forged.Header.Set("Nats-Expected-Stream", topo.RawStream)
	forged.Header.Set(HeaderTenant, "t1")
	if _, err := js.PublishMsg(context.Background(), forged); err != nil {
		t.Fatal(err)
	}
	limit := js.Conn().MaxPayload()
	big := nats.NewMsg(subject)
	big.Header.Set(HeaderTenant, "t1")
	big.Header.Set(HeaderSource, "sim")
	big.Data = make([]byte, limit-300)
	for i := range big.Data {
		big.Data[i] = 'x'
	}
	if _, err := js.PublishMsg(context.Background(), big); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := DeadLetter(context.Background(), js, fetchOne(t, cons), "parse: test poison"); err != nil {
			t.Fatalf("message %d: %v", i, err)
		}
	}
	dlq, err := js.Stream(context.Background(), topo.DeadStream)
	if err != nil {
		t.Fatal(err)
	}
	first, err := dlq.GetMsg(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if first.Header.Get("Nats-Expected-Stream") != "" || first.Header.Get(HeaderTenant) != "t1" || first.Header.Get(HeaderDeadReason) == "" {
		t.Fatalf("dead letter headers %v", first.Header)
	}
	second, err := dlq.GetMsg(context.Background(), 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Data) > deadKeepBytes || second.Header.Get(HeaderDeadOriginalSize) != fmt.Sprint(len(big.Data)) || len(second.Header.Get(HeaderDeadSHA256)) != 64 {
		t.Fatalf("oversize dead letter: %d bytes, headers %v", len(second.Data), second.Header)
	}
	deadline := time.Now().Add(5 * time.Second)
	for rawInfo(t, js, topo).State.Msgs != 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if n := rawInfo(t, js, topo).State.Msgs; n != 0 {
		t.Fatalf("%d poison messages stay in the raw stream", n)
	}
}
