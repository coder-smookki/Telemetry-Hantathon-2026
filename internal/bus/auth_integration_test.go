//go:build integration

package bus

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"transitlab/internal/ports"
)

// Переменные окружения паролей пользователей служб для проверки прав
// (deploy/nats/nats.conf); без них проверка пропускается (сервер NATS без
// аутентификации).
const (
	envAPIPassword    = "TRANSITLAB_NATS_API_PASSWORD"
	envIngestPassword = "TRANSITLAB_NATS_INGEST_PASSWORD"
)

// permissionErrors собирает асинхронные ошибки соединения (нарушения прав
// подписки сервер сообщает асинхронно).
type permissionErrors struct {
	mu   sync.Mutex
	errs []error
}

// handler возвращает обработчик асинхронных ошибок соединения.
func (p *permissionErrors) handler() nats.ErrHandler {
	return func(_ *nats.Conn, _ *nats.Subscription, err error) {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.errs = append(p.errs, err)
	}
}

// count возвращает число собранных ошибок.
func (p *permissionErrors) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.errs)
}

// connectAs подключается к NATS_URL пользователем user с паролем из
// переменной env и приставкой ответов inbox.
func connectAs(t *testing.T, user, env, inbox string, errs *permissionErrors) (*nats.Conn, jetstream.JetStream) {
	t.Helper()
	nc, err := nats.Connect(natsURL, nats.UserInfo(user, os.Getenv(env)), nats.CustomInboxPrefix(inbox), nats.ErrorHandler(errs.handler()))
	if err != nil {
		t.Fatalf("connect %s: %v", user, err)
	}
	t.Cleanup(nc.Close)
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}
	return nc, js
}

// denied проверяет, что вызов f с коротким сроком завершается ошибкой
// (запрет прав сервер отвечает отказом или молчанием до истечения срока).
func denied(t *testing.T, what string, f func(ctx context.Context) error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	if err := f(ctx); err == nil {
		t.Errorf("%s: allowed, want a permissions error", what)
	}
}

// TestLeastPrivilegeUsers проверяет права пользователей служб из
// deploy/nats/nats.conf на реальном сервере (security-11). Рабочий
// процесс приёма создаёт потоки, читает и подтверждает сырьё, пишет мёртвые
// письма и события; API проверяет потоки, публикует сырьё и получает
// события. Запрещено: API - публиковать события и мёртвые письма, читать
// сырьё, подписываться на темы и ответы другой службы, удалять потоки;
// рабочему процессу - публиковать сырьё (обход проверок API), удалять и
// очищать потоки; подключение без пароля и с неверным паролем.
func TestLeastPrivilegeUsers(t *testing.T) {
	if os.Getenv(envAPIPassword) == "" || os.Getenv(envIngestPassword) == "" {
		t.Skip("NATS service passwords are not set; the server runs without authentication")
	}
	topo := DefaultTopology()
	resetStreams(t, connectIT(t), topo)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	ingestErrs, apiErrs := &permissionErrors{}, &permissionErrors{}
	_, jsI := connectAs(t, "transitlab-ingest", envIngestPassword, InboxIngest, ingestErrs)
	if err := Setup(ctx, jsI, topo); err != nil {
		t.Fatalf("ingest setup: %v", err)
	}
	live, err := Consumer(ctx, jsI, topo, LaneLive)
	if err != nil {
		t.Fatalf("ingest consumer: %v", err)
	}
	ncA, jsA := connectAs(t, "transitlab-api", envAPIPassword, InboxAPI, apiErrs)
	if err := Ensure(ctx, jsA, topo); err != nil {
		t.Fatalf("api ensure: %v", err)
	}
	if _, _, _, err := RawFill(ctx, jsA, topo); err != nil {
		t.Fatalf("api raw fill: %v", err)
	}
	feed, err := SubscribeRevisions(ctx, jsA, topo, FeedOptions{TenantID: "t1"})
	if err != nil {
		t.Fatalf("api revisions feed: %v", err)
	}
	now := time.Now().UTC()
	point := func(n int) ports.RawMessage {
		raw, _ := json.Marshal(map[string]any{"vehicle_id": "B1", "timestamp": now.Format(time.RFC3339), "n": n})
		return ports.RawMessage{TenantID: "t1", SourceID: "sim", Format: "point-json", Payload: raw}
	}
	if res, err := NewPublisher(jsA, nil).Publish(ctx, []ports.RawMessage{point(1), point(2)}, now); err != nil || res.Published != 2 {
		t.Fatalf("api publish: %+v %v", res, err)
	}
	batch, err := live.Fetch(2, jetstream.FetchMaxWait(5*time.Second))
	if err != nil {
		t.Fatalf("ingest fetch: %v", err)
	}
	var got []jetstream.Msg
	for m := range batch.Messages() {
		got = append(got, m)
	}
	if len(got) != 2 {
		t.Fatalf("ingest fetched %d messages: %v", len(got), batch.Error())
	}
	if err := got[0].DoubleAck(ctx); err != nil {
		t.Fatalf("ingest ack: %v", err)
	}
	if err := DeadLetter(ctx, jsI, got[1], "permission test"); err != nil {
		t.Fatalf("ingest dead letter: %v", err)
	}
	note, _ := json.Marshal(ports.Notification{Kind: KindTripRevised, TenantID: "t1", TripID: "T1", Version: 1})
	if err := PublishNotifications(ctx, jsI, [][]byte{note}); err != nil {
		t.Fatalf("ingest relay: %v", err)
	}
	select {
	case n := <-feed.C:
		if n.TripID != "T1" || n.TenantID != "t1" {
			t.Fatalf("feed delivered %+v", n)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("api did not receive the relayed event")
	}

	eventSubject, _ := EventSubject("t1", KindTripRevised)
	deadSubject, _ := DeadSubject(LaneLive, "t1", "sim")
	rawSubject, _ := TelemetrySubject(LaneLive, "t1", "sim")
	denied(t, "api publishes a forged event", func(ctx context.Context) error {
		_, err := jsA.Publish(ctx, eventSubject, note)
		return err
	})
	denied(t, "api publishes a dead letter", func(ctx context.Context) error {
		_, err := jsA.Publish(ctx, deadSubject, []byte("x"))
		return err
	})
	denied(t, "api consumes raw telemetry", func(ctx context.Context) error {
		_, err := Consumer(ctx, jsA, topo, LaneLate)
		return err
	})
	denied(t, "api deletes the raw stream", func(ctx context.Context) error {
		return jsA.DeleteStream(ctx, topo.RawStream)
	})
	denied(t, "ingest publishes raw telemetry", func(ctx context.Context) error {
		_, err := jsI.Publish(ctx, rawSubject, []byte(`{"vehicle_id":"B1"}`))
		return err
	})
	denied(t, "ingest deletes the event stream", func(ctx context.Context) error {
		return jsI.DeleteStream(ctx, topo.EventStream)
	})
	denied(t, "ingest purges the dead letters", func(ctx context.Context) error {
		s, err := jsI.Stream(ctx, topo.DeadStream)
		if err != nil {
			return err
		}
		return s.Purge(ctx)
	})
	before := apiErrs.count()
	for _, subject := range []string{"tel.v1.>", InboxIngest + ".>", "_INBOX.>"} {
		if _, err := ncA.SubscribeSync(subject); err != nil {
			t.Fatalf("subscribe %s: %v", subject, err)
		}
	}
	if err := ncA.Flush(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for apiErrs.count() < before+3 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if apiErrs.count() < before+3 {
		t.Errorf("api subscriptions to foreign subjects: %d permission errors, want 3", apiErrs.count()-before)
	}
	apiUser := "transitlab-api"
	cases := []struct{ name, user, secret string }{
		{name: "без учётных данных"},
		{name: "неверные учётные данные", user: apiUser, secret: os.Getenv(envAPIPassword) + "-x"},
	}
	for _, c := range cases {
		opts := []nats.Option{nats.MaxReconnects(0)}
		if c.user != "" {
			opts = append(opts, nats.UserInfo(c.user, c.secret))
		}
		nc, err := nats.Connect(natsURL, opts...)
		if err == nil {
			nc.Close()
			t.Errorf("%s: connected", c.name)
		} else if !errors.Is(err, nats.ErrAuthorization) {
			t.Logf("%s: %v", c.name, err)
		}
	}
	resetStreams(t, connectIT(t), topo)
}
