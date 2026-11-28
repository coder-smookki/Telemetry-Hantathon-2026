package engine

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"transitlab/internal/assign"
	"transitlab/internal/domain"
	"transitlab/internal/memstore"
	"transitlab/internal/policy"
	"transitlab/internal/ports"
	"transitlab/internal/routecontrol"
	"transitlab/internal/telemetry"
)

// commitAttempts - число попыток записи ревизии при конфликте CAS с другим
// писателем того же хранилища.
const commitAttempts = 3

// recomputeDirty забирает отмеченные рейсы и пересчитывает их по
// возрастанию идентификатора. Забранные рейсы до окончания своего
// пересчёта считаются пересчитываемыми (inflight), чтобы settle другого
// вызова дождался их. Возвращает рейсы с новой ревизией и уведомления
// trip.revised. При ошибке необработанные рейсы снова отмечаются и ошибка
// возвращается.
func (e *Engine) recomputeDirty(ctx context.Context) ([]string, []ports.Notification, error) {
	e.mu.Lock()
	ids := make([]string, 0, len(e.dirty))
	marks := make(map[string]dirtyMark, len(e.dirty))
	for id, m := range e.dirty {
		ids = append(ids, id)
		marks[id] = m
		e.inflight[id]++
	}
	e.dirty = map[string]dirtyMark{}
	e.mu.Unlock()
	sort.Strings(ids)
	var revised []string
	var notes []ports.Notification
	for i, id := range ids {
		v, changed, err := e.recompute(ctx, id, marks[id])
		if err != nil {
			e.mu.Lock()
			for _, rest := range ids[i:] {
				e.dirty[rest] = e.dirty[rest].merge(marks[rest])
				e.landed(rest)
			}
			e.mu.Unlock()
			return revised, notes, fmt.Errorf("engine: recompute %s: %w", id, err)
		}
		e.mu.Lock()
		e.landed(id)
		e.mu.Unlock()
		if changed {
			revised = append(revised, id)
			notes = append(notes, ports.Notification{Kind: NotifyTripRevised, TenantID: v.TenantID, TripID: id, Version: int64(v.Revision), Payload: v})
		}
	}
	return revised, notes, nil
}

// landed снимает признак пересчёта рейса id, взятого recomputeDirty, и
// будит ожидающих settle. Вызывается под e.mu.
func (e *Engine) landed(id string) {
	if e.inflight[id]--; e.inflight[id] <= 0 {
		delete(e.inflight, id)
	}
	e.idle.Broadcast()
}

// recompute пересчитывает рейс tripID по полной истории его наблюдений и
// посещений маяков с действующими зонами помех под мьютексом владельца и
// сохраняет новую ревизию, только если изменилось каноническое содержание
// решения (Canonical). Ручное решение диспетчера последней ревизии
// накладывается на новый автоматический расчёт (withManual): итог
// остаётся решением диспетчера, а смена автоматического итога видна в
// AutoResult и в причине ревизии. Первая ревизия не создаётся по отметке
// только из запаса окна, а также по отметке без своих данных (пересчёт по
// запросу, зона помех) у незавершённого рейса без наблюдений. Возвращает
// последнюю ревизию и признак создания новой.
func (e *Engine) recompute(ctx context.Context, tripID string, mark dirtyMark) (domain.Verdict, bool, error) {
	lk := e.tripLock(tripID)
	lk.Lock()
	defer lk.Unlock()
	trip, ok := e.trips[tripID]
	if !ok {
		return domain.Verdict{}, false, fmt.Errorf("unknown trip %s", tripID)
	}
	win, _ := e.assigner.Window(tripID)
	obs, err := e.tripObservations(ctx, tripID, win)
	if err != nil {
		return domain.Verdict{}, false, err
	}
	beacons, err := e.tripBeacons(ctx, tripID, win)
	if err != nil {
		return domain.Verdict{}, false, err
	}
	zones, err := e.activeZones(ctx, win.Start, win.End)
	if err != nil {
		return domain.Verdict{}, false, err
	}
	e.mu.Lock()
	finished := e.finished[tripID]
	e.mu.Unlock()
	auto := e.evaluate(trip, win, evidence{obs: obs, beacons: beacons, zones: zones}, finished, e.clock())
	for attempt := 0; ; attempt++ {
		latest, had, err := e.revs.Latest(ctx, e.tenant, tripID)
		if err != nil {
			return domain.Verdict{}, false, err
		}
		if !had && (mark.contextOnly() || (mark.withoutOwnData() && len(obs) == 0 && len(beacons) == 0 && !finished)) {
			return domain.Verdict{}, false, nil
		}
		v := auto
		if had && latest.Manual != nil {
			v = withManual(auto, *latest.Manual)
		}
		if had && Canonical(latest).Equal(Canonical(v)) {
			return latest, false, nil
		}
		expected := 0
		if had {
			expected = latest.Revision
		}
		v.ChangeReason = changeReason(latest, had, v, mark)
		saved, err := e.revs.Commit(ctx, v, expected)
		if errors.Is(err, ports.ErrRevisionConflict) && attempt+1 < commitAttempts {
			continue
		}
		if err != nil {
			return domain.Verdict{}, false, err
		}
		return saved, true, nil
	}
}

// tripObservations возвращает копии наблюдений рейса tripID с окном win в
// порядке memstore.Less после кинематического фильтра. Фильтр работает на
// истории устройства рейса в окне, расширенном на запас KinematicMarginS в
// обе стороны, а не только на точках рейса: признак выброса у границы окна
// зависит от соседних участков трека, и так ядро совпадает с оценкой по
// полному потоку устройства. В результат входят только наблюдения,
// назначенные этому рейсу. Рейс без единственного устройства не имеет
// наблюдений.
func (e *Engine) tripObservations(ctx context.Context, tripID string, win assign.Window) ([]domain.Observation, error) {
	dev, ok := e.assigner.Device(tripID)
	if !ok {
		return nil, nil
	}
	got, err := e.store.Range(ctx, e.tenant, dev, win.Start.Add(-e.margin), win.End.Add(e.margin))
	if err != nil {
		return nil, err
	}
	hist := make([]domain.Observation, len(got))
	for i, o := range got {
		hist[i] = memstore.CloneObservation(o)
	}
	sort.Slice(hist, func(i, j int) bool { return memstore.Less(hist[i], hist[j]) })
	telemetry.FlagKinematics(hist, e.pol.ImpliedSpeedMaxKmh, e.maxBurstS)
	var obs []domain.Observation
	for _, o := range hist {
		if a := e.assigner.Assign(dev, o.EventTime); a.Outcome == assign.Assigned && a.TripID == tripID {
			obs = append(obs, o)
		}
	}
	return obs, nil
}

// evidence - входные доказательства расчёта рейса: наблюдения в порядке
// memstore.Less после кинематического фильтра, посещения остановок по
// Bluetooth-маякам и зоны помех ГЛОНАСС/GPS, пересекающие окно рейса.
type evidence struct {
	obs     []domain.Observation
	beacons []domain.StopBeaconVisit
	zones   []domain.InterferenceZone
}

// evaluate вычисляет вердикт рейса по доказательствам ev (наблюдения,
// упорядоченные по memstore.Less и уже прошедшие кинематический фильтр,
// посещения маяков, зоны помех): контроль трассы (C),
// сопоставление остановок, критерии A и B, объединение и решение по
// состоянию рейса. Вердикт несёт арендатора плана, ТС рейса и
// доказательные события контроля трассы (разрывы, стоянки, события
// качества ГЛОНАСС/GPS). Для незавершённого рейса окно оценки обрезается моментом
// max(now, последнее время измерения), будущие остановки остаются PENDING.
func (e *Engine) evaluate(trip domain.TripInstance, win assign.Window, ev evidence, finished bool, now time.Time) domain.Verdict {
	obs := ev.obs
	pol := e.pol
	pattern := e.patterns[trip.PatternID]
	line := e.lines[trip.PatternID]
	lifecycle := domain.LifecycleInProgress
	if finished {
		lifecycle = domain.LifecycleFinished
	}
	var watermark time.Time
	for _, o := range obs {
		if o.EventTime.After(watermark) {
			watermark = o.EventTime
		}
	}
	windowEnd := win.End
	if !finished {
		limit := now
		if watermark.After(limit) {
			limit = watermark
		}
		if limit.Before(windowEnd) {
			windowEnd = limit
		}
	}
	var endAlong float64
	if pattern.EndAlongM != nil {
		endAlong = *pattern.EndAlongM
	}
	ctl := routecontrol.ControlTrip(routecontrol.TripInput{
		Trace: routecontrol.TraceInput{
			TripID: trip.TripID, Line: line, Obs: obs, Policy: pol,
			WindowStart: win.Start, WindowEnd: windowEnd, PlannedStart: trip.PlannedStart, Finished: finished,
			Zones: ev.zones, EndAlongM: endAlong,
		},
		Stops: pattern.Stops, Planned: plannedStopTimes(trip, pattern), Beacons: ev.beacons,
	})
	tr, stops := ctl.Trace, ctl.Stops
	if stops == nil {
		stops = []domain.StopVisit{}
	}
	a := policy.EvaluateCheckpoints(stops, pol.CheckpointEnabled)
	b, counts := policy.EvaluateStops(stops, pol)
	c := domain.Criterion{Enabled: true, State: tr.Trace, Reasons: tr.Reasons}
	combined := policy.CombineAB(pol.Combine, a, b)
	raw := policy.ApplyTrace(combined, tr.Trace)
	result, status, insufficient := policy.Decide(raw, lifecycle)
	var reasons []string
	for _, cr := range []domain.Criterion{a, b, c} {
		if cr.Enabled {
			for _, r := range cr.Reasons {
				reasons = appendOnce(reasons, r)
			}
		}
	}
	if insufficient {
		reasons = appendOnce(reasons, domain.ReasonInsufficientEvidence)
	}
	if reasons == nil {
		reasons = []string{}
	}
	planVersion := e.plan.PlanVersion
	if planVersion == "" {
		planVersion = pattern.PlanVersion
	}
	return domain.Verdict{
		TripID:           trip.TripID,
		TenantID:         e.tenant,
		VehicleID:        e.vehicleOf(trip),
		PatternID:        trip.PatternID,
		PlanVersion:      planVersion,
		PolicyID:         pol.PolicyID,
		PolicyVersion:    pol.Version,
		AlgorithmVersion: Version + "/" + routecontrol.AlgorithmVersion + "/" + telemetry.QualityVersion,
		Lifecycle:        lifecycle,
		Status:           status,
		Result:           result,
		ReasonCodes:      reasons,
		A:                a,
		B:                b,
		C:                c,
		Combined:         combined,
		StopCounts:       counts,
		Stops:            stops,
		Violations:       violations(trip.TripID, tr.Deviations, stops, pol),
		Gaps:             nonNilEvents(tr.Gaps),
		Dwells:           nonNilEvents(tr.Dwells),
		QualityEvents:    nonNilEvents(tr.QualityEvents),
		Coverage:         tr.Coverage,
		EvidenceComplete: raw != domain.TriUnknown,
		InputRevision:    int64(len(obs)),
		InputWatermark:   watermark,
		EvaluatedAt:      now,
	}
}

// plannedStopTimes возвращает плановые времена вхождений остановок рейса:
// StopTimes рейса при совпадении длины с вариантом, иначе PlannedStart +
// PlannedOffsetS; вхождение без плана получает нулевое время.
func plannedStopTimes(trip domain.TripInstance, pattern domain.RoutePattern) []time.Time {
	if len(trip.StopTimes) == len(pattern.Stops) {
		return append([]time.Time(nil), trip.StopTimes...)
	}
	out := make([]time.Time, len(pattern.Stops))
	for i, s := range pattern.Stops {
		if s.PlannedOffsetS != nil {
			out[i] = trip.PlannedStart.Add(time.Duration(*s.PlannedOffsetS) * time.Second)
		}
	}
	return out
}

// violations собирает нарушения рейса: подтверждённые сходы и события
// MISSED/EARLY/LATE по остановкам и КП. Для пропуска границы события -
// окно допуска планового времени, для раннего и позднего посещения -
// фактическое время.
func violations(tripID string, deviations []domain.Event, stops []domain.StopVisit, pol domain.Policy) []domain.Event {
	out := make([]domain.Event, 0, len(deviations))
	for _, d := range deviations {
		out = append(out, memstore.CloneEvent(d))
	}
	for _, s := range stops {
		var typ domain.EventType
		switch {
		case s.Status == domain.VisitMissed && s.IsCheckpoint:
			typ = domain.EventCheckpointMissed
		case s.Status == domain.VisitMissed:
			typ = domain.EventMissedStop
		case s.Status == domain.VisitEarly && s.IsCheckpoint:
			typ = domain.EventCheckpointEarly
		case s.Status == domain.VisitEarly:
			typ = domain.EventStopEarly
		case s.Status == domain.VisitLate && s.IsCheckpoint:
			typ = domain.EventCheckpointLate
		case s.Status == domain.VisitLate:
			typ = domain.EventStopLate
		default:
			continue
		}
		seq := s.Seq
		ev := domain.Event{
			ID:        fmt.Sprintf("%s/stop/%d/%s", tripID, s.Seq, s.Status),
			Type:      typ,
			TripID:    tripID,
			StopSeq:   &seq,
			Confirmed: true,
			Evidence:  append([]string(nil), s.Evidence...),
			Note:      s.Name,
		}
		switch {
		case s.ActualTime != nil:
			ev.Start = domain.TimeBound{Earliest: *s.ActualTime, Latest: *s.ActualTime}
			ev.End = ev.Start
		case s.PlannedTime != nil:
			from := s.PlannedTime.Add(-time.Duration(pol.EarlyToleranceS) * time.Second)
			to := s.PlannedTime.Add(time.Duration(pol.LateToleranceS) * time.Second)
			ev.Start = domain.TimeBound{Earliest: from, Latest: from}
			ev.End = domain.TimeBound{Earliest: to, Latest: to}
			ev.MaxDurationS = to.Sub(from).Seconds()
		}
		out = append(out, ev)
	}
	return out
}

// nonNilEvents возвращает глубокую копию evs; пустой результат - пустой
// список, а не nil, чтобы карточка рейса передавала [] вместо null.
func nonNilEvents(evs []domain.Event) []domain.Event {
	if len(evs) == 0 {
		return []domain.Event{}
	}
	return memstore.CloneEvents(evs)
}

func appendOnce(list []string, s string) []string {
	for _, x := range list {
		if x == s {
			return list
		}
	}
	return append(list, s)
}
