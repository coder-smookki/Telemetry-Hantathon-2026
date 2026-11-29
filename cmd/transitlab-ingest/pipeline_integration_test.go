//go:build integration

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"transitlab/internal/bus"
	"transitlab/internal/bus/busload"
	"transitlab/internal/domain"
	"transitlab/internal/engine"
	"transitlab/internal/ports"
	"transitlab/internal/store/postgres"
)

const (
	itTenant = "t1"
	itSource = "sim"
)

var (
	databaseURL string
	natsURL     string
	errInjected = errors.New("injected")
)

func TestMain(m *testing.M) {
	databaseURL, natsURL = os.Getenv("DATABASE_URL"), os.Getenv("NATS_URL")
	if databaseURL == "" || natsURL == "" {
		fmt.Fprintln(os.Stderr, "integration tests need DATABASE_URL and NATS_URL")
		os.Exit(1)
	}
	os.Exit(m.Run())
}

type sentMsg struct {
	msg        ports.RawMessage
	receivedAt time.Time
}

type env struct {
	dayStartS int
	t         *testing.T
	dsn       string
	pool      *pgxpool.Pool
	st        *postgres.Store
	fleet     busload.Fleet
	planPath  string
	topo      bus.Topology
	sent      []sentMsg
}

type instance struct {
	w      *worker
	nc     *nats.Conn
	pool   *pgxpool.Pool
	cancel context.CancelFunc
	done   chan error
}

func newEnv(t *testing.T, fleet busload.Fleet) *env {
	t.Helper()
	ctx := context.Background()
	admin, err := postgres.Open(ctx, databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	suffix := make([]byte, 6)
	if _, err := rand.Read(suffix); err != nil {
		t.Fatal(err)
	}
	schema := "it_ingest_" + hex.EncodeToString(suffix)
	ident := pgx.Identifier{schema}.Sanitize()
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+ident); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("search_path", schema+",public")
	u.RawQuery = q.Encode()
	e := &env{t: t, dsn: u.String(), fleet: fleet, topo: bus.DefaultTopology()}
	e.topo.AckWait = 2 * time.Second
	if e.pool, err = postgres.Open(ctx, e.dsn); err != nil {
		t.Fatal(err)
	}
	migs, err := postgres.Migrations()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := postgres.NewMigrator(e.pool, migs).Up(ctx); err != nil {
		t.Fatal(err)
	}
	e.st = postgres.New(e.pool, postgres.WithDirtyRanges())
	e.dayStartS = awayServiceDayStart(time.Now())
	raw, err := json.Marshal(e.plan())
	if err != nil {
		t.Fatal(err)
	}
	e.planPath = filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(e.planPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	e.resetStreams()
	t.Cleanup(func() {
		e.resetStreams()
		e.pool.Close()
		if _, err := admin.Exec(context.Background(), "DROP SCHEMA "+ident+" CASCADE"); err != nil {
			t.Errorf("drop schema: %v", err)
		}
		admin.Close()
	})
	return e
}

func (e *env) connect() (*nats.Conn, jetstream.JetStream) {
	e.t.Helper()
	auth, err := bus.AuthOptions(natsURL, os.Getenv)
	if err != nil {
		e.t.Fatal(err)
	}
	nc, err := nats.Connect(natsURL, auth...)
	if err != nil {
		e.t.Fatal(err)
	}
	js, err := jetstream.New(nc)
	if err != nil {
		e.t.Fatal(err)
	}
	return nc, js
}

func (e *env) resetStreams() {
	nc, js := e.connect()
	defer nc.Close()
	for _, s := range []string{e.topo.RawStream, e.topo.DeadStream, e.topo.EventStream} {
		if err := js.DeleteStream(context.Background(), s); err != nil && !errors.Is(err, jetstream.ErrStreamNotFound) {
			e.t.Fatalf("delete stream %s: %v", s, err)
		}
	}
	if err := bus.Setup(context.Background(), js, e.topo); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) start(h hooks, mutate func(*config)) *instance {
	e.t.Helper()
	cfg := defaultConfig()
	cfg.PlanPath, cfg.TenantID, cfg.DatabaseURL, cfg.NatsURL = e.planPath, itTenant, e.dsn, natsURL
	cfg.AckWait, cfg.Batch, cfg.Linger, cfg.LiveWorkers, cfg.LateWorkers = e.topo.AckWait, 32, 20*time.Millisecond, 1, 1
	cfg.AdvanceEvery, cfg.DrainEvery, cfg.RelayEvery, cfg.StatsEvery, cfg.PoolSize = 300*time.Millisecond, 0, 100*time.Millisecond, 0, 8
	if mutate != nil {
		mutate(&cfg)
	}
	if err := cfg.validate(); err != nil {
		e.t.Fatal(err)
	}
	nc, js := e.connect()
	pcfg, err := pgxpoolConfig(e.dsn, cfg.PoolSize)
	if err != nil {
		e.t.Fatal(err)
	}
	pool, err := postgres.OpenConfig(context.Background(), pcfg)
	if err != nil {
		e.t.Fatal(err)
	}
	level := slog.LevelError
	var out io.Writer = io.Discard
	if testing.Verbose() {
		out, level = os.Stderr, slog.LevelWarn
	}
	w, err := newWorker(cfg, slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: level})), postgres.New(pool, postgres.WithDirtyRanges()), js, cfg.topology())
	if err != nil {
		e.t.Fatal(err)
	}
	w.hooks = h
	ctx, cancel := context.WithCancel(context.Background())
	in := &instance{w: w, nc: nc, pool: pool, cancel: cancel, done: make(chan error, 1)}
	go func() { in.done <- w.run(ctx) }()
	return in
}

func (in *instance) stop(t *testing.T) error {
	t.Helper()
	in.cancel()
	var err error
	select {
	case err = <-in.done:
	case <-time.After(60 * time.Second):
		t.Fatal("worker did not stop")
	}
	in.nc.Close()
	in.pool.Close()
	return err
}

func (in *instance) waitCrash(t *testing.T) {
	t.Helper()
	select {
	case err := <-in.done:
		if !errors.Is(err, errCrash) {
			t.Fatalf("worker returned %v, want injected crash", err)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("injected crash did not happen")
	}
	in.cancel()
	in.nc.Close()
	in.pool.Close()
}

func (e *env) publish(pts []busload.Point, receivedAt time.Time) {
	e.t.Helper()
	msgs := make([]ports.RawMessage, len(pts))
	for i, p := range pts {
		msgs[i] = ports.RawMessage{TenantID: itTenant, SourceID: itSource, Format: "point-json", Payload: p.Payload}
	}
	e.publishRaw(msgs, receivedAt)
}

func (e *env) publishRaw(msgs []ports.RawMessage, receivedAt time.Time) {
	e.t.Helper()
	nc, js := e.connect()
	defer nc.Close()
	res, err := bus.NewPublisher(js, nil).Publish(context.Background(), msgs, receivedAt)
	if err != nil || res.Published+res.Duplicates != len(msgs) {
		e.t.Fatalf("publish %d: %+v, %v", len(msgs), res, err)
	}
	for _, m := range msgs {
		e.sent = append(e.sent, sentMsg{msg: m, receivedAt: receivedAt})
	}
}

func (e *env) count(sql string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		e.t.Fatalf("%s: %v", sql, err)
	}
	return n
}

func (e *env) waitIdle(timeout time.Duration) {
	e.t.Helper()
	nc, js := e.connect()
	defer nc.Close()
	deadline := time.Now().Add(timeout)
	ctx := context.Background()
	for {
		busy := e.count("SELECT count(*) FROM dirty_ranges") + e.count("SELECT count(*) FROM outbox WHERE published_at IS NULL AND dead_at IS NULL")
		for _, lane := range bus.Lanes {
			c, err := js.Consumer(ctx, e.topo.RawStream, e.topo.ConsumerName(lane))
			if err != nil {
				busy++
				continue
			}
			info, err := c.Info(ctx)
			if err != nil {
				e.t.Fatal(err)
			}
			busy += int(info.NumPending) + info.NumAckPending
		}
		if busy == 0 {
			return
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("pipeline not idle after %v: %d items pending", timeout, busy)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (e *env) reference(asOf time.Time) map[string]engine.Decision {
	e.t.Helper()
	ctx := context.Background()
	eng, err := engine.New(engine.Config{TenantID: itTenant, Plan: e.plan(), Policy: domain.DefaultPolicy("default", 100), Clock: func() time.Time { return asOf }})
	if err != nil {
		e.t.Fatal(err)
	}
	for _, s := range e.sent {
		if _, err := eng.Ingest(ctx, []ports.RawMessage{s.msg}, s.receivedAt); err != nil {
			e.t.Fatal(err)
		}
	}
	if _, err := eng.Advance(ctx, asOf); err != nil {
		e.t.Fatal(err)
	}
	out := map[string]engine.Decision{}
	for _, tr := range e.fleet.Plan().Trips {
		v, ok, err := eng.Trip(ctx, tr.TripID)
		if err != nil || !ok {
			e.t.Fatalf("reference trip %s: %v %v", tr.TripID, ok, err)
		}
		out[tr.TripID] = engine.Canonical(v)
	}
	return out
}

func (e *env) mismatches(ref map[string]engine.Decision) []string {
	e.t.Helper()
	var bad []string
	for id, want := range ref {
		v, ok, err := e.st.Latest(context.Background(), itTenant, id)
		if err != nil {
			e.t.Fatal(err)
		}
		if !ok || !engine.Canonical(v).Equal(want) {
			bad = append(bad, fmt.Sprintf("%s: got %s %v rev %d", id, v.Result, v.ReasonCodes, v.Revision))
		}
	}
	return bad
}

func (e *env) assertNoDuplicateRevisions() int {
	e.t.Helper()
	total := 0
	for _, tr := range e.fleet.Plan().Trips {
		h, err := e.st.History(context.Background(), itTenant, tr.TripID)
		if err != nil {
			e.t.Fatal(err)
		}
		for i := range h {
			if h[i].Revision != i+1 {
				e.t.Fatalf("trip %s revision %d at position %d", tr.TripID, h[i].Revision, i)
			}
			if i > 0 && engine.Canonical(h[i]).Equal(engine.Canonical(h[i-1])) {
				e.t.Fatalf("trip %s revisions %d and %d have equal content (duplicate revision)", tr.TripID, i, i+1)
			}
		}
		total += len(h)
	}
	return total
}

func (e *env) uniquePoints() int {
	ids := map[string]bool{}
	for _, s := range e.sent {
		var p struct {
			EventID string `json:"event_id"`
		}
		if json.Unmarshal(s.msg.Payload, &p) == nil && p.EventID != "" {
			ids[p.EventID] = true
		}
	}
	return len(ids)
}

// awayServiceDayStart возвращает начало суток обслуживания плана теста в
// секундах после полуночи UTC, отстоящее от момента now на 12 часов. Рейсы
// тестов (pastFleet - 3 часа назад, liveFleet - 30 минут назад) и данные,
// принятые по ходу теста, попадают в одни сутки обслуживания, и окно
// автоматического пересчёта (решение заказчика 2: до начала следующих
// суток обслуживания) не закрывается посреди теста, в какое бы время его ни
// запустили. С полуночью в начале суток тесты опоздавших данных падали
// с 00:00 до 03:45 UTC: рейс трёхчасовой давности относился к прошлым
// суткам, и опоздавшие точки по правилу ждали человека.
func awayServiceDayStart(now time.Time) int {
	u := now.UTC()
	return (u.Hour()*3600 + u.Minute()*60 + u.Second() + 12*3600) % 86400
}

// plan возвращает план парка теста с началом суток обслуживания, выбранным
// при создании окружения (awayServiceDayStart): его публикует рабочий
// процесс, по нему же считает эталон reference и его же дополняют тесты.
func (e *env) plan() domain.Plan {
	p := e.fleet.Plan()
	p.ServiceDayStartS = e.dayStartS
	return p
}

func pastFleet(vehicles, detourEvery int) busload.Fleet {
	start := time.Now().UTC().Truncate(time.Minute).Add(-3 * time.Hour)
	return busload.Fleet{Vehicles: vehicles, TripStart: start, TripDuration: 40 * time.Minute, DetourEvery: detourEvery}
}

func tracks(f busload.Fleet, vehicles []int) []busload.Point {
	var out []busload.Point
	for _, i := range vehicles {
		out = append(out, f.Track(i, f.TripStart, f.TripStart.Add(f.TripDuration+5*time.Minute), busload.Step{MinS: 5, MaxS: 30}, 11)...)
	}
	return out
}

func liveFleet(vehicles, detourEvery int) busload.Fleet {
	start := time.Now().UTC().Add(-30 * time.Minute)
	return busload.Fleet{Vehicles: vehicles, TripStart: start, TripDuration: 40 * time.Minute, DetourEvery: detourEvery}
}

// crashScenario публикует точки парка до момента «две минуты назад» в две
// фазы: сначала все, кроме объезда первого ТС, и ждёт их обработки, затем
// только точки объезда (меньше одной пачки). Процесс падает после фиксации
// этой последней пачки (at = "record") или после её пересчёта (at =
// "ingest"), до ACK. Сход появляется только в упавшей пачке, поэтому её
// пересчёт обязательно даёт новую ревизию: без этого волна 5, которая
// пишет ревизию только при значимом изменении, делала проверку
// восстановления зависимой от того, какие точки попали в последнюю пачку.
// Возвращает число опубликованных точек и строк работы после падения.
func (e *env) crashScenario(at string) (int, int) {
	e.t.Helper()
	var before, detour []busload.Point
	until := time.Now().UTC().Add(-2 * time.Minute)
	for i := 0; i < e.fleet.Vehicles; i++ {
		for _, pt := range e.fleet.Track(i, e.fleet.TripStart, until, busload.Step{MinS: 5, MaxS: 30}, 11) {
			if i == 0 && e.inDetour(i, pt.EventTime) {
				detour = append(detour, pt)
				continue
			}
			before = append(before, pt)
		}
	}
	if len(detour) < 2 {
		e.t.Fatalf("crash scenario: vehicle 1 has %d detour points, want at least 2", len(detour))
	}
	last := uint64(len(before) + len(detour))
	crash := func(b batchInfo) error {
		if b.LastSeq == last {
			return errInjected
		}
		return nil
	}
	h := hooks{afterRecord: crash}
	if at == "ingest" {
		h = hooks{afterIngest: crash}
	}
	crashed := e.start(h, nil)
	e.publish(before, time.Now().UTC())
	e.waitIdle(60 * time.Second)
	e.publish(detour, time.Now().UTC())
	crashed.waitCrash(e.t)
	return len(before) + len(detour), e.count("SELECT count(*) FROM dirty_ranges")
}

// inDetour сообщает, находится ли ТС номер i в момент t на участке объезда
// синтетической линии (busload.DetourFromM-DetourToM при равномерном
// движении от TripStart).
func (e *env) inDetour(i int, t time.Time) bool {
	along := t.Sub(e.fleet.TripStart).Seconds() * busload.LineLengthM / e.fleet.TripDuration.Seconds()
	return e.fleet.Detour(i) && along >= busload.DetourFromM && along <= busload.DetourToM
}

// TestL09CrashAfterCommitBeforeAck проверяет L09 на рейсах в движении
// (Advance их не пересчитывает): процесс падает после фиксации последней
// пачки (сырьё, журнал, наблюдения, работа) до пересчёта и ACK. После
// перезапуска работа восстанавливается из dirty_ranges, повторная доставка
// даёт только DUPLICATE, итог каждого рейса равен эталону однократного
// воспроизведения, дублей ревизий нет.
func TestL09CrashAfterCommitBeforeAck(t *testing.T) {
	e := newEnv(t, liveFleet(4, 2))
	total, pending := e.crashScenario("record")
	if pending == 0 {
		t.Fatal("no durable work left after the crash")
	}
	unique := e.uniquePoints()
	if n := e.count("SELECT count(*) FROM observations"); n != unique {
		t.Fatalf("observations after crash = %d, want %d (the crashed batch was committed)", n, unique)
	}
	restarted := e.start(hooks{}, nil)
	e.waitIdle(60 * time.Second)
	if err := restarted.stop(t); err != nil {
		t.Fatal(err)
	}
	if bad := e.mismatches(e.reference(time.Now().UTC())); len(bad) > 0 {
		t.Fatalf("verdicts differ from the reference after recovery: %v", bad)
	}
	revs := e.assertNoDuplicateRevisions()
	rec := restarted.w.stats.snapshot(time.Now(), 0)
	late := rec.Lanes[bus.LaneLate]
	if rec.Recovery.Ranges == 0 || rec.Recovery.Revised == 0 || late.Accepted != 0 || late.Duplicates == 0 {
		t.Fatalf("restart: recovery %+v, late lane accepted %d duplicates %d; want recovered work, only duplicates", rec.Recovery, late.Accepted, late.Duplicates)
	}
	if n := e.count("SELECT count(*) FROM dedup_ledger"); n != unique {
		t.Fatalf("ledger rows = %d, want %d", n, unique)
	}
	raw := e.count("SELECT count(*) FROM raw_telemetry")
	t.Logf("published %d, unique %d, raw deliveries %d, redelivered %d, revisions %d, recovered ranges %d, recovered trips %d, revised on recovery %d",
		total, unique, raw, late.Duplicates, revs, rec.Recovery.Ranges, rec.Recovery.Trips, rec.Recovery.Revised)
}

// TestL09WithoutDurableWorkLosesRevision - контрольный опыт к L09: тот же
// сбой, но работа удалена до перезапуска (как без dirty_ranges). Повторная
// доставка даёт только DUPLICATE, ядро рейс не пересчитывает, и итог
// хотя бы одного рейса расходится с эталоном: ревизия потеряна. Значит,
// сохранность обеспечивает именно долговременная работа.
func TestL09WithoutDurableWorkLosesRevision(t *testing.T) {
	e := newEnv(t, liveFleet(4, 2))
	e.crashScenario("record")
	if _, err := e.pool.Exec(context.Background(), "DELETE FROM dirty_ranges"); err != nil {
		t.Fatal(err)
	}
	restarted := e.start(hooks{}, nil)
	e.waitIdle(60 * time.Second)
	if err := restarted.stop(t); err != nil {
		t.Fatal(err)
	}
	bad := e.mismatches(e.reference(time.Now().UTC()))
	if len(bad) == 0 {
		t.Fatal("without durable work every verdict still matches; the crash scenario does not exercise the lost revision")
	}
	t.Logf("lost revisions without durable work: %v", bad)
}

// TestL09CrashAfterIngestBeforeAck проверяет L09: падение после пересчёта
// и записи ревизий, но до удаления работы и ACK. После перезапуска работа
// пересчитывается без новых ревизий (содержание не изменилось), повторная
// доставка - DUPLICATE, итог равен эталону.
func TestL09CrashAfterIngestBeforeAck(t *testing.T) {
	e := newEnv(t, liveFleet(4, 2))
	e.crashScenario("ingest")
	before := e.assertNoDuplicateRevisions()
	restarted := e.start(hooks{}, nil)
	e.waitIdle(60 * time.Second)
	if err := restarted.stop(t); err != nil {
		t.Fatal(err)
	}
	if bad := e.mismatches(e.reference(time.Now().UTC())); len(bad) > 0 {
		t.Fatalf("verdicts differ from the reference: %v", bad)
	}
	after := e.assertNoDuplicateRevisions()
	rec := restarted.w.stats.snapshot(time.Now(), 0)
	if rec.Recovery.Ranges == 0 || rec.Recovery.Revised != 0 || after != before {
		t.Fatalf("recovery %+v, revisions %d -> %d; want recomputed work without new revisions", rec.Recovery, before, after)
	}
}

// TestL09CrashDuringReplay проверяет L09 «сбой при replay»: после падения до
// пересчёта второй процесс падает уже во время восстановления (после
// пересчёта, до удаления работы); третий процесс доводит восстановление,
// итог равен эталону, дублей ревизий нет.
func TestL09CrashDuringReplay(t *testing.T) {
	e := newEnv(t, liveFleet(4, 2))
	e.crashScenario("record")
	second := e.start(hooks{afterRecompute: func() error { return errInjected }}, nil)
	second.waitCrash(t)
	if n := e.count("SELECT count(*) FROM dirty_ranges"); n == 0 {
		t.Fatal("work was removed although recovery crashed")
	}
	third := e.start(hooks{}, nil)
	e.waitIdle(60 * time.Second)
	if err := third.stop(t); err != nil {
		t.Fatal(err)
	}
	if bad := e.mismatches(e.reference(time.Now().UTC())); len(bad) > 0 {
		t.Fatalf("verdicts differ from the reference: %v", bad)
	}
	e.assertNoDuplicateRevisions()
}

// TestU09RestartBurstLatePacket проверяет U09: после штатного перезапуска
// приходит пачка (новые рейсы, повторы с другим оформлением JSON) и поздний
// пакет прошлого рейса, закрывающий его пробел. Потерь и дублей нет,
// прежние ревизии сохранены, поздний пакет даёт новую FINAL-ревизию
// FAIL -> PASS, задержка обработки измерена.
func TestU09RestartBurstLatePacket(t *testing.T) {
	e := newEnv(t, pastFleet(6, 0))
	f := e.fleet
	gapFrom, gapTo := f.TripStart.Add(15*time.Minute), f.TripStart.Add(25*time.Minute)
	var phase1, late []busload.Point
	for _, p := range tracks(f, []int{0, 1, 2}) {
		if p.VehicleID == busload.VehicleID(1) && !p.EventTime.Before(gapFrom) && p.EventTime.Before(gapTo) {
			late = append(late, p)
			continue
		}
		phase1 = append(phase1, p)
	}
	e.publish(phase1, time.Now().UTC())
	first := e.start(hooks{}, nil)
	e.waitIdle(60 * time.Second)
	if err := first.stop(t); err != nil {
		t.Fatal(err)
	}
	gapTrip := busload.TripID(1)
	before, err := e.st.History(context.Background(), itTenant, gapTrip)
	if err != nil || len(before) == 0 || before[len(before)-1].Result != domain.TriFail {
		t.Fatalf("trip with a 10-minute gap before the late packet: %d revisions, %v", len(before), err)
	}

	second := e.start(hooks{}, nil)
	burst := tracks(f, []int{3, 4, 5})
	e.publish(burst, time.Now().UTC())
	dups := make([]ports.RawMessage, 0, 40)
	for _, p := range phase1[:40] {
		reformatted := strings.Replace(string(p.Payload), "{", "{ ", 1)
		dups = append(dups, ports.RawMessage{TenantID: itTenant, SourceID: itSource, Format: "point-json", Payload: []byte(reformatted)})
	}
	e.publishRaw(dups, time.Now().UTC())
	e.publish(late, time.Now().UTC())
	e.waitIdle(60 * time.Second)
	if err := second.stop(t); err != nil {
		t.Fatal(err)
	}

	unique := e.uniquePoints()
	if n := e.count("SELECT count(*) FROM observations"); n != unique {
		t.Fatalf("observations = %d, want %d unique points", n, unique)
	}
	if n := e.count("SELECT count(*) FROM dedup_ledger"); n != unique {
		t.Fatalf("ledger = %d, want %d", n, unique)
	}
	sum := second.w.stats.snapshot(time.Now(), 0)
	lane := sum.Lanes[bus.LaneLate]
	// Доставка «хотя бы один раз»: на медленном раннере брокер может
	// повторно доставить сообщения после AckWait, поэтому дублей не меньше
	// заложенных, а не ровно столько; отсутствие лишних наблюдений и строк
	// журнала проверено выше точными счётчиками.
	if lane.Duplicates < int64(len(dups)) || lane.Accepted != int64(len(burst)+len(late)) {
		t.Fatalf("after restart: accepted %d, duplicates %d; want %d and at least %d", lane.Accepted, lane.Duplicates, len(burst)+len(late), len(dups))
	}
	after, err := e.st.History(context.Background(), itTenant, gapTrip)
	if err != nil || len(after) <= len(before) {
		t.Fatalf("late packet did not add a revision: %d -> %d, %v", len(before), len(after), err)
	}
	for i := range before {
		if !engine.Canonical(after[i]).Equal(engine.Canonical(before[i])) || after[i].Revision != before[i].Revision {
			t.Fatalf("revision %d changed after restart", before[i].Revision)
		}
	}
	if v := after[len(after)-1]; v.Result != domain.TriPass || v.Status != domain.StatusFinal {
		t.Fatalf("late packet result %s %s %v, want FINAL PASS", v.Status, v.Result, v.ReasonCodes)
	}
	if bad := e.mismatches(e.reference(time.Now().UTC())); len(bad) > 0 {
		t.Fatalf("verdicts differ from the reference: %v", bad)
	}
	e.assertNoDuplicateRevisions()
	if lane.LagMs["count"] != float64(lane.Messages) || lane.LagMs["p99"] <= 0 {
		t.Fatalf("lag not measured: %+v", lane.LagMs)
	}
	t.Logf("U09: unique %d, accepted after restart %d, duplicates %d, late lane lag ms p50 %.1f p95 %.1f p99 %.1f max %.1f",
		unique, lane.Accepted, lane.Duplicates, lane.LagMs["p50"], lane.LagMs["p95"], lane.LagMs["p99"], lane.LagMs["max"])
}

// TestPoisonMessagesGoToDeadLetters проверяет мёртвые письма: неразбираемая
// точка, точка с управляющим символом в идентификаторе устройства
// (отклоняется при разборе) и сообщение с заголовками другого арендатора
// уходят сразу, точка, которую база отвергает (NUL в тексте времени
// измерения, который сохраняется как исходное значение), - после отдельной
// обработки и IsolateAfter доставок; соседние сообщения той же пачки
// приняты.
func TestPoisonMessagesGoToDeadLetters(t *testing.T) {
	e := newEnv(t, pastFleet(1, 0))
	good := tracks(e.fleet, []int{0})[:5]
	msgs := []ports.RawMessage{}
	for _, p := range good[:3] {
		msgs = append(msgs, ports.RawMessage{TenantID: itTenant, SourceID: itSource, Format: "point-json", Payload: p.Payload})
	}
	msgs = append(msgs,
		ports.RawMessage{TenantID: itTenant, SourceID: itSource, Format: "point-json", Payload: []byte(`{"vehicle_id":`)},
		ports.RawMessage{TenantID: itTenant, SourceID: itSource, Format: "point-json", Payload: []byte(strings.Replace(string(good[3].Payload), `"V0001-`, `"V0001\u0000-`, 1))},
		ports.RawMessage{TenantID: itTenant, SourceID: itSource, Format: "point-json", Payload: []byte(strings.Replace(string(good[3].Payload), `"timestamp":"`, `"timestamp":"\u0000`, 1))},
		ports.RawMessage{TenantID: itTenant, SourceID: itSource, Format: "point-json", Payload: good[4].Payload},
	)
	e.publishRaw(msgs, time.Now().UTC())
	nc, js := e.connect()
	defer nc.Close()
	forged := nats.NewMsg("tel.v1.late.t1.sim")
	forged.Data = good[0].Payload
	forged.Header.Set(bus.HeaderTenant, "t2")
	forged.Header.Set(bus.HeaderSource, itSource)
	forged.Header.Set(bus.HeaderFormat, "point-json")
	forged.Header.Set(bus.HeaderReceivedAt, time.Now().UTC().Format(time.RFC3339Nano))
	if _, err := js.PublishMsg(context.Background(), forged); err != nil {
		t.Fatal(err)
	}
	w := e.start(hooks{}, func(c *config) { c.IsolateAfter = 3 })
	e.waitIdle(60 * time.Second)
	if err := w.stop(t); err != nil {
		t.Fatal(err)
	}
	if n := e.count("SELECT count(*) FROM observations"); n != 4 {
		t.Fatalf("observations = %d, want the 4 valid points", n)
	}
	stream, err := js.Stream(context.Background(), e.topo.DeadStream)
	if err != nil {
		t.Fatal(err)
	}
	info, err := stream.Info(context.Background())
	if err != nil || info.State.Msgs != 4 {
		t.Fatalf("dead letters = %+v, %v; want 4", info.State, err)
	}
	reasons := map[string]bool{}
	for seq := uint64(1); seq <= info.State.LastSeq; seq++ {
		m, err := stream.GetMsg(context.Background(), seq)
		if err != nil {
			t.Fatal(err)
		}
		reason := m.Header.Get(bus.HeaderDeadReason)
		reasons[strings.SplitN(reason, ":", 2)[0]] = true
		if m.Header.Get(bus.HeaderDeadSubject) == "" || m.Header.Get(bus.HeaderDeadSeq) == "" {
			t.Fatalf("dead letter without origin headers: %v", m.Header)
		}
	}
	for _, want := range []string{"parse", "decode", "record"} {
		if !reasons[want] {
			t.Fatalf("dead letter reasons %v lack %q", reasons, want)
		}
	}
}

// TestRelayFanOutDedup проверяет ретрансляцию outbox для нескольких
// экземпляров API: две ленты получают каждую ревизию каждого рейса ровно
// один раз и по порядку, все строки outbox отмечены опубликованными, а
// повторная публикация (сбой ретранслятора до отметки) не даёт повторов ни
// у брокера, ни у получателей.
func TestRelayFanOutDedup(t *testing.T) {
	e := newEnv(t, pastFleet(3, 2))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var feeds []*bus.Feed
	for i := 0; i < 2; i++ {
		nc, js := e.connect()
		defer nc.Close()
		f, err := bus.SubscribeRevisions(ctx, js, e.topo, bus.FeedOptions{TenantID: itTenant})
		if err != nil {
			t.Fatal(err)
		}
		feeds = append(feeds, f)
	}
	e.publish(tracks(e.fleet, []int{0, 1, 2}), time.Now().UTC())
	w := e.start(hooks{}, nil)
	e.waitIdle(60 * time.Second)
	if err := w.stop(t); err != nil {
		t.Fatal(err)
	}
	collect := func(f *bus.Feed) map[string][]int64 {
		got := map[string][]int64{}
		for {
			select {
			case n := <-f.C:
				got[n.TripID] = append(got[n.TripID], n.Version)
			case <-time.After(time.Second):
				return got
			}
		}
	}
	want := map[string][]int64{}
	for _, tr := range e.fleet.Plan().Trips {
		h, err := e.st.History(context.Background(), itTenant, tr.TripID)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range h {
			want[tr.TripID] = append(want[tr.TripID], int64(v.Revision))
		}
	}
	for i, f := range feeds {
		got := collect(f)
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("feed %d got %v, want %v", i, got, want)
		}
	}
	rows, err := e.pool.Query(context.Background(), "SELECT payload FROM outbox ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	payloads, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		t.Fatal(err)
	}
	nc, js := e.connect()
	defer nc.Close()
	if err := bus.PublishNotifications(context.Background(), js, payloads); err != nil {
		t.Fatal(err)
	}
	stray := nats.NewMsg("evt.v1.t1.trip.revised")
	stray.Data = payloads[0]
	if _, err := js.PublishMsg(context.Background(), stray, jetstream.WithMsgID("replay-after-window")); err != nil {
		t.Fatal(err)
	}
	for i, f := range feeds {
		if extra := collect(f); len(extra) != 0 {
			t.Fatalf("feed %d received repeated revisions %v", i, extra)
		}
		if f.Duplicates() != 1 {
			t.Fatalf("feed %d duplicates = %d, want 1 (the replay outside the broker window)", i, f.Duplicates())
		}
	}
	if n := e.count("SELECT count(*) FROM outbox WHERE published_at IS NULL"); n != 0 {
		t.Fatalf("unpublished outbox rows: %d", n)
	}
}

// TestBeaconVisitReachesTripInBusMode проверяет посещение маяка в режиме
// брокера: сообщение beacon-json не уходит в мёртвые письма, посещение
// сохраняется в beacon_visits, остановка рейса получает способ посещения
// "beacon" без спутниковых точек; повторная публикация того же посещения
// не создаёт вторую строку.
func TestBeaconVisitReachesTripInBusMode(t *testing.T) {
	fleet := pastFleet(1, 0)
	e := newEnv(t, fleet)
	plan := e.plan()
	plan.Patterns[0].Stops[2].BeaconID = "BCN-IT-3"
	raw, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.planPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	trip := plan.Trips[0]
	at := trip.PlannedStart.Add(time.Duration(*plan.Patterns[0].Stops[2].PlannedOffsetS) * time.Second)
	msg := ports.RawMessage{TenantID: itTenant, SourceID: itSource, Format: "beacon-json",
		Payload: []byte(fmt.Sprintf(`{"device_id":%q,"beacon_id":"BCN-IT-3","event_time":%q}`, trip.VehicleID, at.Format(time.RFC3339)))}
	w := e.start(hooks{}, nil)
	e.publishRaw([]ports.RawMessage{msg}, time.Now().UTC())
	e.waitIdle(60 * time.Second)
	e.publishRaw([]ports.RawMessage{msg}, time.Now().UTC().Add(time.Second))
	e.waitIdle(60 * time.Second)
	if err := w.stop(t); err != nil {
		t.Fatal(err)
	}
	if n := e.count("SELECT count(*) FROM beacon_visits WHERE beacon_id = 'BCN-IT-3'"); n != 1 {
		t.Fatalf("beacon visits stored = %d, want 1", n)
	}
	nc, js := e.connect()
	defer nc.Close()
	if stream, err := js.Stream(context.Background(), e.topo.DeadStream); err == nil {
		if info, err := stream.Info(context.Background()); err != nil || info.State.Msgs != 0 {
			t.Fatalf("dead letters = %+v, %v; want none", info.State, err)
		}
	}
	v, ok, err := e.st.Latest(context.Background(), itTenant, trip.TripID)
	if err != nil || !ok || len(v.Stops) < 3 {
		t.Fatalf("latest revision of %s: ok=%v err=%v stops=%d", trip.TripID, ok, err, len(v.Stops))
	}
	if s := v.Stops[2]; s.Method != domain.VisitByBeacon || s.ActualTime == nil || !s.ActualTime.Equal(at) {
		t.Fatalf("stop 3 = %+v", s)
	}
}

// TestOutboxPoisonDeadLetterStream20 проверяет stream-20 в рабочем
// процессе: уведомление outbox, которое брокер не может принять (нет
// рейса), становится мёртвым письмом outbox и не задерживает ретрансляцию
// остальных уведомлений; ретранслятор не держит транзакцию во время
// публикации и учитывает мёртвые письма в отчёте.
func TestOutboxPoisonDeadLetterStream20(t *testing.T) {
	fleet := pastFleet(1, 0)
	e := newEnv(t, fleet)
	if _, err := e.pool.Exec(context.Background(), `INSERT INTO outbox (topic, payload) VALUES ('trip.revised', '{"kind":"trip.revised","tenant_id":"t1","version":1}')`); err != nil {
		t.Fatal(err)
	}
	w := e.start(hooks{}, nil)
	e.publish(tracks(fleet, []int{0}), time.Now().UTC())
	e.waitIdle(60 * time.Second)
	deadline := time.Now().Add(30 * time.Second)
	for e.count("SELECT count(*) FROM outbox WHERE dead_at IS NOT NULL") == 0 && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if err := w.stop(t); err != nil {
		t.Fatal(err)
	}
	if n := e.count("SELECT count(*) FROM outbox WHERE dead_at IS NOT NULL AND last_error LIKE '%no trip%'"); n != 1 {
		t.Fatalf("outbox dead letters = %d, want the message without a trip", n)
	}
	if n := e.count("SELECT count(*) FROM outbox WHERE published_at IS NULL AND dead_at IS NULL"); n != 0 {
		t.Fatalf("outbox rows left unpublished behind the poison message: %d", n)
	}
	if n := e.count("SELECT count(*) FROM outbox WHERE published_at IS NOT NULL"); n == 0 {
		t.Fatal("no revision notification was published")
	}
	if got := w.w.stats.snapshot(time.Now(), 0).RelayDead; got != 1 {
		t.Fatalf("relay dead letters in the report = %d, want 1", got)
	}
}

// TestPolicyRegistryRefusesChangedSettingsStream05 проверяет stream-05:
// рабочий процесс с теми же идентификатором и версией политики, но другим
// порогом схода, не запускается (errConfig), с новой версией -
// запускается; срок хранения мёртвых писем следует настройке хранилища.
func TestPolicyRegistryRefusesChangedSettingsStream05(t *testing.T) {
	e := newEnv(t, pastFleet(1, 0))
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := defaultConfig()
	pol, err := buildPolicy(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := registerPolicy(ctx, e.st, pol, logger); err != nil {
		t.Fatal(err)
	}
	if err := registerPolicy(ctx, e.st, pol, logger); err != nil {
		t.Fatalf("restart with the same settings: %v", err)
	}
	cfg.ThresholdM = 150
	changed, err := buildPolicy(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := registerPolicy(ctx, e.st, changed, logger); !errors.Is(err, errConfig) || !errors.Is(err, ports.ErrPolicyConflict) {
		t.Fatalf("restart with -threshold 150 under version 1 = %v, want errConfig and ErrPolicyConflict", err)
	}
	cfg.PolicyVersion = 2
	if next, err := buildPolicy(cfg); err != nil || registerPolicy(ctx, e.st, next, logger) != nil {
		t.Fatalf("restart with -policy-version 2 must start: %v", err)
	}
	topo, err := retainedTopology(ctx, cfg, e.st, logger)
	if err != nil || topo.DeadMaxAge != 365*24*time.Hour {
		t.Fatalf("default dead letter age = %v, %v", topo.DeadMaxAge, err)
	}
	if _, err := e.st.SetRetention(ctx, 0, "engineer"); err != nil {
		t.Fatal(err)
	}
	if topo, err := retainedTopology(ctx, cfg, e.st, logger); err != nil || topo.DeadMaxAge != 0 {
		t.Fatalf("dead letter age without retention limit = %v, %v", topo.DeadMaxAge, err)
	}
}
