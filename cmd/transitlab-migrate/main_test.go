package main

import (
	"bytes"
	"strings"
	"testing"
)

// TestRunRejectsBadArguments проверяет код выхода 2 и сообщение для ошибок
// аргументов без обращения к базе.
func TestRunRejectsBadArguments(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		envURL  string
		wantErr string
	}{
		{"no command", nil, "postgres://x", "usage"},
		{"unknown command", []string{"sideways"}, "postgres://x", "unknown command"},
		{"missing url", []string{"up"}, "", "DATABASE_URL"},
		{"zero steps", []string{"down", "-steps", "0"}, "postgres://x", "-steps"},
		{"extra argument", []string{"up", "now"}, "postgres://x", "unexpected arguments"},
		{"unknown flag", []string{"-force", "up"}, "postgres://x", "flag provided but not defined"},
		{"retention under a year", []string{"retention", "-days", "90", "-by", "engineer"}, "postgres://x", "at least 365"},
		{"retention without author", []string{"retention", "-days", "400"}, "postgres://x", "-by"},
		{"verify extra argument", []string{"verify", "trip-1"}, "postgres://x", "unexpected arguments"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := run(tc.args, tc.envURL, &stdout, &stderr); code != 2 {
				t.Fatalf("exit code = %d, want 2 (stderr %q)", code, stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.wantErr) {
				t.Errorf("stderr %q does not mention %q", stderr.String(), tc.wantErr)
			}
			if stdout.Len() != 0 {
				t.Errorf("stdout = %q, want empty", stdout.String())
			}
		})
	}
}

// TestRunReportsConnectionError проверяет код выхода 1, если база по
// корректной строке подключения недоступна.
func TestRunReportsConnectionError(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run([]string{"-timeout", "3s", "status"}, "postgres://u:p@127.0.0.1:1/db?sslmode=disable&connect_timeout=2", &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1 (stderr %q)", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "transitlab-migrate:") {
		t.Errorf("stderr = %q", stderr.String())
	}
}

// TestUsageDoesNotPrintConnectionString проверяет, что справка и ошибка
// разбора флагов не печатают строку подключения из DATABASE_URL с паролем.
func TestUsageDoesNotPrintConnectionString(t *testing.T) {
	const secret = "postgres://transitlab:S3cretPassw0rd@db.internal:5432/transitlab"
	for _, args := range [][]string{{"-h"}, {"-no-such-flag", "status"}} {
		var stdout, stderr bytes.Buffer
		run(args, secret, &stdout, &stderr)
		if strings.Contains(stdout.String()+stderr.String(), "S3cretPassw0rd") {
			t.Fatalf("%v printed the connection string: %q", args, stderr.String())
		}
	}
}
