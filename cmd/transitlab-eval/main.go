// Команда transitlab-eval выполняет контроль трассы для файла телематики
// CTRL-RZV: разбирает CSV, пропускает повторные строки (тот же fingerprint),
// проверяет поля и кинематику, назначает точки плановым рейсам по времени
// измерения и для каждого рейса выявляет сходы, разрывы наблюдений,
// критические стоянки и события качества GPS. По умолчанию все рейсы
// считаются завершёнными (FINAL); с флагом -as-of оценка выполняется на
// момент времени: учитываются только точки не позже него, рейс до планового
// окончания плюс FinalizeGraceS остаётся незавершённым (PROVISIONAL). Флаг
// -route-completion включает требование полноты маршрута
// (Policy.RouteCompletionRequired, по умолчанию выключено). Контроль рейса
// выполняется routecontrol.ControlTrip: трасса, остановки и объезд по
// одометру (в CSV CTRL-RZV одометра нет). Результат печатается таблицей и
// сохраняется в JSON. Для воспроизведения прежнего замера флаг -policy
// принимает политику из отчёта прежнего запуска, а -received-at задаёт
// время приёма точек: тогда отчёты двух запусков совпадают побайтно, а
// policy_sha256 отчёта называет правила, по которым он посчитан.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math"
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

// tripReport - результат оценки одного рейса. VehicleID - устройство,
// чьи точки попали в окно рейса (наиболее частое); StopSharePct и
// OnTimeSharePct - доля посещённых и посещённых в окне допуска вхождений
// остановок в процентах.
type tripReport struct {
	tripSpec
	VehicleID      string                   `json:"vehicle_id"`
	WindowStart    time.Time                `json:"window_start"`
	WindowEnd      time.Time                `json:"window_end"`
	Lifecycle      domain.Lifecycle         `json:"lifecycle"`
	Status         domain.VerdictStatus     `json:"status"`
	Trace          routecontrol.TraceResult `json:"trace"`
	Result         domain.Tri               `json:"result"`
	Insufficent    bool                     `json:"insufficient_evidence"`
	Stops          []domain.StopVisit       `json:"stops,omitempty"`
	A              domain.Criterion         `json:"criterion_a"`
	B              domain.Criterion         `json:"criterion_b"`
	Counts         domain.StopCounts        `json:"stop_counts"`
	StopSharePct   float64                  `json:"stop_share_pct"`
	OnTimeSharePct float64                  `json:"on_time_share_pct"`
	Combined       domain.Tri               `json:"combined_ab"`
	Reasons        []string                 `json:"reason_codes"`
}

// report - отчёт по файлу телематики. Points - число строк файла,
// DuplicateRows - пропущенные повторы строк, VehicleIDs - устройства файла,
// AsOf - момент оценки (пусто - все рейсы завершены), ReceivedAt - время
// приёма, которое получили точки (-received-at; иначе момент запуска),
// PolicySHA256 - хеш содержания политики (domain.Policy.ContentSHA256):
// по нему отчёты разных запусков сравниваются по правилам.
type report struct {
	File          string        `json:"file"`
	FileSHA256    string        `json:"file_sha256"`
	DeviceTZ      string        `json:"device_tz"`
	AsOf          *time.Time    `json:"as_of,omitempty"`
	ReceivedAt    time.Time     `json:"received_at"`
	Policy        domain.Policy `json:"policy"`
	PolicySHA256  string        `json:"policy_sha256"`
	Points        int           `json:"points"`
	DuplicateRows int           `json:"duplicate_rows"`
	VehicleIDs    []string      `json:"vehicle_ids"`
	Spikes        int           `json:"position_spike_points"`
	Suspect       int           `json:"position_suspect_points"`
	Gross         int           `json:"gross_position_errors"`
	SpeedInvalid  int           `json:"speed_invalid_points"`
	CoordInvalid  int           `json:"coord_invalid_points"`
	Unassigned    int           `json:"unassigned_points"`
	Trips         []tripReport  `json:"trips"`
	Algorithm     string        `json:"algorithm_version"`
	Quality       string        `json:"quality_version"`
	Note          string        `json:"note"`
}

// defaultScheduleTZ - пояс времён расписания по умолчанию (пусто в
// evalOptions.ScheduleTZ): местное время профиля с UTC+5, для которого
// написан формат schedule.json.
const defaultScheduleTZ = "+05:00"

// evalOptions - входные файлы и настройки оценки из флагов. Policy - путь к
// JSON domain.Policy (например, политика из отчёта прежнего запуска):
// политика собирается из DefaultPolicy, поверх которой читается файл,
// затем флаги -threshold, -hold и -route-completion, заданные явно
// (Set), заменяют значения файла. ReceivedAt - время приёма точек в RFC
// 3339 (пусто - момент запуска): с ним два запуска на тех же файлах дают
// одинаковый отчёт. ScheduleTZ - пояс времён расписания (IANA-имя, UTC или
// смещение вида +05:00; пусто - defaultScheduleTZ; stops-14).
type evalOptions struct {
	CSV, Forward, Reverse, Trips, Stops, Schedule string
	DeviceTZ, ScheduleTZ                          string
	ThresholdM                                    float64
	HoldS                                         int
	AsOf                                          string
	RouteCompletion                               bool
	Policy                                        string
	ReceivedAt                                    string
	Out                                           string
	Set                                           map[string]bool
}

func main() {
	var o evalOptions
	flag.StringVar(&o.CSV, "csv", "", "CSV телематики профиля CTRL-RZV")
	flag.StringVar(&o.Forward, "forward", "", "WKT LINESTRING прямого направления")
	flag.StringVar(&o.Reverse, "reverse", "", "WKT LINESTRING обратного направления")
	flag.StringVar(&o.Trips, "trips", "", "JSON со списком плановых рейсов")
	flag.StringVar(&o.Stops, "stops", "", "CSV координат остановок (direction, point_order, name, latitude, longitude)")
	flag.StringVar(&o.Schedule, "schedule", "", "JSON расписания с плановыми временами остановок по кругорейсам")
	flag.StringVar(&o.DeviceTZ, "device-tz", "", "часовой пояс DeviceTime: UTC или смещение вида +05:00; пусто - не подтверждён")
	flag.StringVar(&o.ScheduleTZ, "schedule-tz", defaultScheduleTZ, "пояс времён расписания: IANA-имя, UTC или смещение вида +05:00; время 24:00 и позже - следующие сутки суток обслуживания")
	flag.Float64Var(&o.ThresholdM, "threshold", 100, "порог схода, м")
	flag.IntVar(&o.HoldS, "hold", 15, "минимальная длительность схода, с")
	flag.StringVar(&o.AsOf, "as-of", "", "момент оценки RFC 3339; пусто - все рейсы завершены")
	flag.BoolVar(&o.RouteCompletion, "route-completion", false, "требовать полноту маршрута: завершённый рейс, не дошедший до конечной, не выполняет критерий C")
	flag.StringVar(&o.Policy, "policy", "", "JSON политики зачёта domain.Policy (например, поле policy прежнего отчёта); явно заданные -threshold, -hold и -route-completion заменяют значения файла")
	flag.StringVar(&o.ReceivedAt, "received-at", "", "время приёма точек RFC 3339; пусто - момент запуска (задайте, чтобы отчёты разных запусков совпадали побайтно)")
	flag.StringVar(&o.Out, "out", "", "путь к JSON-отчёту")
	flag.Parse()
	o.Set = map[string]bool{}
	flag.Visit(func(f *flag.Flag) { o.Set[f.Name] = true })
	if err := run(o); err != nil {
		log.Fatal(err)
	}
}

// evalPolicy собирает политику оценки по o: DefaultPolicy с порогом
// -threshold, удержанием -hold и требованием полноты маршрута; с файлом
// -policy - DefaultPolicy, поверх которой прочитан файл, и явно заданные
// флаги. Ошибка - файл не читается или не разбирается.
func evalPolicy(o evalOptions) (domain.Policy, error) {
	pol := domain.DefaultPolicy("ctrl-rzv-cp1", o.ThresholdM)
	if o.Policy != "" {
		raw, err := os.ReadFile(o.Policy)
		if err != nil {
			return domain.Policy{}, err
		}
		if err := json.Unmarshal(raw, &pol); err != nil {
			return domain.Policy{}, fmt.Errorf("policy %s: %w", o.Policy, err)
		}
	}
	if o.Policy == "" || o.Set["threshold"] {
		pol.TraceThresholdM = o.ThresholdM
	}
	if o.Policy == "" || o.Set["hold"] {
		pol.TraceHoldS = o.HoldS
	}
	if o.Policy == "" || o.Set["route-completion"] {
		pol.RouteCompletionRequired = o.RouteCompletion
	}
	return pol, nil
}

func run(o evalOptions) error {
	pol, err := evalPolicy(o)
	if err != nil {
		return err
	}
	polSHA, err := pol.ContentSHA256()
	if err != nil {
		return fmt.Errorf("policy digest: %w", err)
	}
	receivedAt := time.Now().UTC()
	if o.ReceivedAt != "" {
		t, err := time.Parse(time.RFC3339, o.ReceivedAt)
		if err != nil {
			return fmt.Errorf("received-at %q: %w", o.ReceivedAt, err)
		}
		receivedAt = t.UTC()
	}
	csvPath, fwdPath, revPath, tripsPath, stopsPath, schedPath, tz, asOfText, out := o.CSV, o.Forward, o.Reverse, o.Trips, o.Stops, o.Schedule, o.DeviceTZ, o.AsOf, o.Out
	schedTZ := o.ScheduleTZ
	if schedTZ == "" {
		schedTZ = defaultScheduleTZ
	}
	schedLoc, err := plan.LoadLocation(schedTZ)
	if err != nil {
		return fmt.Errorf("schedule-tz: %w", err)
	}
	loc, err := parseTZ(tz)
	if err != nil {
		return err
	}
	var asOf *time.Time
	if asOfText != "" {
		t, err := time.Parse(time.RFC3339, asOfText)
		if err != nil {
			return fmt.Errorf("as-of %q: %w", asOfText, err)
		}
		t = t.UTC()
		asOf = &t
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
	obs, err := telemetry.ParseCtrlCSV(f, telemetry.CSVOptions{TenantID: "demo", SourceID: "ctrl-rzv", Location: loc, ReceivedAt: receivedAt, Policy: pol})
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	rep := report{File: csvPath, FileSHA256: hex.EncodeToString(sum[:]), DeviceTZ: tz, AsOf: asOf, ReceivedAt: receivedAt,
		Policy: pol, PolicySHA256: polSHA, Points: len(obs),
		Algorithm: routecontrol.AlgorithmVersion, Quality: telemetry.QualityVersion,
		Note: "точки назначены рейсам по плановому времени"}
	obs, rep.DuplicateRows = dedupe(obs)
	if asOf != nil {
		obs = notAfter(obs, *asOf)
		rep.Note += "; оценка на момент as_of: точки позже него не учитываются"
	}
	telemetry.SortByEventTime(obs)
	rep.VehicleIDs = devices(obs)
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
		lifecycle, evalEnd := lifecycleAt(t, ws, we, asOf, pol)
		finished := lifecycle == domain.LifecycleFinished
		occ := stops[t.Direction]
		var planned []time.Time
		if len(occ) > 0 {
			planned = sched.plannedUTC(t.Direction, roundTrip[t.Direction], len(occ), t.PlannedStart, schedLoc)
		}
		ctl := routecontrol.ControlTrip(routecontrol.TripInput{
			Trace: routecontrol.TraceInput{TripID: t.TripID, Line: line, Obs: obs, Policy: pol, WindowStart: ws, WindowEnd: evalEnd, PlannedStart: t.PlannedStart, Finished: finished},
			Stops: occ, Planned: planned,
		})
		tr := ctl.Trace
		assigned += tr.Coverage.TotalPoints
		rep.Gross += tr.GrossErrors
		trp := tripReport{tripSpec: t, VehicleID: tripVehicle(obs, ws, we), WindowStart: ws, WindowEnd: we, Lifecycle: lifecycle, Trace: tr}
		cTrace := domain.Criterion{Enabled: true, State: tr.Trace, Reasons: tr.Reasons}
		combined := domain.TriPass
		if len(occ) > 0 {
			trp.Stops = ctl.Stops
			trp.A = policy.EvaluateCheckpoints(trp.Stops, pol.CheckpointEnabled)
			trp.B, trp.Counts = policy.EvaluateStops(trp.Stops, pol)
			trp.StopSharePct, trp.OnTimeSharePct = sharePct(trp.Counts.Visited, trp.Counts.Total), sharePct(trp.Counts.OnTime, trp.Counts.Total)
			combined = policy.CombineAB(pol.Combine, trp.A, trp.B)
			trp.Reasons = append(append(trp.Reasons, trp.A.Reasons...), trp.B.Reasons...)
		}
		trp.Combined = combined
		trp.Reasons = append(trp.Reasons, cTrace.Reasons...)
		final, status, insufficient := policy.Decide(policy.ApplyTrace(combined, tr.Trace), lifecycle)
		if insufficient {
			trp.Reasons = append(trp.Reasons, domain.ReasonInsufficientEvidence)
		}
		trp.Result, trp.Status, trp.Insufficent = final, status, insufficient
		rep.Trips = append(rep.Trips, trp)
	}
	rep.Unassigned = len(obs) - assigned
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

// dedupe оставляет первое вхождение каждого наблюдения с тем же
// fingerprint (повтор строки файла) и возвращает число пропущенных повторов.
func dedupe(obs []domain.Observation) ([]domain.Observation, int) {
	seen := make(map[string]bool, len(obs))
	out := obs[:0:0]
	for _, o := range obs {
		if seen[o.EventID] {
			continue
		}
		seen[o.EventID] = true
		out = append(out, o)
	}
	return out, len(obs) - len(out)
}

// notAfter оставляет наблюдения с временем измерения не позже asOf;
// наблюдения без подтверждённого времени сохраняются (они не участвуют в
// расчётах по времени).
func notAfter(obs []domain.Observation, asOf time.Time) []domain.Observation {
	var out []domain.Observation
	for _, o := range obs {
		if o.EventTime.IsZero() || !o.EventTime.After(asOf) {
			out = append(out, o)
		}
	}
	return out
}

// lifecycleAt возвращает состояние рейса на момент asOf и конец окна
// оценки: без asOf рейс завершён и оценивается по всему окну; рейс
// завершён, если asOf не раньше планового окончания плюс FinalizeGraceS;
// до начала окна рейс запланирован; иначе выполняется, и окно обрезается
// моментом asOf.
func lifecycleAt(t tripSpec, ws, we time.Time, asOf *time.Time, pol domain.Policy) (domain.Lifecycle, time.Time) {
	if asOf == nil || !asOf.Before(t.PlannedEnd.Add(time.Duration(pol.FinalizeGraceS)*time.Second)) {
		return domain.LifecycleFinished, we
	}
	end := *asOf
	if end.After(we) {
		end = we
	}
	if asOf.Before(ws) {
		return domain.LifecycleScheduled, ws
	}
	return domain.LifecycleInProgress, end
}

// devices возвращает отсортированный список устройств наблюдений.
func devices(obs []domain.Observation) []string {
	set := map[string]bool{}
	for _, o := range obs {
		set[o.DeviceID] = true
	}
	out := make([]string, 0, len(set))
	for d := range set {
		out = append(out, d)
	}
	sort.Strings(out)
	return out
}

// tripVehicle возвращает устройство с наибольшим числом точек в окне рейса
// [ws, we] (при равенстве - меньшее по алфавиту) или пустую строку.
func tripVehicle(obs []domain.Observation, ws, we time.Time) string {
	count := map[string]int{}
	for _, o := range obs {
		if !o.EventTime.IsZero() && !o.EventTime.Before(ws) && !o.EventTime.After(we) {
			count[o.DeviceID]++
		}
	}
	best := ""
	for d, n := range count {
		if n > count[best] || (n == count[best] && d < best) {
			best = d
		}
	}
	return best
}

// sharePct возвращает долю part от total в процентах с точностью 0,1.
func sharePct(part, total int) float64 {
	if total == 0 {
		return 0
	}
	return math.Round(1000*float64(part)/float64(total)) / 10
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

// plannedUTC возвращает плановые времена n вхождений направления dir в
// кругорейсе roundTrip рейса с плановым началом tripStart. Время
// расписания - смещение от начала суток обслуживания в поясе loc
// (plan.ParseServiceTime: 24:05 - следующие календарные сутки, stops-14),
// момент - domain.ServiceDayInstant. Сутки обслуживания - местная дата
// начала рейса или предыдущая, если с ней первое плановое время ближе к
// началу рейса (рейс после полуночи с временами 24:00 и позже).
// Вхождение без времени или с неразбираемым временем получает нулевой
// момент.
func (s schedule) plannedUTC(dir domain.Direction, roundTrip, n int, tripStart time.Time, loc *time.Location) []time.Time {
	d, ok := s.Directions[dir]
	if !ok {
		return nil
	}
	offsets := make([]int, n)
	first := -1
	for i := 0; i < n; i++ {
		offsets[i] = -1
		if i >= len(d.Stops) {
			continue
		}
		hm, ok := d.Stops[i].Planned[fmt.Sprintf("round_trip_%d", roundTrip)]
		if !ok {
			continue
		}
		sec, err := plan.ParseServiceTime(hm)
		if err != nil {
			continue
		}
		offsets[i] = sec
		if first < 0 {
			first = sec
		}
	}
	out := make([]time.Time, n)
	if first < 0 {
		return out
	}
	date := serviceDate(tripStart, loc, first)
	for i, sec := range offsets {
		if sec < 0 {
			continue
		}
		if t, err := domain.ServiceDayInstant(date, loc, sec); err == nil {
			out[i] = t
		}
	}
	return out
}

// serviceDate возвращает сутки обслуживания (YYYY-MM-DD) рейса с плановым
// началом tripStart: местную дату начала в поясе loc или предыдущую, если
// с ней момент первого планового времени firstS ближе к началу рейса.
func serviceDate(tripStart time.Time, loc *time.Location, firstS int) string {
	local := tripStart.In(loc)
	day := local.Format(time.DateOnly)
	prev := local.AddDate(0, 0, -1).Format(time.DateOnly)
	a, errA := domain.ServiceDayInstant(day, loc, firstS)
	b, errB := domain.ServiceDayInstant(prev, loc, firstS)
	if errA == nil && errB == nil && b.Sub(tripStart).Abs() < a.Sub(tripStart).Abs() {
		return prev
	}
	return day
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
	fmt.Printf("%s: точек %d (повторов %d), ТС %v, выбросов %d, грубых ошибок положения %d, подозрительных %d, скорость невалидна %d, вне рейсов %d\n",
		r.File, r.Points, r.DuplicateRows, r.VehicleIDs, r.Spikes, r.Gross, r.Suspect, r.SpeedInvalid, r.Unassigned)
	for _, t := range r.Trips {
		tr := t.Trace
		fmt.Printf("  %s %-7s ТС %s окно %s-%s: точек %d/%d, покрытие %.0f с, разрывов %d, сходов %d (кандидатов %d), стоянок %d, событий качества %d, прогресс %.0f м, C=%s -> %s %s\n",
			t.TripID, t.Direction, t.VehicleID, t.WindowStart.Format("15:04"), t.WindowEnd.Format("15:04"),
			tr.Coverage.UsablePoints, tr.Coverage.TotalPoints, tr.Coverage.ObservedS, tr.Coverage.GapCount,
			len(tr.Deviations), len(tr.Unconfirmed), len(tr.Dwells), len(tr.QualityEvents), tr.ProgressM, tr.Trace, t.Result, t.Status)
		if len(t.Stops) > 0 {
			fmt.Printf("      A=%s B=%s (посещено %d из %d = %.1f %%, в окне %d, требуется %d) A|B=%s -> итог %s %v\n",
				t.A.State, t.B.State, t.Counts.Visited, t.Counts.Total, t.StopSharePct, t.Counts.OnTime, t.Counts.Required, t.Combined, t.Result, t.Reasons)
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
