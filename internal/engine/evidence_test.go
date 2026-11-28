package engine

import (
	"context"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/memstore"
	"transitlab/internal/ports"
	"transitlab/internal/telemetry"
)

// steady возвращает точки движения по straightFwd с шагом step секунд от
// start до прибытия и ещё tail после него.
func steady(start time.Time, step int, tail time.Duration) []point {
	return drive(start, straightFwd, []int{step}, tail)
}

// TestGapEvidenceOnlyRevision проверяет решение о ревизиях по
// доказательствам: разрыв 90 с между остановками не меняет критерии, но
// входит в карточку; досылка, закрывающая разрыв, создаёт новую ревизию с
// причиной "OBSERVATION_GAP removed" при том же итоге, а прежняя ревизия
// сохраняет разрыв.
func TestGapEvidenceOnlyRevision(t *testing.T) {
	h := newHarness(t)
	pts := steady(t1Start, 10, 30*time.Second)
	msgs := tripMessages(pts, "T1", true)
	gapFrom, gapTo := t1Start.Add(330*time.Second), t1Start.Add(420*time.Second)
	var held []ports.RawMessage
	for i, p := range pts {
		if p.t.After(gapFrom) && p.t.Before(gapTo) {
			held = append(held, msgs[i])
			continue
		}
		h.ingest(msgs[i:i+1], p.t.Add(time.Second))
	}
	h.advance(t1End.Add(15 * time.Minute))
	prev := h.latest("T1")
	if prev.Result != domain.TriPass || prev.C.State != domain.TriPass || len(prev.Gaps) != 1 {
		t.Fatalf("before backfill: %+v gaps %+v", Canonical(prev), prev.Gaps)
	}
	g := prev.Gaps[0]
	if g.Type != domain.EventObservationGap || !g.Start.Earliest.Equal(gapFrom) || !g.End.Latest.Equal(gapTo) || g.ObservedDurationS != 90 {
		t.Fatalf("gap event %+v", g)
	}
	if prev.Dwells == nil || prev.QualityEvents == nil || len(prev.Dwells) != 0 {
		t.Fatalf("evidence lists must be present and empty: dwells %v quality %v", prev.Dwells, prev.QualityEvents)
	}
	res := h.ingest(held, t1End.Add(20*time.Minute))
	if len(res.Revised) != 1 {
		t.Fatalf("backfill revised %v, want T1", res.Revised)
	}
	v := h.latest("T1")
	if v.Result != prev.Result || v.C.State != prev.C.State || len(v.Gaps) != 0 || v.Revision != prev.Revision+1 {
		t.Fatalf("after backfill: %+v gaps %+v", Canonical(v), v.Gaps)
	}
	if !strings.Contains(v.ChangeReason, "late data") || !strings.Contains(v.ChangeReason, "OBSERVATION_GAP removed") {
		t.Fatalf("change reason %q", v.ChangeReason)
	}
	if old := h.history("T1")[prev.Revision-1]; len(old.Gaps) != 1 || !Canonical(old).Equal(Canonical(prev)) {
		t.Fatal("previous revision lost its gap")
	}
}

// dwellTrip возвращает точки рейса T1 со стоянкой: движение до 6000 м,
// стоянка stand с нулевой скоростью и продолжение до конца трассы; шаг
// step секунд.
func dwellTrip(step int, stand time.Duration) []point {
	var out []point
	stopAt := t1Start.Add(600 * time.Second)
	for t := t1Start; !t.After(stopAt.Add(stand + 630*time.Second)); t = t.Add(time.Duration(step) * time.Second) {
		var x, speed float64
		switch {
		case !t.After(stopAt):
			x, speed = busMps*t.Sub(t1Start).Seconds(), busMps*3.6
		case !t.After(stopAt.Add(stand)):
			x, speed = 6000, 0
		default:
			x, speed = math.Min(6000+busMps*t.Sub(stopAt.Add(stand)).Seconds(), lineLenM), busMps*3.6
		}
		if x >= lineLenM {
			speed = 0
		}
		out = append(out, point{t: t, x: x, speedKmh: speed, course: 90})
	}
	return out
}

// TestDwellRevisionOnce проверяет, что критическая стоянка создаёт одну
// ревизию при появлении (LONG_DWELL с началом в первой точке с нулевой
// скоростью), а её рост с каждой точкой стоящего ТС ревизий не создаёт;
// итоговая ревизия содержит полную длительность стоянки.
func TestDwellRevisionOnce(t *testing.T) {
	h := newHarness(t)
	stand := 7 * time.Minute
	pts := dwellTrip(10, stand)
	msgs := tripMessages(pts, "T1", true)
	stopAt := t1Start.Add(600 * time.Second)
	var during []domain.Verdict
	for i, p := range pts {
		before := len(h.history("T1"))
		h.ingest(msgs[i:i+1], p.t.Add(time.Second))
		if p.t.After(stopAt) && !p.t.After(stopAt.Add(stand)) {
			during = append(during, h.history("T1")[before:]...)
		}
	}
	if len(during) != 1 || !strings.Contains(during[0].ChangeReason, "LONG_DWELL added") || len(during[0].Dwells) != 1 {
		var reasons []string
		for _, v := range during {
			reasons = append(reasons, v.ChangeReason)
		}
		t.Fatalf("revisions while standing: %d %q", len(during), reasons)
	}
	firstStill := stopAt.Add(10 * time.Second)
	if d := during[0].Dwells[0]; !d.Start.Earliest.Equal(firstStill) || d.ObservedDurationS < 300 || d.ObservedDurationS >= 310 {
		t.Fatalf("dwell at first report %+v", d)
	}
	h.advance(t1End.Add(30 * time.Minute))
	v := h.latest("T1")
	if len(v.Dwells) != 1 || v.Dwells[0].ObservedDurationS != stopAt.Add(stand).Sub(firstStill).Seconds() || v.Result != domain.TriPass {
		t.Fatalf("final dwell %+v result %s", v.Dwells, v.Result)
	}
}

// boundaryDay строит день с выбросом у границы окон рейсов: T1 доезжает до
// конца трассы и стоит на конечной, T2 стоит и уезжает обратно; первые три
// точки окна T2 (с середины перерыва) - выброс на 600 м от трассы.
// Возвращает точки, сообщения и идентификаторы точек выброса.
func boundaryDay() ([]point, []ports.RawMessage, []string) {
	mid := t1End.Add(t2Start.Sub(t1End) / 2)
	var pts []point
	var ids []string
	for _, p := range drive(t1Start, straightFwd, []int{10}, 0) {
		pts = append(pts, p)
		ids = append(ids, fmt.Sprintf("T1-%d", len(ids)+1))
	}
	last := pts[len(pts)-1].t
	for t := last.Add(10 * time.Second); t.Before(t2Start); t = t.Add(5 * time.Second) {
		p := point{t: t, x: lineLenM, course: 90}
		id := fmt.Sprintf("B-%d", len(ids)+1)
		if !t.Before(mid) && t.Before(mid.Add(15*time.Second)) {
			p.y = 600
			id = fmt.Sprintf("S-%d", len(ids)+1)
		}
		pts = append(pts, p)
		ids = append(ids, id)
	}
	for _, p := range drive(t2Start, straightRev, []int{10}, 30*time.Second) {
		pts = append(pts, p)
		ids = append(ids, fmt.Sprintf("T2-%d", len(ids)+1))
	}
	msgs := make([]ports.RawMessage, len(pts))
	var spikes []string
	for i, p := range pts {
		seq := int64(i + 1)
		msgs[i] = pointMsg(p, msgOpt{id: ids[i], seq: &seq})
		if strings.HasPrefix(ids[i], "S-") {
			spikes = append(spikes, ids[i])
		}
	}
	return pts, msgs, spikes
}

// TestKinematicContextAcrossBoundary проверяет область кинематического
// фильтра: выброс в начале окна T2 по точкам одного окна не распознаётся
// (он крайний участок), а по истории устройства с запасом вокруг окна
// распознаётся как POSITION_SPIKE; признаки точек рейса совпадают с
// фильтром по всему потоку устройства, как в transitlab-eval.
func TestKinematicContextAcrossBoundary(t *testing.T) {
	pts, msgs, spikes := boundaryDay()
	if len(spikes) != 3 {
		t.Fatalf("fixture: %d spike points", len(spikes))
	}
	h := newHarness(t)
	h.ingest(sortedCopy(msgs, pts), afterAll())
	h.advance(afterAll())
	ctx := context.Background()
	win, _ := h.eng.assigner.Window("T2")
	got, err := h.eng.tripObservations(ctx, "T2", win)
	if err != nil {
		t.Fatal(err)
	}
	all, _ := h.store.Range(ctx, tenant, device, day, day.Add(48*time.Hour))
	full := make([]domain.Observation, len(all))
	for i, o := range all {
		full[i] = memstore.CloneObservation(o)
	}
	telemetry.FlagKinematics(full, h.eng.pol.ImpliedSpeedMaxKmh, h.eng.maxBurstS)
	flags := map[string][]domain.QualityFlag{}
	for _, o := range full {
		flags[o.EventID] = o.Flags
	}
	var window []domain.Observation
	for _, o := range got {
		if fmt.Sprint(o.Flags) != fmt.Sprint(flags[o.EventID]) {
			t.Errorf("%s: engine flags %v, device stream flags %v", o.EventID, o.Flags, flags[o.EventID])
		}
		c := memstore.CloneObservation(o)
		c.Flags = nil
		window = append(window, c)
	}
	telemetry.FlagKinematics(window, h.eng.pol.ImpliedSpeedMaxKmh, h.eng.maxBurstS)
	byID := map[string]domain.Observation{}
	for _, o := range got {
		byID[o.EventID] = o
	}
	for _, o := range window {
		if !strings.HasPrefix(o.EventID, "S-") {
			continue
		}
		if o.HasFlag(domain.FlagPositionSpike) {
			t.Fatalf("fixture does not discriminate: window-only filter flags %s", o.EventID)
		}
		if e := byID[o.EventID]; !e.HasFlag(domain.FlagPositionSpike) || e.UsableForGeometry() {
			t.Fatalf("%s not flagged with device context: %v", o.EventID, e.Flags)
		}
	}
	for _, id := range spikes {
		if _, ok := byID[id]; !ok {
			t.Fatalf("spike %s is not a T2 observation", id)
		}
	}
}

// TestContextLateDataRecomputesNeighbour проверяет L02 на границе рейсов:
// точки T1, пришедшие после всех точек T2 (включая выброс в начале окна
// T2), дают тот же итог обоих рейсов, что отсортированный эталон; если
// решение T2 без контекста отличалось, T2 получает новую ревизию.
func TestContextLateDataRecomputesNeighbour(t *testing.T) {
	pts, msgs, _ := boundaryDay()
	ref := referenceDecisions(t, msgs, pts)
	mid := t1End.Add(t2Start.Sub(t1End) / 2)
	var early, late []ports.RawMessage
	var earlyPts, latePts []point
	for i, p := range pts {
		if p.t.Before(mid) {
			late, latePts = append(late, msgs[i]), append(latePts, p)
		} else {
			early, earlyPts = append(early, msgs[i]), append(earlyPts, p)
		}
	}
	h := newHarness(t)
	h.ingest(sortedCopy(early, earlyPts), afterAll())
	h.advance(afterAll())
	before := h.latest("T2")
	h.ingest(sortedCopy(late, latePts), afterAll().Add(time.Minute))
	h.advance(afterAll().Add(time.Hour))
	for _, trip := range []string{"T1", "T2"} {
		if got := Canonical(h.latest(trip)); !got.Equal(ref[trip]) {
			t.Fatalf("%s differs from the sorted reference\n got %+v\nwant %+v", trip, got, ref[trip])
		}
	}
	if !Canonical(before).Equal(ref["T2"]) && h.latest("T2").Revision == before.Revision {
		t.Fatal("T2 was not recomputed after context data arrived")
	}
}

// TestMarkNeighbourTrips проверяет отметку для пересчёта: наблюдение
// отмечает свой рейс и рейсы того же устройства, в запас окна которых оно
// попадает (контекст кинематического фильтра), в том числе наблюдение вне
// окон рейсов; наблюдение арендатора без плана рейсов не отмечает.
func TestMarkNeighbourTrips(t *testing.T) {
	mid := t1End.Add(t2Start.Sub(t1End) / 2)
	pos := ll(lineLenM, 0)
	cases := []struct {
		name   string
		tenant string
		at     time.Time
		want   []string
	}{
		{"own window only", tenant, t1Start.Add(5 * time.Minute), []string{"T1"}},
		{"T1 within T2 margin", tenant, mid.Add(-time.Minute), []string{"T1", "T2"}},
		{"T2 within T1 margin", tenant, mid.Add(3 * time.Minute), []string{"T1", "T2"}},
		{"outside windows within margin", tenant, t2End.Add(15*time.Minute + 2*time.Minute), []string{"T2"}},
		{"outside windows and margins", tenant, t2End.Add(time.Hour), nil},
		{"tenant without plan", otherTenant, mid.Add(-time.Minute), nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.eng.markObservation(domain.Observation{TenantID: c.tenant, SourceID: source, DeviceID: device, EventID: "x", EventTime: c.at, Pos: &pos})
			var got []string
			for _, id := range []string{"T1", "T2"} {
				if m := h.eng.dirty[id]; m.data || m.context {
					got = append(got, id)
				}
			}
			if fmt.Sprint(got) != fmt.Sprint(c.want) {
				t.Fatalf("dirty %v, want %v", got, c.want)
			}
		})
	}
}

// TestQualityEventsInVerdict проверяет, что события качества GPS из
// контроля трассы попадают в вердикт, и решение о ревизиях: поздняя точка
// с невалидной скоростью и валидными координатами меняет только события
// качества и новой ревизии не создаёт, а прежняя ревизия остаётся
// последней.
func TestQualityEventsInVerdict(t *testing.T) {
	h := newHarness(t)
	pts := steady(t1Start, 10, 30*time.Second)
	msgs := tripMessages(pts, "T1", true)
	bad := 500.0
	first, second := 20, 80
	msgs[first] = pointMsg(pts[first], msgOpt{id: "T1-bad-1", speed: &bad})
	late := pointMsg(pts[second], msgOpt{id: "T1-bad-2", speed: &bad})
	var onTime []ports.RawMessage
	for i, m := range msgs {
		if i != second {
			onTime = append(onTime, m)
		}
	}
	h.ingest(onTime, t1End.Add(time.Minute))
	h.advance(t1End.Add(15 * time.Minute))
	prev := h.latest("T1")
	speedEvents := func(v domain.Verdict) int {
		n := 0
		for _, ev := range v.QualityEvents {
			if ev.Type == domain.EventSpeedInvalid {
				n++
			}
		}
		return n
	}
	if prev.Result != domain.TriPass || speedEvents(prev) != 1 {
		t.Fatalf("verdict %+v quality %+v", Canonical(prev), prev.QualityEvents)
	}
	res := h.ingest([]ports.RawMessage{late}, t1End.Add(20*time.Minute))
	if res.Accepted != 1 || len(res.Revised) != 0 {
		t.Fatalf("quality-only late point: %+v", res)
	}
	if v := h.latest("T1"); v.Revision != prev.Revision || speedEvents(v) != 1 {
		t.Fatalf("quality-only change created revision %d (prev %d)", v.Revision, prev.Revision)
	}
	win, _ := h.eng.assigner.Window("T1")
	obs, err := h.eng.tripObservations(context.Background(), "T1", win)
	if err != nil {
		t.Fatal(err)
	}
	flagged := 0
	for _, o := range obs {
		if o.HasFlag(domain.FlagSpeedInvalid) {
			flagged++
		}
	}
	if flagged != 2 {
		t.Fatalf("history has %d SPEED_INVALID points, want 2", flagged)
	}
}

// TestContextDoesNotCreateFirstRevision проверяет, что наблюдения другого
// рейса в запасе окна не создают первую ревизию рейса без собственных
// наблюдений, а рейс с ревизией пересчитывается без новой ревизии, если
// решение не изменилось.
func TestContextDoesNotCreateFirstRevision(t *testing.T) {
	h := newHarness(t)
	pts := drive(t1Start, straightFwd, []int{10}, 9*time.Minute)
	msgs := tripMessages(pts, "T1", true)
	h.ingest(msgs, t1End.Add(9*time.Minute))
	if _, ok, _ := h.eng.Trip(context.Background(), "T2"); ok {
		t.Fatal("context data created the first revision of T2")
	}
	sum, _ := h.eng.Trips(context.Background())
	if sum[1].TripID != "T2" || sum[1].Revision != 0 || sum[1].Lifecycle != domain.LifecycleScheduled {
		t.Fatalf("T2 summary %+v", sum[1])
	}
	h.advance(t2End.Add(15 * time.Minute))
	v := h.latest("T2")
	extra := point{t: t2Start.Add(-11 * time.Minute), x: lineLenM}
	res := h.ingest([]ports.RawMessage{pointMsg(extra, msgOpt{id: "T1-extra"})}, t2End.Add(16*time.Minute))
	if res.Accepted != 1 || len(res.Revised) != 0 || h.latest("T2").Revision != v.Revision {
		t.Fatalf("context point revised T2: %+v", res)
	}
}
