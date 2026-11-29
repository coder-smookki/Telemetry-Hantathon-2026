package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"transitlab/internal/domain"
	"transitlab/internal/engine"
	"transitlab/internal/memstore"
	"transitlab/internal/ports"
	"transitlab/internal/store/postgres"
)

// TestPrerecorded проверяет выдачу итогов пачки ядру: по ключу и хешу, по
// порядку для повтора ключа внутри пачки, отказ при другом хеше, признак
// сохранённого наблюдения и счёт невыданных итогов.
func TestPrerecorded(t *testing.T) {
	obs := func(id string) domain.Observation {
		return domain.Observation{TenantID: "t1", SourceID: "s", EventID: id}
	}
	items := []postgres.LedgerItem{
		{Observation: obs("a"), PayloadSHA256: "h1"},
		{Observation: obs("b"), PayloadSHA256: "h2"},
		{Observation: obs("a"), PayloadSHA256: "h1"},
		{Observation: obs("a"), PayloadSHA256: "h9"},
	}
	results := []postgres.LedgerResult{
		{Outcome: ports.LedgerNew, Entry: ports.LedgerEntry{IngestOffset: 1}},
		{Outcome: ports.LedgerDuplicate, Entry: ports.LedgerEntry{IngestOffset: 7}},
		{Outcome: ports.LedgerDuplicate, Entry: ports.LedgerEntry{IngestOffset: 1}},
		{Outcome: ports.LedgerConflict, Entry: ports.LedgerEntry{IngestOffset: 1}},
	}
	p := newPrerecorded(items, results)
	if !p.isStored(keyOf(obs("a"))) || p.isStored(keyOf(obs("b"))) {
		t.Fatal("stored set must contain only NEW keys")
	}
	if _, ok := p.take(keyOf(obs("a")), "other"); ok {
		t.Fatal("take with an unknown hash must fail")
	}
	want := []ports.LedgerOutcome{ports.LedgerNew, ports.LedgerDuplicate}
	for i, w := range want {
		r, ok := p.take(keyOf(obs("a")), "h1")
		if !ok || r.outcome != w {
			t.Fatalf("take %d = %v, %v; want %v", i, r.outcome, ok, w)
		}
	}
	if r, ok := p.take(keyOf(obs("a")), "h9"); !ok || r.outcome != ports.LedgerConflict {
		t.Fatalf("conflict take = %v, %v", r.outcome, ok)
	}
	if _, ok := p.take(keyOf(obs("a")), "h1"); ok {
		t.Fatal("results must be handed out once")
	}
	if n := p.unclaimed(); n != 1 {
		t.Fatalf("unclaimed = %d, want 1", n)
	}
	ctx := withPrerecorded(context.Background(), p)
	if prerecordedFrom(ctx) != p || prerecordedFrom(context.Background()) != nil {
		t.Fatal("context round trip")
	}
	if err := (batchObservations{}).Append(ctx, []domain.Observation{obs("a")}); err != nil {
		t.Fatalf("Append of an observation stored by the batch must not reach the store: %v", err)
	}
}

// TestPermanentAndBackoff проверяет классификацию ошибок записи и задержку
// повторной доставки.
func TestPermanentAndBackoff(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{fmt.Errorf("wrap: %w", postgres.ErrInvalidInput), true},
		{&pgconn.PgError{Code: "22021"}, true},
		{&pgconn.PgError{Code: "23514"}, true},
		{&pgconn.PgError{Code: "54000"}, true},
		{&pgconn.PgError{Code: "40001"}, false},
		{&pgconn.PgError{Code: "57P01"}, false},
		{errors.New("connection refused"), false},
		{context.DeadlineExceeded, false},
	}
	for _, c := range cases {
		if got := permanent(fmt.Errorf("batch: %w", c.err)); got != c.want {
			t.Fatalf("permanent(%v) = %v, want %v", c.err, got, c.want)
		}
	}
	steps := map[uint64]time.Duration{0: 500 * time.Millisecond, 1: 500 * time.Millisecond, 2: time.Second, 3: 2 * time.Second, 8: 30 * time.Second, 100: 30 * time.Second}
	for n, want := range steps {
		if got := backoff(n); got != want {
			t.Fatalf("backoff(%d) = %v, want %v", n, got, want)
		}
	}
}

// TestTripsFor проверяет поиск рейсов по интервалам работы: пересечение с
// окном включительно, чужой арендатор и устройство без рейсов пропускаются.
func TestTripsFor(t *testing.T) {
	base := time.Date(2026, 11, 28, 6, 0, 0, 0, time.UTC)
	w := &worker{tenant: "t1", byDevice: map[string][]tripSpan{
		"B1": {{id: "T1", start: base, end: base.Add(time.Hour)}, {id: "T2", start: base.Add(2 * time.Hour), end: base.Add(3 * time.Hour)}},
		"B2": {{id: "T3", start: base, end: base.Add(time.Hour)}},
	}}
	got := w.tripsFor([]postgres.DirtyRange{
		{TenantID: "t1", DeviceID: "B1", From: base.Add(time.Hour), To: base.Add(2 * time.Hour)},
		{TenantID: "t2", DeviceID: "B2", From: base, To: base},
		{TenantID: "t1", DeviceID: "B9", From: base, To: base},
		{TenantID: "t1", DeviceID: "B2", From: base.Add(-time.Minute), To: base.Add(-time.Second)},
	})
	if fmt.Sprint(got) != "[T1 T2]" {
		t.Fatalf("tripsFor = %v, want [T1 T2]", got)
	}
}

// TestTripSpansKinematicMargin проверяет, что восстановление по
// долговременной работе выбирает те же рейсы, что живой путь: интервал
// работы через 5 минут после окна T1 (внутри запаса кинематического фильтра
// ядра) пересчитывает T1, интервал за пределами запаса - нет.
func TestTripSpansKinematicMargin(t *testing.T) {
	base := time.Date(2026, 11, 28, 6, 0, 0, 0, time.UTC)
	a, b := domain.LatLon{Lat: 61, Lon: 69}, domain.LatLon{Lat: 61, Lon: 69.1}
	plan := domain.Plan{PlanVersion: "p1", Patterns: []domain.RoutePattern{{
		PatternID: "F", Direction: domain.DirectionForward, PlanVersion: "p1", Shape: []domain.LatLon{a, b},
		Stops: []domain.StopOccurrence{
			{Seq: 1, StopID: "S1", Name: "S1", Pos: a, PosSource: domain.PositionProvided, IsCheckpoint: true},
			{Seq: 2, StopID: "S2", Name: "S2", Pos: b, PosSource: domain.PositionProvided, IsCheckpoint: true},
		},
	}}, Trips: []domain.TripInstance{{TripID: "T1", PatternID: "F", VehicleID: "B1", ServiceDate: "2026-11-28", PlannedStart: base, PlannedEnd: base.Add(20 * time.Minute)}}}
	eng, err := engine.New(engine.Config{TenantID: "t1", Plan: plan, Policy: domain.DefaultPolicy("p", 100)})
	if err != nil {
		t.Fatal(err)
	}
	w := &worker{tenant: "t1", byDevice: tripSpans(plan, eng)}
	win, _, _ := eng.TripWindow("T1")
	near := win.End.Add(5 * time.Minute)
	if got := w.tripsFor([]postgres.DirtyRange{{TenantID: "t1", DeviceID: "B1", From: near, To: near}}); fmt.Sprint(got) != "[T1]" {
		t.Fatalf("range in the kinematic margin: tripsFor = %v, want [T1]", got)
	}
	far := win.End.Add(eng.KinematicMargin() + time.Second)
	if got := w.tripsFor([]postgres.DirtyRange{{TenantID: "t1", DeviceID: "B1", From: far, To: far}}); len(got) != 0 {
		t.Fatalf("range beyond the margin: tripsFor = %v, want none", got)
	}
}

// TestStatsStayBounded проверяет, что метрики полос не растут с числом
// обработанных сообщений: после 300 000 задержек выборка полосы не больше
// sampleCap, число и максимум точные, а перцентили равномерного
// распределения близки к истинным.
func TestStatsStayBounded(t *testing.T) {
	s := newStats(time.Now())
	lags := make([]time.Duration, 1000)
	for b := 0; b < 300; b++ {
		for i := range lags {
			lags[i] = time.Duration(b*1000+i) * time.Millisecond
		}
		s.batch("late", time.Now(), time.Millisecond, time.Millisecond, len(lags), 0, 0, 0, 0, lags)
	}
	l := s.lanes["late"]
	if len(l.lagMs.vals) > sampleCap || len(l.recordMs.vals) > sampleCap {
		t.Fatalf("samples grow without bound: lag %d record %d", len(l.lagMs.vals), len(l.recordMs.vals))
	}
	p := s.snapshot(time.Now(), 0).Lanes["late"].LagMs
	if p["count"] != 300000 || p["max"] != 299999 {
		t.Fatalf("exact count and max: %v", p)
	}
	if p50 := p["p50"]; p50 < 140000 || p50 > 160000 {
		t.Fatalf("p50 of a uniform 0..300 s sample = %v ms", p50)
	}
}

// TestSummaryReportsWorkBacklog проверяет, что отчёт рабочего процесса
// несёт невыполненную долговременную работу (число строк и возраст самой
// старой): по ним видно, что пересчёт отстаёт или завис.
func TestSummaryReportsWorkBacklog(t *testing.T) {
	path := t.TempDir() + "/stats.json"
	sum := newStats(time.Now()).snapshot(time.Now(), 0)
	sum.Backlog, sum.BacklogOldestS = 3, 12.5
	if err := writeSummary(path, sum); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got["work_backlog"] != 3.0 || got["work_backlog_oldest_s"] != 12.5 {
		t.Fatalf("summary backlog fields: %v %v", got["work_backlog"], got["work_backlog_oldest_s"])
	}
}

// TestConfigValidateAndPercentiles проверяет проверку настроек и
// перцентили отчёта по ближайшему рангу.
func TestConfigValidateAndPercentiles(t *testing.T) {
	ok := defaultConfig()
	ok.DatabaseURL, ok.NatsURL = "postgres://x", "nats://x"
	if err := ok.validate(); err != nil {
		t.Fatalf("default config: %v", err)
	}
	bad := []func(*config){
		func(c *config) { c.DatabaseURL = "" },
		func(c *config) { c.NatsURL = "" },
		func(c *config) { c.Batch = 0 },
		func(c *config) { c.LateWorkers = 0 },
		func(c *config) { c.PoolSize = 1 },
		func(c *config) { c.MaxAckPending = c.Batch - 1 },
		func(c *config) { c.AckWait = time.Millisecond },
		func(c *config) { c.IsolateAfter = 0 },
		func(c *config) { c.FaultExitAfterCommit = -1 },
		func(c *config) { c.PolicyVersion = 0 },
		func(c *config) { c.CorrectionHorizonDays = 0 },
		func(c *config) { c.CorrectionHorizonDays = 32 },
		func(c *config) { c.RelayTimeout = time.Millisecond },
	}
	for i, mutate := range bad {
		c := ok
		mutate(&c)
		if err := c.validate(); !errors.Is(err, errConfig) {
			t.Fatalf("case %d: validate = %v, want errConfig", i, err)
		}
	}
	xs := make([]float64, 0, 100)
	for i := 100; i >= 1; i-- {
		xs = append(xs, float64(i))
	}
	p := percentiles(xs)
	if p["p50"] != 50 || p["p95"] != 95 || p["p99"] != 99 || p["max"] != 100 || p["count"] != 100 {
		t.Fatalf("percentiles = %v", p)
	}
	if len(percentiles(nil)) != 0 {
		t.Fatal("percentiles of an empty sample must be empty")
	}
	if _, err := readPlan(""); !errors.Is(err, errConfig) {
		t.Fatalf("readPlan without path = %v", err)
	}
}

// TestFaultInjection проверяет точки внедрения сбоя: флаг завершает процесс
// кодом 75 ровно на N-й фиксации, ошибка точки помечает обработчик упавшим.
func TestFaultInjection(t *testing.T) {
	var codes []int
	saved := exitProcess
	exitProcess = func(code int) { codes = append(codes, code) }
	defer func() { exitProcess = saved }()
	w := &worker{log: discardLogger()}
	var n atomic.Int64
	for i := 0; i < 4; i++ {
		if err := w.fault(nil, batchInfo{ID: fmt.Sprint(i)}, &n, 3); err != nil {
			t.Fatalf("fault without hook = %v", err)
		}
	}
	if fmt.Sprint(codes) != "[75]" {
		t.Fatalf("exit codes = %v, want one exit 75 at the third commit", codes)
	}
	crash := func(b batchInfo) error {
		if b.LastSeq == 9 {
			return errors.New("boom")
		}
		return nil
	}
	if err := w.fault(crash, batchInfo{LastSeq: 8}, &n, 0); err != nil || w.crashed.Load() {
		t.Fatalf("hook before the crash point = %v, crashed %v", err, w.crashed.Load())
	}
	if err := w.fault(crash, batchInfo{LastSeq: 9}, &n, 0); !errors.Is(err, errCrash) || !w.crashed.Load() {
		t.Fatalf("hook at the crash point = %v, crashed %v", err, w.crashed.Load())
	}
	if err := w.process(context.Background(), "late", nil, false); !errors.Is(err, errCrash) {
		t.Fatalf("process after the crash = %v, want errCrash", err)
	}
}

// discardLogger возвращает журнал без вывода.
func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// TestBuildPolicyVersionAndHorizon проверяет политику рабочего процесса
// (stream-05, решение заказчика 2): версия и горизонт исправлений берутся
// из флагов, по умолчанию версия 1 и 7 суток; другие настройки под той же
// версией дают другой хеш содержания, и реестр политик отклоняет запуск.
func TestBuildPolicyVersionAndHorizon(t *testing.T) {
	cfg := defaultConfig()
	pol, err := buildPolicy(cfg)
	if err != nil || pol.Version != 1 || pol.CorrectionHorizonDays != domain.DefaultCorrectionHorizonDays || pol.TraceHoldS != 15 {
		t.Fatalf("default policy = v%d horizon %d hold %d, %v", pol.Version, pol.CorrectionHorizonDays, pol.TraceHoldS, err)
	}
	cfg.PolicyVersion, cfg.CorrectionHorizonDays, cfg.FinalizeGraceS = 3, 1, 60
	pol, err = buildPolicy(cfg)
	if err != nil || pol.Version != 3 || pol.CorrectionHorizonDays != 1 || pol.FinalizeGraceS != 60 {
		t.Fatalf("policy from flags = %+v, %v", pol, err)
	}
	for _, mutate := range []func(*config){
		func(c *config) { c.ThresholdM = 0 },
		func(c *config) { c.HoldS = -1 },
		func(c *config) { c.PolicyVersion = 0 },
		func(c *config) { c.CorrectionHorizonDays = 40 },
	} {
		c := defaultConfig()
		mutate(&c)
		if _, err := buildPolicy(c); !errors.Is(err, errConfig) {
			t.Fatalf("buildPolicy(%+v) = %v, want errConfig", c, err)
		}
	}
	reg := memstore.NewPolicies(nil)
	ctx := context.Background()
	base, _ := buildPolicy(defaultConfig())
	if err := registerPolicy(ctx, reg, base, discardLogger()); err != nil {
		t.Fatal(err)
	}
	changed := defaultConfig()
	changed.ThresholdM = 150
	other, _ := buildPolicy(changed)
	if err := registerPolicy(ctx, reg, other, discardLogger()); !errors.Is(err, errConfig) || !errors.Is(err, ports.ErrPolicyConflict) {
		t.Fatalf("changed settings under the same version = %v, want errConfig", err)
	}
}
