//go:build integration

package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/jackc/pgx/v5/pgconn"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// wave5Verdict возвращает образец вердикта с заполненными полями волны 5
// (дата, хеши политики и входа, позиция входа, исполнитель, охват и
// «нужно повторное решение» с картами событий).
func wave5Verdict(tripID string, offset int64) domain.Verdict {
	v := fixtureVerdict(tripID, domain.TriUnknown)
	v.ServiceDate = "2026-11-28"
	v.PolicySHA256 = strings.Repeat("a", 64)
	v.InputDigest = strings.Repeat("b", 64)
	v.InputMaxOffset = offset
	v.Actor = domain.ActorEngine
	v.VehicleID = "bus-1"
	return v
}

// pgCode возвращает SQLSTATE ошибки PostgreSQL или пустую строку.
func pgCode(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

// TestCommitHashChainProduct19 проверяет хеш-цепочку ревизий (product-19,
// бэклог 22): Commit ставит CommittedAt по часам базы, PrevSHA256 =
// ContentSHA256 предыдущей ревизии и ContentSHA256 = RevisionDigest;
// хеш переживает чтение из базы, включая карты охвата ручного решения;
// VerifyChains принимает цепочку и находит изменённый владельцем байт
// payload ревизии 2.
func TestCommitHashChainProduct19(t *testing.T) {
	ctx := context.Background()
	st, pool := newTestStore(t)
	before := time.Now().Add(-time.Minute)
	v1, err := st.Commit(ctx, wave5Verdict("chain-1", 10), 0)
	if err != nil {
		t.Fatal(err)
	}
	if v1.PrevSHA256 != "" || len(v1.ContentSHA256) != 64 || v1.CommittedAt.Before(before) || v1.CommittedAt.Location() != time.UTC {
		t.Fatalf("revision 1 chain fields: prev %q content %q committed %v", v1.PrevSHA256, v1.ContentSHA256, v1.CommittedAt)
	}
	next := wave5Verdict("chain-1", 20)
	next.Status, next.Lifecycle, next.Result = domain.StatusFinal, domain.LifecycleFinished, domain.TriFail
	next.AutoResult = domain.TriPass
	next.Result = domain.TriFail
	next.Manual = &domain.ManualDecision{TripID: "chain-1", TenantID: "t1", Result: domain.TriFail, Reason: "проверка",
		DecidedBy: "dispatcher-1", DecidedAt: v1.CommittedAt, Kind: domain.DecisionFail,
		Scope: domain.EventScope{"ev-2": domain.EventOffRoute, "ev-1": domain.EventLongDwell}, BaseRevision: 1, BaseAutoResult: domain.TriPass}
	next.NeedsDecision = domain.NeedsDecision{Since: v1.CommittedAt, Events: domain.EventScope{"ev-9": domain.EventSectionSkipped}}
	next.FinishTrigger, next.FinishedAt = domain.FinishPlannedEnd, v1.CommittedAt
	v2, err := st.Commit(ctx, next, 1)
	if err != nil {
		t.Fatal(err)
	}
	if v2.PrevSHA256 != v1.ContentSHA256 || v2.ContentSHA256 == v1.ContentSHA256 {
		t.Fatalf("revision 2 prev %q, want %q", v2.PrevSHA256, v1.ContentSHA256)
	}
	hist, err := st.History(ctx, "t1", "chain-1")
	if err != nil || len(hist) != 2 {
		t.Fatalf("History = %d revisions, %v", len(hist), err)
	}
	for i, got := range hist {
		want := []domain.Verdict{v1, v2}[i]
		digest, err := domain.RevisionDigest(got)
		if err != nil || digest != got.ContentSHA256 || got.ContentSHA256 != want.ContentSHA256 {
			t.Fatalf("revision %d digest after reading %s, stored %s, committed %s (%v)", i+1, digest, got.ContentSHA256, want.ContentSHA256, err)
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Fatalf("revision %d changed in the database (-commit +read):\n%s", i+1, diff)
		}
	}
	var committed time.Time
	var prev, content, actor, sd string
	if err := pool.QueryRow(ctx, `SELECT committed_at, prev_sha256, content_sha256, actor, service_date::text, input_max_offset
FROM verdict_revisions WHERE tenant_id = 't1' AND trip_id = 'chain-1' AND revision = 2`).Scan(&committed, &prev, &content, &actor, &sd, new(int64)); err != nil {
		t.Fatal(err)
	}
	if !committed.Equal(v2.CommittedAt) || prev != v1.ContentSHA256 || content != v2.ContentSHA256 || actor != domain.ActorEngine || sd != "2026-11-28" {
		t.Fatalf("revision 2 columns: committed %v prev %s content %s actor %s date %s", committed, prev, content, actor, sd)
	}
	rep, err := st.VerifyChains(ctx, "", "")
	if err != nil || rep.Trips != 1 || rep.Revisions != 2 || rep.Verified != 2 || len(rep.Breaks) != 0 {
		t.Fatalf("VerifyChains = %+v, %v", rep, err)
	}
	for _, sql := range []string{
		"ALTER TABLE verdict_revisions DISABLE TRIGGER verdict_revisions_append_only",
		`UPDATE verdict_revisions SET payload = jsonb_set(payload, '{change_reason}', '"подмена"') WHERE trip_id = 'chain-1' AND revision = 2`,
		"ALTER TABLE verdict_revisions ENABLE TRIGGER verdict_revisions_append_only",
	} {
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	rep, err = st.VerifyChains(ctx, "t1", "chain-1")
	if err != nil || len(rep.Breaks) != 1 || rep.Breaks[0].Revision != 2 || !strings.Contains(rep.Breaks[0].Reason, "content changed") {
		t.Fatalf("VerifyChains after tampering = %+v, %v; want a break at revision 2", rep, err)
	}
}

// TestCommitLifecycleRegressionStream08 проверяет stream-08: после FINAL
// ревизии Commit отклоняет PROVISIONAL (ports.ErrLifecycleRegression) и
// ничего не пишет, поздняя FINAL ревизия принимается; триггер базы
// отклоняет такую ревизию и при записи в обход хранилища, а также ревизию с
// неверным prev_sha256.
func TestCommitLifecycleRegressionStream08(t *testing.T) {
	ctx := context.Background()
	st, pool := newTestStore(t)
	final := wave5Verdict("life-1", 5)
	final.Status, final.Lifecycle, final.Result = domain.StatusFinal, domain.LifecycleFinished, domain.TriPass
	v1, err := st.Commit(ctx, final, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Commit(ctx, wave5Verdict("life-1", 6), 1); !errors.Is(err, ports.ErrLifecycleRegression) {
		t.Fatalf("PROVISIONAL after FINAL = %v, want ErrLifecycleRegression", err)
	}
	late := final
	late.InputMaxOffset = 9
	if _, err := st.Commit(ctx, late, 1); err != nil {
		t.Fatalf("late FINAL after FINAL = %v", err)
	}
	insert := `INSERT INTO verdict_revisions (tenant_id, trip_id, revision, supersedes, lifecycle, status, result, input_revision, evaluated_at, payload, prev_sha256)
VALUES ('t1', 'life-1', 3, 2, 'IN_PROGRESS', $1, 'UNKNOWN', 1, now(), '{}'::jsonb, $2)`
	if _, err := pool.Exec(ctx, insert, "PROVISIONAL", nil); pgCode(err) != sqlstateLifecycleRegression {
		t.Fatalf("direct PROVISIONAL after FINAL = %v, want SQLSTATE %s", err, sqlstateLifecycleRegression)
	}
	if _, err := pool.Exec(ctx, insert, "FINAL", v1.ContentSHA256); pgCode(err) != sqlstateChainLink {
		t.Fatalf("direct revision with a wrong prev_sha256 = %v, want SQLSTATE %s", err, sqlstateChainLink)
	}
	if h, err := st.History(ctx, "t1", "life-1"); err != nil || len(h) != 2 {
		t.Fatalf("History = %d revisions, %v; want 2", len(h), err)
	}
}

// TestCommitStaleInputStream09 проверяет stream-09: ревизия, построенная по
// более старому набору наблюдений (наибольшая позиция 44 после 119),
// отклоняется ports.ErrStaleInput и не записывается; та же и большая
// позиция принимаются; устаревшее ожидание номера - ErrRevisionConflict.
func TestCommitStaleInputStream09(t *testing.T) {
	ctx := context.Background()
	st, _ := newTestStore(t)
	if _, err := st.Commit(ctx, wave5Verdict("stale-1", 119), 0); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Commit(ctx, wave5Verdict("stale-1", 44), 1); !errors.Is(err, ports.ErrStaleInput) {
		t.Fatalf("older input = %v, want ErrStaleInput", err)
	}
	same := wave5Verdict("stale-1", 119)
	same.ChangeReason = "manual decision"
	if _, err := st.Commit(ctx, same, 1); err != nil {
		t.Fatalf("equal input = %v", err)
	}
	if _, err := st.Commit(ctx, wave5Verdict("stale-1", 120), 2); err != nil {
		t.Fatalf("newer input = %v", err)
	}
	if h, err := st.History(ctx, "t1", "stale-1"); err != nil || len(h) != 3 || h[2].InputMaxOffset != 120 {
		t.Fatalf("History = %d revisions, %v", len(h), err)
	}
	if _, err := st.Commit(ctx, wave5Verdict("stale-1", 119), 2); !errors.Is(err, ports.ErrRevisionConflict) {
		t.Fatalf("stale expected revision = %v, want ErrRevisionConflict", err)
	}
	bad := wave5Verdict("stale-2", 1)
	bad.InputDigest = "not-a-digest"
	if _, err := st.Commit(ctx, bad, 0); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid input digest = %v, want ErrInvalidInput", err)
	}
	bad = wave5Verdict("stale-2", 1)
	bad.ServiceDate = "28.11.2026"
	if _, err := st.Commit(ctx, bad, 0); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid service date = %v, want ErrInvalidInput", err)
	}
}

// TestLatestManyFinishedState проверяет чтение последних ревизий многих
// рейсов одним запросом: по ним ядро восстанавливает завершённые рейсы при
// запуске (stream-06).
func TestLatestManyFinishedState(t *testing.T) {
	ctx := context.Background()
	st, _ := newTestStore(t)
	if _, err := st.Commit(ctx, wave5Verdict("many-1", 1), 0); err != nil {
		t.Fatal(err)
	}
	final := wave5Verdict("many-1", 2)
	final.Status, final.Lifecycle, final.Result = domain.StatusFinal, domain.LifecycleFinished, domain.TriPass
	if _, err := st.Commit(ctx, final, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Commit(ctx, wave5Verdict("many-2", 1), 0); err != nil {
		t.Fatal(err)
	}
	got, err := st.LatestMany(ctx, "t1", []string{"many-1", "many-2", "many-3"})
	if err != nil || len(got) != 2 || got["many-1"].Revision != 2 || got["many-1"].Status != domain.StatusFinal || got["many-2"].Revision != 1 {
		t.Fatalf("LatestMany = %+v, %v", got, err)
	}
	if other, err := st.LatestMany(ctx, "t2", []string{"many-1"}); err != nil || len(other) != 0 {
		t.Fatalf("LatestMany of another tenant = %+v, %v", other, err)
	}
}

// TestObservationsAppendOnlyProduct19 проверяет бэклог 22: история
// наблюдений и остальные неизменяемые таблицы отклоняют UPDATE, DELETE и
// TRUNCATE (SQLSTATE 23000), а исходный event_id источника (ID_REUSED,
// telemetry-07) сохраняется и читается.
func TestObservationsAppendOnlyProduct19(t *testing.T) {
	ctx := context.Background()
	st, pool := newTestStore(t)
	o := fixtureObservation("fp:append", time.Date(2026, 11, 28, 6, 0, 0, 0, time.UTC))
	o.SourceEventID = "X-17"
	o.Flags = append(o.Flags, domain.FlagIDReused)
	if _, _, err := st.Record(ctx, o, "sha-append", []byte("raw")); err != nil {
		t.Fatal(err)
	}
	got, err := st.Range(ctx, "t1", "bus-1", o.EventTime, o.EventTime)
	if err != nil || len(got) != 1 || got[0].SourceEventID != "X-17" {
		t.Fatalf("Range = %+v, %v; want the source event id kept", got, err)
	}
	statements := []string{"UPDATE observations SET speed_mps = 1", "DELETE FROM observations"}
	for _, tbl := range []string{"raw_telemetry", "dedup_ledger", "observations", "verdict_revisions", "beacon_visits", "audit_log",
		"policy_versions", "plan_versions", "device_bindings", "vehicle_assignments", "storage_settings"} {
		statements = append(statements, "TRUNCATE "+tbl+" CASCADE")
	}
	for _, sql := range statements {
		if _, err := pool.Exec(ctx, sql); pgCode(err) != "23000" {
			t.Errorf("%s: error = %v, want SQLSTATE 23000", sql, err)
		}
	}
	if n := count(t, pool, "SELECT count(*) FROM observations"); n != 1 {
		t.Fatalf("observations after refused changes = %d, want 1", n)
	}
}

// TestCrossSourceDuplicateTelemetry08 проверяет telemetry-08: точка
// другого источника с тем же измерением (устройство, время до секунды,
// координаты до 1e-5 градуса) даёт LedgerCrossSource, сохраняет сырьё и
// запись журнала, но не пополняет историю; её повторная доставка -
// LedgerDuplicate; точка того же источника с другим event_id и точка в
// другую секунду или в 2 м остаются наблюдениями; в одной пачке
// RecordBatch побеждает первый по ключу источник.
func TestCrossSourceDuplicateTelemetry08(t *testing.T) {
	ctx := context.Background()
	st, pool := newTestStore(t)
	at := time.Date(2026, 11, 28, 7, 0, 0, 400_000_000, time.UTC)
	live := fixtureObservation("live-1", at)
	live.SourceID = "gateway"
	if outcome, _, err := st.Record(ctx, live, "sha-live", []byte("l")); err != nil || outcome != ports.LedgerNew {
		t.Fatalf("live point = %s, %v", outcome, err)
	}
	export := live
	export.SourceID, export.EventID = "platform", "exp-1"
	export.EventTime = at.Truncate(time.Second)
	export.Pos = &domain.LatLon{Lat: live.Pos.Lat + 2e-6, Lon: live.Pos.Lon - 3e-6}
	outcome, entry, err := st.Record(ctx, export, "sha-exp", []byte("e"))
	if err != nil || outcome != ports.LedgerCrossSource || entry.EventID != "exp-1" || entry.PayloadSHA256 != "sha-exp" {
		t.Fatalf("same measurement from another source = %s %+v, %v; want DUPLICATE_CROSS_SOURCE", outcome, entry, err)
	}
	if outcome, _, err := st.Record(ctx, export, "sha-exp", []byte("e")); err != nil || outcome != ports.LedgerDuplicate {
		t.Fatalf("redelivery of the cross-source duplicate = %s, %v", outcome, err)
	}
	if n := count(t, pool, "SELECT count(*) FROM observations"); n != 1 {
		t.Fatalf("observations = %d, want 1 (history not extended)", n)
	}
	if n := count(t, pool, "SELECT count(*) FROM dedup_ledger WHERE source_id = 'platform'"); n != 1 {
		t.Fatalf("ledger rows of the second source = %d, want 1", n)
	}
	again := live
	again.EventID = "live-1b"
	if outcome, _, err := st.Record(ctx, again, "sha-live-b", []byte("l2")); err != nil || outcome != ports.LedgerNew {
		t.Fatalf("same source, another event id = %s, %v; want NEW", outcome, err)
	}
	for i, o := range []domain.Observation{
		func() domain.Observation {
			x := export
			x.EventID, x.EventTime = "exp-2", at.Add(time.Second)
			return x
		}(),
		func() domain.Observation {
			x := export
			x.EventID, x.Pos = "exp-3", &domain.LatLon{Lat: live.Pos.Lat + 2e-5, Lon: live.Pos.Lon}
			return x
		}(),
	} {
		if outcome, _, err := st.Record(ctx, o, fmt.Sprintf("sha-other-%d", i), []byte("o")); err != nil || outcome != ports.LedgerNew {
			t.Fatalf("different measurement %d = %s, %v; want NEW", i, outcome, err)
		}
	}
	t2 := at.Add(time.Hour)
	a := fixtureObservation("batch-a", t2)
	a.SourceID = "a-source"
	b := a
	b.SourceID, b.EventID = "b-source", "batch-b"
	res, err := st.RecordBatch(ctx, []LedgerItem{{Observation: b, PayloadSHA256: "hb", Raw: []byte("b")}, {Observation: a, PayloadSHA256: "ha", Raw: []byte("a")}})
	if err != nil || res[0].Outcome != ports.LedgerCrossSource || res[1].Outcome != ports.LedgerNew {
		t.Fatalf("RecordBatch with one measurement from two sources = %+v, %v", res, err)
	}
	if got, err := st.Range(ctx, "t1", "bus-1", t2, t2); err != nil || len(got) != 1 || got[0].SourceID != "a-source" {
		t.Fatalf("history after the batch = %+v, %v", got, err)
	}
	noPos := fixtureObservation("nopos-1", t2)
	noPos.Pos = nil
	noPos2 := noPos
	noPos2.SourceID, noPos2.EventID = "other", "nopos-2"
	for _, o := range []domain.Observation{noPos, noPos2} {
		if outcome, _, err := st.Record(ctx, o, "sha-"+o.EventID, []byte("n")); err != nil || outcome != ports.LedgerNew {
			t.Fatalf("point without coordinates %s = %s, %v; want NEW", o.EventID, outcome, err)
		}
	}
}

// TestPolicyRegistryStream05 проверяет stream-05 (бэклог 1): первая
// регистрация пары (id, version) создаёт запись, повтор с тем же
// содержанием возвращает её без новой записи, другое содержание под той же
// парой - ports.ErrPolicyConflict (запуск с -threshold 150 под версией 1),
// новая версия записывается; конкурентные регистрации дают одну запись.
func TestPolicyRegistryStream05(t *testing.T) {
	ctx := context.Background()
	st, pool := newTestStore(t)
	p := domain.DefaultPolicy("region-1", 100)
	rec, created, err := st.RegisterPolicy(ctx, p)
	if err != nil || !created || rec.Version != p.Version || len(rec.SHA256) != 64 || rec.RegisteredAt.IsZero() {
		t.Fatalf("first RegisterPolicy = %+v %v, %v", rec, created, err)
	}
	again, created, err := st.RegisterPolicy(ctx, p)
	if err != nil || created || again.SHA256 != rec.SHA256 || !again.RegisteredAt.Equal(rec.RegisteredAt) {
		t.Fatalf("repeat RegisterPolicy = %+v %v, %v", again, created, err)
	}
	if diff := cmp.Diff(p, again.Policy); diff != "" {
		t.Fatalf("stored policy differs (-registered +read):\n%s", diff)
	}
	changed := domain.DefaultPolicy("region-1", 150)
	if _, _, err := st.RegisterPolicy(ctx, changed); !errors.Is(err, ports.ErrPolicyConflict) {
		t.Fatalf("other content under the same version = %v, want ErrPolicyConflict", err)
	}
	changed.Version = p.Version + 1
	if rec2, created, err := st.RegisterPolicy(ctx, changed); err != nil || !created || rec2.SHA256 == rec.SHA256 {
		t.Fatalf("new version = %+v %v, %v", rec2, created, err)
	}
	if _, ok, err := st.Policy(ctx, "region-1", 99); err != nil || ok {
		t.Fatalf("Policy of an unknown version = %v, %v", ok, err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	news := 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, created, err := st.RegisterPolicy(ctx, domain.DefaultPolicy("race", 100))
			if err != nil {
				t.Error(err)
			}
			mu.Lock()
			defer mu.Unlock()
			if created {
				news++
			}
		}()
	}
	wg.Wait()
	if news != 1 || count(t, pool, "SELECT count(*) FROM policy_versions WHERE policy_id = 'race'") != 1 {
		t.Fatalf("concurrent registrations created %d records", news)
	}
	for _, bad := range []domain.Policy{{Version: 1}, {PolicyID: "x"}} {
		if _, _, err := st.RegisterPolicy(ctx, bad); !errors.Is(err, ports.ErrInvalid) {
			t.Fatalf("RegisterPolicy(%+v) = %v, want ErrInvalid", bad, err)
		}
	}
}

// planFixture возвращает версию плана арендатора t1 на дату date с одним
// вариантом и одним рейсом.
func planFixture(version, date string) domain.Plan {
	start := time.Date(2026, 11, 24, 4, 0, 0, 0, time.UTC)
	return domain.Plan{
		PlanVersion: version, SourceProfile: "SYN", Timezone: "Asia/Yekaterinburg", TenantID: "t1", ServiceDate: date,
		Patterns: []domain.RoutePattern{{PatternID: "p1", RouteNumber: "1", Direction: domain.DirectionForward,
			Shape: []domain.LatLon{{Lat: 61, Lon: 69}, {Lat: 61.01, Lon: 69.01}}}},
		Trips: []domain.TripInstance{{TripID: version + "-t1", PatternID: "p1", ServiceDate: date, PlannedStart: start, PlannedEnd: start.Add(time.Hour)}},
	}
}

// TestPlanStoreStops15 проверяет реестр версий плана по дате обслуживания
// (бэклог 4, stops-15) по правилам реестра памяти: на дату действует
// опубликованная версия с наибольшим уже наступившим EffectiveFrom (нулевой
// - момент публикации), при равенстве - опубликованная позже; черновик и
// ещё не вступившая версия не действуют, но видны в списке версий; повтор
// публикации того же содержания безопасен, другое содержание под той же
// версией, версия без даты и блокирующее замечание проверки -
// ports.ErrInvalid.
func TestPlanStoreStops15(t *testing.T) {
	ctx := context.Background()
	st, _ := newTestStore(t)
	first, err := st.PublishPlan(ctx, planFixture("v1", "2026-11-24"))
	if err != nil || first.Status != domain.PlanPublished || first.PublishedAt.IsZero() || !first.EffectiveFrom.Equal(first.PublishedAt) {
		t.Fatalf("PublishPlan = %s %v %v, %v", first.Status, first.PublishedAt, first.EffectiveFrom, err)
	}
	if got, ok, err := st.PlanFor(ctx, "t1", "2026-11-24"); err != nil || !ok || got.PlanVersion != "v1" || !cmp.Equal(got, first) {
		t.Fatalf("PlanFor = %s %v, %v", got.PlanVersion, ok, err)
	}
	if _, ok, err := st.PlanFor(ctx, "t1", "2026-11-25"); err != nil || ok {
		t.Fatalf("PlanFor of a date without a plan = %v, %v", ok, err)
	}
	early := planFixture("v0", "2026-11-24")
	early.EffectiveFrom = time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC)
	if _, err := st.PublishPlan(ctx, early); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := st.PlanFor(ctx, "t1", "2026-11-24"); got.PlanVersion != "v1" {
		t.Fatalf("PlanFor = %s, want v1 (latest effective_from)", got.PlanVersion)
	}
	future := planFixture("v2", "2026-11-24")
	future.EffectiveFrom = time.Now().Add(time.Hour).UTC()
	if _, err := st.PublishPlan(ctx, future); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := st.PlanFor(ctx, "t1", "2026-11-24"); got.PlanVersion != "v1" {
		t.Fatalf("a version that is not yet in effect was chosen: %s", got.PlanVersion)
	}
	tie := planFixture("v1b", "2026-11-24")
	tie.EffectiveFrom = first.EffectiveFrom
	if _, err := st.PublishPlan(ctx, tie); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := st.PlanFor(ctx, "t1", "2026-11-24"); got.PlanVersion != "v1b" {
		t.Fatalf("equal effective_from: PlanFor = %s, want the later publication v1b", got.PlanVersion)
	}
	draft := planFixture("v-draft", "2026-11-24")
	draft.Status = domain.PlanDraft
	if _, err := st.PublishPlan(ctx, draft); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := st.PlanFor(ctx, "t1", "2026-11-24"); got.PlanVersion != "v1b" {
		t.Fatalf("a draft took effect: PlanFor = %s", got.PlanVersion)
	}
	again, err := st.PublishPlan(ctx, planFixture("v1", "2026-11-24"))
	if err != nil || !again.PublishedAt.Equal(first.PublishedAt) {
		t.Fatalf("repeat publication = %v, %v; want the stored version", again.PublishedAt, err)
	}
	other := planFixture("v1", "2026-11-24")
	other.Trips[0].PlannedEnd = other.Trips[0].PlannedEnd.Add(time.Minute)
	if _, err := st.PublishPlan(ctx, other); !errors.Is(err, ports.ErrInvalid) {
		t.Fatalf("other content under the same version = %v, want ErrInvalid", err)
	}
	blocked := planFixture("v-blocked", "2026-11-24")
	blocked.Issues = []domain.PlanIssue{{Code: "STOP_ORDER", Severity: domain.IssueError, Message: "порядок остановок"}}
	if _, err := st.PublishPlan(ctx, blocked); !errors.Is(err, ports.ErrInvalid) {
		t.Fatalf("plan with a blocking issue = %v, want ErrInvalid", err)
	}
	if _, err := st.PublishPlan(ctx, planFixture("v-nodate", "")); !errors.Is(err, ports.ErrInvalid) {
		t.Fatalf("plan without a service date = %v, want ErrInvalid", err)
	}
	warned := planFixture("v-warned", "2026-11-27")
	warned.Issues = []domain.PlanIssue{{Code: "LINE_PAST_LAST_STOP", Severity: domain.IssueWarning, Message: "линия продолжается"}}
	warned.PublishedBy = "engineer-1"
	if _, err := st.PublishPlan(ctx, warned); err != nil {
		t.Fatal(err)
	}
	infos, err := st.PlanVersions(ctx, "t1", "2026-11-24")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, in := range infos {
		names = append(names, in.PlanVersion+"/"+string(in.Status))
	}
	if want := []string{"v1/PUBLISHED", "v0/PUBLISHED", "v2/PUBLISHED", "v1b/PUBLISHED", "v-draft/DRAFT"}; !cmp.Equal(names, want) {
		t.Fatalf("PlanVersions(2026-11-24) = %v, want %v", names, want)
	}
	all, err := st.PlanVersions(ctx, "t1", "")
	last := all[len(all)-1]
	if err != nil || len(all) != 6 || last.PlanVersion != "v-warned" || last.Warnings != 1 || last.Trips != 1 || last.PublishedBy != "engineer-1" || last.ServiceDate != "2026-11-27" {
		t.Fatalf("PlanVersions(all) = %+v, %v", all, err)
	}
	if _, _, err := st.PlanFor(ctx, "t1", "24.11.2026"); !errors.Is(err, ports.ErrInvalid) {
		t.Fatalf("PlanFor with a bad date = %v, want ErrInvalid", err)
	}
	if _, ok, err := st.PlanFor(ctx, "t2", "2026-11-24"); err != nil || ok {
		t.Fatalf("plan of another tenant = %v, %v", ok, err)
	}
}

// TestAssignmentStoreBacklog3 проверяет наряд и привязки (бэклог 3,
// решение заказчика 4) по правилам хранилища памяти: привязка действует в
// [ValidFrom, ValidTo), пустая роль - primary, пробелы по краям
// отбрасываются; назначения одного рейса образуют цепочку Supersedes в
// порядке записи, в том числе при конкурентной записи; заданное время
// записи сохраняется; недопустимые записи - ports.ErrInvalid; таблицы
// неизменяемы.
func TestAssignmentStoreBacklog3(t *testing.T) {
	ctx := context.Background()
	st, pool := newTestStore(t)
	t0 := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	b1, err := st.AddBinding(ctx, domain.DeviceBinding{TenantID: "t1", DeviceID: " dev-1 ", VehicleID: "bus-1",
		ValidFrom: t0, ValidTo: t0.Add(12 * time.Hour), Reason: "установка", CreatedBy: "engineer-1"})
	if err != nil || b1.ID != "bind-000000000001" || b1.CreatedAt.IsZero() || b1.Role != domain.DevicePrimary || b1.DeviceID != "dev-1" {
		t.Fatalf("AddBinding = %+v, %v", b1, err)
	}
	b2, err := st.AddBinding(ctx, domain.DeviceBinding{TenantID: "t1", DeviceID: "dev-1", VehicleID: "bus-2", Role: domain.DevicePrimary,
		ValidFrom: t0.Add(12 * time.Hour), Reason: "перенос трекера", CreatedBy: "engineer-1", CreatedAt: t0.Add(13 * time.Hour)})
	if err != nil || !b2.CreatedAt.Equal(t0.Add(13*time.Hour)) {
		t.Fatalf("AddBinding with a given created_at = %+v, %v", b2, err)
	}
	active, err := st.Bindings(ctx, "t1", ports.AssignmentQuery{DeviceID: "dev-1", At: t0.Add(12 * time.Hour)})
	if err != nil || len(active) != 1 || active[0].ID != b2.ID {
		t.Fatalf("bindings at the move = %+v, %v; want only the new one (ValidTo is exclusive)", active, err)
	}
	all, err := st.Bindings(ctx, "t1", ports.AssignmentQuery{})
	if err != nil || len(all) != 2 || !cmp.Equal(all[0], b1) {
		t.Fatalf("all bindings = %+v, %v", all, err)
	}
	if byVehicle, err := st.Bindings(ctx, "t1", ports.AssignmentQuery{VehicleID: "bus-2"}); err != nil || len(byVehicle) != 1 {
		t.Fatalf("bindings of bus-2 = %+v, %v", byVehicle, err)
	}
	for _, bad := range []domain.DeviceBinding{
		{TenantID: "t1", VehicleID: "bus-1", ValidFrom: t0},
		{TenantID: "t1", DeviceID: "d", VehicleID: "bus-1", Role: "backup", ValidFrom: t0},
		{TenantID: "t1", DeviceID: "d", VehicleID: "bus-1"},
		{TenantID: "t1", DeviceID: "d", VehicleID: "bus-1", Role: domain.DeviceSecondary, ValidFrom: t0, ValidTo: t0},
	} {
		if _, err := st.AddBinding(ctx, bad); !errors.Is(err, ports.ErrInvalid) {
			t.Fatalf("AddBinding(%+v) = %v, want ErrInvalid", bad, err)
		}
	}

	order := domain.VehicleAssignment{TenantID: "t1", ServiceDate: "2026-11-28", TripID: " trip-1 ",
		VehicleID: "bus-1", Source: domain.AssignmentOrder, Reason: "суточный наряд", CreatedBy: "order-file"}
	a1, err := st.AddAssignment(ctx, order)
	if err != nil || a1.Supersedes != "" || a1.ID != "asg-000000000001" || a1.TripID != "trip-1" {
		t.Fatalf("first assignment = %+v, %v", a1, err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sub := domain.VehicleAssignment{TenantID: "t1", ServiceDate: "2026-11-28", TripID: "trip-1", VehicleID: fmt.Sprintf("bus-%d", 10+i),
				EffectiveFrom: t0.Add(5 * time.Hour), Source: domain.AssignmentDispatcher, Reason: "подмена", CreatedBy: "dispatcher-1"}
			if _, err := st.AddAssignment(ctx, sub); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	chain, err := st.Assignments(ctx, "t1", ports.AssignmentQuery{ServiceDate: "2026-11-28", TripID: "trip-1"})
	if err != nil || len(chain) != 7 {
		t.Fatalf("assignments of trip-1 = %d, %v; want 7", len(chain), err)
	}
	seen := map[string]bool{}
	for i := 1; i < len(chain); i++ {
		if chain[i].Supersedes != chain[i-1].ID || chain[i].CreatedAt.Before(chain[i-1].CreatedAt) || seen[chain[i].Supersedes] {
			t.Fatalf("assignment %d supersedes %q at %v, want %q after %v", i, chain[i].Supersedes, chain[i].CreatedAt, chain[i-1].ID, chain[i-1].CreatedAt)
		}
		seen[chain[i].Supersedes] = true
	}
	block, err := st.AddAssignment(ctx, domain.VehicleAssignment{TenantID: "t1", ServiceDate: "2026-11-28", BlockID: "block-1", VehicleID: "bus-1",
		Source: domain.AssignmentOrder, Reason: "суточный наряд"})
	if err != nil || block.Supersedes != "" || !strings.HasPrefix(block.ID, "asg-") {
		t.Fatalf("block assignment = %+v, %v", block, err)
	}
	if byVehicle, err := st.Assignments(ctx, "t1", ports.AssignmentQuery{VehicleID: "bus-1"}); err != nil || len(byVehicle) != 2 {
		t.Fatalf("assignments of bus-1 = %d, %v; want 2", len(byVehicle), err)
	}
	if other, err := st.Assignments(ctx, "t2", ports.AssignmentQuery{}); err != nil || len(other) != 0 {
		t.Fatalf("assignments of another tenant = %d, %v", len(other), err)
	}
	for _, bad := range []domain.VehicleAssignment{
		{TenantID: "t1", ServiceDate: "2026-11-28", VehicleID: "bus-1", Reason: "x"},
		{TenantID: "t1", ServiceDate: "2026-11-28", TripID: "a", BlockID: "b", VehicleID: "bus-1", Reason: "x"},
		{TenantID: "t1", ServiceDate: "2026-11-28", TripID: "a", VehicleID: "bus-1", Reason: "  "},
		{TenantID: "t1", ServiceDate: "28.11.2026", TripID: "a", VehicleID: "bus-1", Reason: "x"},
		{TenantID: "t1", ServiceDate: "2026-11-28", TripID: "a", VehicleID: " ", Reason: "x"},
		{TenantID: "t1", ServiceDate: "2026-11-28", TripID: "a", VehicleID: "bus-1", Reason: "x", Source: "GUESS"},
	} {
		if _, err := st.AddAssignment(ctx, bad); !errors.Is(err, ports.ErrInvalid) {
			t.Fatalf("AddAssignment(%+v) = %v, want ErrInvalid", bad, err)
		}
	}
	if _, err := st.Assignments(ctx, "t1", ports.AssignmentQuery{ServiceDate: "28.11"}); !errors.Is(err, ports.ErrInvalid) {
		t.Fatalf("Assignments with a bad date = %v, want ErrInvalid", err)
	}
	for _, sql := range []string{"UPDATE vehicle_assignments SET vehicle_id = 'x'", "DELETE FROM device_bindings"} {
		if _, err := pool.Exec(ctx, sql); pgCode(err) != "23000" {
			t.Fatalf("%s = %v, want SQLSTATE 23000", sql, err)
		}
	}
}

// TestRetentionSetting проверяет срок хранения (решение заказчика 7):
// без записи действует 365 суток, срок меньше года отклоняется, 0 - без
// срока, повтор той же настройки не пишет новую строку.
func TestRetentionSetting(t *testing.T) {
	ctx := context.Background()
	st, pool := newTestStore(t)
	if r, err := st.Retention(ctx); err != nil || r.Days != DefaultRetentionDays || !r.SetAt.IsZero() {
		t.Fatalf("default retention = %+v, %v", r, err)
	}
	if _, err := st.SetRetention(ctx, 90, "engineer"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("90 days = %v, want ErrInvalidInput", err)
	}
	r, err := st.SetRetention(ctx, 730, "engineer")
	if err != nil || r.Days != 730 || r.SetAt.IsZero() {
		t.Fatalf("SetRetention(730) = %+v, %v", r, err)
	}
	if _, err := st.SetRetention(ctx, 730, "engineer"); err != nil || count(t, pool, "SELECT count(*) FROM storage_settings") != 1 {
		t.Fatalf("repeat of the same setting wrote a row or failed: %v", err)
	}
	if r, err := st.SetRetention(ctx, 0, "engineer"); err != nil || r.Days != 0 {
		t.Fatalf("SetRetention(0) = %+v, %v", r, err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO storage_settings (track_retention_days, set_by) VALUES (30, 'x')"); pgCode(err) != "23514" {
		t.Fatalf("direct 30 days = %v, want a check violation", err)
	}
}
