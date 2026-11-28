package sim

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// defaultStrandedS - время работы терминала после поломки по умолчанию, с.
const defaultStrandedS = 1800

// emitted - точка, созданная терминалом: содержимое, время измерения и
// размер в байтах для учёта объёма офлайн-буфера.
type emitted struct {
	point DevicePoint
	t     time.Time
	size  int
}

// measState - учёт искажения измерений одним событием сценария в одном
// рейсе: число искажённых точек, первая и последняя из них, направление
// смещения (радианы от севера) и наибольшая величина искажения (м).
type measState struct {
	count       int
	first, last time.Time
	dir         float64
	maxOff      float64
}

// add учитывает искажённую точку в момент t с величиной искажения off метров.
func (m *measState) add(t time.Time, off float64) {
	if m.count == 0 {
		m.first = t
	}
	m.count++
	m.last = t
	m.maxOff = math.Max(m.maxOff, off)
}

// vehicleRun - прогон одного ТС: рейсы, истинная траектория с шагом 1 с,
// истинные события и вхождения остановок, созданные точки, разрывы связи и
// доставки.
type vehicleRun struct {
	id         string
	trips      []*tripPlan
	cancelled  int
	start, end time.Time
	samples    []TruthSample
	events     []TruthEvent
	stops      []TruthStop
	points     []emitted
	outages    []window
	deliveries []Delivery
	man        VehicleManifest
	counts     Counts
	evSeq      map[string]int
}

// ceilSecond округляет момент вверх до целой секунды.
func ceilSecond(t time.Time) time.Time {
	r := t.Truncate(time.Second)
	if r.Before(t) {
		r = r.Add(time.Second)
	}
	return r
}

// buildVehicle планирует рейсы trips одного ТС (упорядочены по плановому
// началу) и строит его истинную траекторию. Отправление следующего рейса не
// раньше прибытия предыдущего плюс минимальный отстой; после поломки
// оставшиеся рейсы ТС отменяются.
func buildVehicle(sc *Scenario, id string, trips []domain.TripInstance, patterns map[string]domain.RoutePattern, lines map[string]*geo.Polyline) *vehicleRun {
	r := newRNG(sc.Seed, id, streamPhysics)
	vr := &vehicleRun{id: id, evSeq: map[string]int{}}
	var earliest time.Time
	for i, tr := range trips {
		tp := planTrip(sc, r, i, tr, patterns[tr.PatternID], lines[tr.PatternID], earliest)
		vr.trips = append(vr.trips, tp)
		if tp.prof.broken {
			vr.cancelled = len(trips) - i - 1
			break
		}
		earliest = ceilSecond(tp.arrival()).Add(time.Duration(sc.Physics.MinLayoverS) * time.Second)
	}
	last := vr.trips[len(vr.trips)-1]
	vr.start = vr.trips[0].departure.Add(-time.Duration(sc.Physics.PreRollS) * time.Second)
	vr.end = ceilSecond(last.arrival()).Add(time.Duration(sc.Physics.PostRollS) * time.Second)
	if last.prof.broken {
		stranded := defaultStrandedS
		if st := last.prof.stops[len(last.prof.stops)-1]; st.inj >= 0 && sc.Injections[st.inj].DurationS > 0 {
			stranded = sc.Injections[st.inj].DurationS
		}
		vr.end = ceilSecond(last.arrival()).Add(time.Duration(stranded) * time.Second)
	}
	vr.sample()
	return vr
}

// sample строит истинную траекторию ТС с шагом 1 с от начала до конца
// прогона ТС, включая отстой до, между и после рейсов.
func (vr *vehicleRun) sample() {
	k := -1
	for t := vr.start; !t.After(vr.end); t = t.Add(time.Second) {
		for k+1 < len(vr.trips) && !vr.trips[k+1].departure.After(t) {
			k++
		}
		s := TruthSample{VehicleID: vr.id, Time: t, State: StateLayover, trip: -1}
		switch {
		case k < 0:
			tp := vr.trips[0]
			x, y, hx, hy := tp.frame(0)
			s.Pos, s.CourseDeg = tp.line.Projection().Inverse(x, y), bearing(hx, hy)
		default:
			tp := vr.trips[k]
			rel := t.Sub(tp.departure).Seconds()
			if tp.prof.broken || rel <= tp.prof.total {
				pos, speed, course, along, dist, state := tp.sampleAt(rel)
				s = TruthSample{VehicleID: vr.id, TripID: tp.trip.TripID, Time: t, Pos: pos, SpeedKmh: speed, CourseDeg: course,
					AlongM: along, DistM: dist, State: state, trip: k, rel: rel}
			} else {
				length := tp.line.Length()
				x, y, hx, hy := tp.frame(length)
				s.Pos, s.CourseDeg, s.AlongM = tp.line.Projection().Inverse(x, y), bearing(hx, hy), length
			}
		}
		vr.samples = append(vr.samples, s)
	}
}

// index возвращает индекс точки истинной траектории для момента t или -1.
func (vr *vehicleRun) index(t time.Time) int {
	i := int(t.Sub(vr.start) / time.Second)
	if i < 0 || i >= len(vr.samples) {
		return -1
	}
	return i
}

// addEvent добавляет истинное событие с идентификатором
// "<ТС>/<тип>/<номер>".
func (vr *vehicleRun) addEvent(ev TruthEvent) {
	vr.evSeq[ev.Type]++
	ev.ID = fmt.Sprintf("%s/%s/%d", vr.id, strings.ToLower(ev.Type), vr.evSeq[ev.Type])
	ev.VehicleID = vr.id
	ev.Start, ev.End = ev.Start.UTC().Truncate(time.Millisecond), ev.End.UTC().Truncate(time.Millisecond)
	ev.MaxDistanceM = math.Round(ev.MaxDistanceM*10) / 10
	vr.events = append(vr.events, ev)
}

// run - непрерывный участок истинной траектории, на котором расстояние до
// трассы строго больше порога: первый и последний момент и наибольшее
// расстояние в метрах.
type run struct {
	first, last time.Time
	maxD        float64
}

// exceedance возвращает участки, на которых истинное расстояние до трассы
// рейса k строго больше thr метров, среди точек траектории в интервале
// [from, to], для которых keep возвращает true, и наибольшее расстояние
// среди всех отобранных точек. Точка с расстоянием не больше порога
// разделяет участки: каждый участок - отдельный сход.
func (vr *vehicleRun) exceedance(k int, from, to time.Time, thr float64, keep func(TruthSample) bool) ([]run, float64) {
	i0, i1 := vr.index(from), vr.index(to)
	if i0 < 0 {
		i0 = 0
	}
	if i1 < 0 {
		i1 = len(vr.samples) - 1
	}
	var runs []run
	maxAll := 0.0
	open := false
	for i := i0; i <= i1; i++ {
		s := vr.samples[i]
		if s.trip != k || !keep(s) {
			continue
		}
		maxAll = math.Max(maxAll, s.DistM)
		if s.DistM <= thr {
			open = false
			continue
		}
		if !open {
			runs = append(runs, run{first: s.Time})
			open = true
		}
		r := &runs[len(runs)-1]
		r.last, r.maxD = s.Time, math.Max(r.maxD, s.DistM)
	}
	return runs, maxAll
}

// tripEvents формирует истинные события рейсов: выполнение рейса,
// посещения остановок (MaxDistanceM - истинное расстояние до остановки в
// момент прибытия), сходы и срезки по истинному расстоянию до трассы,
// длительные стоянки и поломки.
func (vr *vehicleRun) tripEvents(sc *Scenario) {
	thr := sc.TruthThresholdM
	for k, tp := range vr.trips {
		id := tp.trip.TripID
		notes := []string{fmt.Sprintf("planned_start=%s", tp.trip.PlannedStart.UTC().Format(TimestampLayout)),
			fmt.Sprintf("delay_s=%d", int(tp.departure.Sub(tp.trip.PlannedStart.UTC().Truncate(time.Second)).Seconds())),
			fmt.Sprintf("completed=%t", !tp.prof.broken)}
		vr.addEvent(TruthEvent{Type: TruthTrip, TripID: id, Start: tp.departure, End: tp.arrival(), Notes: strings.Join(append(notes, tp.notes...), "; ")})
		occ := tp.pattern.Stops
		visit := func(i int, from, to time.Time) {
			d := 0.0
			if j := vr.index(from); j >= 0 {
				d = geo.DistanceM(vr.samples[j].Pos, occ[i].Pos)
			}
			vr.addEvent(TruthEvent{Type: TruthStopVisit, TripID: id, Start: from, End: to, MaxDistanceM: d,
				Notes: fmt.Sprintf("seq=%d stop_id=%s checkpoint=%t", occ[i].Seq, occ[i].StopID, occ[i].IsCheckpoint)})
		}
		if len(occ) > 0 && tp.occAlong[0] <= 1 {
			visit(0, tp.departure, tp.departure)
		}
		for _, p := range tp.prof.pieces {
			if p.stop < 0 {
				continue
			}
			st := tp.prof.stops[p.stop]
			from := tp.departure.Add(time.Duration(p.t0 * float64(time.Second)))
			to := from.Add(time.Duration(p.dur * float64(time.Second)))
			if math.IsInf(p.dur, 1) {
				to = vr.end
			}
			if st.occ >= 0 {
				visit(st.occ, from, to)
			}
			if st.inj < 0 {
				continue
			}
			switch {
			case math.IsInf(st.dwellS, 1):
				vr.addEvent(TruthEvent{Type: TruthBreakdown, TripID: id, Start: from, End: to,
					Notes: fmt.Sprintf("along_m=%.1f; trips_cancelled=%d", st.routeM, vr.cancelled)})
			case st.dwellS >= 0:
				vr.addEvent(TruthEvent{Type: TruthLongDwell, TripID: id, Start: from, End: to, Notes: fmt.Sprintf("along_m=%.1f", st.routeM)})
			}
		}
		if !tp.prof.broken && len(occ) > 0 && tp.occAlong[len(occ)-1] >= tp.line.Length()-1 {
			visit(len(occ)-1, tp.arrival(), tp.arrival())
		}
		for _, l := range tp.laterals {
			from := tp.departure.Add(time.Duration(l.atS) * time.Second)
			to := from.Add(time.Duration(l.durS) * time.Second)
			vr.deviationEvent(TruthLateral, k, from, to, thr, func(TruthSample) bool { return true },
				fmt.Sprintf("injection=%d offset_m=%.0f side=%+.0f ramp_s=%.0f", l.inj, l.distM, l.side, l.rampS))
		}
		for _, sh := range tp.shortcuts {
			in := func(s TruthSample) bool { return s.AlongM > sh.fromM && s.AlongM < sh.toM }
			var skipped []string
			for _, o := range sh.skipped {
				skipped = append(skipped, fmt.Sprint(occ[o].Seq))
			}
			vr.deviationEvent(TruthShortcut, k, tp.departure, vr.end, thr, in,
				fmt.Sprintf("injection=%d route_from_m=%.0f route_to_m=%.0f chord_m=%.0f saved_m=%.0f skipped_stop_seq=[%s]",
					sh.inj, sh.fromM, sh.toM, sh.chordM, sh.savedM(), strings.Join(skipped, " ")))
		}
	}
}

// deviationEvent добавляет истинные события схода типа typ рейса k: по
// одному на каждый участок превышения порога thr в интервале [from, to]
// среди точек, отобранных keep. Если порог не превышен, сохраняется одно
// событие с Deviation = false и границами внедрения.
func (vr *vehicleRun) deviationEvent(typ string, k int, from, to time.Time, thr float64, keep func(TruthSample) bool, notes string) {
	runs, maxAll := vr.exceedance(k, from, to, thr, keep)
	trip := vr.trips[k].trip.TripID
	if len(runs) == 0 {
		vr.addEvent(TruthEvent{Type: typ, TripID: trip, Start: from, End: to, MaxDistanceM: maxAll, Notes: notes + "; max distance not above threshold"})
		return
	}
	for i, r := range runs {
		n := notes
		if len(runs) > 1 {
			n = fmt.Sprintf("%s; part %d of %d", notes, i+1, len(runs))
		}
		vr.addEvent(TruthEvent{Type: typ, TripID: trip, Start: r.first, End: r.last, MaxDistanceM: r.maxD, Deviation: true, Notes: n})
	}
}

// emit создаёт точки терминала: моменты передачи по режиму эмиссии с
// отдельными потоками случайных чисел ТС, шум GPS и скорости и искажения
// измерений из событий сценария. Формирует истинные события искажений.
func (vr *vehicleRun) emit(sc *Scenario) {
	re := newRNG(sc.Seed, vr.id, streamEmission)
	rn := newRNG(sc.Seed, vr.id, streamNoise)
	e := sc.Emission
	next := func() int {
		if e.Mode == EmissionFixed {
			return e.FixedS
		}
		return re.intRange(e.MinS, e.MaxS)
	}
	meas := map[[2]int]*measState{}
	seq := int64(0)
	for t := vr.start.Add(time.Duration(re.intn(next())) * time.Second); !t.After(vr.end); t = t.Add(time.Duration(next()) * time.Second) {
		s := vr.samples[vr.index(t)]
		seq++
		p := vr.observe(sc, s, seq, rn, meas)
		vr.points = append(vr.points, emitted{point: p, t: t, size: pointSize(p)})
	}
	vr.man.Emitted = len(vr.points)
	vr.measurementEvents(sc, meas)
}

// observe строит точку терминала с номером seq по истинной точке s:
// добавляет шум и искажения измерений, округляет поля до точности
// передачи и учитывает искажения в meas и счётчиках прогона.
func (vr *vehicleRun) observe(sc *Scenario, s TruthSample, seq int64, rn *rng, meas map[[2]int]*measState) DevicePoint {
	sigma := sc.Emission.NoiseSigmaM
	east, north := rn.norm()*sigma, rn.norm()*sigma
	speed := math.Max(0, s.SpeedKmh+rn.norm()*sc.Emission.SpeedNoiseKmh)
	if s.SpeedKmh == 0 {
		speed = 0
	}
	coordMode := ""
	if s.trip >= 0 {
		tp := vr.trips[s.trip]
		for j, in := range sc.Injections {
			if !in.appliesTo(tp.trip.TripID) {
				continue
			}
			at, dur := float64(in.AtS), float64(in.DurationS)
			key := [2]int{j, s.trip}
			st := meas[key]
			active := false
			switch in.Type {
			case InjectSpike:
				active = s.rel >= at && (st == nil || st.count < max(in.Points, 1))
			case InjectDrift:
				active = s.rel >= at && s.rel <= at+dur
			case InjectInvalidSpeed, InjectInvalidCoords:
				if in.Points > 0 {
					active = s.rel >= at && (st == nil || st.count < in.Points)
				} else {
					active = s.rel >= at && s.rel <= at+dur
				}
			}
			if !active {
				continue
			}
			if st == nil {
				st = &measState{dir: rn.uniform(0, 2*math.Pi)}
				meas[key] = st
			}
			switch in.Type {
			case InjectSpike:
				m := in.DistanceM * (0.9 + 0.2*rn.float64())
				east, north = east+m*math.Sin(st.dir), north+m*math.Cos(st.dir)
				st.add(s.Time, m)
				vr.counts.SpikePoints++
			case InjectDrift:
				m := in.DistanceM * (s.rel - at) / dur
				east, north = east+m*math.Sin(st.dir), north+m*math.Cos(st.dir)
				st.add(s.Time, m)
				vr.counts.DriftPoints++
			case InjectInvalidSpeed:
				speed = in.SpeedKmh
				if speed == 0 {
					speed = 500
				}
				st.add(s.Time, 0)
				vr.counts.InvalidSpeed++
			case InjectInvalidCoords:
				coordMode = in.CoordMode
				if coordMode == "" {
					coordMode = CoordsZero
				}
				st.add(s.Time, 0)
				vr.counts.InvalidCoords++
			}
		}
	}
	pos := geo.NewLocalProjection(s.Pos).Inverse(east, north)
	switch coordMode {
	case CoordsZero:
		pos = domain.LatLon{}
	case CoordsOutOfRange:
		pos = domain.LatLon{Lat: 91, Lon: 181}
	}
	course := math.Round(s.CourseDeg*10) / 10
	if course >= 360 {
		course = 0
	}
	return DevicePoint{
		VehicleID: vr.id,
		Timestamp: s.Time.UTC().Format(TimestampLayout),
		Latitude:  round7(pos.Lat),
		Longitude: round7(pos.Lon),
		SpeedKmh:  math.Round(speed*10) / 10,
		Course:    course,
		EventID:   fmt.Sprintf("sim:%s/%s/%d", sc.RunID, vr.id, seq),
		SourceSeq: seq,
	}
}

// measurementEvents формирует истинные события искажений измерений по
// учёту meas; событие без искажённых точек сохраняется с границами
// внедрения и пометкой.
func (vr *vehicleRun) measurementEvents(sc *Scenario, meas map[[2]int]*measState) {
	types := map[string]string{InjectSpike: TruthSpike, InjectDrift: TruthDrift, InjectInvalidSpeed: TruthInvalidSpeed, InjectInvalidCoords: TruthInvalidCoords}
	for k, tp := range vr.trips {
		for j, in := range sc.Injections {
			typ, ok := types[in.Type]
			if !ok || !in.appliesTo(tp.trip.TripID) {
				continue
			}
			st := meas[[2]int{j, k}]
			if st == nil {
				from := tp.departure.Add(time.Duration(in.AtS) * time.Second)
				vr.addEvent(TruthEvent{Type: typ, TripID: tp.trip.TripID, Start: from, End: from.Add(time.Duration(in.DurationS) * time.Second),
					Notes: fmt.Sprintf("injection=%d; no emitted point affected", j)})
				continue
			}
			vr.addEvent(TruthEvent{Type: typ, TripID: tp.trip.TripID, Start: st.first, End: st.last, MaxDistanceM: st.maxOff,
				Notes: fmt.Sprintf("injection=%d points=%d", j, st.count)})
		}
	}
}

// sortEvents упорядочивает истинные события по началу, ТС, типу и идентификатору.
func sortEvents(evs []TruthEvent) {
	sort.SliceStable(evs, func(i, j int) bool {
		a, b := evs[i], evs[j]
		if !a.Start.Equal(b.Start) {
			return a.Start.Before(b.Start)
		}
		if a.VehicleID != b.VehicleID {
			return a.VehicleID < b.VehicleID
		}
		if a.Type != b.Type {
			return a.Type < b.Type
		}
		return a.ID < b.ID
	})
}
