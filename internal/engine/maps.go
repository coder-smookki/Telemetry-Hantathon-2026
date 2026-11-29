package engine

import (
	"context"

	"transitlab/internal/domain"
	"transitlab/internal/memstore"
	"transitlab/internal/plan"
	"transitlab/internal/ports"
	"transitlab/internal/routecontrol"
)

// patternOf возвращает идентификатор варианта, по которому оценивается рейс
// trip (route-06): временную схему плана, действующую на плановое начало
// рейса (plan.PatternFor), иначе вариант рейса.
func (e *Engine) patternOf(trip domain.TripInstance) string {
	if p, ok := plan.PatternFor(e.plan, trip); ok {
		return p.PatternID
	}
	return trip.PatternID
}

// Pattern реализует ports.MapReader: вариант маршрута плана арендатора с
// геометрией и вхождениями остановок (копия); false - варианта нет или он
// принадлежит плану другого арендатора.
func (e *Engine) Pattern(ctx context.Context, tenantID, patternID string) (domain.RoutePattern, bool, error) {
	if err := ctx.Err(); err != nil {
		return domain.RoutePattern{}, false, err
	}
	p, ok := e.patterns[patternID]
	if !ok || tenantID != e.tenant {
		return domain.RoutePattern{}, false, nil
	}
	return clonePattern(p), true, nil
}

// Track реализует ports.MapReader: точки рейса арендатора в окне оценки в
// каноническом порядке с признаками доказательства по тем же данным и
// правилам, что последняя ревизия: Usable - точка доказывает положение
// (вошла в контроль трассы), DistanceM и ProgressM - расстояние до линии и
// положение вдоль неё по контролю трассы, Excluded - тип события качества,
// исключившего точку (выброс, грубая ошибка, зона помех, точность
// альтернативного источника), или признак качества, по которому координата
// не доказательство, или AfterArrival у точки после прибытия на конечную
// (её контроль трассы не оценивает); пусто у пригодной точки. Ожидающие данные (после окна автоматического пересчёта) в трек
// не входят, пока их не применит пересчёт человеком. false - рейса нет у
// арендатора.
func (e *Engine) Track(ctx context.Context, tenantID, tripID string) (ports.TripTrack, bool, error) {
	if err := e.ownTrip(tenantID, tripID); err != nil {
		return ports.TripTrack{}, false, nil
	}
	latest, had, err := e.revs.Latest(ctx, e.tenant, tripID)
	if err != nil {
		return ports.TripTrack{}, false, err
	}
	in, err := e.inputs(ctx, tripID, latest, had, false)
	if err != nil {
		return ports.TripTrack{}, false, err
	}
	trip := e.trips[tripID]
	finished := e.finishedOrFinal(tripID, had && latest.Status == domain.StatusFinal)
	trace, _ := e.traceInput(trip, in, finished, e.clock().UTC())
	tr := routecontrol.DetectTrace(trace)
	used := make(map[string]routecontrol.PointDistance, len(tr.Distances))
	for _, d := range tr.Distances {
		used[d.EventID] = d
	}
	excluded := map[string]string{}
	for _, ev := range tr.QualityEvents {
		for _, id := range ev.Evidence {
			if _, seen := excluded[id]; !seen {
				excluded[id] = string(ev.Type)
			}
		}
	}
	out := ports.TripTrack{TripID: tripID, TenantID: e.tenant, DeviceID: in.device, WindowStart: trace.WindowStart, WindowEnd: trace.WindowEnd, Items: []ports.TrackPoint{}}
	if had {
		out.Revision = latest.Revision
	}
	for _, o := range in.obs {
		if o.EventTime.Before(trace.WindowStart) || o.EventTime.After(trace.WindowEnd) {
			continue
		}
		c := memstore.CloneObservation(o)
		p := ports.TrackPoint{
			EventID: c.EventID, SourceID: c.SourceID, EventTime: c.EventTime, ReceivedAt: c.ReceivedAt, Pos: c.Pos,
			SpeedMps: c.SpeedMps, BearingDeg: c.BearingDeg, AccuracyM: c.AccuracyM, OdometerM: c.OdometerM,
			SourceKind: c.SourceKind, Flags: c.Flags,
		}
		if d, ok := used[c.EventID]; ok {
			dist, along := d.DistanceM, d.AlongM
			p.Usable, p.DistanceM, p.ProgressM = true, &dist, &along
		} else {
			p.Excluded = excluded[c.EventID]
			if p.Excluded == "" {
				p.Excluded = unusableFlag(c)
			}
			if p.Excluded == "" && tr.Arrived && !tr.EndAt.IsZero() && c.EventTime.After(tr.EndAt) {
				p.Excluded = AfterArrival
			}
		}
		out.Items = append(out.Items, p)
	}
	return out, true, nil
}

// AfterArrival - код TrackPoint.Excluded точки после прибытия на конечную:
// контроль трассы заканчивает рейс на прибытии (манёвры и стоянка после
// него рейсу не засчитываются и не оцениваются).
const AfterArrival = "AFTER_ARRIVAL"

// unusableFlag возвращает первый признак качества наблюдения o, по которому
// его координата не доказательство (пусто, если координата пригодна по
// признакам); точка без координаты - COORD_INVALID.
func unusableFlag(o domain.Observation) string {
	if o.UsableForGeometry() {
		return ""
	}
	if o.Pos == nil {
		return string(domain.FlagCoordInvalid)
	}
	for _, f := range o.Flags {
		probe := domain.Observation{Pos: o.Pos, EventTime: o.EventTime, Flags: []domain.QualityFlag{f}}
		if !probe.UsableForGeometry() {
			return string(f)
		}
	}
	return string(domain.FlagTimeInvalid)
}

// clonePattern возвращает копию варианта маршрута, списки и указатели
// которой не разделяются с планом ядра.
func clonePattern(p domain.RoutePattern) domain.RoutePattern {
	p.Shape = append([]domain.LatLon(nil), p.Shape...)
	stops := make([]domain.StopOccurrence, len(p.Stops))
	for i, s := range p.Stops {
		if s.PlannedOffsetS != nil {
			v := *s.PlannedOffsetS
			s.PlannedOffsetS = &v
		}
		if s.DistAlongM != nil {
			v := *s.DistAlongM
			s.DistAlongM = &v
		}
		stops[i] = s
	}
	p.Stops = stops
	if p.EndAlongM != nil {
		v := *p.EndAlongM
		p.EndAlongM = &v
	}
	return p
}
