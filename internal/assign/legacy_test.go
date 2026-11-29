package assign

import (
	"fmt"
	"sort"
	"testing"
	"time"

	"pgregory.net/rapid"

	"transitlab/internal/domain"
)

// legacyAssigner - назначение волны 4 (копия прежней реализации New,
// Assign, Window, Device, Claims и Near) как эталон: без наряда и привязок
// новое назначение должно совпадать с ним точно.
type legacyAssigner struct {
	byDevice map[string][]Window
	claims   map[string][]string
	windows  map[string]Window
}

// newLegacy строит эталонное назначение волны 4.
func newLegacy(p domain.Plan, cfg Config) *legacyAssigner {
	early := time.Duration(cfg.EarlyToleranceS) * time.Second
	late := time.Duration(cfg.LateToleranceS) * time.Second
	a := &legacyAssigner{byDevice: map[string][]Window{}, claims: map[string][]string{}, windows: map[string]Window{}}
	devices := map[string]bool{}
	for _, t := range p.Trips {
		if t.VehicleID != "" {
			devices[t.VehicleID] = true
		}
	}
	for d := range cfg.DevicePatterns {
		devices[d] = true
	}
	for d := range devices {
		patterns := map[string]bool{}
		for _, id := range cfg.DevicePatterns[d] {
			patterns[id] = true
		}
		var cand []domain.TripInstance
		for _, t := range p.Trips {
			if t.VehicleID == d || (t.VehicleID == "" && patterns[t.PatternID]) {
				cand = append(cand, t)
			}
		}
		sort.Slice(cand, func(i, j int) bool {
			if !cand[i].PlannedStart.Equal(cand[j].PlannedStart) {
				return cand[i].PlannedStart.Before(cand[j].PlannedStart)
			}
			return cand[i].TripID < cand[j].TripID
		})
		ws := make([]Window, 0, len(cand))
		for i, t := range cand {
			w := Window{TripID: t.TripID, DeviceID: d, Start: t.PlannedStart.Add(-early), End: t.PlannedEnd.Add(late)}
			if i > 0 {
				prev := cand[i-1].PlannedEnd
				if mid := prev.Add(t.PlannedStart.Sub(prev) / 2); mid.After(w.Start) {
					w.Start = mid
				}
			}
			if i+1 < len(cand) {
				next := cand[i+1].PlannedStart
				if mid := t.PlannedEnd.Add(next.Sub(t.PlannedEnd) / 2); !mid.After(w.End) {
					w.End, w.EndExclusive = mid, true
				}
			}
			ws = append(ws, w)
			a.claims[t.TripID] = append(a.claims[t.TripID], d)
		}
		a.byDevice[d] = ws
	}
	for _, t := range p.Trips {
		if c := a.claims[t.TripID]; len(c) == 1 {
			for _, w := range a.byDevice[c[0]] {
				if w.TripID == t.TripID {
					a.windows[t.TripID] = w
				}
			}
			continue
		}
		sort.Strings(a.claims[t.TripID])
		a.windows[t.TripID] = Window{TripID: t.TripID, Start: t.PlannedStart.Add(-early), End: t.PlannedEnd.Add(late)}
	}
	return a
}

// assign - эталонное Assign волны 4.
func (a *legacyAssigner) assign(deviceID string, t time.Time) Assignment {
	if t.IsZero() {
		return Assignment{Outcome: Unassigned}
	}
	var hits []string
	for _, w := range a.byDevice[deviceID] {
		if w.Contains(t) {
			hits = append(hits, w.TripID)
		}
	}
	switch {
	case len(hits) == 0:
		return Assignment{Outcome: Unassigned}
	case len(hits) > 1:
		sort.Strings(hits)
		return Assignment{Outcome: Ambiguous, Candidates: hits}
	case len(a.claims[hits[0]]) > 1:
		return Assignment{Outcome: Ambiguous, Candidates: hits}
	}
	return Assignment{Outcome: Assigned, TripID: hits[0]}
}

// near - эталонное Near волны 4.
func (a *legacyAssigner) near(deviceID string, t time.Time, margin time.Duration) []string {
	if t.IsZero() {
		return nil
	}
	var out []string
	for _, w := range a.byDevice[deviceID] {
		if len(a.claims[w.TripID]) != 1 {
			continue
		}
		if !t.Before(w.Start.Add(-margin)) && !t.After(w.End.Add(margin)) {
			out = append(out, w.TripID)
		}
	}
	sort.Strings(out)
	return out
}

// TestLegacyEquivalence проверяет на случайных планах (рейсы с ТС и без,
// наборы вариантов устройств, пересекающиеся и встык рейсы), что без
// наряда и привязок Assign, Window, Device, Claims и Near совпадают с
// назначением волны 4 в любой момент окна.
func TestLegacyEquivalence(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(1, 8).Draw(t, "trips")
		var p domain.Plan
		for i := 0; i < n; i++ {
			start := rapid.IntRange(0, 240).Draw(t, "start")
			dur := rapid.IntRange(0, 60).Draw(t, "dur")
			p.Trips = append(p.Trips, domain.TripInstance{
				TripID: fmt.Sprintf("T%d", i), PatternID: rapid.SampledFrom([]string{"F", "R", "X"}).Draw(t, "pattern"),
				VehicleID: rapid.SampledFrom([]string{"", "BUS1", "BUS2"}).Draw(t, "vehicle"), ServiceDate: "2026-11-24",
				PlannedStart: clock(10, start, 0), PlannedEnd: clock(10, start+dur, 0),
			})
		}
		cfg := Config{EarlyToleranceS: 600, LateToleranceS: 900, DevicePatterns: map[string][]string{}}
		for _, d := range []string{"BUS1", "BUS3", "BUS4"} {
			if rapid.Bool().Draw(t, "has-patterns") {
				cfg.DevicePatterns[d] = rapid.SliceOfDistinct(rapid.SampledFrom([]string{"F", "R", "X", "Y"}), rapid.ID[string]).Draw(t, "patterns")
			}
		}
		got, want := New(p, cfg), newLegacy(p, cfg)
		for _, tr := range p.Trips {
			gw, gok := got.Window(tr.TripID)
			ww, wok := want.windows[tr.TripID]
			if gok != wok || gw != ww {
				t.Fatalf("window %s: %+v %v, want %+v %v", tr.TripID, gw, gok, ww, wok)
			}
			wantDev, wantOK := "", false
			if c := want.claims[tr.TripID]; len(c) == 1 {
				wantDev, wantOK = c[0], true
			}
			if d, ok := got.Device(tr.TripID); d != wantDev || ok != wantOK {
				t.Fatalf("device %s: %q %v, want %q %v", tr.TripID, d, ok, wantDev, wantOK)
			}
			wc := append([]string(nil), want.claims[tr.TripID]...)
			sort.Strings(wc)
			if fmt.Sprint(got.Claims(tr.TripID)) != fmt.Sprint(wc) {
				t.Fatalf("claims %s: %v, want %v", tr.TripID, got.Claims(tr.TripID), wc)
			}
		}
		for i := 0; i < 30; i++ {
			at := clock(9, 30, 0).Add(time.Duration(rapid.IntRange(0, 6*3600).Draw(t, "at")) * time.Second)
			dev := rapid.SampledFrom([]string{"BUS1", "BUS2", "BUS3", "BUS4", "BUS9"}).Draw(t, "device")
			ga, wa := got.Assign(dev, at), want.assign(dev, at)
			if ga.Outcome != wa.Outcome || ga.TripID != wa.TripID || fmt.Sprint(ga.Candidates) != fmt.Sprint(wa.Candidates) {
				t.Fatalf("assign %s@%s: %+v, want %+v", dev, at.Format("15:04:05"), ga, wa)
			}
			if g, w := fmt.Sprint(got.Near(dev, at, 4*time.Minute)), fmt.Sprint(want.near(dev, at, 4*time.Minute)); g != w {
				t.Fatalf("near %s@%s: %s, want %s", dev, at.Format("15:04:05"), g, w)
			}
		}
	})
}
