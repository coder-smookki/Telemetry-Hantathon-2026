package main

import (
	"bytes"
	"strings"
	"testing"
)

// TestFlagsDoNotPrintConnectionStrings проверяет, что справка флагов не
// печатает строки подключения из DATABASE_URL и NATS_URL с паролями, а после
// разбора незаданные флаги берутся из окружения.
func TestFlagsDoNotPrintConnectionStrings(t *testing.T) {
	env := map[string]string{
		"DATABASE_URL": "postgres://transitlab:S3cretPassw0rd@db.internal:5432/transitlab",
		"NATS_URL":     "nats://worker:N4tsTok3n@nats.internal:4222",
	}
	for k, v := range env {
		t.Setenv(k, v)
	}
	var cfg config
	fs := newFlags(&cfg)
	var out bytes.Buffer
	fs.SetOutput(&out)
	fs.PrintDefaults()
	if strings.Contains(out.String(), "S3cretPassw0rd") || strings.Contains(out.String(), "N4tsTok3n") {
		t.Fatalf("usage prints connection strings: %s", out.String())
	}
	if err := fs.Parse(nil); err != nil {
		t.Fatal(err)
	}
	connFromEnv(&cfg, func(k string) string { return env[k] })
	if cfg.DatabaseURL != env["DATABASE_URL"] || cfg.NatsURL != env["NATS_URL"] {
		t.Fatalf("environment not applied: %q %q", cfg.DatabaseURL, cfg.NatsURL)
	}
	cfg = config{DatabaseURL: "postgres://flag"}
	connFromEnv(&cfg, func(k string) string { return env[k] })
	if cfg.DatabaseURL != "postgres://flag" {
		t.Fatalf("flag value replaced by the environment: %q", cfg.DatabaseURL)
	}
}
