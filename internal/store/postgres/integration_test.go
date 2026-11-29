//go:build integration

package postgres

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

var databaseURL string

func TestMain(m *testing.M) {
	databaseURL = os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		fmt.Fprintln(os.Stderr, "integration tests need DATABASE_URL")
		os.Exit(1)
	}
	os.Exit(m.Run())
}

func newTestStore(t testing.TB) (*Store, *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	admin, err := Open(ctx, databaseURL)
	if err != nil {
		t.Fatalf("open admin pool: %v", err)
	}
	suffix := make([]byte, 6)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatal(err)
	}
	schema := "it_" + hex.EncodeToString(suffix)
	ident := pgx.Identifier{schema}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+ident); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema + ",public"
	cfg.MaxConns = 32
	pool, err := OpenConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("open test pool: %v", err)
	}
	t.Cleanup(func() {
		pool.Close()
		if _, err := admin.Exec(context.Background(), "DROP SCHEMA "+ident+" CASCADE"); err != nil {
			t.Errorf("drop schema %s: %v", schema, err)
		}
		admin.Close()
	})
	migs, err := Migrations()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewMigrator(pool, migs).Up(ctx); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	return New(pool), pool
}

func ptr[T any](v T) *T { return &v }

func fixtureObservation(eventID string, eventTime time.Time) domain.Observation {
	return domain.Observation{
		TenantID:       "t1",
		SourceID:       "ctrl-rzv",
		DeviceID:       "bus-1",
		EventID:        eventID,
		EventIDKind:    domain.EventIDFingerprint,
		DeviceTimeRaw:  eventTime.Format("2006-01-02 15:04:05"),
		EventTime:      eventTime,
		ReceivedAt:     time.Date(2026, 11, 28, 8, 0, 0, 123456000, time.UTC),
		IngestOffset:   10,
		Pos:            &domain.LatLon{Lat: 61.0042, Lon: 69.0019},
		SpeedMps:       ptr(8.5),
		BearingDeg:     ptr(271.0),
		Flags:          []domain.QualityFlag{domain.FlagAltitudeUnavailable},
		QualityVersion: "q1",
		RawRef:         "case1.csv#L2",
	}
}

func count(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("count %q: %v", sql, err)
	}
	return n
}

// TestMigratorUpDownAndDrift проверяет повторный Up без изменений, откат
// Down по одной версии с удалением объектов каждой миграции, откат
// оставшихся, повторное применение и обнаружение неизвестной или
// изменённой миграции в базе.
func TestMigratorUpDownAndDrift(t *testing.T) {
	ctx := context.Background()
	_, pool := newTestStore(t)
	migs, err := Migrations()
	if err != nil {
		t.Fatal(err)
	}
	m := NewMigrator(pool, migs)
	if done, err := m.Up(ctx); err != nil || len(done) != 0 {
		t.Fatalf("second Up = %v, %v; want no migrations", done, err)
	}
	status, err := m.Status(ctx)
	if err != nil || len(status) != len(migs) || status[0].AppliedAt.IsZero() {
		t.Fatalf("Status = %+v, %v", status, err)
	}
	table := func(name string) func() bool {
		return func() bool {
			var reg *string
			if err := pool.QueryRow(ctx, "SELECT to_regclass(current_schema() || '.' || $1)::text", name).Scan(&reg); err != nil {
				t.Fatal(err)
			}
			return reg == nil
		}
	}
	column := func(tbl, col string) func() bool {
		return func() bool {
			return count(t, pool, "SELECT count(*) FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = $1 AND column_name = $2", tbl, col) == 0
		}
	}
	steps := []struct {
		name    string
		removed func() bool
	}{
		{"outbox_retention", table("storage_settings")},
		{"assignments", table("vehicle_assignments")},
		{"registry", table("plan_versions")},
		{"evidence_chain", column("observations", "source_event_id")},
		{"roles_evidence", table("audit_log")},
		{"revision_tenant", column("verdict_revisions", "tenant_id")},
		{"dirty_ranges", table("dirty_ranges")},
	}
	if len(steps) != len(migs)-1 {
		t.Fatalf("test covers %d migrations, embedded %d: add a step for the new migration", len(steps)+1, len(migs))
	}
	for i, st := range steps {
		done, err := m.Down(ctx, 1)
		if err != nil || len(done) != 1 || done[0].Name != st.name {
			t.Fatalf("Down #%d = %v, %v; want %s", i+1, done, err, st.name)
		}
		if !st.removed() {
			t.Fatalf("objects of %s remain after Down", st.name)
		}
	}
	if done, err := m.Down(ctx, 5); err != nil || len(done) != 1 {
		t.Fatalf("Down(5) on remaining = %v, %v", done, err)
	}
	if !table("verdict_revisions")() {
		t.Fatal("verdict_revisions remains after reverting the core migration")
	}
	if done, err := m.Up(ctx); err != nil || len(done) != len(migs) {
		t.Fatalf("Up after Down = %v, %v", done, err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO schema_migrations (version, name, checksum) VALUES (9999, 'future', 'x')"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Up(ctx); !errors.Is(err, ErrMigrationDrift) {
		t.Fatalf("Up with unknown applied version = %v, want ErrMigrationDrift", err)
	}
	if _, err := pool.Exec(ctx, "DELETE FROM schema_migrations WHERE version = 9999"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "UPDATE schema_migrations SET checksum = 'changed' WHERE version = $1", migs[0].Version); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Up(ctx); !errors.Is(err, ErrMigrationDrift) {
		t.Fatalf("Up with changed checksum = %v, want ErrMigrationDrift", err)
	}
}

// TestRecordDuplicateKeepsFirstEntry проверяет L03: повтор того же ключа с
// тем же payload после окна брокера даёт DUPLICATE с исходной записью,
// время и позиция первого приёма не меняются, наблюдение в истории одно,
// а каждая доставка сохранена в сырье.
func TestRecordDuplicateKeepsFirstEntry(t *testing.T) {
	ctx := context.Background()
	st, pool := newTestStore(t)
	o := fixtureObservation("fp:dup", time.Date(2026, 11, 28, 5, 0, 0, 0, time.UTC))
	outcome, first, err := st.Record(ctx, o, "sha-a", []byte(`{"p":1}`))
	if err != nil || outcome != ports.LedgerNew {
		t.Fatalf("first Record = %s, %v", outcome, err)
	}
	want := ports.LedgerEntry{TenantID: "t1", SourceID: "ctrl-rzv", EventID: "fp:dup", PayloadSHA256: "sha-a",
		FirstReceivedAt: o.ReceivedAt, IngestOffset: 10}
	if d := cmp.Diff(want, first); d != "" {
		t.Fatalf("first entry (-want +got):\n%s", d)
	}
	again := o
	again.ReceivedAt = o.ReceivedAt.Add(2 * time.Hour)
	again.IngestOffset = 99
	outcome, second, err := st.Record(ctx, again, "sha-a", []byte(`{"p":1}`))
	if err != nil || outcome != ports.LedgerDuplicate {
		t.Fatalf("second Record = %s, %v", outcome, err)
	}
	if d := cmp.Diff(first, second); d != "" {
		t.Fatalf("duplicate must return the original entry (-first +second):\n%s", d)
	}
	got, err := st.Range(ctx, "t1", "bus-1", o.EventTime, o.EventTime)
	if err != nil {
		t.Fatal(err)
	}
	if d := cmp.Diff([]domain.Observation{o}, got); d != "" {
		t.Fatalf("history (-want +got):\n%s", d)
	}
	if n := count(t, pool, "SELECT count(*) FROM raw_telemetry WHERE event_id = 'fp:dup'"); n != 2 {
		t.Errorf("raw deliveries = %d, want 2", n)
	}
	if n := count(t, pool, "SELECT count(*) FROM dedup_ledger"); n != 1 {
		t.Errorf("ledger rows = %d, want 1", n)
	}
}

// TestRecordConflictQuarantined проверяет L04: тот же ключ с другим payload
// сохраняется в карантин без замены исходной записи и наблюдения; повтор
// того же конфликта не создаёт второй записи карантина.
func TestRecordConflictQuarantined(t *testing.T) {
	ctx := context.Background()
	st, pool := newTestStore(t)
	o := fixtureObservation("fp:conf", time.Date(2026, 11, 28, 5, 1, 0, 0, time.UTC))
	if outcome, _, err := st.Record(ctx, o, "sha-a", []byte("a")); err != nil || outcome != ports.LedgerNew {
		t.Fatalf("Record original = %s, %v", outcome, err)
	}
	changed := o
	changed.Pos = &domain.LatLon{Lat: 61.5, Lon: 69.5}
	changed.ReceivedAt = o.ReceivedAt.Add(time.Minute)
	for i := 0; i < 2; i++ {
		outcome, entry, err := st.Record(ctx, changed, "sha-b", []byte("b"))
		if err != nil || outcome != ports.LedgerConflict {
			t.Fatalf("Record conflicting #%d = %s, %v", i, outcome, err)
		}
		if entry.PayloadSHA256 != "sha-a" || !entry.FirstReceivedAt.Equal(o.ReceivedAt) {
			t.Fatalf("conflict must return the original entry, got %+v", entry)
		}
	}
	if outcome, _, err := st.Record(ctx, changed, "sha-c", []byte("c")); err != nil || outcome != ports.LedgerConflict {
		t.Fatalf("Record third payload = %s, %v", outcome, err)
	}
	conflicts, err := st.OpenConflicts(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(conflicts) != 2 {
		t.Fatalf("open conflicts = %d, want 2: %+v", len(conflicts), conflicts)
	}
	c := conflicts[0]
	if c.EventID != "fp:conf" || c.PayloadSHA256 != "sha-b" || c.OriginalPayloadSHA256 != "sha-a" ||
		c.Status != "OPEN" || !c.ReceivedAt.Equal(changed.ReceivedAt) || c.RawID == 0 {
		t.Errorf("conflict = %+v", c)
	}
	got, err := st.Range(ctx, "t1", "bus-1", o.EventTime, o.EventTime)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || *got[0].Pos != *o.Pos {
		t.Fatalf("history must keep the original observation, got %+v", got)
	}
	if n := count(t, pool, "SELECT count(*) FROM raw_telemetry WHERE event_id = 'fp:conf'"); n != 4 {
		t.Errorf("raw deliveries = %d, want 4", n)
	}
}

// TestRecordConcurrentSameKey проверяет, что конкурентные Record одного
// ключа дают ровно один NEW, остальные - DUPLICATE с той же записью, а при
// конкурентной доставке двух разных payload проигравший попадает в
// карантин один раз.
func TestRecordConcurrentSameKey(t *testing.T) {
	ctx := context.Background()
	st, pool := newTestStore(t)
	const workers = 24
	run := func(eventID string, sha func(i int) string) ([]ports.LedgerOutcome, []ports.LedgerEntry) {
		o := fixtureObservation(eventID, time.Date(2026, 11, 28, 5, 2, 0, 0, time.UTC))
		outcomes := make([]ports.LedgerOutcome, workers)
		entries := make([]ports.LedgerEntry, workers)
		errs := make([]error, workers)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				x := o
				x.ReceivedAt = o.ReceivedAt.Add(time.Duration(i) * time.Millisecond)
				x.IngestOffset = int64(100 + i)
				<-start
				outcomes[i], entries[i], errs[i] = st.Record(ctx, x, sha(i), []byte(sha(i)))
			}(i)
		}
		close(start)
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("worker %d: %v", i, err)
			}
		}
		return outcomes, entries
	}

	outcomes, entries := run("fp:race", func(int) string { return "sha-a" })
	tally := map[ports.LedgerOutcome]int{}
	for i, o := range outcomes {
		tally[o]++
		if d := cmp.Diff(entries[0], entries[i]); d != "" {
			t.Errorf("worker %d entry differs (-0 +i):\n%s", i, d)
		}
	}
	if tally[ports.LedgerNew] != 1 || tally[ports.LedgerDuplicate] != workers-1 {
		t.Fatalf("outcomes = %v, want 1 NEW and %d DUPLICATE", tally, workers-1)
	}
	if n := count(t, pool, "SELECT count(*) FROM observations WHERE event_id = 'fp:race'"); n != 1 {
		t.Errorf("observations = %d, want 1", n)
	}
	if n := count(t, pool, "SELECT count(*) FROM raw_telemetry WHERE event_id = 'fp:race'"); n != workers {
		t.Errorf("raw deliveries = %d, want %d", n, workers)
	}

	outcomes, entries = run("fp:race2", func(i int) string { return []string{"sha-x", "sha-y"}[i%2] })
	tally = map[ports.LedgerOutcome]int{}
	for _, o := range outcomes {
		tally[o]++
	}
	winner := entries[0].PayloadSHA256
	if tally[ports.LedgerNew] != 1 || tally[ports.LedgerDuplicate] != workers/2-1 || tally[ports.LedgerConflict] != workers/2 {
		t.Fatalf("mixed outcomes = %v (winner %s)", tally, winner)
	}
	if n := count(t, pool, "SELECT count(*) FROM ledger_conflicts WHERE event_id = 'fp:race2'"); n != 1 {
		t.Errorf("quarantine rows = %d, want 1", n)
	}
}

// TestRecordAssignsOffsetAndRejectsInvalid проверяет назначение позиции
// приёма из последовательности при IngestOffset = 0 и отказ без записи при
// нарушении контракта.
func TestRecordAssignsOffsetAndRejectsInvalid(t *testing.T) {
	ctx := context.Background()
	st, pool := newTestStore(t)
	base := time.Date(2026, 11, 28, 5, 3, 0, 0, time.UTC)
	var offsets []int64
	for i, id := range []string{"fp:o1", "fp:o2"} {
		o := fixtureObservation(id, base.Add(time.Duration(i)*time.Second))
		o.IngestOffset = 0
		outcome, entry, err := st.Record(ctx, o, "sha-"+id, nil)
		if err != nil || outcome != ports.LedgerNew || entry.IngestOffset <= 0 {
			t.Fatalf("Record %s = %s, %+v, %v", id, outcome, entry, err)
		}
		offsets = append(offsets, entry.IngestOffset)
	}
	if offsets[1] <= offsets[0] {
		t.Errorf("assigned offsets %v are not increasing", offsets)
	}
	got, err := st.Range(ctx, "t1", "bus-1", base, base.Add(time.Second))
	if err != nil || len(got) != 2 || got[0].IngestOffset != offsets[0] || got[1].IngestOffset != offsets[1] {
		t.Fatalf("history offsets = %+v, %v; want %v", got, err, offsets)
	}

	tests := []struct {
		name   string
		mutate func(*domain.Observation)
		sha    string
	}{
		{"empty tenant", func(o *domain.Observation) { o.TenantID = "" }, "s"},
		{"empty event", func(o *domain.Observation) { o.EventID = "" }, "s"},
		{"empty device", func(o *domain.Observation) { o.DeviceID = "" }, "s"},
		{"zero received_at", func(o *domain.Observation) { o.ReceivedAt = time.Time{} }, "s"},
		{"empty payload hash", func(*domain.Observation) {}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			o := fixtureObservation("fp:bad", base)
			tc.mutate(&o)
			if _, _, err := st.Record(ctx, o, tc.sha, []byte("x")); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("Record = %v, want ErrInvalidInput", err)
			}
		})
	}
	if n := count(t, pool, "SELECT count(*) FROM raw_telemetry"); n != 2 {
		t.Errorf("raw rows = %d, want 2 (invalid input must not be stored)", n)
	}
}

// TestAppendRangeOrderAndRoundTrip проверяет порядок Range (event_time,
// source_seq с NULL в конце, event_id побайтово), включительные границы,
// игнорирование повторов ключа, исключение наблюдений без времени и полное
// сохранение полей наблюдения.
func TestAppendRangeOrderAndRoundTrip(t *testing.T) {
	ctx := context.Background()
	st, _ := newTestStore(t)
	t0 := time.Date(2026, 11, 28, 5, 10, 0, 0, time.UTC)
	mk := func(id string, at time.Time, seq *int64) domain.Observation {
		o := fixtureObservation(id, at)
		o.SourceSeq = seq
		return o
	}
	rich := mk("e-rich", t0.Add(-500*time.Millisecond), ptr[int64](7))
	rich.EventIDKind = domain.EventIDSource
	rich.AltitudeM = ptr(41.5)
	rich.AccuracyM = ptr(3.2)
	rich.Flags = []domain.QualityFlag{domain.FlagSpeedInvalid, domain.FlagAltitudeNotEvaluated}
	rich.SpeedMps = nil
	invalidPos := mk("e-late", t0.Add(30*time.Second), nil)
	invalidPos.Pos = nil
	invalidPos.Flags = []domain.QualityFlag{domain.FlagCoordInvalid}
	noTime := mk("e-notime", time.Time{}, nil)
	noTime.EventTime = time.Time{}
	noTime.Flags = []domain.QualityFlag{domain.FlagTimeUnconfirmedTZ}
	otherDevice := mk("e-other", t0, nil)
	otherDevice.DeviceID = "bus-2"
	seq2 := mk("e-b", t0, ptr[int64](2))
	seq1 := mk("e-z", t0, ptr[int64](1))
	nilLower := mk("e-a", t0, nil)
	nilUpper := mk("e-B", t0, nil)
	outside := mk("e-out", t0.Add(5*time.Minute), nil)
	dupOfSeq2 := seq2
	dupOfSeq2.SpeedMps = ptr(99.0)

	batch := []domain.Observation{outside, nilLower, invalidPos, seq2, noTime, otherDevice, nilUpper, rich, seq1, dupOfSeq2}
	if err := st.Append(ctx, batch); err != nil {
		t.Fatalf("Append: %v", err)
	}
	if err := st.Append(ctx, batch); err != nil {
		t.Fatalf("repeated Append: %v", err)
	}
	got, err := st.Range(ctx, "t1", "bus-1", rich.EventTime, invalidPos.EventTime)
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.Observation{rich, seq1, seq2, nilUpper, nilLower, invalidPos}
	if d := cmp.Diff(want, got); d != "" {
		t.Fatalf("Range (-want +got):\n%s", d)
	}
	if got, err := st.Range(ctx, "t1", "bus-1", t0.Add(time.Minute), t0); err != nil || len(got) != 0 {
		t.Fatalf("Range with from > to = %v, %v", got, err)
	}
	if got, err := st.Range(ctx, "t1", "bus-2", t0, t0); err != nil || len(got) != 1 || got[0].EventID != "e-other" {
		t.Fatalf("Range other device = %v, %v", got, err)
	}
}

// TestAppendIsAtomic проверяет, что ошибка базы на одном наблюдении пачки
// откатывает всю пачку.
func TestAppendIsAtomic(t *testing.T) {
	ctx := context.Background()
	st, _ := newTestStore(t)
	t0 := time.Date(2026, 11, 28, 5, 20, 0, 0, time.UTC)
	good := fixtureObservation("e-good", t0)
	bad := fixtureObservation("e-bad", t0.Add(time.Second))
	bad.RawRef = "nul\x00byte"
	if err := st.Append(ctx, []domain.Observation{good, bad}); err == nil {
		t.Fatal("Append with NUL byte succeeded, want error")
	}
	got, err := st.Range(ctx, "t1", "bus-1", t0, t0.Add(time.Second))
	if err != nil || len(got) != 0 {
		t.Fatalf("history after failed Append = %v, %v; want empty", got, err)
	}
	if err := st.Append(ctx, []domain.Observation{{TenantID: "t1"}}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("Append invalid = %v, want ErrInvalidInput", err)
	}
}

// TestAppendOnlyTables проверяет, что сырьё, журнал и ревизии вердиктов
// нельзя изменить или удалить.
func TestAppendOnlyTables(t *testing.T) {
	ctx := context.Background()
	st, pool := newTestStore(t)
	o := fixtureObservation("fp:imm", time.Date(2026, 11, 28, 5, 30, 0, 0, time.UTC))
	if _, _, err := st.Record(ctx, o, "sha", []byte("raw")); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Commit(ctx, fixtureVerdict("trip-imm", domain.TriUnknown), 0); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		"UPDATE raw_telemetry SET payload = 'x'",
		"DELETE FROM raw_telemetry",
		"UPDATE dedup_ledger SET payload_sha256 = 'x'",
		"DELETE FROM dedup_ledger",
		"UPDATE verdict_revisions SET result = 'PASS'",
		"DELETE FROM verdict_revisions",
	} {
		_, err := pool.Exec(ctx, sql)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23000" {
			t.Errorf("%s: error = %v, want SQLSTATE 23000", sql, err)
		}
	}
}

func fixtureVerdict(tripID string, result domain.Tri) domain.Verdict {
	planned := time.Date(2026, 11, 28, 5, 0, 0, 0, time.UTC)
	actual := planned.Add(95*time.Second + 250*time.Millisecond)
	return domain.Verdict{
		TripID:           tripID,
		TenantID:         "t1",
		PatternID:        "syn-route-1-forward",
		PlanVersion:      "plan-1",
		PolicyID:         "default",
		PolicyVersion:    1,
		AlgorithmVersion: "rc-1",
		Lifecycle:        domain.LifecycleInProgress,
		Status:           domain.StatusProvisional,
		Result:           result,
		ReasonCodes:      []string{},
		A:                domain.Criterion{Enabled: true, State: domain.TriPass},
		B:                domain.Criterion{Enabled: true, State: domain.TriUnknown, Reasons: []string{"PENDING"}},
		C:                domain.Criterion{Enabled: true, State: domain.TriPass},
		Combined:         domain.TriPass,
		StopCounts:       domain.StopCounts{Total: 10, Visited: 3, OnTime: 3, Required: 5},
		Stops: []domain.StopVisit{{
			Seq: 1, StopID: "s1", Name: "Stop 1", IsCheckpoint: true, Status: domain.VisitOnTime,
			PlannedTime: &planned, ActualTime: &actual, DeltaS: ptr(95), MinDistanceM: ptr(12.5),
			Evidence: []string{"fp:1"},
		}},
		Violations: []domain.Event{{
			ID: "ev-1", Type: domain.EventLongDwell, TripID: tripID,
			Start:             domain.TimeBound{Earliest: planned, Latest: planned.Add(5 * time.Second)},
			End:               domain.TimeBound{Earliest: actual, Latest: actual.Add(7 * time.Second)},
			ObservedDurationS: 310.5, MaxDurationS: 322, RouteFromM: ptr(120.25), Confirmed: true,
		}},
		Coverage: domain.Coverage{TotalPoints: 40, UsablePoints: 39, ObservedS: 900, GapCount: 0,
			FirstEventTime: planned, LastEventTime: actual, LastReceivedAt: actual.Add(3 * time.Second)},
		InputRevision:  42,
		InputWatermark: actual,
		EvaluatedAt:    actual.Add(time.Second + 7*time.Nanosecond),
	}
}

// TestCommitCompareAndSwap проверяет CAS ревизий: первая ревизия при
// expectedLatest = 0, конфликт при устаревшем и забегающем ожидании,
// цепочку Supersedes, неизменность сохранённого вердикта, порядок History и
// уведомления outbox.
func TestCommitCompareAndSwap(t *testing.T) {
	ctx := context.Background()
	st, _ := newTestStore(t)
	v1 := fixtureVerdict("trip-1", domain.TriUnknown)
	r1, err := st.Commit(ctx, v1, 0)
	if err != nil || r1.Revision != 1 || r1.Supersedes != nil {
		t.Fatalf("Commit #1 = rev %d supersedes %v, %v", r1.Revision, r1.Supersedes, err)
	}
	for _, expected := range []int{0, 2, 7} {
		if _, err := st.Commit(ctx, v1, expected); !errors.Is(err, ports.ErrRevisionConflict) {
			t.Fatalf("Commit with expected %d at latest 1 = %v, want ErrRevisionConflict", expected, err)
		}
	}
	v2 := fixtureVerdict("trip-1", domain.TriPass)
	v2.ChangeReason = "late data"
	r2, err := st.Commit(ctx, v2, 1)
	if err != nil || r2.Revision != 2 || r2.Supersedes == nil || *r2.Supersedes != 1 {
		t.Fatalf("Commit #2 = %+v, %v", r2, err)
	}
	v3 := fixtureVerdict("trip-1", domain.TriFail)
	v3.Lifecycle, v3.Status = domain.LifecycleFinished, domain.StatusFinal
	v3.ReasonCodes = []string{domain.ReasonInsufficientEvidence}
	if _, err := st.Commit(ctx, v3, 1); !errors.Is(err, ports.ErrRevisionConflict) {
		t.Fatalf("stale Commit = %v, want ErrRevisionConflict", err)
	}
	r3, err := st.Commit(ctx, v3, 2)
	if err != nil || r3.Revision != 3 || *r3.Supersedes != 2 {
		t.Fatalf("Commit #3 = %+v, %v", r3, err)
	}
	latest, ok, err := st.Latest(ctx, "t1", "trip-1")
	if err != nil || !ok {
		t.Fatalf("Latest = %v, %v", ok, err)
	}
	if d := cmp.Diff(r3, latest); d != "" {
		t.Fatalf("Latest (-committed +stored):\n%s", d)
	}
	history, err := st.History(ctx, "t1", "trip-1")
	if err != nil {
		t.Fatal(err)
	}
	if d := cmp.Diff([]domain.Verdict{r1, r2, r3}, history); d != "" {
		t.Fatalf("History (-want +got):\n%s", d)
	}
	if _, ok, err := st.Latest(ctx, "t1", "trip-none"); err != nil || ok {
		t.Fatalf("Latest of unknown trip = %v, %v", ok, err)
	}
	if h, err := st.History(ctx, "t1", "trip-none"); err != nil || len(h) != 0 {
		t.Fatalf("History of unknown trip = %v, %v", h, err)
	}

	pending, err := st.PendingOutbox(ctx, 10)
	if err != nil || len(pending) != 3 {
		t.Fatalf("PendingOutbox = %d, %v; want 3", len(pending), err)
	}
	for i, m := range pending {
		var n ports.Notification
		if err := json.Unmarshal(m.Payload, &n); err != nil {
			t.Fatal(err)
		}
		if m.Topic != TopicTripRevised || n.Kind != "trip.revised" || n.TripID != "trip-1" || n.Version != int64(i+1) {
			t.Errorf("outbox[%d] = %s %+v", i, m.Topic, n)
		}
	}
	ids := []int64{pending[0].ID, pending[1].ID, pending[2].ID}
	at := time.Date(2026, 11, 28, 6, 0, 0, 0, time.UTC)
	if n, err := st.MarkPublished(ctx, ids, at); err != nil || n != 3 {
		t.Fatalf("MarkPublished = %d, %v", n, err)
	}
	if n, err := st.MarkPublished(ctx, ids, at); err != nil || n != 0 {
		t.Fatalf("second MarkPublished = %d, %v; want 0", n, err)
	}
	if pending, err := st.PendingOutbox(ctx, 10); err != nil || len(pending) != 0 {
		t.Fatalf("PendingOutbox after publish = %d, %v", len(pending), err)
	}
}

// TestCommitConcurrentSingleWinner проверяет, что из конкурентных Commit с
// одинаковым expectedLatest успешен ровно один, а номера ревизий идут без
// пропусков.
func TestCommitConcurrentSingleWinner(t *testing.T) {
	ctx := context.Background()
	st, _ := newTestStore(t)
	const workers = 16
	for expected := 0; expected < 3; expected++ {
		var wg sync.WaitGroup
		var mu sync.Mutex
		wins, conflicts := 0, 0
		start := make(chan struct{})
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, err := st.Commit(ctx, fixtureVerdict("trip-race", domain.TriUnknown), expected)
				mu.Lock()
				defer mu.Unlock()
				switch {
				case err == nil:
					wins++
				case errors.Is(err, ports.ErrRevisionConflict):
					conflicts++
				default:
					t.Errorf("Commit: %v", err)
				}
			}()
		}
		close(start)
		wg.Wait()
		if wins != 1 || conflicts != workers-1 {
			t.Fatalf("expected %d: wins %d conflicts %d", expected, wins, conflicts)
		}
	}
	history, err := st.History(ctx, "t1", "trip-race")
	if err != nil || len(history) != 3 {
		t.Fatalf("History = %d, %v", len(history), err)
	}
	for i, v := range history {
		if v.Revision != i+1 {
			t.Errorf("history[%d].Revision = %d", i, v.Revision)
		}
	}
}

// TestRevisionsIsolatedByTenant проверяет, что цепочка ревизий в базе
// принадлежит паре (арендатор, рейс): одинаковый рейс двух арендаторов
// получает две цепочки с ревизией 1, чтение одного арендатора не видит
// ревизий другого, а вердикт без арендатора отклоняется без записи.
func TestRevisionsIsolatedByTenant(t *testing.T) {
	ctx := context.Background()
	st, _ := newTestStore(t)
	a := fixtureVerdict("trip-shared", domain.TriPass)
	b := fixtureVerdict("trip-shared", domain.TriFail)
	b.TenantID = "t2"
	if r, err := st.Commit(ctx, a, 0); err != nil || r.Revision != 1 {
		t.Fatalf("tenant t1 commit = %+v, %v", r, err)
	}
	if r, err := st.Commit(ctx, b, 0); err != nil || r.Revision != 1 || r.Supersedes != nil {
		t.Fatalf("tenant t2 must start its own chain: %+v, %v", r, err)
	}
	if got, ok, err := st.Latest(ctx, "t1", "trip-shared"); err != nil || !ok || got.TenantID != "t1" || got.Result != domain.TriPass {
		t.Fatalf("tenant t1 latest = %+v, %v, %v", got, ok, err)
	}
	if h, err := st.History(ctx, "t2", "trip-shared"); err != nil || len(h) != 1 || h[0].TenantID != "t2" {
		t.Fatalf("tenant t2 history = %+v, %v", h, err)
	}
	none := fixtureVerdict("trip-no-tenant", domain.TriPass)
	none.TenantID = ""
	if _, err := st.Commit(ctx, none, 0); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("verdict without tenant = %v, want ErrInvalidInput", err)
	}
}

// TestRevisionTenantBackfill проверяет миграцию 0003 на данных, записанных
// до неё: ревизии получают арендатора из payload (без арендатора в payload -
// default), цепочки читаются по паре (арендатор, рейс), а запрет изменения
// таблицы после миграции снова действует.
func TestRevisionTenantBackfill(t *testing.T) {
	ctx := context.Background()
	st, pool := newTestStore(t)
	migs, err := Migrations()
	if err != nil {
		t.Fatal(err)
	}
	m := NewMigrator(pool, migs)
	back := 0
	for i, mig := range migs {
		if mig.Name == "revision_tenant" {
			back = len(migs) - i
		}
	}
	if done, err := m.Down(ctx, back); err != nil || len(done) != back || done[back-1].Name != "revision_tenant" {
		t.Fatalf("Down(%d) = %v, %v", back, done, err)
	}
	insert := `INSERT INTO verdict_revisions (trip_id, revision, supersedes, lifecycle, status, result, input_revision, evaluated_at, payload)
VALUES ($1, $2, $3, 'IN_PROGRESS', 'PROVISIONAL', 'UNKNOWN', 1, now(), $4::jsonb)`
	rows := []struct {
		trip       string
		revision   int
		supersedes *int
		payload    string
	}{
		{"old-t1", 1, nil, `{"trip_id":"old-t1","tenant_id":"t1","revision":1}`},
		{"old-t1", 2, ptr(1), `{"trip_id":"old-t1","tenant_id":"t1","revision":2}`},
		{"old-legacy", 1, nil, `{"trip_id":"old-legacy","tenant_id":"","revision":1}`},
	}
	for _, r := range rows {
		if _, err := pool.Exec(ctx, insert, r.trip, r.revision, r.supersedes, r.payload); err != nil {
			t.Fatalf("insert %s/%d: %v", r.trip, r.revision, err)
		}
	}
	if done, err := m.Up(ctx); err != nil || len(done) != back {
		t.Fatalf("Up = %v, %v", done, err)
	}
	if h, err := st.History(ctx, "t1", "old-t1"); err != nil || len(h) != 2 {
		t.Fatalf("t1 chain after backfill = %+v, %v", h, err)
	}
	if _, ok, err := st.Latest(ctx, "default", "old-legacy"); err != nil || !ok {
		t.Fatalf("legacy revision without tenant must belong to default: %v %v", ok, err)
	}
	if n := count(t, pool, "SELECT count(*) FROM verdict_revisions WHERE tenant_id = 't1'"); n != 2 {
		t.Fatalf("t1 rows = %d, want 2", n)
	}
	if _, err := pool.Exec(ctx, "UPDATE verdict_revisions SET result = 'PASS'"); err == nil {
		t.Fatal("append-only trigger is not active after the migration")
	}
}

// TestCommitRejectsInvalidVerdict проверяет отказ без записи для
// окончательного вердикта без итога и отрицательной ожидаемой ревизии.
func TestCommitRejectsInvalidVerdict(t *testing.T) {
	ctx := context.Background()
	st, _ := newTestStore(t)
	v := fixtureVerdict("trip-bad", domain.TriUnknown)
	v.Lifecycle, v.Status = domain.LifecycleFinished, domain.StatusFinal
	if _, err := st.Commit(ctx, v, 0); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("FINAL UNKNOWN = %v, want ErrInvalidInput", err)
	}
	if _, err := st.Commit(ctx, fixtureVerdict("trip-bad", domain.TriPass), -1); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("negative expected = %v, want ErrInvalidInput", err)
	}
	if h, err := st.History(ctx, "t1", "trip-bad"); err != nil || len(h) != 0 {
		t.Fatalf("History = %v, %v; want empty", h, err)
	}
}

// TestRecordBatchOutcomesInInputOrder проверяет, что RecordBatch возвращает
// итоги в порядке входа, обрабатывает повтор и конфликт ключа внутри пачки
// как повторную доставку и не сохраняет ничего при ошибке контракта.
func TestRecordBatchOutcomesInInputOrder(t *testing.T) {
	ctx := context.Background()
	st, pool := newTestStore(t)
	t0 := time.Date(2026, 11, 28, 5, 40, 0, 0, time.UTC)
	k1 := fixtureObservation("fp:k1", t0)
	k2 := fixtureObservation("fp:k2", t0.Add(time.Second))
	k3 := fixtureObservation("fp:k3", t0.Add(2*time.Second))
	k1Late := k1
	k1Late.ReceivedAt = k1.ReceivedAt.Add(time.Minute)
	items := []LedgerItem{
		{Observation: k3, PayloadSHA256: "sha-3", Raw: []byte("3")},
		{Observation: k1, PayloadSHA256: "sha-1", Raw: []byte("1")},
		{Observation: k2, PayloadSHA256: "sha-2", Raw: []byte("2")},
		{Observation: k1Late, PayloadSHA256: "sha-1", Raw: []byte("1")},
		{Observation: k1Late, PayloadSHA256: "sha-1b", Raw: []byte("1b")},
	}
	res, err := st.RecordBatch(ctx, items)
	if err != nil {
		t.Fatal(err)
	}
	want := []ports.LedgerOutcome{ports.LedgerNew, ports.LedgerNew, ports.LedgerNew, ports.LedgerDuplicate, ports.LedgerConflict}
	for i, r := range res {
		if r.Outcome != want[i] {
			t.Errorf("item %d outcome = %s, want %s", i, r.Outcome, want[i])
		}
		if r.Entry.EventID != items[i].Observation.EventID {
			t.Errorf("item %d entry is for %s", i, r.Entry.EventID)
		}
	}
	if !res[3].Entry.FirstReceivedAt.Equal(k1.ReceivedAt) || res[4].Entry.PayloadSHA256 != "sha-1" {
		t.Errorf("duplicate/conflict must return the first entry: %+v %+v", res[3].Entry, res[4].Entry)
	}
	if n := count(t, pool, "SELECT count(*) FROM observations"); n != 3 {
		t.Errorf("observations = %d, want 3", n)
	}
	if n := count(t, pool, "SELECT count(*) FROM ledger_conflicts"); n != 1 {
		t.Errorf("conflicts = %d, want 1", n)
	}
	bad := fixtureObservation("fp:k4", t0)
	bad.DeviceID = ""
	if _, err := st.RecordBatch(ctx, []LedgerItem{{Observation: fixtureObservation("fp:k5", t0), PayloadSHA256: "s"}, {Observation: bad, PayloadSHA256: "s"}}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("RecordBatch with invalid item = %v, want ErrInvalidInput", err)
	}
	if n := count(t, pool, "SELECT count(*) FROM raw_telemetry"); n != 5 {
		t.Errorf("raw rows = %d, want 5 (rejected batch must not be stored)", n)
	}
}

// TestRecordBatchConcurrentOverlappingKeys проверяет, что конкурентные пачки
// с одинаковыми ключами в разном порядке не взаимоблокируются и дают ровно
// один NEW на ключ.
func TestRecordBatchConcurrentOverlappingKeys(t *testing.T) {
	ctx := context.Background()
	st, pool := newTestStore(t)
	const workers, keys = 8, 60
	t0 := time.Date(2026, 11, 28, 5, 50, 0, 0, time.UTC)
	var wg sync.WaitGroup
	var mu sync.Mutex
	news := map[string]int{}
	start := make(chan struct{})
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			items := make([]LedgerItem, keys)
			for k := 0; k < keys; k++ {
				idx := (k*7 + w*13) % keys
				if w%2 == 1 {
					idx = keys - 1 - idx
				}
				o := fixtureObservation(fmt.Sprintf("fp:ov%02d", idx), t0.Add(time.Duration(idx)*time.Second))
				o.ReceivedAt = o.ReceivedAt.Add(time.Duration(w) * time.Millisecond)
				items[k] = LedgerItem{Observation: o, PayloadSHA256: fmt.Sprintf("sha-%02d", idx), Raw: []byte("x")}
			}
			<-start
			res, err := st.RecordBatch(ctx, items)
			if err != nil {
				t.Errorf("worker %d: %v", w, err)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			for i, r := range res {
				switch r.Outcome {
				case ports.LedgerNew:
					news[items[i].Observation.EventID]++
				case ports.LedgerDuplicate:
				default:
					t.Errorf("worker %d item %d outcome %s", w, i, r.Outcome)
				}
			}
		}(w)
	}
	close(start)
	wg.Wait()
	if len(news) != keys {
		t.Fatalf("keys with NEW = %d, want %d", len(news), keys)
	}
	for k, n := range news {
		if n != 1 {
			t.Errorf("key %s got %d NEW outcomes", k, n)
		}
	}
	if n := count(t, pool, "SELECT count(*) FROM observations"); n != keys {
		t.Errorf("observations = %d, want %d", n, keys)
	}
}
