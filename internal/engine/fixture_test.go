package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"sort"
	"strconv"
	"sync"
	"time"

	"transitlab/internal/assign"
	"transitlab/internal/domain"
	"transitlab/internal/geo"
	"transitlab/internal/memstore"
	"transitlab/internal/ports"
)

const (
	lineLenM  = 12000.0
	stopStepM = 1500.0
	busMps    = 10.0
	device    = "BUS1"
	source    = "sim"
	tenant    = "t1"
)

var (
	origin  = domain.LatLon{Lat: 61.0, Lon: 69.0}
	proj    = geo.NewLocalProjection(origin)
	day     = time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	t1Start = day.Add(10 * time.Hour)
	t1End   = t1Start.Add(20 * time.Minute)
	t2Start = day.Add(10*time.Hour + 40*time.Minute)
	t2End   = t2Start.Add(20 * time.Minute)
	msk     = time.FixedZone("+05:00", 5*3600)
)

var (
	straightFwd = [][2]float64{{0, 0}, {lineLenM, 0}}
	straightRev = [][2]float64{{lineLenM, 0}, {0, 0}}
	detourFwd   = [][2]float64{{0, 0}, {5000, 0}, {5000, 250}, {5800, 250}, {5800, 0}, {lineLenM, 0}}
)

func ll(x, y float64) domain.LatLon { return proj.Inverse(x, y) }

func testPlan() domain.Plan {
	mk := func(id string, dir domain.Direction, xs func(k int) float64) domain.RoutePattern {
		var stops []domain.StopOccurrence
		for k := 0; k <= 8; k++ {
			stops = append(stops, domain.StopOccurrence{
				Seq: k + 1, StopID: fmt.Sprintf("%s%d", id, k+1), Name: fmt.Sprintf("stop %s%d", id, k+1),
				Pos: ll(xs(k), 0), PosSource: domain.PositionProvided, IsCheckpoint: k == 0 || k == 8,
			})
		}
		shape := []domain.LatLon{ll(xs(0), 0), ll((xs(0)+xs(8))/2, 0), ll(xs(8), 0)}
		return domain.RoutePattern{PatternID: id, RouteNumber: "1", Direction: dir, SourceProfile: "SYN", PlanVersion: "plan-test-1", Shape: shape, Stops: stops}
	}
	fwd := mk("F", domain.DirectionForward, func(k int) float64 { return float64(k) * stopStepM })
	rev := mk("R", domain.DirectionReverse, func(k int) float64 { return lineLenM - float64(k)*stopStepM })
	times := func(start time.Time) []time.Time {
		out := make([]time.Time, 9)
		for k := range out {
			out[k] = start.Add(time.Duration(k) * 150 * time.Second)
		}
		return out
	}
	return domain.Plan{
		PlanVersion: "plan-test-1", SourceProfile: "SYN", Timezone: "+05:00",
		Patterns: []domain.RoutePattern{fwd, rev},
		Trips: []domain.TripInstance{
			{TripID: "T1", PatternID: "F", VehicleID: device, ServiceDate: "2026-03-01", PlannedStart: t1Start, PlannedEnd: t1End, StopTimes: times(t1Start)},
			{TripID: "T2", PatternID: "R", VehicleID: device, ServiceDate: "2026-03-01", PlannedStart: t2Start, PlannedEnd: t2End, StopTimes: times(t2Start)},
		},
	}
}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

// Now возвращает текущее время поддельных часов.
func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

// Set устанавливает время поддельных часов t.
func (c *fakeClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

type tester interface {
	Helper()
	Fatal(args ...any)
	Fatalf(format string, args ...any)
}

type harness struct {
	t      tester
	eng    *Engine
	ledger *memstore.Ledger
	store  *memstore.Observations
	revs   *memstore.Revisions
	clock  *fakeClock
}

func newHarness(t tester) *harness {
	t.Helper()
	return newHarnessWith(t, nil)
}

// newHarnessWith создаёт тестовое ядро; mutate изменяет конфигурацию перед
// созданием (nil - без изменений).
func newHarnessWith(t tester, mutate func(*Config)) *harness {
	t.Helper()
	h := &harness{t: t, ledger: memstore.NewLedger(), store: memstore.NewObservations(), revs: memstore.NewRevisions(), clock: &fakeClock{t: t1Start}}
	cfg := Config{
		TenantID: tenant, Plan: testPlan(), Policy: domain.DefaultPolicy("test-policy", 100),
		Sources: map[string]SourceConfig{source: {TenantID: tenant}, "ctrl": {TenantID: tenant, Location: time.UTC}},
		Ledger:  h.ledger, Observations: h.store, Revisions: h.revs, Clock: h.clock.Now,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	eng, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	h.eng = eng
	return h
}

func (h *harness) ingest(msgs []ports.RawMessage, at time.Time) ports.IngestResult {
	h.t.Helper()
	h.clock.Set(at)
	res, err := h.eng.Ingest(context.Background(), msgs, at)
	if err != nil {
		h.t.Fatal(err)
	}
	return res
}

func (h *harness) advance(at time.Time) []string {
	h.t.Helper()
	h.clock.Set(at)
	ids, err := h.eng.Advance(context.Background(), at)
	if err != nil {
		h.t.Fatal(err)
	}
	return ids
}

func (h *harness) latest(tripID string) domain.Verdict {
	h.t.Helper()
	v, ok, err := h.eng.Trip(context.Background(), tripID)
	if err != nil || !ok {
		h.t.Fatalf("trip %s: ok=%v err=%v", tripID, ok, err)
	}
	return v
}

func (h *harness) outages() []domain.Event {
	h.t.Helper()
	evs, err := h.eng.LinkOutages(context.Background(), tenant, device)
	if err != nil {
		h.t.Fatal(err)
	}
	return evs
}

func (h *harness) history(tripID string) []domain.Verdict {
	h.t.Helper()
	vs, err := h.eng.Revisions(context.Background(), tripID)
	if err != nil {
		h.t.Fatal(err)
	}
	return vs
}

type point struct {
	t        time.Time
	x, y     float64
	speedKmh float64
	course   float64
}

func (p point) offRouteM() float64 { return math.Abs(p.y) }

func pathLen(path [][2]float64) float64 {
	s := 0.0
	for i := 1; i < len(path); i++ {
		s += math.Hypot(path[i][0]-path[i-1][0], path[i][1]-path[i-1][1])
	}
	return s
}

func along(path [][2]float64, s float64) (x, y, course float64) {
	for i := 1; i < len(path); i++ {
		dx, dy := path[i][0]-path[i-1][0], path[i][1]-path[i-1][1]
		seg := math.Hypot(dx, dy)
		course = math.Mod(math.Atan2(dx, dy)*180/math.Pi+360, 360)
		if s <= seg || i == len(path)-1 {
			f := math.Min(s/seg, 1)
			return path[i-1][0] + f*dx, path[i-1][1] + f*dy, course
		}
		s -= seg
	}
	return path[0][0], path[0][1], 0
}

// drive генерирует точки движения по path со скоростью busMps от start с
// шагами dts (по кругу) до прибытия и ещё tail после него.
func drive(start time.Time, path [][2]float64, dts []int, tail time.Duration) []point {
	total := pathLen(path)
	end := start.Add(time.Duration(total/busMps*float64(time.Second)) + tail)
	var out []point
	for k, t := 0, start; !t.After(end); k++ {
		s := busMps * t.Sub(start).Seconds()
		x, y, c := along(path, s)
		speed := busMps * 3.6
		if s >= total {
			speed = 0
		}
		out = append(out, point{t: t, x: x, y: y, speedKmh: speed, course: c})
		t = t.Add(time.Duration(dts[k%len(dts)]) * time.Second)
	}
	return out
}

func randomDts(seed uint64, n int) []int {
	r := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	out := make([]int, n)
	for i := range out {
		out[i] = 5 + r.IntN(26)
	}
	return out
}

type msgOpt struct {
	id    string
	seq   *int64
	speed *float64
	lat   *string
}

func pointMsg(p point, o msgOpt) ports.RawMessage {
	pos := ll(p.x, p.y)
	m := map[string]any{
		"vehicle_id": device,
		"timestamp":  p.t.In(msk).Format(time.RFC3339),
		"latitude":   json.Number(strconv.FormatFloat(pos.Lat, 'f', 7, 64)),
		"longitude":  json.Number(strconv.FormatFloat(pos.Lon, 'f', 7, 64)),
		"speed_kmh":  p.speedKmh,
		"course":     p.course,
	}
	if o.id != "" {
		m["event_id"] = o.id
	}
	if o.seq != nil {
		m["source_seq"] = *o.seq
	}
	if o.speed != nil {
		m["speed_kmh"] = *o.speed
	}
	if o.lat != nil {
		m["latitude"] = *o.lat
	}
	b, err := json.Marshal(m)
	if err != nil {
		panic(err)
	}
	return ports.RawMessage{TenantID: tenant, SourceID: source, Format: "point-json", Payload: b}
}

// tripMessages строит сообщения точек с явными идентификаторами prefix-N и
// номерами источника, если withIDs, иначе только временем (timestamp-only).
func tripMessages(pts []point, prefix string, withIDs bool) []ports.RawMessage {
	out := make([]ports.RawMessage, len(pts))
	for i, p := range pts {
		o := msgOpt{}
		if withIDs {
			seq := int64(i + 1)
			o.id, o.seq = fmt.Sprintf("%s-%d", prefix, i+1), &seq
		}
		out[i] = pointMsg(p, o)
	}
	return out
}

func fullDay(seed uint64, withIDs bool) (t1, t2 []point, msgs []ports.RawMessage) {
	t1 = drive(t1Start, straightFwd, randomDts(seed, 64), 30*time.Second)
	t2 = drive(t2Start, straightRev, randomDts(seed+1, 64), 30*time.Second)
	msgs = append(tripMessages(t1, "T1", withIDs), tripMessages(t2, "T2", withIDs)...)
	return t1, t2, msgs
}

func afterAll() time.Time { return t2End.Add(16 * time.Minute) }

func sortedCopy(msgs []ports.RawMessage, pts []point) []ports.RawMessage {
	idx := make([]int, len(msgs))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return pts[idx[a]].t.Before(pts[idx[b]].t) })
	out := make([]ports.RawMessage, len(msgs))
	for i, j := range idx {
		out[i] = msgs[j]
	}
	return out
}

func hasViolation(v domain.Verdict, typ domain.EventType) bool {
	for _, e := range v.Violations {
		if e.Type == typ {
			return true
		}
	}
	return false
}

func hasReason(v domain.Verdict, code string) bool {
	for _, r := range v.ReasonCodes {
		if r == code {
			return true
		}
	}
	return false
}

// tripObservations возвращает наблюдения рейса tripID после кинематического
// фильтра так, как их читает пересчёт человеком (вся сохранённая история);
// окно win не используется и оставлено для прежней сигнатуры в тестах.
func (e *Engine) tripObservations(ctx context.Context, tripID string, _ assign.Window) ([]domain.Observation, error) {
	in, err := e.inputs(ctx, tripID, domain.Verdict{}, false, true)
	return in.obs, err
}

// referenceDecisions возвращает каноническое итоговое решение по рейсам при
// однократном отсортированном воспроизведении msgs.
func referenceDecisions(t tester, msgs []ports.RawMessage, pts []point) map[string]Decision {
	t.Helper()
	h := newHarness(t)
	h.ingest(sortedCopy(msgs, pts), afterAll())
	h.advance(afterAll())
	return map[string]Decision{"T1": Canonical(h.latest("T1")), "T2": Canonical(h.latest("T2"))}
}
