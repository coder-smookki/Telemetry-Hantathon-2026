package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

var ref = geo.NewLocalProjection(domain.LatLon{Lat: 61.0, Lon: 69.0})

func wkt(xs ...float64) string {
	var parts []string
	for _, x := range xs {
		p := ref.Inverse(x, 0)
		parts = append(parts, fmt.Sprintf("%.7f %.7f", p.Lon, p.Lat))
	}
	return "LINESTRING (" + strings.Join(parts, ", ") + ")"
}

// fixture пишет синтетические входные файлы: прямая 3 км туда и обратно,
// по три остановки на направление (крайние - КП), расписание двух рейсов
// по местному времени +05:00 и CSV одного автобуса (5 м/с, на конечной
// стоит с нулевой скоростью: одинаковые координаты при скорости выше 3
// км/ч - замороженная позиция, telemetry-09) с одним повтором строки.
// Возвращает пути к файлам.
func fixture(t *testing.T) map[string]string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{}
	write := func(name, body string) {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		files[name] = p
	}
	write("fwd.wkt", wkt(0, 3000))
	write("rev.wkt", wkt(3000, 0))
	var stops strings.Builder
	stops.WriteString("direction,point_order,name,latitude,longitude\n")
	for i, x := range []float64{0, 1500, 3000} {
		p, q := ref.Inverse(x, 0), ref.Inverse(3000-x, 0)
		fmt.Fprintf(&stops, "forward,%d,F%d,%.7f,%.7f\nreverse,%d,R%d,%.7f,%.7f\n", i, i, p.Lat, p.Lon, i, i, q.Lat, q.Lon)
	}
	write("stops.csv", stops.String())
	write("schedule.json", `{"directions":{
		"forward":{"stops":[{"order":0,"name":"F0","planned":{"round_trip_1":"09:00"}},{"order":1,"name":"F1","planned":{"round_trip_1":"09:05"}},{"order":2,"name":"F2","planned":{"round_trip_1":"09:10"}}]},
		"reverse":{"stops":[{"order":0,"name":"R0","planned":{"round_trip_1":"09:20"}},{"order":1,"name":"R1","planned":{"round_trip_1":"09:25"}},{"order":2,"name":"R2","planned":{"round_trip_1":"09:30"}}]}}}`)
	write("trips.json", `[
		{"trip_id":"T1F","direction":"forward","planned_start":"2026-01-01T09:00:00+05:00","planned_end":"2026-01-01T09:10:00+05:00"},
		{"trip_id":"T1R","direction":"reverse","planned_start":"2026-01-01T09:20:00+05:00","planned_end":"2026-01-01T09:30:00+05:00"}]`)
	var csv strings.Builder
	csv.WriteString(`"DeviceCode","Longitude","Latitude","Speed","Course","DeviceTime"` + "\n")
	start := time.Date(2026, 1, 1, 4, 0, 0, 0, time.UTC)
	row := func(at time.Time, x float64, speedKmh int) {
		p := ref.Inverse(x, 3)
		fmt.Fprintf(&csv, "\"BUS7\",%.7f,%.7f,%d,90,%s\n", p.Lon, p.Lat, speedKmh, at.Format("2006-01-02 15:04:05"))
	}
	for s := 0; s <= 600; s += 10 {
		row(start.Add(time.Duration(s)*time.Second), 5*float64(s), 18)
	}
	row(start.Add(300*time.Second), 1500, 18)
	for s := 610; s < 1200; s += 30 {
		row(start.Add(time.Duration(s)*time.Second), 3000, 0)
	}
	row(start.Add(1200*time.Second), 3000, 0)
	for s := 1210; s <= 1800; s += 10 {
		row(start.Add(time.Duration(s)*time.Second), 3000-5*float64(s-1200), 18)
	}
	write("case.csv", csv.String())
	return files
}

func evalReport(t *testing.T, f map[string]string, asOf string) report {
	t.Helper()
	out := filepath.Join(t.TempDir(), "report.json")
	if err := run(evalOptions{CSV: f["case.csv"], Forward: f["fwd.wkt"], Reverse: f["rev.wkt"], Trips: f["trips.json"], Stops: f["stops.csv"],
		Schedule: f["schedule.json"], DeviceTZ: "UTC", ThresholdM: 100, HoldS: 15, AsOf: asOf, Out: out}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var r report
	if err := json.Unmarshal(raw, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

// TestEvalDefaultAllFinished проверяет путь по умолчанию: повтор строки
// пропущен и посчитан, рейсы завершены (FINAL), в отчёте есть ТС рейса и
// доля посещённых остановок в процентах.
func TestEvalDefaultAllFinished(t *testing.T) {
	r := evalReport(t, fixture(t), "")
	if r.Points != 143 || r.DuplicateRows != 1 || r.Unassigned != 0 || len(r.VehicleIDs) != 1 || r.VehicleIDs[0] != "BUS7" || r.AsOf != nil {
		t.Fatalf("report header: points=%d dup=%d unassigned=%d vehicles=%v", r.Points, r.DuplicateRows, r.Unassigned, r.VehicleIDs)
	}
	for _, tr := range r.Trips {
		if tr.Lifecycle != domain.LifecycleFinished || tr.Status != domain.StatusFinal || tr.Result != domain.TriPass {
			t.Fatalf("%s: lifecycle %s status %s result %s reasons %v", tr.TripID, tr.Lifecycle, tr.Status, tr.Result, tr.Reasons)
		}
		if tr.VehicleID != "BUS7" || tr.StopSharePct != 100 || tr.OnTimeSharePct != 100 || tr.Counts.Visited != 3 {
			t.Fatalf("%s: vehicle %q share %.1f/%.1f counts %+v", tr.TripID, tr.VehicleID, tr.StopSharePct, tr.OnTimeSharePct, tr.Counts)
		}
		if !tr.Trace.Arrived || tr.Trace.ProgressM < 2800 {
			t.Fatalf("%s: arrived %v progress %.0f", tr.TripID, tr.Trace.Arrived, tr.Trace.ProgressM)
		}
	}
}

// TestEvalAsOfKeepsUnfinishedProvisional проверяет флаг -as-of: рейс,
// который на момент оценки ещё идёт, остаётся PROVISIONAL с ожидаемыми
// остановками; будущий рейс - запланирован; точки позже момента не
// учитываются.
func TestEvalAsOfKeepsUnfinishedProvisional(t *testing.T) {
	r := evalReport(t, fixture(t), "2026-01-01T04:04:00Z")
	if r.AsOf == nil || !r.AsOf.Equal(time.Date(2026, 1, 1, 4, 4, 0, 0, time.UTC)) {
		t.Fatalf("as_of = %v", r.AsOf)
	}
	f, rv := r.Trips[0], r.Trips[1]
	if f.Lifecycle != domain.LifecycleInProgress || f.Status != domain.StatusProvisional || f.Insufficent {
		t.Fatalf("forward: lifecycle %s status %s insufficient %v", f.Lifecycle, f.Status, f.Insufficent)
	}
	if f.Stops[0].Status != domain.VisitOnTime || f.Stops[2].Status != domain.VisitPending || f.Trace.Coverage.TotalPoints != 25 {
		t.Fatalf("forward stops %s/%s points %d", f.Stops[0].Status, f.Stops[2].Status, f.Trace.Coverage.TotalPoints)
	}
	if rv.Lifecycle != domain.LifecycleScheduled || rv.Status != domain.StatusProvisional || rv.Result == domain.TriFail {
		t.Fatalf("reverse: lifecycle %s status %s result %s", rv.Lifecycle, rv.Status, rv.Result)
	}
	late := evalReport(t, fixture(t), "2026-01-01T06:00:00Z")
	for _, tr := range late.Trips {
		if tr.Status != domain.StatusFinal || tr.Result != domain.TriPass {
			t.Fatalf("%s after grace: %s %s", tr.TripID, tr.Status, tr.Result)
		}
	}
}

// TestDedupeKeepsFirst проверяет пропуск повторов по fingerprint с
// сохранением первого вхождения и порядка.
func TestDedupeKeepsFirst(t *testing.T) {
	in := []domain.Observation{{EventID: "a", DeviceID: "1"}, {EventID: "b"}, {EventID: "a", DeviceID: "2"}, {EventID: "c"}, {EventID: "b"}}
	out, n := dedupe(in)
	if n != 2 || len(out) != 3 || out[0].DeviceID != "1" || out[1].EventID != "b" || out[2].EventID != "c" {
		t.Fatalf("dedupe = %+v, %d", out, n)
	}
	if sharePct(7, 13) != 53.8 || sharePct(0, 0) != 0 {
		t.Fatalf("share = %v %v", sharePct(7, 13), sharePct(0, 0))
	}
}

// TestEvalReproducibleBaseline проверяет опции воспроизведения замера: с
// -received-at два запуска на тех же файлах дают побайтно одинаковый отчёт
// с этим временем приёма и хешем политики; политика из файла (поле policy
// прежнего отчёта) воспроизводится с тем же хешем, а явно заданный
// -threshold заменяет её порог.
func TestEvalReproducibleBaseline(t *testing.T) {
	f := fixture(t)
	dir := t.TempDir()
	base := evalOptions{CSV: f["case.csv"], Forward: f["fwd.wkt"], Reverse: f["rev.wkt"], Trips: f["trips.json"], Stops: f["stops.csv"],
		Schedule: f["schedule.json"], DeviceTZ: "UTC", ThresholdM: 100, HoldS: 15, ReceivedAt: "2026-01-01T12:00:00Z"}
	var outputs [][]byte
	for i := 0; i < 2; i++ {
		o := base
		o.Out = filepath.Join(dir, fmt.Sprintf("r%d.json", i))
		if err := run(o); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(o.Out)
		if err != nil {
			t.Fatal(err)
		}
		outputs = append(outputs, raw)
	}
	if string(outputs[0]) != string(outputs[1]) {
		t.Fatal("two runs with -received-at gave different reports")
	}
	var first report
	if err := json.Unmarshal(outputs[0], &first); err != nil {
		t.Fatal(err)
	}
	want, _ := first.Policy.ContentSHA256()
	if !first.ReceivedAt.Equal(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)) || first.PolicySHA256 != want || len(want) != 64 {
		t.Fatalf("received_at %v, policy_sha256 %s (want %s)", first.ReceivedAt, first.PolicySHA256, want)
	}
	polPath := filepath.Join(dir, "policy.json")
	polRaw, _ := json.Marshal(first.Policy)
	if err := os.WriteFile(polPath, polRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	pol, err := evalPolicy(evalOptions{Policy: polPath, ThresholdM: 150, HoldS: 30, Set: map[string]bool{}})
	if sha, _ := pol.ContentSHA256(); err != nil || sha != first.PolicySHA256 {
		t.Fatalf("policy from the report file: sha %s, %v; want %s", sha, err, first.PolicySHA256)
	}
	pol, err = evalPolicy(evalOptions{Policy: polPath, ThresholdM: 150, HoldS: 30, Set: map[string]bool{"threshold": true}})
	if err != nil || pol.TraceThresholdM != 150 || pol.TraceHoldS != first.Policy.TraceHoldS {
		t.Fatalf("explicit -threshold over the file: threshold %v hold %d, %v", pol.TraceThresholdM, pol.TraceHoldS, err)
	}
	if err := run(evalOptions{CSV: f["case.csv"], ReceivedAt: "yesterday"}); err == nil {
		t.Fatal("a bad -received-at was accepted")
	}
}

// TestPlannedUTCServiceDayStops14 проверяет сценарий stops-14 в оценке:
// времена расписания - смещения от начала суток обслуживания в поясе
// расписания, 24:05 и позже - следующие календарные сутки, а рейс,
// начавшийся после полуночи по расписанию с временами 24:00 и позже,
// остаётся рейсом своих суток; пояс задаётся IANA-именем или смещением.
func TestPlannedUTCServiceDayStops14(t *testing.T) {
	var s schedule
	raw := `{"directions":{"forward":{"stops":[
		{"order":1,"name":"A","planned":{"round_trip_1":"23:40","round_trip_2":"24:30"}},
		{"order":2,"name":"B","planned":{"round_trip_1":"24:05","round_trip_2":"24:45"}},
		{"order":3,"name":"C","planned":{"round_trip_1":"24:20","round_trip_2":"25:00"}}]}}}`
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatal(err)
	}
	plus5 := time.FixedZone("+05:00", 5*3600)
	moscow, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	utc := func(v string) time.Time {
		x, err := time.Parse(time.RFC3339, v)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	cases := []struct {
		name      string
		roundTrip int
		start     time.Time
		loc       *time.Location
		want      []string
	}{
		{"evening trip past midnight", 1, time.Date(2026, 11, 24, 23, 40, 0, 0, plus5), plus5,
			[]string{"2026-11-24T18:40:00Z", "2026-11-24T19:05:00Z", "2026-11-24T19:20:00Z"}},
		{"night trip of the previous service day", 2, time.Date(2026, 11, 25, 0, 30, 0, 0, plus5), plus5,
			[]string{"2026-11-24T19:30:00Z", "2026-11-24T19:45:00Z", "2026-11-24T20:00:00Z"}},
		{"IANA zone", 1, time.Date(2026, 11, 24, 23, 40, 0, 0, moscow), moscow,
			[]string{"2026-11-24T20:40:00Z", "2026-11-24T21:05:00Z", "2026-11-24T21:20:00Z"}},
	}
	for _, c := range cases {
		got := s.plannedUTC(domain.DirectionForward, c.roundTrip, 3, c.start, c.loc)
		for i, w := range c.want {
			if !got[i].Equal(utc(w)) {
				t.Errorf("%s: stop %d = %s, want %s", c.name, i+1, got[i].UTC().Format(time.RFC3339), w)
			}
		}
	}
}
