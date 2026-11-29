package routecontrol

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/telemetry"
)

// pointsAt строит наблюдения по шагам (секунды до точки) и смещениям от
// прямой линии; автобус едет вдоль линии со скоростью speed м/с.
func pointsAt(prefix string, start time.Time, startX float64, steps []step, speed float64) []domain.Observation {
	var out []domain.Observation
	now, x := start, startX
	for i, s := range steps {
		now = now.Add(time.Duration(s.dt) * time.Second)
		x += speed * float64(s.dt)
		p := ref.Inverse(x, s.offset)
		v := speed
		out = append(out, domain.Observation{EventID: fmt.Sprintf("%s%03d", prefix, i), EventTime: now, Pos: &p, SpeedMps: &v})
	}
	return out
}

func eventTypes(evs []domain.Event) map[domain.EventType]int {
	m := map[domain.EventType]int{}
	for _, e := range evs {
		m[e.Type]++
	}
	return m
}

// TestExcursionSpikeFlagged проверяет правило отлёта с быстрым возвратом:
// три точки в 600 м от трассы с шагами 15, 5, 5, 15 с проходят
// кинематический фильтр (каждый шаг медленнее 150 км/ч), но путь туда и
// обратно быстрее 100 км/ч - это выброс положения, а не сход.
func TestExcursionSpikeFlagged(t *testing.T) {
	steps := irregular(10, 0)
	steps = append(steps, step{15, 600}, step{5, 600}, step{5, 600}, step{15, 0})
	steps = append(steps, irregular(10, 0)...)
	obs := track(steps, 8)
	if n := telemetry.FlagKinematics(obs, 150, 120); n != 0 {
		t.Fatalf("spike must pass the kinematic filter, flagged %d", n)
	}
	res := DetectTrace(input(obs, straightLine(t), 15))
	if len(res.Deviations)+len(res.Unconfirmed) != 0 || res.Trace != domain.TriPass {
		t.Fatalf("spike became a deviation: %+v %+v", res.Deviations, res.Unconfirmed)
	}
	types := eventTypes(res.QualityEvents)
	if types[domain.EventPositionSpike] != 1 {
		t.Fatalf("quality events = %+v", res.QualityEvents)
	}
	ev := res.QualityEvents[0]
	if len(ev.Evidence) != 3 || !strings.Contains(ev.Note, "быстрее") || ev.MaxDistanceM < 590 {
		t.Fatalf("spike event = %+v", ev)
	}
}

// TestSlowExcursionStaysDeviation проверяет, что реальный сход на 300 м
// длительностью 60 с не признаётся выбросом: такой путь автобус проходит
// медленнее 100 км/ч.
func TestSlowExcursionStaysDeviation(t *testing.T) {
	steps := irregular(10, 0)
	steps = append(steps, step{10, 150}, step{10, 300}, step{10, 300}, step{10, 300}, step{10, 300}, step{10, 300}, step{10, 300}, step{10, 150}, step{10, 0})
	steps = append(steps, irregular(10, 0)...)
	res := DetectTrace(input(track(steps, 8), straightLine(t), 15))
	if len(res.Deviations) != 1 || res.Trace != domain.TriFail {
		t.Fatalf("real 300 m deviation lost: deviations=%d quality=%+v", len(res.Deviations), res.QualityEvents)
	}
	if eventTypes(res.QualityEvents)[domain.EventPositionSpike] != 0 {
		t.Fatalf("real deviation flagged as spike: %+v", res.QualityEvents)
	}
}

// TestQualityEventsDoNotFailTrip проверяет события качества GPS: невалидная
// скорость, невалидные координаты, подозрительная скорость, кинематический
// выброс и ряд грубых ошибок длиннее кинематического окна 120 с дают по
// одному событию каждого вида и не влияют на критерий C.
func TestQualityEventsDoNotFailTrip(t *testing.T) {
	steps := irregular(12, 0)
	steps = append(steps, step{5, 24000}, step{5, 0})
	steps = append(steps, irregular(6, 0)...)
	for i := 0; i < 30; i++ {
		steps = append(steps, step{5, 30000})
	}
	steps = append(steps, irregular(60, 0)...)
	obs := track(steps, 8)
	obs[3].AddFlag(domain.FlagSpeedInvalid)
	obs[4].AddFlag(domain.FlagSpeedInvalid)
	obs[6].AddFlag(domain.FlagSpeedSuspect)
	obs[8].Pos = nil
	obs[8].AddFlag(domain.FlagCoordInvalid)
	telemetry.FlagKinematics(obs, 150, 120)
	res := DetectTrace(input(obs, straightLine(t), 15))
	if res.Trace != domain.TriPass || len(res.Deviations) != 0 {
		t.Fatalf("quality problems failed the trip: trace=%s deviations=%+v", res.Trace, res.Deviations)
	}
	want := map[domain.EventType]int{domain.EventSpeedInvalid: 1, domain.EventSpeedSuspect: 1, domain.EventCoordInvalid: 1, domain.EventPositionSpike: 1, domain.EventGrossPosition: 1}
	got := eventTypes(res.QualityEvents)
	for typ, n := range want {
		if got[typ] != n {
			t.Fatalf("%s events = %d, want %d: %+v", typ, got[typ], n, res.QualityEvents)
		}
	}
	for _, e := range res.QualityEvents {
		if e.Type == domain.EventSpeedInvalid && len(e.Evidence) != 2 {
			t.Fatalf("speed invalid evidence = %v", e.Evidence)
		}
		if e.Type == domain.EventGrossPosition && len(e.Evidence) != 30 {
			t.Fatalf("gross evidence = %d", len(e.Evidence))
		}
		if !strings.HasPrefix(e.ID, "trip/") || e.Start.Latest.IsZero() {
			t.Fatalf("event id/bounds = %+v", e)
		}
	}
	for i := 1; i < len(res.QualityEvents); i++ {
		if res.QualityEvents[i].Start.Latest.Before(res.QualityEvents[i-1].Start.Latest) {
			t.Fatal("quality events must be ordered by start")
		}
	}
}

// TestInterleavedSpikesGiveOneQualityEvent проверяет, что чередование
// выбросов с нормальными точками даёт одно событие качества с
// доказательствами только по выбросам.
func TestInterleavedSpikesGiveOneQualityEvent(t *testing.T) {
	steps := irregular(6, 0)
	for i := 0; i < 10; i++ {
		steps = append(steps, step{5, 0}, step{5, 24000 + float64(i)})
	}
	steps = append(steps, irregular(6, 0)...)
	obs := track(steps, 8)
	telemetry.FlagKinematics(obs, 150, 120)
	res := DetectTrace(input(obs, straightLine(t), 15))
	if len(res.QualityEvents) != 1 || len(res.QualityEvents[0].Evidence) != 10 {
		t.Fatalf("quality events = %+v", res.QualityEvents)
	}
}

// TestEventIDsStableWhenEarlierDeviationAppears проверяет VR-04 и L06:
// поздние данные с более ранним сходом не меняют идентификатор
// последующего схода, разрыва и стоянки.
func TestEventIDsStableWhenEarlierDeviationAppears(t *testing.T) {
	head := track(irregular(10, 0), 8)
	early := pointsAt("late", head[len(head)-1].EventTime, 8*float64(len(head))*17, []step{{10, 0}, {10, 250}, {10, 250}, {10, 250}, {10, 0}}, 8)
	tailStart := early[len(early)-1].EventTime.Add(120 * time.Second)
	tail := pointsAt("tail", tailStart, 0, []step{{10, 0}, {10, 0}, {10, 300}, {10, 300}, {10, 300}, {10, 0}, {10, 0}, {10, 0}}, 8)
	base := append(append([]domain.Observation{}, head...), tail...)
	full := append(append(append([]domain.Observation{}, head...), early...), tail...)
	telemetry.SortByEventTime(full)
	before := DetectTrace(wave5Rule(input(base, straightLine(t), 15)))
	after := DetectTrace(wave5Rule(input(full, straightLine(t), 15)))
	if len(before.Deviations) != 1 || len(after.Deviations) != 2 {
		t.Fatalf("deviations before=%d after=%d", len(before.Deviations), len(after.Deviations))
	}
	if before.Deviations[0].ID != after.Deviations[1].ID {
		t.Fatalf("later deviation id changed: %s -> %s", before.Deviations[0].ID, after.Deviations[1].ID)
	}
	if after.Deviations[0].ID == after.Deviations[1].ID || !strings.HasPrefix(after.Deviations[0].ID, "trip/off/") {
		t.Fatalf("ids = %s, %s", after.Deviations[0].ID, after.Deviations[1].ID)
	}
	if len(before.Gaps) != 1 || len(after.Gaps) != 1 || before.Gaps[0].ID == "" {
		t.Fatalf("gaps before=%+v after=%+v", before.Gaps, after.Gaps)
	}
}

// TestEventIDCollision проверяет разрешение совпадения основы
// идентификатора суффиксом и запись момента с долями секунды.
func TestEventIDCollision(t *testing.T) {
	ids := eventIDs{}
	at := time.Date(2026, 11, 24, 4, 55, 20, 0, time.UTC)
	if a, b := ids.next("T", "off", at), ids.next("T", "off", at); a != "T/off/20261124T045520Z" || b != "T/off/20261124T045520Z-2" {
		t.Fatalf("ids = %s, %s", a, b)
	}
	if c := ids.next("T", "gap", at); c != "T/gap/20261124T045520Z" {
		t.Fatalf("other kind = %s", c)
	}
	if d := ids.next("T", "off", at.Add(500*time.Millisecond)); d != "T/off/20261124T045520.5Z" {
		t.Fatalf("fractional = %s", d)
	}
}

// TestConfirmModes проверяет режимы подтверждения при редкой телеметрии:
// две точки за порогом через 10 с между точками на трассе через 10 с не
// подтверждаются по наблюдённой длительности (10 с < 15 с) и подтверждаются
// по оценке (середина интервала 10-30 с = 20 с); одна точка не
// подтверждается ни в каком режиме.
func TestConfirmModes(t *testing.T) {
	steps := append(irregular(10, 0), step{10, 0}, step{10, 200}, step{10, 200}, step{10, 0})
	steps = append(steps, irregular(10, 0)...)
	obs := track(steps, 8)
	in := wave5Rule(input(obs, straightLine(t), 15))
	if res := DetectTrace(in); len(res.Deviations) != 0 || len(res.Unconfirmed) != 1 {
		t.Fatalf("observed span: deviations=%d candidates=%d", len(res.Deviations), len(res.Unconfirmed))
	}
	in.Policy.TraceConfirmMode = domain.ConfirmEstimatedDuration
	res := DetectTrace(in)
	if len(res.Deviations) != 1 || res.Deviations[0].ObservedDurationS != 10 || res.Deviations[0].MaxDurationS != 30 {
		t.Fatalf("estimated duration: %+v", res.Deviations)
	}
	single := append(irregular(10, 0), step{10, 0}, step{10, 200}, step{10, 0})
	single = append(single, irregular(10, 0)...)
	in = wave5Rule(input(track(single, 8), straightLine(t), 15))
	in.Policy.TraceConfirmMode = domain.ConfirmEstimatedDuration
	if res := DetectTrace(in); len(res.Deviations) != 0 {
		t.Fatalf("one observation must not confirm a deviation: %+v", res.Deviations)
	}
}
