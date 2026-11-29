//go:build integration

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"transitlab/internal/store/postgres"
)

// TestRunAgainstDatabase проверяет команды up, status, verify, retention и
// down на отдельной схеме базы DATABASE_URL: применение, повторный up без
// изменений, проверку пустых цепочек, срок хранения по умолчанию и
// заданный, откат и повторное применение.
func TestRunAgainstDatabase(t *testing.T) {
	raw := os.Getenv("DATABASE_URL")
	if raw == "" {
		t.Fatal("integration tests need DATABASE_URL")
	}
	ctx := context.Background()
	admin, err := postgres.Open(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	suffix := make([]byte, 6)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatal(err)
	}
	schema := "cli_" + hex.EncodeToString(suffix)
	ident := pgx.Identifier{schema}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+ident); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := admin.Exec(context.Background(), "DROP SCHEMA "+ident+" CASCADE"); err != nil {
			t.Errorf("drop schema: %v", err)
		}
	}()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema+",public")
	u.RawQuery = q.Encode()
	dsn := u.String()

	steps := []struct {
		args []string
		want string
	}{
		{[]string{"status"}, "0001_core pending"},
		{[]string{"up"}, "applied 0001_core"},
		{[]string{"up"}, "schema is up to date"},
		{[]string{"status"}, "0001_core applied"},
		{[]string{"status"}, "0005_evidence_chain applied"},
		{[]string{"status"}, "0008_outbox_retention applied"},
		{[]string{"verify"}, "chains 0, revisions 0, verified 0, without hash 0, breaks 0"},
		{[]string{"retention"}, "track retention 365 days (default, not set)"},
		{[]string{"retention", "-days", "730", "-by", "engineer"}, "track retention 730 days, set by engineer"},
		{[]string{"retention"}, "track retention 730 days, set by engineer"},
		{[]string{"retention", "-days", "0", "-by", "engineer"}, "track retention unlimited"},
		{[]string{"down"}, "reverted 0008_outbox_retention"},
		{[]string{"status"}, "0008_outbox_retention pending"},
		{[]string{"down", "-steps", "3"}, "reverted 0005_evidence_chain"},
		{[]string{"status"}, "0004_roles_evidence applied"},
		{[]string{"down"}, "reverted 0004_roles_evidence"},
		{[]string{"down"}, "reverted 0003_revision_tenant"},
		{[]string{"status"}, "0003_revision_tenant pending"},
		{[]string{"down"}, "reverted 0002_dirty_ranges"},
		{[]string{"status"}, "0002_dirty_ranges pending"},
		{[]string{"-database-url", dsn, "down", "-steps", "3"}, "reverted 0001_core"},
		{[]string{"-database-url", dsn, "down", "-steps", "3"}, "nothing to revert"},
		{[]string{"up"}, "applied 0008_outbox_retention"},
	}
	for _, s := range steps {
		var stdout, stderr bytes.Buffer
		if code := run(s.args, dsn, &stdout, &stderr); code != 0 {
			t.Fatalf("%v: exit %d, stderr %q", s.args, code, stderr.String())
		}
		if !strings.Contains(stdout.String(), s.want) {
			t.Fatalf("%v: stdout %q does not contain %q", s.args, stdout.String(), s.want)
		}
	}
}
