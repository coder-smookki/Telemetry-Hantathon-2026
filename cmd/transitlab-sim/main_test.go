package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"transitlab/internal/api"
	"transitlab/internal/domain"
	"transitlab/internal/engine"
	"transitlab/internal/sim"
)

func fixedNow() time.Time { return time.Date(2026, 11, 28, 10, 0, 30, 0, time.UTC) }

func TestScenarioFilesRun(t *testing.T) {
	files, err := filepath.Glob("testdata/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no scenario files: %v", err)
	}
	for _, name := range files {
		t.Run(filepath.Base(name), func(t *testing.T) {
			dir := t.TempDir()
			if err := run(context.Background(), options{scenarioPath: name, outDir: dir}, fixedNow); err != nil {
				t.Fatal(err)
			}
			for _, f := range []string{sim.FileObserved, sim.FileTruth, sim.FileEvents, sim.FileStops, sim.FileManifest, sim.FilePlan} {
				if st, err := os.Stat(filepath.Join(dir, f)); err != nil || st.Size() == 0 {
					t.Errorf("%s missing or empty: %v", f, err)
				}
			}
		})
	}
}

func TestRunRequiresOutputOrStream(t *testing.T) {
	if err := run(context.Background(), options{}, fixedNow); err == nil {
		t.Fatal("run without -out and -stream succeeded")
	}
}

func TestStartFlag(t *testing.T) {
	got, err := startTime("now", fixedNow, 120)
	if err != nil || !got.Equal(time.Date(2026, 11, 28, 10, 4, 0, 0, time.UTC)) {
		t.Errorf("start now = %v, %v; want the next whole minute after pre-roll and lead", got, err)
	}
	if got, err := startTime("2026-11-28T12:30:00+05:00", fixedNow, 120); err != nil || !got.Equal(time.Date(2026, 11, 28, 7, 30, 0, 0, time.UTC)) {
		t.Errorf("explicit start = %v, %v", got, err)
	}
	if _, err := startTime("tomorrow", fixedNow, 120); err == nil {
		t.Error("bad start accepted")
	}
	dir := t.TempDir()
	if err := run(context.Background(), options{outDir: dir, start: "now"}, fixedNow); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, sim.FilePlan))
	if err != nil {
		t.Fatal(err)
	}
	var plan domain.Plan
	if err := json.Unmarshal(raw, &plan); err != nil {
		t.Fatal(err)
	}
	if !plan.Trips[0].PlannedStart.Equal(time.Date(2026, 11, 28, 10, 4, 0, 0, time.UTC)) {
		t.Errorf("first planned start %v", plan.Trips[0].PlannedStart)
	}
	if err := run(context.Background(), options{outDir: dir, start: "now", planPath: filepath.Join(dir, sim.FilePlan)}, fixedNow); err == nil {
		t.Error("-start with an external plan accepted")
	}
}

func TestAPIKeySources(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(path, []byte("  file-key-0123456789\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if k, err := apiKey(path); err != nil || k != "file-key-0123456789" {
		t.Errorf("key from file %q, %v", k, err)
	}
	t.Setenv(envAPIKey, "env-key-0123456789")
	if k, err := apiKey(""); err != nil || k != "env-key-0123456789" {
		t.Errorf("key from environment %q, %v", k, err)
	}
	t.Setenv(envAPIKey, "")
	if _, err := apiKey(""); err == nil {
		t.Error("missing key accepted")
	}
	empty := filepath.Join(t.TempDir(), "empty")
	if err := os.WriteFile(empty, []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := apiKey(empty); err == nil {
		t.Error("empty key file accepted")
	}
}

func TestStreamIntoAPI(t *testing.T) {
	sc := sim.DefaultScenario()
	plan, err := sim.NewBuiltinPlan(sc.Builtin)
	if err != nil {
		t.Fatal(err)
	}
	out, err := sim.Run(sc, plan, sim.PlanSourceBuiltin)
	if err != nil {
		t.Fatal(err)
	}
	last := out.Deliveries[len(out.Deliveries)-1].ReceivedAt
	clock := func() time.Time { return last.Add(time.Minute) }
	eng, err := engine.New(engine.Config{TenantID: "sim-tenant", Plan: plan, Policy: domain.DefaultPolicy("test", 100), Clock: clock})
	if err != nil {
		t.Fatal(err)
	}
	const key = "ingest-key-0123456789"
	h := api.New(eng, api.Options{Keys: map[string]api.Key{key: {Role: api.RoleIngest, TenantID: "sim-tenant", SourceID: "sim", Devices: []string{"SYN-V*"}}}, Now: clock})
	srv := httptest.NewServer(h)
	defer srv.Close()
	dir := t.TempDir()
	keyFile, report := filepath.Join(dir, "key"), filepath.Join(dir, "stream.json")
	if err := os.WriteFile(keyFile, []byte(key), 0o600); err != nil {
		t.Fatal(err)
	}
	o := options{stream: streamOptions{url: srv.URL, keyFile: keyFile, speed: 0, maxBatch: 200, waitReady: 5 * time.Second,
		drainTimeout: time.Second, reportPath: report}}
	if err := run(context.Background(), o, fixedNow); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	var st sim.StreamStats
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatal(err)
	}
	c := out.Manifest.Counts
	if st.Deliveries != c.ObservedRows || st.Sent != c.ObservedRows || st.Accepted != c.UniqueDelivered || st.Duplicates != c.Duplicates+c.Resent ||
		st.Conflicts != 0 || st.Rejected != 0 || st.Unsent != 0 {
		t.Fatalf("stream stats %+v, simulator counts %+v", st, c)
	}
	o.stream.keyFile = filepath.Join(dir, "wrong")
	if err := os.WriteFile(o.stream.keyFile, []byte("wrong-key-0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(context.Background(), o, fixedNow); err == nil || !strings.Contains(err.Error(), "401") {
		t.Errorf("unknown key: %v, want a 401 rejection", err)
	}
}
