package engine

import (
	"context"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// churnCounts - число ревизий рейса в сценарии поздних данных: всего,
// окончательных и созданных после первой окончательной ревизии.
type churnCounts struct {
	total, final, afterFinal int
}

// countChurn считает ревизии рейса tripID по истории h.
func countChurn(h *harness, tripID string) churnCounts {
	var c churnCounts
	seenFinal := false
	for _, v := range h.history(tripID) {
		c.total++
		if v.Status == domain.StatusFinal {
			c.final++
			if seenFinal {
				c.afterFinal++
			}
			seenFinal = true
		}
	}
	return c
}

// churnLateTail - сценарий stream-12 и telemetry-06: рейс T1 принимает
// точки в пути по одной до 6-й минуты, завершается по плану с открытым
// хвостовым разрывом, а остальные точки приходят поздно по одной на вызов
// Ingest в той же дате наряда. Возвращает ядро и счётчики ревизий T1.
func churnLateTail(t *testing.T, seed uint64) (*harness, churnCounts) {
	t.Helper()
	h := newHarness(t)
	pts := drive(t1Start, straightFwd, randomDts(seed, 64), 30*time.Second)
	msgs := tripMessages(pts, "T1", true)
	cut := t1Start.Add(6 * time.Minute)
	var late []int
	for i, p := range pts {
		if p.t.Before(cut) {
			h.ingest(msgs[i:i+1], p.t.Add(2*time.Second))
			continue
		}
		late = append(late, i)
	}
	h.advance(afterAll())
	for k, i := range late {
		h.ingest(msgs[i:i+1], afterAll().Add(time.Duration(k+1)*time.Second))
	}
	return h, countChurn(h, "T1")
}

// churnAllLate - сценарий ленты compose: часы сервера уже после конца
// рейсов, оба рейса завершены по плану без данных, затем все точки
// приходят по порядку по одной на вызов Ingest.
func churnAllLate(t *testing.T, seed uint64) (*harness, churnCounts, churnCounts) {
	t.Helper()
	h := newHarness(t)
	t1, t2, msgs := fullDay(seed, true)
	h.advance(afterAll())
	pts := append(append([]point(nil), t1...), t2...)
	ordered := sortedCopy(msgs, pts)
	for k := range ordered {
		h.ingest(ordered[k:k+1], afterAll().Add(time.Duration(k+1)*time.Second))
	}
	return h, countChurn(h, "T1"), countChurn(h, "T2")
}

// churnBatches - история рейса T1 после окончательного вердикта без данных
// приходит batches пачками по порядку.
func churnBatches(t *testing.T, seed uint64, batches int) churnCounts {
	t.Helper()
	h := newHarness(t)
	pts := drive(t1Start, straightFwd, randomDts(seed, 64), 30*time.Second)
	msgs := tripMessages(pts, "T1", true)
	h.advance(afterAll())
	size := (len(msgs) + batches - 1) / batches
	for b := 0; b*size < len(msgs); b++ {
		hi := min((b+1)*size, len(msgs))
		h.ingest(msgs[b*size:hi], afterAll().Add(time.Duration(b+1)*time.Minute))
	}
	return countChurn(h, "T1")
}

// TestMeasureRevisionChurn печатает число ревизий в сценариях поздних
// данных (бэклог 19): хвост по одной точке, лента compose по одной точке и
// история десятью пачками. До волны 5 (замер в
// deliverables/wave5/engine/churn-before.txt) хвост давал 48 окончательных
// ревизий на рейс, лента - 69-71, пачки - 10-11.
func TestMeasureRevisionChurn(t *testing.T) {
	for _, seed := range []uint64{3, 7, 11} {
		_, tail := churnLateTail(t, seed)
		_, a1, a2 := churnAllLate(t, seed)
		b := churnBatches(t, seed, 10)
		t.Logf("seed %d: late tail total=%d final=%d after_final=%d; all late T1 total=%d final=%d after_final=%d, T2 total=%d final=%d after_final=%d; 10 batches total=%d final=%d after_final=%d",
			seed, tail.total, tail.final, tail.afterFinal, a1.total, a1.final, a1.afterFinal, a2.total, a2.final, a2.afterFinal, b.total, b.final, b.afterFinal)
	}
}

// TestLateTailChurnStream12 проверяет stream-12 и telemetry-06: открытый
// хвостовой разрыв завершённого рейса входит в ключ решения без границ,
// поэтому поздняя точка, которая только сдвигает начало хвоста, новой
// окончательной ревизии не создаёт; ревизии остаются при смене остановок,
// критериев, итога и при исчезновении разрыва. Итог совпадает с
// отсортированным эталоном, а число окончательных ревизий после первой не
// больше 12 (до волны 5 - 47 на тех же данных).
func TestLateTailChurnStream12(t *testing.T) {
	for _, seed := range []uint64{3, 7, 11, 19} {
		h, c := churnLateTail(t, seed)
		if c.afterFinal > 12 {
			t.Errorf("seed %d: %d final revisions after the first one", seed, c.afterFinal)
		}
		pts := drive(t1Start, straightFwd, randomDts(seed, 64), 30*time.Second)
		ref := newHarness(t)
		ref.ingest(tripMessages(pts, "T1", true), afterAll())
		ref.advance(afterAll())
		if got, want := Canonical(h.latest("T1")), Canonical(ref.latest("T1")); !got.Equal(want) {
			t.Errorf("seed %d: final decision differs from the sorted reference\n got %+v\nwant %+v", seed, got, want)
		}
	}
	for _, seed := range []uint64{3, 7} {
		h, a1, a2 := churnAllLate(t, seed)
		if a1.total > 14 || a2.total > 14 {
			t.Errorf("seed %d: compose-like feed gave %d and %d revisions", seed, a1.total, a2.total)
		}
		if v := h.latest("T1"); v.Status != domain.StatusFinal || v.Result != domain.TriPass {
			t.Errorf("seed %d: T1 %s %s", seed, v.Status, v.Result)
		}
	}
}

// TestOpenDeviationNoRevisionPerPoint проверяет telemetry-06: точки,
// которые только продлевают идущий сход (возврат на трассу ещё не
// наблюдался), ревизий не создают; ревизии есть при подтверждении схода и
// при его закрытии, а итоговые границы схода совпадают с отсортированным
// эталоном.
func TestOpenDeviationNoRevisionPerPoint(t *testing.T) {
	h := newHarness(t)
	pts := drive(t1Start, detourFwd, []int{5}, 30*time.Second)
	msgs := tripMessages(pts, "T1", true)
	during := 0
	closed := false
	for i, p := range pts {
		before := len(h.history("T1"))
		h.ingest(msgs[i:i+1], p.t.Add(time.Second))
		added := len(h.history("T1")) - before
		if p.offRouteM() > 100 {
			during += added
		}
		if !closed && p.offRouteM() == 0 && p.x > 5800 && added > 0 {
			closed = true
		}
	}
	if during > 2 {
		t.Fatalf("%d revisions while the bus stayed off the route", during)
	}
	if !closed {
		t.Fatal("no revision when the deviation closed")
	}
	h.advance(afterAll())
	ref := newHarness(t)
	ref.ingest(msgs, afterAll())
	ref.advance(afterAll())
	got, want := h.latest("T1"), ref.latest("T1")
	if !Canonical(got).Equal(Canonical(want)) || len(got.Violations) != len(want.Violations) {
		t.Fatalf("final verdict differs from the sorted reference")
	}
	for i := range got.Violations {
		g, w := got.Violations[i], want.Violations[i]
		if !g.Start.Earliest.Equal(w.Start.Earliest) || !g.End.Latest.Equal(w.End.Latest) || g.MaxDistanceM != w.MaxDistanceM {
			t.Fatalf("violation %d bounds %+v, reference %+v", i, g, w)
		}
	}
}

// TestRevisionSignificanceProduct08 проверяет значимость уведомлений
// trip.revised (stream-01, product-08): первая ревизия и смена итога или
// критериев - MAJOR, а продвижение по остановкам без смены итога - MINOR;
// у каждого уведомления о ревизии значимость задана.
func TestRevisionSignificanceProduct08(t *testing.T) {
	h := newHarness(t)
	sub, err := h.eng.Subscribe(t.Context(), tenant)
	if err != nil {
		t.Fatal(err)
	}
	pts := drive(t1Start, straightFwd, []int{10}, 30*time.Second)
	for i, m := range tripMessages(pts, "T1", true) {
		h.ingest([]ports.RawMessage{m}, pts[i].t.Add(time.Second))
	}
	h.advance(afterAll())
	var major, minor int
	for _, n := range kinds(drain(sub), NotifyTripRevised) {
		if n.TripID != "T1" {
			continue
		}
		switch n.Significance {
		case ports.SignificanceMajor:
			major++
		case ports.SignificanceMinor:
			minor++
		default:
			t.Fatalf("revision %d without significance", n.Version)
		}
	}
	hist := h.history("T1")
	if major == 0 || minor == 0 || major+minor != len(hist) {
		t.Fatalf("major %d minor %d of %d revisions", major, minor, len(hist))
	}
	if significance(hist[0], false, hist[0]) != ports.SignificanceMajor {
		t.Fatal("first revision is not MAJOR")
	}
}

// TestIngestTimedCoalesces проверяет бэклог 19 для пачки брокера: поздние
// точки окончательного рейса с разными временами приёма одним вызовом
// IngestTimed дают не больше одной новой ревизии рейса и тот же итог, что
// тот же поток по одной точке на вызов.
func TestIngestTimedCoalesces(t *testing.T) {
	h, rest, before := lateTail(t, 41)
	timed := make([]TimedMessage, len(rest))
	for i, m := range rest {
		timed[i] = TimedMessage{Message: m, ReceivedAt: afterAll().Add(time.Duration(i+1) * time.Second)}
	}
	h.clock.Set(afterAll().Add(time.Minute))
	res, err := h.eng.IngestTimed(context.Background(), timed)
	if err != nil || res.Accepted != len(rest) {
		t.Fatalf("timed batch: %+v %v", res, err)
	}
	if n := len(h.history("T1")) - before.Revision; n > 1 {
		t.Fatalf("one timed batch created %d revisions", n)
	}
	single, _, _ := lateTail(t, 41)
	for i, m := range rest {
		single.ingest([]ports.RawMessage{m}, afterAll().Add(time.Duration(i+1)*time.Second))
	}
	if got, want := Canonical(h.latest("T1")), Canonical(single.latest("T1")); !got.Equal(want) {
		t.Fatalf("timed batch decision differs from point by point\n got %+v\nwant %+v", got, want)
	}
}
