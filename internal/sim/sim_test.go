package sim

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"
)

func mustRun(t *testing.T, sc Scenario) *Output {
	t.Helper()
	plan, err := NewBuiltinPlan(sc.Builtin)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Run(sc, plan, PlanSourceBuiltin)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func richScenario() Scenario {
	sc := DefaultScenario()
	sc.RunID, sc.Seed = "test", 7
	sc.Transport.RandomOutages = 1
	sc.Injections = []Injection{
		{Type: InjectLateral, TripID: "SYN-V1-01F", AtS: 400, DurationS: 120, DistanceM: 200},
		{Type: InjectShortcut, TripID: "SYN-V1-01R", AtS: 300, LengthM: 1800},
		{Type: InjectSpike, TripID: "SYN-V2-01F", AtS: 300, DistanceM: 800, Points: 3},
		{Type: InjectDrift, TripID: "SYN-V2-01R", AtS: 200, DurationS: 600, DistanceM: 300},
		{Type: InjectInvalidSpeed, TripID: "SYN-V2-02F", AtS: 100, Points: 2},
		{Type: InjectInvalidCoords, TripID: "SYN-V2-02F", AtS: 500, Points: 2, CoordMode: CoordsOutOfRange},
		{Type: InjectLongDwell, TripID: "SYN-V1-02F", AtS: 600, DurationS: 420},
		{Type: InjectOutage, TripID: "SYN-V1-02R", AtS: 200, DurationS: 900},
		{Type: InjectBreakdown, TripID: "SYN-V2-02R", AtS: 700, DurationS: 900},
	}
	return sc
}

func render(t *testing.T, out *Output) map[string][]byte {
	t.Helper()
	files := map[string]func(*bytes.Buffer) error{
		FileObserved: func(b *bytes.Buffer) error { return out.WriteObserved(b) },
		FileTruth:    func(b *bytes.Buffer) error { return out.WriteTruth(b) },
		FileEvents:   func(b *bytes.Buffer) error { return out.WriteEvents(b) },
		FileStops:    func(b *bytes.Buffer) error { return out.WriteStops(b) },
		FileManifest: func(b *bytes.Buffer) error { return out.WriteManifest(b) },
	}
	res := map[string][]byte{}
	for name, w := range files {
		var b bytes.Buffer
		if err := w(&b); err != nil {
			t.Fatal(err)
		}
		res[name] = b.Bytes()
	}
	return res
}

func TestDeterministicBytes(t *testing.T) {
	a := render(t, mustRun(t, richScenario()))
	b := render(t, mustRun(t, richScenario()))
	for name := range a {
		if !bytes.Equal(a[name], b[name]) {
			t.Errorf("%s differs between identical runs", name)
		}
	}
	other := richScenario()
	other.Seed = 8
	c := render(t, mustRun(t, other))
	if bytes.Equal(a[FileObserved], c[FileObserved]) {
		t.Error("different seeds produced identical observed data")
	}
}

func TestDeterministicFiles(t *testing.T) {
	dirA, dirB := t.TempDir(), t.TempDir()
	for _, dir := range []string{dirA, dirB} {
		if err := mustRun(t, richScenario()).WriteDir(dir, true); err != nil {
			t.Fatal(err)
		}
	}
	var ma, mb Manifest
	for dir, m := range map[string]*Manifest{dirA: &ma, dirB: &mb} {
		raw := readFile(t, dir+"/"+FileManifest)
		if err := json.Unmarshal(raw, m); err != nil {
			t.Fatal(err)
		}
	}
	if len(ma.Files) != 5 {
		t.Fatalf("manifest lists %d files, want 5", len(ma.Files))
	}
	for i := range ma.Files {
		if ma.Files[i] != mb.Files[i] {
			t.Errorf("file digest differs: %+v vs %+v", ma.Files[i], mb.Files[i])
		}
	}
}

func TestUniformIntervalDistribution(t *testing.T) {
	r := newRNG(123, "SYN-V1", streamEmission)
	const n = 200000
	seen := map[int]int{}
	sum := 0
	for i := 0; i < n; i++ {
		v := r.intRange(5, 30)
		if v < 5 || v > 30 {
			t.Fatalf("interval %d outside [5, 30]", v)
		}
		seen[v]++
		sum += v
	}
	if mean := float64(sum) / n; math.Abs(mean-17.5) > 0.1 {
		t.Errorf("mean interval %.3f, want 17.5 +- 0.1", mean)
	}
	if len(seen) != 26 {
		t.Errorf("%d distinct intervals, want 26", len(seen))
	}
	for v, c := range seen {
		if f := float64(c) / n; math.Abs(f-1.0/26) > 0.003 {
			t.Errorf("interval %d frequency %.4f, want %.4f", v, f, 1.0/26)
		}
	}
}

func eventTimesByVehicle(t *testing.T, out *Output) map[string][]time.Time {
	t.Helper()
	seen := map[string]bool{}
	res := map[string][]time.Time{}
	for _, d := range out.Deliveries {
		if seen[d.Row.EventID] {
			continue
		}
		seen[d.Row.EventID] = true
		res[d.Row.VehicleID] = append(res[d.Row.VehicleID], d.EventTime)
	}
	for _, ts := range res {
		sort.Slice(ts, func(i, j int) bool { return ts[i].Before(ts[j]) })
	}
	return res
}

func TestRunIntervalsUniform(t *testing.T) {
	sc := DefaultScenario()
	sc.Builtin.Vehicles, sc.Builtin.RoundTrips = 4, 3
	out := mustRun(t, sc)
	sum, n := 0.0, 0
	for vid, ts := range eventTimesByVehicle(t, out) {
		for i := 1; i < len(ts); i++ {
			dt := ts[i].Sub(ts[i-1]).Seconds()
			if dt < 5 || dt > 30 {
				t.Fatalf("%s: interval %.0f s outside [5, 30]", vid, dt)
			}
			sum += dt
			n++
		}
	}
	if mean := sum / float64(n); math.Abs(mean-17.5) > 0.8 {
		t.Errorf("mean emitted interval %.2f over %d intervals, want about 17.5", mean, n)
	}
}

func TestFixedIntervals(t *testing.T) {
	for _, fixed := range []int{1, 5, 10, 15, 30} {
		sc := DefaultScenario()
		sc.Builtin.Vehicles, sc.Builtin.RoundTrips = 1, 1
		sc.Emission.Mode, sc.Emission.FixedS = EmissionFixed, fixed
		for vid, ts := range eventTimesByVehicle(t, mustRun(t, sc)) {
			for i := 1; i < len(ts); i++ {
				if dt := ts[i].Sub(ts[i-1]); dt != time.Duration(fixed)*time.Second {
					t.Fatalf("fixed %d s: %s interval %v", fixed, vid, dt)
				}
			}
		}
	}
}

func TestIndependentVehicleStreams(t *testing.T) {
	sc := DefaultScenario()
	ts := eventTimesByVehicle(t, mustRun(t, sc))
	a, b := ts["SYN-V1"], ts["SYN-V2"]
	var da, db []time.Duration
	for i := 1; i < 20; i++ {
		da = append(da, a[i].Sub(a[i-1]))
		db = append(db, b[i].Sub(b[i-1]))
	}
	same := true
	for i := range da {
		same = same && da[i] == db[i]
	}
	if same {
		t.Error("vehicles share the same interval sequence")
	}
}

func item(sec, size int) emitted {
	base := time.Date(2026, 11, 28, 6, 0, 0, 0, time.UTC)
	return emitted{point: DevicePoint{SourceSeq: int64(sec)}, t: base.Add(time.Duration(sec) * time.Second), size: size}
}

func seqs(items []emitted) []int64 {
	var out []int64
	for _, it := range items {
		out = append(out, it.point.SourceSeq)
	}
	return out
}

func TestBufferDropOldest(t *testing.T) {
	tests := []struct {
		name        string
		cfg         Buffer
		push        []emitted
		flushAt     int
		wantSeqs    []int64
		wantRecords int
		wantBytes   int
		wantAge     int
	}{
		{"records", Buffer{MaxAgeS: 7200, MaxRecords: 3}, []emitted{item(1, 10), item(2, 10), item(3, 10), item(4, 10), item(5, 10)}, 5, []int64{3, 4, 5}, 2, 0, 0},
		{"bytes", Buffer{MaxAgeS: 7200, MaxBytes: 25}, []emitted{item(1, 10), item(2, 10), item(3, 10)}, 3, []int64{2, 3}, 0, 1, 0},
		{"age", Buffer{MaxAgeS: 60}, []emitted{item(0, 10), item(30, 10), item(100, 10)}, 100, []int64{100}, 0, 0, 2},
		{"age at reconnect", Buffer{MaxAgeS: 60}, []emitted{item(0, 10), item(50, 10)}, 100, []int64{50}, 0, 0, 1},
		{"zero age", Buffer{MaxAgeS: 0}, []emitted{item(0, 10), item(10, 10)}, 20, nil, 0, 0, 2},
		{"unlimited", Buffer{MaxAgeS: 86400}, []emitted{item(1, 10), item(2, 10)}, 3, []int64{1, 2}, 0, 0, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b := &offlineBuffer{cfg: tc.cfg}
			for _, p := range tc.push {
				b.push(p, p.t)
			}
			b.expire(item(tc.flushAt, 0).t)
			got := seqs(b.drain())
			if len(got) != len(tc.wantSeqs) {
				t.Fatalf("kept %v, want %v", got, tc.wantSeqs)
			}
			for i := range got {
				if got[i] != tc.wantSeqs[i] {
					t.Fatalf("kept %v, want %v", got, tc.wantSeqs)
				}
			}
			if b.lostRecords != tc.wantRecords || b.lostBytes != tc.wantBytes || b.lostAge != tc.wantAge {
				t.Errorf("lost records/bytes/age = %d/%d/%d, want %d/%d/%d", b.lostRecords, b.lostBytes, b.lostAge, tc.wantRecords, tc.wantBytes, tc.wantAge)
			}
			if b.lost() != len(tc.push)-len(got) {
				t.Errorf("lost %d, want %d", b.lost(), len(tc.push)-len(got))
			}
		})
	}
}

func TestBufferAccountingProperty(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		cfg := Buffer{MaxAgeS: rapid.IntRange(0, 3600).Draw(rt, "age"), MaxRecords: rapid.IntRange(0, 20).Draw(rt, "records"), MaxBytes: rapid.IntRange(0, 400).Draw(rt, "bytes")}
		b := &offlineBuffer{cfg: cfg}
		n := rapid.IntRange(0, 60).Draw(rt, "n")
		sec := 0
		for i := 0; i < n; i++ {
			sec += rapid.IntRange(1, 120).Draw(rt, "dt")
			p := item(sec, rapid.IntRange(1, 50).Draw(rt, "size"))
			b.push(p, p.t)
			if cfg.MaxRecords > 0 && len(b.items) > cfg.MaxRecords {
				rt.Fatalf("buffer holds %d records over limit %d", len(b.items), cfg.MaxRecords)
			}
			if cfg.MaxBytes > 0 && b.bytes > cfg.MaxBytes {
				rt.Fatalf("buffer holds %d bytes over limit %d", b.bytes, cfg.MaxBytes)
			}
		}
		kept := len(b.drain())
		if kept+b.lost() != n || b.buffered != n {
			rt.Fatalf("kept %d + lost %d != pushed %d", kept, b.lost(), n)
		}
	})
}

func outageScenario() Scenario {
	sc := DefaultScenario()
	sc.Builtin.Vehicles, sc.Builtin.RoundTrips = 1, 1
	sc.Transport.DuplicateProb, sc.Transport.ResendBatchProb = 0, 0
	sc.Transport.HistoryBatchSize = 7
	sc.Injections = []Injection{{Type: InjectOutage, TripID: "SYN-V1-01F", AtS: 120, DurationS: 900}}
	return sc
}

func TestReconnectCurrentFirstThenHistory(t *testing.T) {
	out := mustRun(t, outageScenario())
	var ev TruthEvent
	for _, e := range out.Events {
		if e.Type == TruthOutage {
			ev = e
		}
	}
	if ev.Type == "" {
		t.Fatal("no LINK_OUTAGE truth event")
	}
	var buffered []Delivery
	for _, d := range out.Deliveries {
		if !d.EventTime.Before(ev.Start) && d.EventTime.Before(ev.End) {
			buffered = append(buffered, d)
		}
	}
	if len(buffered) < 10 {
		t.Fatalf("only %d points emitted during the outage", len(buffered))
	}
	first := buffered[0]
	if first.Kind != DeliveryCurrent {
		t.Fatalf("first delivery after reconnect is %s, want current", first.Kind)
	}
	for _, d := range buffered[1:] {
		if !d.EventTime.Before(first.EventTime) {
			t.Errorf("history point %s is not older than the current point", d.Row.EventID)
		}
		if d.Kind != DeliveryHistory || !d.ReceivedAt.After(first.ReceivedAt) {
			t.Errorf("point %s delivered as %s at %v before current %v", d.Row.EventID, d.Kind, d.ReceivedAt, first.ReceivedAt)
		}
		if d.ReceivedAt.Before(ev.End) {
			t.Errorf("point %s received during the outage", d.Row.EventID)
		}
	}
	inOrder := true
	for i := 2; i < len(buffered); i++ {
		inOrder = inOrder && buffered[i].EventTime.After(buffered[i-1].EventTime)
	}
	if inOrder {
		t.Error("history was not shuffled")
	}
	if out.Manifest.Counts.Lost != 0 || out.Manifest.Counts.Buffered != len(buffered) {
		t.Errorf("buffered %d lost %d, want %d and 0", out.Manifest.Counts.Buffered, out.Manifest.Counts.Lost, len(buffered))
	}
}

func TestOutageLossesCounted(t *testing.T) {
	sc := outageScenario()
	sc.Buffer = Buffer{MaxAgeS: 7200, MaxRecords: 5}
	out := mustRun(t, sc)
	c := out.Manifest.Counts
	if c.Lost == 0 || c.Lost != c.Emitted-c.UniqueDelivered {
		t.Fatalf("lost %d, emitted %d, delivered %d", c.Lost, c.Emitted, c.UniqueDelivered)
	}
	if v := out.Manifest.Vehicles[0]; v.LostRecords != c.Lost {
		t.Errorf("lost_records %d, want %d", v.LostRecords, c.Lost)
	}
}

func TestDuplicatesKeepEventID(t *testing.T) {
	sc := outageScenario()
	sc.Transport.DuplicateProb = 1
	sc.Transport.ResendBatchProb = 1
	out := mustRun(t, sc)
	byID := map[string][]Delivery{}
	for _, d := range out.Deliveries {
		byID[d.Row.EventID] = append(byID[d.Row.EventID], d)
	}
	resent := 0
	for id, ds := range byID {
		if len(ds) < 2 {
			t.Fatalf("%s delivered %d times, want at least 2", id, len(ds))
		}
		for _, d := range ds[1:] {
			if d.Row.DevicePoint != ds[0].Row.DevicePoint {
				t.Fatalf("%s payload changed on redelivery", id)
			}
		}
		for _, d := range ds {
			if d.Kind == DeliveryResend {
				resent++
			}
		}
		if !strings.HasPrefix(id, "sim:run1/SYN-V1/") {
			t.Fatalf("unexpected event id %s", id)
		}
	}
	if resent == 0 {
		t.Error("no history batch was resent")
	}
	if out.Manifest.Counts.UniqueDelivered != len(byID) {
		t.Errorf("unique delivered %d, want %d", out.Manifest.Counts.UniqueDelivered, len(byID))
	}
}

func TestObservedRowsHaveNoTruthFields(t *testing.T) {
	out := mustRun(t, richScenario())
	var buf bytes.Buffer
	if err := out.WriteObserved(&buf); err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{"vehicle_id": true, "timestamp": true, "latitude": true, "longitude": true, "speed_kmh": true,
		"course": true, "event_id": true, "source_seq": true, "received_at": true}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != len(out.Deliveries) {
		t.Fatalf("%d lines for %d deliveries", len(lines), len(out.Deliveries))
	}
	for _, line := range lines {
		var row map[string]any
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatal(err)
		}
		if len(row) != len(allowed) {
			t.Fatalf("row has %d fields: %s", len(row), line)
		}
		for k := range row {
			if !allowed[k] {
				t.Fatalf("unexpected field %q in observed row", k)
			}
		}
		if _, err := time.Parse(time.RFC3339, row["timestamp"].(string)); err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(row["timestamp"].(string), "Z") || !strings.HasSuffix(row["received_at"].(string), "Z") {
			t.Fatalf("times are not UTC: %s", line)
		}
	}
}

func TestPhysicsLimits(t *testing.T) {
	sc := DefaultScenario()
	sc.Builtin.Vehicles, sc.Builtin.RoundTrips = 3, 2
	out := mustRun(t, sc)
	ph := sc.Physics
	for i := 1; i < len(out.Truth); i++ {
		a, b := out.Truth[i-1], out.Truth[i]
		if b.SpeedKmh > ph.LimitKmh+1e-6 {
			t.Fatalf("%s %v speed %.2f km/h above limit", b.VehicleID, b.Time, b.SpeedKmh)
		}
		if a.VehicleID != b.VehicleID || a.TripID != b.TripID || b.TripID == "" {
			continue
		}
		acc := (b.SpeedKmh - a.SpeedKmh) / 3.6
		if acc > ph.MaxAccelMps2+1e-6 || -acc > ph.MaxDecelMps2+1e-6 {
			t.Fatalf("%s %v acceleration %.3f m/s2 outside limits", b.VehicleID, b.Time, acc)
		}
	}
	dwells := 0
	for _, ev := range out.Events {
		if ev.Type != TruthStopVisit || ev.End.Equal(ev.Start) {
			continue
		}
		d := ev.End.Sub(ev.Start).Seconds()
		if d < float64(ph.DwellMinS)-1e-3 || d > float64(ph.DwellMaxS)+1e-3 {
			t.Fatalf("dwell %.1f s outside [%d, %d]", d, ph.DwellMinS, ph.DwellMaxS)
		}
		dwells++
	}
	if dwells == 0 {
		t.Fatal("no intermediate stop dwells")
	}
	for _, ev := range out.Events {
		if ev.Type == TruthTrip && !strings.Contains(ev.Notes, "completed=true") {
			t.Errorf("trip %s not completed without injections", ev.TripID)
		}
	}
}

func TestInjectedEventsTruth(t *testing.T) {
	out := mustRun(t, richScenario())
	byType := map[string][]TruthEvent{}
	for _, ev := range out.Events {
		byType[ev.Type] = append(byType[ev.Type], ev)
	}
	lat := byType[TruthLateral]
	if len(lat) != 1 || !lat[0].Deviation {
		t.Fatalf("lateral truth %+v", lat)
	}
	if d := lat[0].End.Sub(lat[0].Start).Seconds(); d < 50 || d > 120 {
		t.Errorf("lateral deviation above threshold for %.0f s", d)
	}
	if lat[0].MaxDistanceM <= 100 || lat[0].MaxDistanceM > 205 {
		t.Errorf("lateral max distance %.1f, want (100, 205]", lat[0].MaxDistanceM)
	}
	sh := byType[TruthShortcut]
	if len(sh) != 1 || !sh[0].Deviation || !strings.Contains(sh[0].Notes, "skipped_stop_seq=[") {
		t.Fatalf("shortcut truth %+v", sh)
	}
	for _, typ := range []string{TruthSpike, TruthDrift, TruthInvalidSpeed, TruthInvalidCoords, TruthLongDwell, TruthBreakdown, TruthOutage} {
		if len(byType[typ]) == 0 {
			t.Errorf("no %s truth event", typ)
		}
		for _, ev := range byType[typ] {
			if ev.Deviation {
				t.Errorf("%s marked as deviation", typ)
			}
		}
	}
	c := out.Manifest.Counts
	if c.SpikePoints != 3 || c.InvalidSpeed != 2 || c.InvalidCoords != 2 || c.DriftPoints == 0 {
		t.Errorf("injection counters %+v", c)
	}
	if c.TruthDeviations != 2 {
		t.Errorf("truth deviations %d, want 2", c.TruthDeviations)
	}
	if ld := byType[TruthLongDwell][0]; ld.End.Sub(ld.Start) < 420*time.Second-time.Millisecond {
		t.Errorf("long dwell lasted %v", ld.End.Sub(ld.Start))
	}
	for _, d := range out.Deliveries {
		if d.Row.SpeedKmh == 500 && (d.Row.Latitude == 0 || d.Row.Latitude > 90) {
			t.Error("invalid speed point lost valid coordinates")
		}
	}
}

func TestBreakdownCancelsLaterTrips(t *testing.T) {
	sc := DefaultScenario()
	sc.Builtin.Vehicles = 1
	sc.Injections = []Injection{{Type: InjectBreakdown, TripID: "SYN-V1-01R", AtS: 300}}
	out := mustRun(t, sc)
	c := out.Manifest.Counts
	if c.Trips != 2 || c.TripsCompleted != 1 || c.TripsCancelled != 2 {
		t.Fatalf("trips %d completed %d cancelled %d, want 2/1/2", c.Trips, c.TripsCompleted, c.TripsCancelled)
	}
	last := out.Truth[len(out.Truth)-1]
	if last.State != StateBreakdown || last.TripID != "SYN-V1-01R" {
		t.Errorf("last truth state %s trip %s", last.State, last.TripID)
	}
}

func TestValidate(t *testing.T) {
	tests := []struct {
		name string
		mut  func(*Scenario)
	}{
		{"fixed interval 7", func(s *Scenario) { s.Emission.Mode, s.Emission.FixedS = EmissionFixed, 7 }},
		{"buffer age over 24 h", func(s *Scenario) { s.Buffer.MaxAgeS = 86401 }},
		{"cruise above limit", func(s *Scenario) { s.Physics.CruiseMaxKmh = 70 }},
		{"unknown injection", func(s *Scenario) { s.Injections = []Injection{{Type: "teleport"}} }},
		{"lateral without distance", func(s *Scenario) { s.Injections = []Injection{{Type: InjectLateral, DurationS: 10}} }},
		{"probability above one", func(s *Scenario) { s.Transport.DuplicateProb = 1.5 }},
		{"empty run id", func(s *Scenario) { s.RunID = "" }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sc := DefaultScenario()
			tc.mut(&sc)
			if err := sc.Validate(); !errors.Is(err, ErrInvalidScenario) {
				t.Fatalf("Validate() = %v, want ErrInvalidScenario", err)
			}
		})
	}
	if err := DefaultScenario().Validate(); err != nil {
		t.Fatalf("default scenario invalid: %v", err)
	}
}

func TestLoadScenarioKeepsDefaults(t *testing.T) {
	sc, err := LoadScenario(strings.NewReader(`{"seed": 99, "emission": {"mode": "fixed", "fixed_s": 30}}`))
	if err != nil {
		t.Fatal(err)
	}
	if sc.Seed != 99 || sc.Emission.FixedS != 30 || sc.Buffer.MaxAgeS != 7200 || sc.Physics.MaxDecelMps2 != 1.8 || sc.Emission.NoiseSigmaM != 4 {
		t.Errorf("unexpected scenario %+v", sc)
	}
	if _, err := LoadScenario(strings.NewReader(`{"sed": 1}`)); err == nil {
		t.Error("unknown field accepted")
	}
	a, b := DefaultScenario(), DefaultScenario()
	b.Seed++
	if a.Hash() == b.Hash() || a.Hash() != DefaultScenario().Hash() {
		t.Error("scenario hash is not a stable function of the scenario")
	}
}

func TestUnknownTripRejected(t *testing.T) {
	sc := DefaultScenario()
	sc.Trips = []string{"SYN-V1-01F", "NOPE"}
	plan, err := NewBuiltinPlan(sc.Builtin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Run(sc, plan, PlanSourceBuiltin); !errors.Is(err, ErrInvalidScenario) {
		t.Fatalf("Run() = %v, want ErrInvalidScenario", err)
	}
}

func TestExceedanceSplitsRuns(t *testing.T) {
	start := time.Date(2026, 11, 28, 6, 0, 0, 0, time.UTC)
	vr := &vehicleRun{start: start}
	for i, d := range []float64{0, 150, 160, 100, 120, 130, 50, 101, 0} {
		vr.samples = append(vr.samples, TruthSample{Time: start.Add(time.Duration(i) * time.Second), DistM: d, trip: 0})
	}
	runs, maxAll := vr.exceedance(0, start, start.Add(time.Minute), 100, func(TruthSample) bool { return true })
	if len(runs) != 3 || maxAll != 160 {
		t.Fatalf("runs %+v max %v", runs, maxAll)
	}
	want := [][2]int{{1, 2}, {4, 5}, {7, 7}}
	for i, r := range runs {
		if !r.first.Equal(start.Add(time.Duration(want[i][0])*time.Second)) || !r.last.Equal(start.Add(time.Duration(want[i][1])*time.Second)) {
			t.Errorf("run %d = %v..%v, want seconds %v", i, r.first, r.last, want[i])
		}
	}
}

func TestPlanWithoutStopDistances(t *testing.T) {
	sc := DefaultScenario()
	sc.Builtin.Vehicles, sc.Builtin.RoundTrips = 1, 1
	plan, err := NewBuiltinPlan(sc.Builtin)
	if err != nil {
		t.Fatal(err)
	}
	want, err := Run(sc, plan, PlanSourceBuiltin)
	if err != nil {
		t.Fatal(err)
	}
	for i := range plan.Patterns {
		for j := range plan.Patterns[i].Stops {
			plan.Patterns[i].Stops[j].DistAlongM = nil
		}
		plan.Trips[i].VehicleID = ""
	}
	got, err := Run(sc, plan, PlanSourceFile)
	if err != nil {
		t.Fatal(err)
	}
	count := func(out *Output) map[string]int {
		c := map[string]int{}
		for _, ev := range out.Events {
			c[ev.Type]++
		}
		return c
	}
	if a, b := count(want), count(got); a[TruthStopVisit] != b[TruthStopVisit] || b[TruthStopVisit] != 2*len(plan.Patterns[0].Stops) {
		t.Errorf("stop visits %d with distances, %d with projection, want %d", a[TruthStopVisit], b[TruthStopVisit], 2*len(plan.Patterns[0].Stops))
	}
	if got.Manifest.Counts.Vehicles != 2 {
		t.Errorf("trips without vehicle should get their own vehicles, got %d", got.Manifest.Counts.Vehicles)
	}
}
