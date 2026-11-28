package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"transitlab/internal/domain"
)

// TestPlanAndArguments проверяет запись плана парка, коды выхода при
// ошибках аргументов и модели шага.
func TestPlanAndArguments(t *testing.T) {
	out := filepath.Join(t.TempDir(), "plan.json")
	var stdout, stderr bytes.Buffer
	if code := run([]string{"plan", "-vehicles", "3", "-reconnect", "2026-11-28T12:00:00Z", "-out", out}, &stdout, &stderr); code != 0 {
		t.Fatalf("plan exit %d: %s", code, stderr.String())
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var p domain.Plan
	if err := json.Unmarshal(raw, &p); err != nil || len(p.Trips) != 3 {
		t.Fatalf("plan: %d trips, %v", len(p.Trips), err)
	}
	if want := time.Date(2026, 11, 28, 11, 25, 0, 0, time.UTC); !p.Trips[0].PlannedStart.Equal(want) {
		t.Fatalf("trip start %v, want %v (offline 30 min plus 5 min before the reconnect)", p.Trips[0].PlannedStart, want)
	}
	for _, args := range [][]string{{}, {"bogus"}, {"plan", "-reconnect", "yesterday"}, {"plan", "-unknown"}} {
		if code := run(args, &stdout, &stderr); code != 2 {
			t.Fatalf("run(%v) = %d, want 2", args, code)
		}
	}
	if code := run([]string{"plan", "-vehicles", "1"}, &stdout, &stderr); code != 1 {
		t.Fatalf("plan without -reconnect = %d, want 1", code)
	}
	for model, want := range map[string]int{"uniform": 30, "fixed5": 5} {
		s, err := scenario{step: model}.stepModel()
		if err != nil || s.MaxS != want {
			t.Fatalf("step %s = %+v, %v", model, s, err)
		}
	}
	if _, err := (scenario{step: "1s"}).stepModel(); err == nil {
		t.Fatal("unknown step model accepted")
	}
}
