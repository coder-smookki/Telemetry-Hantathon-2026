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

// commitAttempts - число попыток шага пересчёта (чтение истории, оценка,
// сравнение и запись) при конфликте записи с другим писателем того же
// хранилища: CAS, устаревший вход, предварительная ревизия после
// окончательной.
const commitAttempts = 3

// errRecomputePanic - пересчёт рейса завершился паникой (stream-13): рейс
// отмечен как сбойный (FailedTrips), остальные рейсы пересчитаны.
var errRecomputePanic = errors.New("engine: recompute panicked")

// dirtyMark - причины пересчёта рейса: data - новое наблюдение рейса, late
// - наблюдение старше уже виденного водяного знака рейса, finish -
// завершение по плановому времени, context - наблюдение того же
// устройства в запасе окна рейса (контекст кинематического фильтра),
// requested - пересчёт по запросу, zone - изменение зон помех, assignment
// - изменение назначения ТС. full - пересчёт по всей сохранённой истории,
// включая данные после окна автоматического пересчёта (пересчёт
// человеком); person и reason - исполнитель-человек (имя ключа) и его
// причина; applied - число применённых ожидающих данных.
type dirtyMark struct {
	data, late, finish, context, requested, zone, assignment bool
	full                                                     bool
	person, reason                                           string
	applied                                                  int
}

// merge возвращает объединение причин m и o; исполнитель и причина берутся
// из o, если заданы.
func (m dirtyMark) merge(o dirtyMark) dirtyMark {
	out := dirtyMark{
		data: m.data || o.data, late: m.late || o.late, finish: m.finish || o.finish, context: m.context || o.context,
		requested: m.requested || o.requested, zone: m.zone || o.zone, assignment: m.assignment || o.assignment,
		full: m.full || o.full, person: m.person, reason: m.reason, applied: m.applied + o.applied,
	}
	if o.person != "" {
		out.person, out.reason = o.person, o.reason
	}
	return out
}

// contextOnly сообщает, что рейс отмечен только наблюдением в запасе окна:
// такая отметка не создаёт первую ревизию рейса, потому что без своих
// наблюдений контекст фильтра на решение не влияет.
func (m dirtyMark) contextOnly() bool {
	return m.context && !m.data && !m.late && !m.finish && !m.requested && !m.zone && !m.assignment && m.applied == 0
}

// withoutOwnData сообщает, что рейс отмечен без новых данных и без
// завершения (пересчёт по запросу, зона помех, контекст): такая отметка не
// создаёт первую ревизию рейса без собственных наблюдений.
func (m dirtyMark) withoutOwnData() bool {
	return !m.data && !m.late && !m.finish
}

// ownEvidence сообщает, что отметка несёт новые доказательства рейса:
// собственные новые или поздние данные, применённые ожидающие данные,
// изменение зон помех или назначения ТС. Только такая отметка может
// изменить окончательный вердикт, посчитанный по другим правилам (бэклог 1).
func (m dirtyMark) ownEvidence() bool {
	return m.data || m.late || m.zone || m.assignment || m.applied > 0
}

// recomputeDirty забирает отмеченные рейсы и пересчитывает их по
// возрастанию идентификатора. Забранные рейсы до окончания своего
// пересчёта считаются пересчитываемыми (inflight), чтобы settle другого
// вызова дождался их; признак снимается в defer и при панике. Паника при
// пересчёте рейса не останавливает пересчёт остальных: рейс отмечается
// сбойным, а после прохода возвращается ошибка errRecomputePanic. При
// ошибке хранилища необработанные рейсы снова отмечаются и ошибка
// возвращается. Возвращает рейсы с новой ревизией и уведомления.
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
	var panicked error
	for i, id := range ids {
		changed, n, err := e.recomputeSafe(ctx, id, marks[id])
		switch {
		case errors.Is(err, errRecomputePanic):
			if panicked == nil {
				panicked = err
			}
			continue
		case err != nil:
			e.mu.Lock()
			for _, rest := range ids[i:] {
				e.dirty[rest] = e.dirty[rest].merge(marks[rest])
			}
			for _, rest := range ids[i+1:] {
				e.landed(rest)
			}
			e.mu.Unlock()
			return revised, notes, fmt.Errorf("engine: recompute %s: %w", id, err)
		}
		if changed {
			revised = append(revised, id)
		}
		notes = append(notes, n...)
	}
	return revised, notes, panicked
}

// recomputeSafe пересчитывает рейс id и в любом случае, в том числе при
// панике, снимает признак пересчёта (landed). Паника превращается в
// ошибку errRecomputePanic, а рейс попадает в FailedTrips; успешный
// пересчёт снимает этот признак.
func (e *Engine) recomputeSafe(ctx context.Context, id string, mark dirtyMark) (changed bool, notes []ports.Notification, err error) {
	defer func() {
		r := recover()
		e.mu.Lock()
		defer e.mu.Unlock()
		switch {
		case r != nil:
			e.failed[id] = fmt.Sprint(r)
			changed, notes, err = false, nil, fmt.Errorf("%w: trip %s: %v", errRecomputePanic, id, r)
		case err == nil:
			delete(e.failed, id)
		}
		e.landed(id)
	}()
	_, changed, notes, err = e.recompute(ctx, id, mark)
	return changed, notes, err
}

// landed снимает признак пересчёта рейса id, взятого recomputeDirty, и
// будит ожидающих settle. Вызывается под e.mu.
func (e *Engine) landed(id string) {
	if e.inflight[id]--; e.inflight[id] <= 0 {
		delete(e.inflight, id)
	}
	e.idle.Broadcast()
}

// retryable сообщает, что запись ревизии отклонена из-за другого писателя
// и шаг пересчёта нужно повторить целиком: CAS, устаревший вход или
// предварительная ревизия после окончательной (stream-08, stream-09).
func retryable(err error) bool {
	return errors.Is(err, ports.ErrRevisionConflict) || errors.Is(err, ports.ErrStaleInput) || errors.Is(err, ports.ErrLifecycleRegression)
}

// recompute пересчитывает рейс tripID под мьютексом владельца и сохраняет
// новую ревизию, только если изменилось каноническое содержание решения
// (Canonical). Единственное исключение - пересчёт человеком, который
// применил ожидающие данные и изменил набор прочитанных наблюдений
// (InputDigest): такая ревизия записывается и при прежнем решении, чтобы
// цепочка показывала, что поздние данные учтены, а следующий
// автоматический пересчёт и восстановление после перезапуска видели их
// учтёнными (InputMaxOffset). Шаг (чтение последней
// ревизии и истории, оценка, сравнение, запись) при конфликте записи
// повторяется целиком, поэтому ревизия никогда не строится по более
// старому набору наблюдений, чем уже записанная (stream-09).
//
// Правила шага: рейс, последняя ревизия которого окончательная, считается
// завершённым (FINISHED выводится из хранилища, stream-08); окончательный
// вердикт, посчитанный по другой политике или другому алгоритму, без новых
// доказательств (ownEvidence) не пересчитывается - его меняет только
// переоценка инженера (бэклог 1); автоматический пересчёт читает только
// данные, принятые в окне автоматического пересчёта или уже учтённые
// последней ревизией, а пересчёт человеком (full) - всю историю (решение
// заказчика 2). Автоматический пересчёт (без исполнителя-человека)
// окончательного вердикта после окна автоматического пересчёта
// (восстановление при запуске, пересчёт работы рабочего процесса шины)
// меняет его только по доказательствам окна, которые ревизия ещё не учла
// (newAutoEvidence: наблюдения и посещения маяков с номером сохранения
// больше учтённого, запись наряда до окончания рейса): изменения, которые
// человек внёс после окна и правила этапа к рейсу не применили (зона помех
// диспетчера после горизонта исправлений, новый план), автоматически в
// окончательный вердикт не попадают. Ручное решение последней ревизии
// накладывается на новый автоматический расчёт (withManual): итог остаётся
// решением диспетчера, смена автоматического итога видна в AutoResult, а
// нарушения вне охвата решения или другой автоматический итог поднимают
// NeedsDecision (решение заказчика 3). Первая ревизия не создаётся по
// отметке только из запаса окна, а также по отметке без своих данных
// (пересчёт по запросу, зона помех) у незавершённого рейса без
// наблюдений. Возвращает последнюю ревизию, признак создания новой и
// уведомления (trip.revised со значимостью и оповещения).
func (e *Engine) recompute(ctx context.Context, tripID string, mark dirtyMark) (domain.Verdict, bool, []ports.Notification, error) {
	lk := e.tripLock(tripID)
	lk.Lock()
	defer lk.Unlock()
	trip, ok := e.trips[tripID]
	if !ok {
		return domain.Verdict{}, false, nil, fmt.Errorf("unknown trip %s", tripID)
	}
	var lastErr error
	for attempt := 0; attempt < commitAttempts; attempt++ {
		latest, had, err := e.revs.Latest(ctx, e.tenant, tripID)
		if err != nil {
			return domain.Verdict{}, false, nil, err
		}
		final := had && latest.Status == domain.StatusFinal
		finished := e.finishedOrFinal(tripID, final)
		if final && e.rulesDiffer(latest) && !mark.ownEvidence() {
			return latest, false, nil, nil
		}
		in, err := e.inputs(ctx, tripID, latest, had, mark.full)
		if err != nil {
			return domain.Verdict{}, false, nil, err
		}
		if !had && (mark.contextOnly() || (mark.withoutOwnData() && len(in.obs) == 0 && len(in.beacons) == 0 && !finished)) {
			return domain.Verdict{}, false, nil, nil
		}
		if !mark.full && in.held.Count > 0 {
			e.holdPending(tripID, in.held)
		}
		now := e.clock().UTC()
		if final && !mark.full && mark.person == "" && e.stageAt(tripID, now) != domain.RecomputeAuto && !newAutoEvidence(in, latest) {
			return latest, false, nil, nil
		}
		v := e.evaluate(trip, in, finished, now)
		v.InputMaxOffset = max(in.maxOffset, latest.InputMaxOffset)
		v.BeaconMaxOffset = max(in.beaconMax, latest.BeaconMaxOffset)
		if mark.person != "" {
			v.Actor = mark.person
		}
		if finished && had && latest.FinishTrigger != "" {
			v.FinishTrigger, v.FinishedAt = latest.FinishTrigger, latest.FinishedAt
		}
		if had && latest.Manual != nil {
			v = withManual(v, *latest.Manual)
			v.NeedsDecision = needsDecision(latest, v, now)
		}
		if had && Canonical(latest).Equal(Canonical(v)) && (mark.applied == 0 || v.InputDigest == latest.InputDigest) {
			return latest, false, nil, nil
		}
		note := ""
		if had && e.rulesDiffer(latest) {
			note = e.rulesNote(latest)
		}
		v.ChangeReason = changeReason(latest, had, v, mark, note)
		expected := 0
		if had {
			expected = latest.Revision
		}
		saved, err := e.revs.Commit(ctx, v, expected)
		if retryable(err) {
			lastErr = err
			continue
		}
		if err != nil {
			return domain.Verdict{}, false, nil, err
		}
		e.noteApplied(ctx, saved)
		notes := []ports.Notification{revisedNote(saved, significance(latest, had, saved))}
		notes = append(notes, e.revisionAlerts(latest, had, saved)...)
		return saved, true, notes, nil
	}
	return domain.Verdict{}, false, nil, lastErr
}

// newAutoEvidence сообщает, что автоматический набор входа in несёт
// доказательства, которые последняя ревизия latest ещё не учла: наблюдение
// или посещение маяка с номером сохранения больше учтённого
// (InputMaxOffset, BeaconMaxOffset) - его приняли в окне автоматического
// пересчёта, а ревизию по нему не записали (сбой до записи), - или другая
// запись наряда, выбранная по правилу времени записи (решение заказчика 4).
func newAutoEvidence(in tripInput, latest domain.Verdict) bool {
	return in.maxOffset > latest.InputMaxOffset || in.beaconMax > latest.BeaconMaxOffset || in.asgID != latest.AssignmentID
}

// finishedOrFinal сообщает, завершён ли рейс tripID: по отметке Advance в
// памяти или по окончательной последней ревизии (final), которая
// записывается в отметку.
func (e *Engine) finishedOrFinal(tripID string, final bool) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if final {
		e.finished[tripID] = true
	}
	return e.finished[tripID]
}

// holdPending записывает данные held, не учтённые автоматическим
// пересчётом рейса (приняты после окна автоматического пересчёта), как
// ожидающие, если у рейса ещё нет ожидающих данных (восстановление после
// перезапуска).
func (e *Engine) holdPending(tripID string, held domain.PendingData) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if cur := e.pending[tripID]; cur.Count == 0 {
		e.pending[tripID] = held
	}
}

// needsDecision возвращает состояние «нужно повторное решение» новой
// ревизии v с ручным решением последней ревизии latest: прежнее состояние
// сохраняется (снимает его только новое решение или отмена), а новые
// нарушения вне охвата решения и смена автоматического итога относительно
// BaseAutoResult поднимают его (Since - момент первого появления, now).
// Решения до волны 5 (без BaseRevision) охвата не имеют, и состояние для
// них не поднимается.
func needsDecision(latest, v domain.Verdict, now time.Time) domain.NeedsDecision {
	nd := domain.NeedsDecision{Since: latest.NeedsDecision.Since, Events: memstore.CloneScope(latest.NeedsDecision.Events)}
	m := latest.Manual
	if m == nil || m.BaseRevision == 0 {
		return nd
	}
	outside := domain.EventScope{}
	for _, ev := range v.Violations {
		if _, ok := m.Scope[ev.ID]; !ok {
			outside[ev.ID] = ev.Type
		}
	}
	autoChanged := m.BaseAutoResult != "" && v.AutoResult != m.BaseAutoResult
	if len(outside) == 0 && !autoChanged {
		return nd
	}
	if nd.Since.IsZero() {
		nd.Since = now
	}
	if len(outside) > 0 {
		if nd.Events == nil {
			nd.Events = domain.EventScope{}
		}
		for id, typ := range outside {
			nd.Events[id] = typ
		}
	}
	return nd
}

// tripInput - входные доказательства расчёта рейса: окно назначения,
// устройство, ТС и запись наряда рейса, наблюдения рейса в порядке memstore.Less после
// кинематического фильтра, посещения остановок по Bluetooth-маякам, зоны
// помех ГЛОНАСС/GPS, пересекающие окно рейса, отпечаток наблюдений рейса
// (domain.ObservationDigest по сохранённым копиям до фильтра; пусто, если
// отпечаток не вычисляется), наибольший IngestOffset прочитанной истории
// устройства, наибольший IngestOffset прочитанных посещений маяков
// (beaconMax) и данные рейса, не учтённые автоматическим пересчётом (held).
// unassigned - у рейса нет единственного устройства (ТС не назначено по
// наряду или плану, или рейс заявлен несколькими устройствами по
// вариантам, бэклог 3): наблюдений нет, критерий C не определяется.
type tripInput struct {
	win        assign.Window
	device     string
	vehicle    string
	asgID      string
	obs        []domain.Observation
	beacons    []domain.StopBeaconVisit
	zones      []domain.InterferenceZone
	digest     string
	maxOffset  int64
	beaconMax  int64
	held       domain.PendingData
	unassigned bool
}

// inputs читает доказательства рейса tripID. Кинематический фильтр
// работает на истории устройства рейса в окне, расширенном на запас
// KinematicMarginS в обе стороны, а не только на точках рейса: признак
// выброса у границы окна зависит от соседних участков трека, и так ядро
// совпадает с оценкой по полному потоку устройства. В результат входят
// только наблюдения, назначенные этому рейсу. Рейс без единственного
// устройства не имеет наблюдений. Без full (автоматический пересчёт)
// читаются только наблюдения, принятые до конца окна автоматического
// пересчёта или уже учтённые последней ревизией latest (IngestOffset не
// больше её InputMaxOffset), и посещения маяков, принятые до конца окна или
// уже учтённые ею (IngestOffset посещения не больше её BeaconMaxOffset:
// ручное решение, его отмена и переоценка копируют этот номер, поэтому они
// не делают ожидающие посещения учтёнными); остальные данные рейса
// возвращаются в held. До
// кинематического фильтра по прочитанной истории оценивается смещение часов
// устройства (telemetry.EstimateClockOffset, telemetry-01): устойчивое
// опережение 60-600 с (CLOCK_SKEW) применяется сразу - точки остаются
// доказательством, а TIME_FUTURE, вызванный только спешащими часами,
// снимается; сдвиг пояса и недели GPS только сообщаются инженеру (noteClock),
// потому что применяются после его подтверждения.
func (e *Engine) inputs(ctx context.Context, tripID string, latest domain.Verdict, had, full bool) (tripInput, error) {
	tv, table, err := e.tripTable(ctx, tripID, latest, had, full)
	if err != nil {
		return tripInput{}, err
	}
	win, _ := table.Window(tripID)
	in := tripInput{win: win, vehicle: tv.vehicle, asgID: tv.assignmentID}
	until := e.windows[tripID].AutoUntil
	keep := func(o domain.Observation) bool {
		return full || o.ReceivedAt.Before(until) || (had && o.IngestOffset > 0 && o.IngestOffset <= latest.InputMaxOffset)
	}
	var own []domain.Observation
	if dev, ok := table.Device(tripID); ok {
		in.device = dev
		got, err := e.store.Range(ctx, e.tenant, dev, win.Start.Add(-e.margin), win.End.Add(e.margin))
		if err != nil {
			return tripInput{}, err
		}
		hist := make([]domain.Observation, 0, len(got))
		for _, o := range got {
			mine := assignedTo(table, dev, o.EventTime, tripID)
			if !keep(o) {
				if mine {
					stage := e.stageAt(tripID, o.ReceivedAt)
					in.held = mergedPending(in.held, domain.PendingData{Count: 1, Since: o.ReceivedAt, NewestEventTime: o.EventTime, Reason: stageReason(stage)})
				}
				continue
			}
			hist = append(hist, memstore.CloneObservation(o))
			if o.IngestOffset > in.maxOffset {
				in.maxOffset = o.IngestOffset
			}
			if mine {
				own = append(own, memstore.CloneObservation(o))
			}
		}
		sort.Slice(hist, func(i, j int) bool { return memstore.Less(hist[i], hist[j]) })
		est := telemetry.EstimateClockOffset(e.tenant, "", dev, hist, e.pol, e.clock().UTC())
		if est.State == domain.ClockSkewed {
			telemetry.ApplyClockEstimate(hist, est, e.pol)
		}
		e.noteClock(est)
		telemetry.FlagKinematics(hist, e.pol.ImpliedSpeedMaxKmh, e.maxBurstS)
		for _, o := range hist {
			if assignedTo(table, dev, o.EventTime, tripID) {
				in.obs = append(in.obs, o)
			}
		}
		beacons, err := e.tripBeacons(ctx, table, tripID, win)
		if err != nil {
			return tripInput{}, err
		}
		for _, v := range beacons {
			if full || v.ReceivedAt.Before(until) || (had && v.IngestOffset > 0 && v.IngestOffset <= latest.BeaconMaxOffset) {
				in.beacons = append(in.beacons, v)
				in.beaconMax = max(in.beaconMax, v.IngestOffset)
				continue
			}
			stage := e.stageAt(tripID, v.ReceivedAt)
			in.held = mergedPending(in.held, domain.PendingData{Count: 1, Since: v.ReceivedAt, NewestEventTime: v.EventTime, Reason: stageReason(stage)})
		}
	} else {
		in.unassigned = true
	}
	if sum, err := domain.ObservationDigest(own); err == nil {
		in.digest = sum
	}
	zones, err := e.activeZones(ctx, win.Start, win.End)
	if err != nil {
		return tripInput{}, err
	}
	in.zones = zones
	return in, nil
}

// evaluate вычисляет автоматический вердикт рейса по доказательствам in
// (наблюдения, упорядоченные по memstore.Less и уже прошедшие
// кинематический фильтр, посещения маяков, зоны помех): контроль трассы
// (C), сопоставление остановок, критерии A и B, объединение и решение по
// состоянию рейса. Вердикт несёт арендатора плана, ТС рейса, дату
// обслуживания, правила расчёта (политика, её хеш, алгоритм), отпечаток
// входа и доказательные события контроля трассы (разрывы, стоянки, события
// качества ГЛОНАСС/GPS); исполнитель - автоматика ядра, завершённый рейс
// получает повод завершения по плановому окончанию. Для незавершённого
// рейса окно оценки обрезается моментом max(now, последнее время
// измерения), будущие остановки остаются PENDING.
func (e *Engine) evaluate(trip domain.TripInstance, in tripInput, finished bool, now time.Time) domain.Verdict {
	obs := in.obs
	pol := e.pol
	pattern := e.patterns[e.patternOf(trip)]
	lifecycle := domain.LifecycleInProgress
	if finished {
		lifecycle = domain.LifecycleFinished
	}
	trace, watermark := e.traceInput(trip, in, finished, now)
	ctl := routecontrol.ControlTrip(routecontrol.TripInput{
		Trace: trace, Stops: pattern.Stops, Planned: plannedStopTimes(trip, pattern), Beacons: in.beacons,
	})
	tr, stops := ctl.Trace, ctl.Stops
	if stops == nil {
		stops = []domain.StopVisit{}
	}
	a := policy.EvaluateCheckpoints(stops, pol.CheckpointEnabled)
	b, counts := policy.EvaluateStops(stops, pol)
	c := domain.Criterion{Enabled: true, State: tr.Trace, Reasons: tr.Reasons}
	if in.unassigned {
		c = domain.Criterion{Enabled: true, State: domain.TriUnknown, Reasons: []string{unassignedReason(finished)}}
	}
	combined := policy.CombineAB(pol.Combine, a, b)
	raw := policy.ApplyTrace(combined, c.State)
	result, status, insufficient := policy.Decide(raw, lifecycle)
	var reasons []string
	for _, cr := range []domain.Criterion{a, b, c} {
		if cr.Enabled {
			for _, r := range cr.Reasons {
				reasons = appendOnce(reasons, r)
			}
		}
	}
	if insufficient && !in.unassigned {
		reasons = appendOnce(reasons, domain.ReasonInsufficientEvidence)
	}
	if reasons == nil {
		reasons = []string{}
	}
	planVersion := e.plan.PlanVersion
	if planVersion == "" {
		planVersion = pattern.PlanVersion
	}
	v := domain.Verdict{
		TripID:           trip.TripID,
		TenantID:         e.tenant,
		VehicleID:        in.vehicle,
		PatternID:        trip.PatternID,
		PlanVersion:      planVersion,
		PolicyID:         pol.PolicyID,
		PolicyVersion:    pol.Version,
		AlgorithmVersion: e.algorithm,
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
		ServiceDate:      e.dates[trip.TripID],
		PolicySHA256:     e.polSHA,
		InputDigest:      in.digest,
		Actor:            domain.ActorEngine,
		AssignmentID:     in.asgID,
	}
	if finished {
		v.FinishTrigger, v.FinishedAt = domain.FinishPlannedEnd, trip.PlannedEnd.Add(e.grace).UTC()
	}
	return v
}

// unassignedReason возвращает причину критерия C рейса без ТС (бэклог 3,
// решение заказчика 4): в пути - ASSIGNMENT_PENDING (ждёт наряда или
// принятого предложения по совпадению трека), после завершения -
// ASSIGNMENT_UNRESOLVED вместо INSUFFICIENT_EVIDENCE: «Незачёт» вызван не
// нехваткой данных перевозчика, а тем, что рейсу не назначено ТС.
func unassignedReason(finished bool) string {
	if finished {
		return domain.ReasonAssignmentUnresolved
	}
	return domain.ReasonAssignmentPending
}

// traceInput возвращает вход контроля трассы рейса trip по доказательствам
// in и водяной знак (наибольшее время измерения наблюдений рейса): окно
// оценки незавершённого рейса обрезается моментом max(now, водяной знак),
// завершённого - полное окно назначения, поэтому окончательный результат
// не зависит от часов.
func (e *Engine) traceInput(trip domain.TripInstance, in tripInput, finished bool, now time.Time) (routecontrol.TraceInput, time.Time) {
	pattern := e.patterns[e.patternOf(trip)]
	var watermark time.Time
	for _, o := range in.obs {
		if o.EventTime.After(watermark) {
			watermark = o.EventTime
		}
	}
	windowEnd := in.win.End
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
	return routecontrol.TraceInput{
		TripID: trip.TripID, Line: e.lines[pattern.PatternID], Obs: in.obs, Policy: e.pol,
		WindowStart: in.win.Start, WindowEnd: windowEnd, PlannedStart: trip.PlannedStart, Finished: finished,
		Zones: in.zones, EndAlongM: endAlong,
	}, watermark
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
