//go:build integration

package main

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"transitlab/internal/bus"
)

// TestConnectBusKeepsWorkerLimits проверяет, что запуск API в режиме
// брокера не откатывает пределы потока сырья, заданные рабочим процессом
// приёма (-raw-max-bytes, -raw-max-age), и что готовность учитывает
// заполнение потока. Нужен NATS_URL; тест пересоздаёт потоки топологии по
// умолчанию, поэтому пакеты с тем же сервером запускаются с -p 1.
func TestConnectBusKeepsWorkerLimits(t *testing.T) {
	url := os.Getenv("NATS_URL")
	if url == "" {
		t.Skip("NATS_URL is not set")
	}
	ctx := context.Background()
	auth, err := bus.AuthOptions(url, os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	nc, err := nats.Connect(url, auth...)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}
	topo := bus.DefaultTopology()
	for _, s := range []string{topo.RawStream, topo.DeadStream, topo.EventStream} {
		if err := js.DeleteStream(ctx, s); err != nil && !errors.Is(err, jetstream.ErrStreamNotFound) {
			t.Fatal(err)
		}
	}
	worker := topo
	worker.RawMaxBytes, worker.RawMaxAge = 64<<20, 720*time.Hour
	if err := bus.Setup(ctx, js, worker); err != nil {
		t.Fatal(err)
	}
	link, err := connectBus(ctx, url, "t1")
	if err != nil {
		t.Fatal(err)
	}
	defer link.close()
	s, err := js.Stream(ctx, topo.RawStream)
	if err != nil {
		t.Fatal(err)
	}
	if cfg := s.CachedInfo().Config; cfg.MaxBytes != 64<<20 || cfg.MaxAge != 720*time.Hour {
		t.Fatalf("API start changed worker limits: max bytes %d, max age %v", cfg.MaxBytes, cfg.MaxAge)
	}
	if err := link.ready(ctx); err != nil {
		t.Fatalf("ready with an empty raw stream: %v", err)
	}
}
