// Команда transitlab-eval выполняет контроль трассы для файла телематики
// CTRL-RZV: разбирает CSV, проверяет поля и кинематику, назначает точки
// плановым рейсам по времени измерения и для каждого рейса выявляет сходы,
// разрывы наблюдений и критические стоянки. Результат печатается таблицей и
// сохраняется в JSON.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"sort"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
	"transitlab/internal/plan"
	"transitlab/internal/policy"
	"transitlab/internal/routecontrol"
	"transitlab/internal/telemetry"
)

type tripSpec struct {
	TripID       string           `json:"trip_id"`
	Direction    domain.Direction `json:"direction"`
	PlannedStart time.Time        `json:"planned_start"`
	PlannedEnd   time.Time        `json:"planned_end"`
}

type tripReport struct {
	tripSpec
	WindowStart time.Time                `json:"window_start"`
	WindowEnd   time.Time                `json:"window_end"`
	Trace       routecontrol.TraceResult `json:"trace"`
	Result      domain.Tri               `json:"result"`
	Insufficent bool                     `json:"insufficient_evidence"`
	Stops       []domain.StopVisit       `json:"stops,omitempty"`
	A           domain.Criterion         `json:"criterion_a"`
	B           domain.Criterion         `json:"criterion_b"`
	Counts      domain.StopCounts        `json:"stop_counts"`
	Combined    domain.Tri               `json:"combined_ab"`
	Reasons     []string                 `json:"reason_codes"`
}

type report struct {
	File         string        `json:"file"`
	FileSHA256   string        `json:"file_sha256"`
	DeviceTZ     string        `json:"device_tz"`
	Policy       domain.Policy `json:"policy"`
	Points       int           `json:"points"`
	Spikes       int           `json:"position_spike_points"`
	Suspect      int           `json:"position_suspect_points"`
	Gross        int           `json:"gross_position_errors"`
	SpeedInvalid int           `json:"speed_invalid_points"`
	CoordInvalid int           `json:"coord_invalid_points"`
	Unassigned   int           `json:"unassigned_points"`
	Trips        []tripReport  `json:"trips"`
	Algorithm    string        `json:"algorithm_version"`
	Quality      string        `json:"quality_version"`
	Note         string        `json:"note"`
}

func main() {
	csvPath := flag.String("csv", "", "CSV телематики профиля CTRL-RZV")
	fwdPath := flag.String("forward", "", "WKT LINESTRING прямого направления")
	revPath := flag.String("reverse", "", "WKT LINESTRING обратного направления")
	tripsPath := flag.String("trips", "", "JSON со списком плановых рейсов")
	stopsPath := flag.String("stops", "", "CSV координат остановок (direction, point_order, name, latitude, longitude)")
	schedPath := flag.String("schedule", "", "JSON расписания с плановыми временами остановок по кругорейсам")
	tz := flag.String("device-tz", "", "часовой пояс DeviceTime: UTC или смещение вида +05:00; пусто - не подтверждён")
	threshold := flag.Float64("threshold", 100, "порог схода, м")
	hold := flag.Int("hold", 15, "минимальная длительность схода, с")
	out := flag.String("out", "", "путь к JSON-отчёту")
	flag.Parse()
	if err := run(*csvPath, *fwdPath, *revPath, *tripsPath, *stopsPath, *schedPath, *tz, *threshold, *hold, *out); err != nil {
		log.Fatal(err)
	}
}

func run(csvPath, fwdPath, revPath, tripsPath, stopsPath, schedPath, tz string, threshold float64, hold int, out string) error {
	pol := domain.DefaultPolicy("ctrl-rzv-cp1", threshold)
	pol.TraceHoldS = hold
	loc, err := parseTZ(tz)
	if err != nil {
		return err
	}
	lines := map[domain.Direction]*geo.Polyline{}
	for dir, p := range map[domain.Direction]string{domain.DirectionForward: fwdPath, domain.DirectionReverse: revPath} {
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		pts, err := plan.ParseWKTLineString(string(raw))
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		if lines[dir], err = geo.NewPolyline(pts); err != nil {
			return err
		}
	}
	stops := map[domain.Direction][]domain.StopOccurrence{}
	var sched schedule
	if stopsPath != "" {
		sf, err := os.Open(stopsPath)
		if err != nil {
			return err
		}
		rows, err := plan.ParseStopCSV(sf)
		sf.Close()
		if err != nil {
			return err
		}
		for dir, line := range lines {
			occ, swapped, err := plan.OrientStops(rows, dir, line)
			if err != nil {
				return err
			}
			occ[0].IsCheckpoint, occ[len(occ)-1].IsCheckpoint = true, true
			if swapped {
				fmt.Printf("предупреждение: в %s оси latitude/longitude переставлены, направление %s\n", stopsPath, dir)
			}
			stops[dir] = occ
		}
		raw, err := os.ReadFile(schedPath)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &sched); err != nil {
			return fmt.Errorf("%s: %w", schedPath, err)
		}
	}
	var trips []tripSpec
	raw, err := os.ReadFile(tripsPath)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, &trips); err != nil {
		return fmt.Errorf("%s: %w", tripsPath, err)
	}
	sort.Slice(trips, func(i, j int) bool { return trips[i].PlannedStart.Before(trips[j].PlannedStart) })
	data, err := os.ReadFile(csvPath)
	if err != nil {
		return err
	}
	f, err := os.Open(csvPath)
	if err != nil {
		return err
	}
	defer f.Close()
	obs, err := telemetry.ParseCtrlCSV(f, telemetry.CSVOptions{TenantID: "demo", SourceID: "ctrl-rzv", Location: loc, ReceivedAt: time.Now().UTC(), Policy: pol})
	if err != nil {
		return err
	}
	telemetry.SortByEventTime(obs)
	sum := sha256.Sum256(data)
	rep := report{File: csvPath, FileSHA256: hex.EncodeToString(sum[:]), DeviceTZ: tz, Policy: pol, Points: len(obs),
		Algorithm: routecontrol.AlgorithmVersion, Quality: telemetry.QualityVersion,
		Note: "точки назначены рейсам по плановому времени"}
	if stopsPath == "" {
		rep.Note += "; критерии A и B не оценивались: не переданы координаты остановок"
	}
	rep.Spikes = telemetry.FlagKinematics(obs, pol.ImpliedSpeedMaxKmh, 120)
	for _, o := range obs {
		switch {
		case o.HasFlag(domain.FlagPositionSuspect):
			rep.Suspect++
		}
		if o.HasFlag(domain.FlagSpeedInvalid) {
			rep.SpeedInvalid++
		}
		if o.HasFlag(domain.FlagCoordInvalid) {
			rep.CoordInvalid++
		}
	}
	assigned := 0
	roundTrip := map[domain.Direction]int{}
	for i, t := range trips {
		roundTrip[t.Direction]++
		ws := t.PlannedStart.Add(-time.Duration(pol.EarlyToleranceS) * time.Second)
		if i > 0 {
			ws = trips[i-1].PlannedEnd.Add(t.PlannedStart.Sub(trips[i-1].PlannedEnd) / 2)
		}
		we := t.PlannedEnd.Add(time.Duration(pol.LateToleranceS) * time.Second)
		if i+1 < len(trips) {
			we = t.PlannedEnd.Add(trips[i+1].PlannedStart.Sub(t.PlannedEnd) / 2)
		}
		line, ok := lines[t.Direction]
		if !ok {
			return fmt.Errorf("trip %s: unknown direction %q", t.TripID, t.Direction)
		}
		tr := routecontrol.DetectTrace(routecontrol.TraceInput{TripID: t.TripID, Line: line, Obs: obs, Policy: pol, WindowStart: ws, WindowEnd: we, PlannedStart: t.PlannedStart})
		assigned += tr.Coverage.TotalPoints
		rep.Gross += tr.GrossErrors
		trp := tripReport{tripSpec: t, WindowStart: ws, WindowEnd: we, Trace: tr}
		cTrace := domain.Criterion{Enabled: true, State: tr.Trace, Reasons: tr.Reasons}
		combined := domain.TriPass
		if occ := stops[t.Direction]; len(occ) > 0 {
			planned := sched.plannedUTC(t.Direction, roundTrip[t.Direction], len(occ), t.PlannedStart)
			trp.Stops = routecontrol.MatchStops(routecontrol.StopInput{Line: line, Stops: occ, Planned: planned, Obs: obs, Policy: pol,
				WindowStart: ws, WindowEnd: we, Finished: true, CoverageKnown: tr.Trace != domain.TriUnknown})
			trp.A = policy.EvaluateCheckpoints(trp.Stops, pol.CheckpointEnabled)
			trp.B, trp.Counts = policy.EvaluateStops(trp.Stops, pol)
			combined = policy.CombineAB(pol.Combine, trp.A, trp.B)
			trp.Reasons = append(append(trp.Reasons, trp.A.Reasons...), trp.B.Reasons...)
		}
		trp.Combined = combined
		trp.Reasons = append(trp.Reasons, cTrace.Reasons...)
		final, _, insufficient := policy.Decide(policy.ApplyTrace(combined, tr.Trace), domain.LifecycleFinished)
		if insufficient {
			trp.Reasons = append(trp.Reasons, domain.ReasonInsufficientEvidence)
		}
		trp.Result, trp.Insufficent = final, insufficient
		rep.Trips = append(rep.Trips, trp)
	}
	rep.Unassigned = rep.Points - assigned
	printReport(rep)
	if out != "" {
		b, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			return err
		}
		return os.WriteFile(out, b, 0o644)
	}
	return nil
}

type schedule struct {
	Directions map[domain.Direction]struct {
		Stops []struct {
			Order   int               `json:"order"`
			Name    string            `json:"name"`
			Planned map[string]string `json:"planned"`
		} `json:"stops"`
	} `json:"directions"`
}

func (s schedule) plannedUTC(dir domain.Direction, roundTrip, n int, tripStart time.Time) []time.Time {
	d, ok := s.Directions[dir]
	if !ok {
		return nil
	}
	local := tripStart.In(time.FixedZone("+05:00", 5*3600))
	out := make([]time.Time, n)
	for i := 0; i < n && i < len(d.Stops); i++ {
		hm, ok := d.Stops[i].Planned[fmt.Sprintf("round_trip_%d", roundTrip)]
		if !ok {
			continue
		}
		t, err := time.ParseInLocation("15:04", hm, local.Location())
		if err != nil {
			continue
		}
		out[i] = time.Date(local.Year(), local.Month(), local.Day(), t.Hour(), t.Minute(), 0, 0, local.Location()).UTC()
	}
	return out
}

func parseTZ(tz string) (*time.Location, error) {
	switch tz {
	case "":
		return nil, nil
	case "UTC", "Z", "+00:00":
		return time.UTC, nil
	}
	t, err := time.Parse("-07:00", tz)
	if err != nil {
		return nil, fmt.Errorf("device-tz %q: %w", tz, err)
	}
	_, off := t.Zone()
	return time.FixedZone(tz, off), nil
}

func printReport(r report) {
	fmt.Printf("%s: точек %d, выбросов %d, грубых ошибок положения %d, подозрительных %d, скорость невалидна %d, вне рейсов %d\n",
		r.File, r.Points, r.Spikes, r.Gross, r.Suspect, r.SpeedInvalid, r.Unassigned)
	for _, t := range r.Trips {
		tr := t.Trace
		fmt.Printf("  %s %-7s окно %s-%s UTC: точек %d/%d, покрытие %.0f с, разрывов %d, сходов %d (кандидатов %d), стоянок %d, C=%s -> %s\n",
			t.TripID, t.Direction, t.WindowStart.Format("15:04"), t.WindowEnd.Format("15:04"),
			tr.Coverage.UsablePoints, tr.Coverage.TotalPoints, tr.Coverage.ObservedS, tr.Coverage.GapCount,
			len(tr.Deviations), len(tr.Unconfirmed), len(tr.Dwells), tr.Trace, t.Result)
		if len(t.Stops) > 0 {
			fmt.Printf("      A=%s B=%s (посещено %d из %d, в окне %d, требуется %d) A|B=%s -> итог %s %v\n",
				t.A.State, t.B.State, t.Counts.Visited, t.Counts.Total, t.Counts.OnTime, t.Counts.Required, t.Combined, t.Result, t.Reasons)
			for _, v := range t.Stops {
				if v.Status != domain.VisitOnTime {
					d := ""
					if v.DeltaS != nil {
						d = fmt.Sprintf(" %+d с", *v.DeltaS)
					}
					fmt.Printf("        %02d %-45s %s%s\n", v.Seq, v.Name, v.Status, d)
				}
			}
		}
		for _, d := range tr.Deviations {
			fmt.Printf("      сход %s: %s-%s UTC, наблюдаемо %.0f с (не более %.0f с), макс. %.0f м, участок %.0f-%.0f м %s\n",
				d.ID, d.Start.Latest.Format("15:04:05"), d.End.Earliest.Format("15:04:05"), d.ObservedDurationS, d.MaxDurationS,
				d.MaxDistanceM, *d.RouteFromM, *d.RouteToM, d.Note)
		}
		for _, d := range tr.Dwells {
			fmt.Printf("      стоянка %s: %s-%s UTC, %.0f мин, %.0f м от трассы\n",
				d.ID, d.Start.Earliest.Format("15:04:05"), d.End.Latest.Format("15:04:05"), d.ObservedDurationS/60, d.MaxDistanceM)
		}
	}
}
