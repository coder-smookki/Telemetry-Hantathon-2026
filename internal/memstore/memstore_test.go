package memstore

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"pgregory.net/rapid"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

var t0 = time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)

func obsAt(id string, sec int, seq *int64) domain.Observation {
	return domain.Observation{TenantID: "t", SourceID: "s", DeviceID: "d", EventID: id, EventTime: t0.Add(time.Duration(sec) * time.Second), SourceSeq: seq, Pos: &domain.LatLon{Lat: 61, Lon: 69}, Flags: []domain.QualityFlag{domain.FlagAltitudeUnavailable}}
}

// TestLedgerOutcomes проверяет NEW, DUPLICATE с неизменным временем первого
// приёма, CONFLICT с карантином без замены и неизменяемость сырья.
func TestLedgerOutcomes(t *testing.T) {
	ctx := context.Background()
	l := NewLedger()
	o := obsAt("e1", 0, nil)
	o.ReceivedAt = t0
	raw := []byte(`{"a":1}`)
	tests := []struct {
		name    string
		digest  string
		recv    time.Time
		raw     []byte
		outcome ports.LedgerOutcome
	}{
		{"new", "h1", t0, raw, ports.LedgerNew},
		{"duplicate later", "h1", t0.Add(48 * time.Hour), []byte(`{"a":1} `), ports.LedgerDuplicate},
		{"conflict", "h2", t0.Add(time.Hour), []byte(`{"a":2}`), ports.LedgerConflict},
	}
	for _, tc := range tests {
		o.ReceivedAt = tc.recv
		got, e, err := l.Record(ctx, o, tc.digest, tc.raw)
		if err != nil || got != tc.outcome {
			t.Fatalf("%s: outcome %s err %v", tc.name, got, err)
		}
		if !e.FirstReceivedAt.Equal(t0) || e.PayloadSHA256 != "h1" || e.IngestOffset != 1 {
			t.Fatalf("%s: entry %+v", tc.name, e)
		}
	}
	raw[0] = 'X'
	if b, _ := l.Raw("t", "s", "e1"); string(b) != `{"a":1}` {
		t.Fatalf("raw mutated: %s", b)
	}
	cs := l.Conflicts()
	if len(cs) != 1 || cs[0].PayloadSHA256 != "h2" || cs[0].Original.PayloadSHA256 != "h1" || string(cs[0].Raw) != `{"a":2}` {
		t.Fatalf("quarantine %+v", cs)
	}
	if _, _, err := l.Record(ctx, domain.Observation{}, "h", nil); !errors.Is(err, ErrEmptyKey) {
		t.Fatalf("empty id: %v", err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := l.Record(cctx, obsAt("e2", 0, nil), "h", nil); err == nil || l.Len() != 1 {
		t.Fatalf("cancelled ctx recorded: %v len %d", err, l.Len())
	}
}

// TestObservationsOrderAndDedup проверяет порядок (EventTime, SourceSeq,
// EventID), игнорирование повторов, границы Range включительно и то, что
// изменение возвращённых копий не затрагивает хранилище.
func TestObservationsOrderAndDedup(t *testing.T) {
	ctx := context.Background()
	s := NewObservations()
	seq := func(v int64) *int64 { return &v }
	in := []domain.Observation{obsAt("c", 10, nil), obsAt("b", 5, seq(2)), obsAt("a", 5, seq(1)), obsAt("z", 5, nil), obsAt("c", 99, nil), obsAt("d", 20, nil)}
	if err := s.Append(ctx, in); err != nil {
		t.Fatal(err)
	}
	got, err := s.Range(ctx, "t", "d", t0.Add(5*time.Second), t0.Add(10*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, o := range got {
		ids = append(ids, o.EventID)
	}
	if fmt.Sprint(ids) != "[z a b c]" {
		t.Fatalf("order %v", ids)
	}
	got[0].Flags[0] = domain.FlagPositionSpike
	got[0].Pos.Lat = 0
	again, _ := s.Range(ctx, "t", "d", t0, t0.Add(time.Minute))
	if again[0].Flags[0] != domain.FlagAltitudeUnavailable || again[0].Pos.Lat != 61 || s.Count("t", "d") != 5 {
		t.Fatalf("store mutated through copy: %+v count %d", again[0], s.Count("t", "d"))
	}
}

// TestObservationsOrderProperty проверяет, что порядок истории не зависит от
// порядка вставки.
func TestObservationsOrderProperty(t *testing.T) {
	base := make([]domain.Observation, 0, 30)
	for i := range 30 {
		var seq *int64
		if i%3 == 0 {
			v := int64(30 - i)
			seq = &v
		}
		base = append(base, obsAt(fmt.Sprintf("e%02d", i), i%7, seq))
	}
	ref := NewObservations()
	if err := ref.Append(context.Background(), base); err != nil {
		t.Fatal(err)
	}
	want, _ := ref.Range(context.Background(), "t", "d", t0, t0.Add(time.Hour))
	rapid.Check(t, func(rt *rapid.T) {
		perm := rapid.Permutation(base).Draw(rt, "perm")
		s := NewObservations()
		for _, o := range perm {
			if err := s.Append(context.Background(), []domain.Observation{o}); err != nil {
				rt.Fatal(err)
			}
		}
		got, _ := s.Range(context.Background(), "t", "d", t0, t0.Add(time.Hour))
		for i := range want {
			if got[i].EventID != want[i].EventID {
				rt.Fatalf("position %d: %s vs %s", i, got[i].EventID, want[i].EventID)
			}
		}
	})
}

// TestRevisionsCAS проверяет нумерацию ревизий, Supersedes, отказ CAS и
// неизменность прошлых ревизий при изменении возвращённых значений.
func TestRevisionsCAS(t *testing.T) {
	ctx := context.Background()
	s := NewRevisions()
	v := domain.Verdict{TripID: "T1", TenantID: "t", Result: domain.TriPass, ReasonCodes: []string{"A"}, Stops: []domain.StopVisit{{Seq: 1, Evidence: []string{"e1"}}}}
	r1, err := s.Commit(ctx, v, 0)
	if err != nil || r1.Revision != 1 || r1.Supersedes != nil {
		t.Fatalf("first commit %+v %v", r1, err)
	}
	if _, err := s.Commit(ctx, v, 0); !errors.Is(err, ports.ErrRevisionConflict) {
		t.Fatalf("stale CAS: %v", err)
	}
	v.Result = domain.TriFail
	r2, err := s.Commit(ctx, v, 1)
	if err != nil || r2.Revision != 2 || r2.Supersedes == nil || *r2.Supersedes != 1 {
		t.Fatalf("second commit %+v %v", r2, err)
	}
	r1.ReasonCodes[0] = "MUTATED"
	r1.Stops[0].Evidence[0] = "MUTATED"
	v.ReasonCodes[0] = "MUTATED"
	hist, _ := s.History(ctx, "t", "T1")
	if len(hist) != 2 || hist[0].Result != domain.TriPass || hist[0].ReasonCodes[0] != "A" || hist[0].Stops[0].Evidence[0] != "e1" {
		t.Fatalf("history mutated: %+v", hist)
	}
	latest, ok, _ := s.Latest(ctx, "t", "T1")
	if !ok || latest.Revision != 2 || latest.Result != domain.TriFail {
		t.Fatalf("latest %+v", latest)
	}
	if _, ok, _ := s.Latest(ctx, "t", "T9"); ok {
		t.Fatal("unknown trip has revisions")
	}
}

// TestRevisionsIsolatedByTenant проверяет, что цепочка ревизий принадлежит
// паре (арендатор, рейс): одинаковый идентификатор рейса двух арендаторов в
// одном хранилище даёт две независимые цепочки с ревизией 1, а вердикт без
// арендатора не сохраняется.
func TestRevisionsIsolatedByTenant(t *testing.T) {
	ctx := context.Background()
	s := NewRevisions()
	a, err := s.Commit(ctx, domain.Verdict{TripID: "T1", TenantID: "A", Result: domain.TriPass}, 0)
	if err != nil || a.Revision != 1 {
		t.Fatalf("tenant A: %+v %v", a, err)
	}
	b, err := s.Commit(ctx, domain.Verdict{TripID: "T1", TenantID: "B", Result: domain.TriFail}, 0)
	if err != nil || b.Revision != 1 || b.Supersedes != nil {
		t.Fatalf("tenant B must start its own chain: %+v %v", b, err)
	}
	got, ok, _ := s.Latest(ctx, "A", "T1")
	if !ok || got.TenantID != "A" || got.Result != domain.TriPass || got.Revision != 1 {
		t.Fatalf("tenant A latest %+v", got)
	}
	if hist, _ := s.History(ctx, "B", "T1"); len(hist) != 1 || hist[0].TenantID != "B" {
		t.Fatalf("tenant B history %+v", hist)
	}
	if _, err := s.Commit(ctx, domain.Verdict{TripID: "T2"}, 0); !errors.Is(err, ErrEmptyKey) {
		t.Fatalf("verdict without tenant: %v", err)
	}
}

// TestRevisionsConcurrentCAS проверяет, что при конкурентной записи с одним
// ожидаемым номером проходит ровно одна ревизия.
func TestRevisionsConcurrentCAS(t *testing.T) {
	s := NewRevisions()
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.Commit(context.Background(), domain.Verdict{TripID: "T", TenantID: "t"}, 0); err == nil {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if hist, _ := s.History(context.Background(), "t", "T"); wins != 1 || len(hist) != 1 {
		t.Fatalf("wins %d, revisions %d", wins, len(hist))
	}
}
