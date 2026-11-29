package engine

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"time"

	"transitlab/internal/assign"
	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// roleEngineer - роль инженера данных (ports.Actor.Role): только ему
// доступен пересчёт после горизонта исправлений и пересчёт интервала.
const roleEngineer = "engineer"

// initWindows рассчитывает для каждого рейса плана дату обслуживания
// (TripInstance.ServiceDate или дата планового начала в поясе плана с
// началом суток Plan.ServiceDayStartS) и окна пересчёта
// (domain.NewRecomputeWindow, решение заказчика 2). Ошибка ErrConfig -
// неверные дата, начало суток или горизонт исправлений.
func (e *Engine) initWindows() error {
	horizon := e.pol.CorrectionHorizonDays
	if horizon == 0 {
		horizon = domain.DefaultCorrectionHorizonDays
	}
	for _, id := range e.order {
		t := e.trips[id]
		date := t.ServiceDate
		if date == "" {
			date = domain.ServiceDateOf(t.PlannedStart, e.loc, e.plan.ServiceDayStartS)
		}
		w, err := domain.NewRecomputeWindow(date, e.loc, e.plan.ServiceDayStartS, t.PlannedEnd, e.pol.FinalizeGraceS, horizon)
		if err != nil {
			return fmt.Errorf("%w: trip %s: %v", ErrConfig, id, err)
		}
		e.dates[id], e.windows[id] = date, w
		e.planDates[date] = true
	}
	return nil
}

// planMissingAlert строит оповещение инженеру о точках даты обслуживания
// date без опубликованного плана (PLAN_MISSING): точки ждут разбора,
// окончательных вердиктов по ним нет.
func (e *Engine) planMissingAlert(date string, at time.Time) ports.Alert {
	return ports.Alert{
		ID: alertID(domain.ReasonPlanMissing, date), TenantID: e.tenant, Code: domain.ReasonPlanMissing,
		Audience: ports.AudienceEngineer, Priority: ports.PriorityNormal, ServiceDate: date, RaisedAt: at.UTC(), UpdatedAt: at.UTC(),
		Note: "Пришли точки ГЛОНАСС/GPS за дату " + date + ", на которую нет опубликованного плана: они ждут разбора, вердикты по ним не считаются.",
	}
}

// stageAt возвращает этап пересчёта рейса tripID для момента at (время
// приёма данных или запроса человека).
func (e *Engine) stageAt(tripID string, at time.Time) domain.RecomputeStage {
	w, ok := e.windows[tripID]
	if !ok {
		return domain.RecomputeAuto
	}
	return w.Stage(at)
}

// pendingRank - сила кода причины ожидающих данных: более сильная причина
// заменяет более слабую (LATE_DATA_AFTER_HORIZON сильнее всех, потому что
// пересчитать рейс может только инженер).
func pendingRank(reason string) int {
	switch reason {
	case domain.ReasonLateDataAfterHorizon:
		return 3
	case domain.ReasonAssignmentAfterTrip:
		return 2
	case domain.ReasonLateDataPending:
		return 1
	}
	return 0
}

// stageReason возвращает причину ожидающих данных для этапа stage.
func stageReason(stage domain.RecomputeStage) string {
	if stage == domain.RecomputeEngineer {
		return domain.ReasonLateDataAfterHorizon
	}
	return domain.ReasonLateDataPending
}

// addPending добавляет к ожидающим данным рейса tripID n записей, принятых
// в receivedAt, с временем измерения eventTime на этапе stage. Вызывается
// под e.mu.
func (e *Engine) addPending(tripID string, receivedAt, eventTime time.Time, n int, stage domain.RecomputeStage) {
	e.mergePending(tripID, domain.PendingData{Count: n, Since: receivedAt, NewestEventTime: eventTime, Reason: stageReason(stage)})
}

// mergePending объединяет ожидающие данные p с уже накопленными у рейса:
// число складывается, Since - самый ранний приём, NewestEventTime - самое
// позднее время измерения, причина - более сильная. Вызывается под e.mu.
func (e *Engine) mergePending(tripID string, p domain.PendingData) {
	e.pending[tripID] = mergedPending(e.pending[tripID], p)
}

// livePending возвращает ожидающие данные рейса на момент now: после
// горизонта исправлений причина становится LATE_DATA_AFTER_HORIZON.
func (e *Engine) livePending(tripID string, now time.Time) domain.PendingData {
	e.mu.Lock()
	p := e.pending[tripID]
	e.mu.Unlock()
	if p.Reason != "" && e.stageAt(tripID, now) == domain.RecomputeEngineer {
		p.Reason = domain.ReasonLateDataAfterHorizon
	}
	return p
}

// takePending снимает ожидающие данные рейса и возвращает их. Вызывается
// под e.mu.
func (e *Engine) takePending(tripID string) domain.PendingData {
	p := e.pending[tripID]
	delete(e.pending, tripID)
	return p
}

// restorePending восстанавливает ожидающие данные рейса tripID с
// окончательной последней ревизией latest после перезапуска (на момент
// asOf): после окна автоматического пересчёта - наблюдения и посещения
// маяков рейса, принятые после этого окна и не учтённые ревизией (номер
// сохранения больше её InputMaxOffset или BeaconMaxOffset); на любом этапе -
// подмену ТС, записанную после окончания рейса и ещё не применённую
// пересчётом человека (lateAssignment по записям наряда list,
// ASSIGNMENT_AFTER_TRIP, решение заказчика 4). Найденные данные
// записываются, если у рейса ещё нет ожидающих данных. Возвращает true,
// если ожидающие данные есть.
func (e *Engine) restorePending(ctx context.Context, tripID string, latest domain.Verdict, asOf time.Time, list []domain.VehicleAssignment) (bool, error) {
	var p domain.PendingData
	if e.stageAt(tripID, asOf) != domain.RecomputeAuto {
		got, err := e.latePending(ctx, tripID, latest)
		if err != nil {
			return false, err
		}
		p = got
	}
	if a, ok := e.lateAssignment(e.trips[tripID], list, latest); ok {
		p = mergedPending(p, domain.PendingData{Count: 1, Since: a.CreatedAt, NewestEventTime: a.CreatedAt, Reason: domain.ReasonAssignmentAfterTrip})
	}
	if p.Count == 0 {
		return false, nil
	}
	e.mu.Lock()
	if cur := e.pending[tripID]; cur.Count == 0 {
		e.pending[tripID] = p
	}
	e.mu.Unlock()
	return true, nil
}

// latePending возвращает данные рейса tripID, принятые после окна
// автоматического пересчёта и не учтённые ревизией latest: наблюдения рейса с
// IngestOffset больше её InputMaxOffset и посещения маяков рейса с
// IngestOffset больше её BeaconMaxOffset.
func (e *Engine) latePending(ctx context.Context, tripID string, latest domain.Verdict) (domain.PendingData, error) {
	table := e.table()
	dev, ok := table.Device(tripID)
	if !ok {
		return domain.PendingData{}, nil
	}
	win, _ := table.Window(tripID)
	got, err := e.store.Range(ctx, e.tenant, dev, win.Start, win.End)
	if err != nil {
		return domain.PendingData{}, err
	}
	until := e.windows[tripID].AutoUntil
	var p domain.PendingData
	add := func(received, event time.Time) {
		stage := e.stageAt(tripID, received)
		p = mergedPending(p, domain.PendingData{Count: 1, Since: received, NewestEventTime: event, Reason: stageReason(stage)})
	}
	for _, o := range got {
		if !o.ReceivedAt.Before(until) && o.IngestOffset > latest.InputMaxOffset && assignedTo(table, dev, o.EventTime, tripID) {
			add(o.ReceivedAt, o.EventTime)
		}
	}
	visits, err := e.tripBeacons(ctx, table, tripID, win)
	if err != nil {
		return domain.PendingData{}, err
	}
	for _, v := range visits {
		if !v.ReceivedAt.Before(until) && v.IngestOffset > latest.BeaconMaxOffset {
			add(v.ReceivedAt, v.EventTime)
		}
	}
	return p, nil
}

// mergedPending возвращает объединение ожидающих данных a и b: число
// складывается, Since - самый ранний приём, NewestEventTime - самое позднее
// время измерения, причина - более сильная (pendingRank).
func mergedPending(a, b domain.PendingData) domain.PendingData {
	if a.Count == 0 && a.Reason == "" {
		return b
	}
	a.Count += b.Count
	if !b.Since.IsZero() && (a.Since.IsZero() || b.Since.Before(a.Since)) {
		a.Since = b.Since
	}
	if b.NewestEventTime.After(a.NewestEventTime) {
		a.NewestEventTime = b.NewestEventTime
	}
	if pendingRank(b.Reason) > pendingRank(a.Reason) {
		a.Reason = b.Reason
	}
	return a
}

// assignedTo сообщает, назначается ли наблюдение устройства dev с временем
// t рейсу tripID по таблице окон table.
func assignedTo(table *assign.Assigner, dev string, t time.Time, tripID string) bool {
	a := table.Assign(dev, t)
	return a.Outcome == assign.Assigned && a.TripID == tripID
}

// pendingNotes возвращает уведомления trip.pending (сводка рейса с
// ожидающими данными) и оповещения LATE_DATA_PENDING,
// LATE_DATA_AFTER_HORIZON или ASSIGNMENT_AFTER_TRIP по рейсам ids. Ошибка
// чтения сводки пропускает уведомление этого рейса: данные уже сохранены.
func (e *Engine) pendingNotes(ctx context.Context, ids []string) []ports.Notification {
	now := e.clock().UTC()
	var notes []ports.Notification
	for _, id := range ids {
		s, err := e.tripSummary(ctx, id, now)
		if err != nil || s.Pending.Count == 0 && s.Pending.Reason == "" {
			continue
		}
		notes = append(notes, ports.Notification{Kind: ports.NotifyTripPending, TenantID: e.tenant, TripID: id, Version: int64(s.Pending.Count), Payload: s})
		if a, ok := e.alerts.raise(e.pendingAlert(id, s, now)); ok {
			notes = append(notes, alertNote(a))
		}
	}
	return notes
}

// pendingAlert строит оповещение об ожидающих данных рейса со сводкой s.
func (e *Engine) pendingAlert(tripID string, s ports.TripSummary, now time.Time) ports.Alert {
	p := s.Pending
	a := ports.Alert{
		ID: alertID(p.Reason, tripID), TenantID: e.tenant, Code: p.Reason, Audience: ports.AudienceDispatcher, Priority: ports.PriorityNormal,
		TripID: tripID, VehicleID: s.VehicleID, ServiceDate: s.ServiceDate, RaisedAt: now, UpdatedAt: now, Count: p.Count,
	}
	switch p.Reason {
	case domain.ReasonLateDataAfterHorizon:
		a.Audience = ports.AudienceEngineer
		a.Note = fmt.Sprintf("Поздние данные по рейсу после горизонта исправлений (%d): пересчитать рейс может только инженер данных с причиной.", p.Count)
	case domain.ReasonAssignmentAfterTrip:
		a.Note = "ТС рейса заменено после окончания рейса: без пересчёта по действию диспетчера рейс не засчитывается."
	default:
		a.Note = fmt.Sprintf("Данные по рейсу пришли после окончания даты наряда (%d): решение не менялось, пересчёт запускает диспетчер или инженер.", p.Count)
	}
	return a
}

// resolvePendingAlerts разрешает оповещения об ожидающих данных рейса после
// пересчёта человеком и возвращает уведомления об их смене.
func (e *Engine) resolvePendingAlerts(tripID string, at time.Time) []ports.Notification {
	var notes []ports.Notification
	for _, code := range []string{domain.ReasonLateDataPending, domain.ReasonLateDataAfterHorizon, domain.ReasonAssignmentAfterTrip} {
		if a, ok := e.alerts.resolve(e.tenant, alertID(code, tripID), at); ok {
			notes = append(notes, alertNote(a))
		}
	}
	return notes
}

// RecomputeTripAs реализует ports.TripRecomputer: пересчёт одного рейса по
// всей сохранённой истории от имени человека с правилами окон пересчёта
// (решение заказчика 2). На этапах AUTO и MANUAL пересчёт запускают
// диспетчер и инженер, на этапе ENGINEER (после горизонта исправлений) -
// только инженер с непустой причиной: иначе ErrRecomputeWindowClosed или
// ErrReasonRequired. Пересчёт применяет ожидающие данные (новая ревизия
// создаётся и тогда, когда решение не изменилось, чтобы цепочка ревизий
// показывала, что данные учтены) и снимает их состояние и оповещения;
// ручное решение остаётся в силе. Запись аудита recompute.trip называет
// исполнителя, причину, этап и число применённых данных. Ошибки:
// ErrNotFound (рейса нет у арендатора), ErrInvalid (непечатная причина).
func (e *Engine) RecomputeTripAs(ctx context.Context, req ports.TripRecomputeRequest, actor ports.Actor) (ports.TripRecomputeOutcome, error) {
	if err := e.ownTrip(req.TenantID, req.TripID); err != nil {
		return ports.TripRecomputeOutcome{}, err
	}
	if actor.ID == "" {
		return ports.TripRecomputeOutcome{}, fmt.Errorf("%w: не указан исполнитель", ports.ErrInvalid)
	}
	reason, err := optionalReason(req.Reason)
	if err != nil {
		return ports.TripRecomputeOutcome{}, err
	}
	now := e.clock().UTC()
	stage := e.stageAt(req.TripID, now)
	if err := personMay(stage, actor, reason); err != nil {
		return ports.TripRecomputeOutcome{Stage: stage}, err
	}
	e.mu.Lock()
	applied := e.takePending(req.TripID)
	e.mu.Unlock()
	mark := dirtyMark{requested: true, full: true, person: actor.ID, reason: reason, applied: applied.Count}
	revised, rerr := e.recomputeMarked(ctx, []string{req.TripID}, mark)
	out := ports.TripRecomputeOutcome{Stage: stage, Revised: slices.Contains(revised, req.TripID)}
	if rerr == nil {
		out.AppliedPending = applied.Count
		e.publish(e.resolvePendingAlerts(req.TripID, now))
		v, _, err := e.Trip(ctx, req.TripID)
		if err != nil {
			rerr = err
		}
		out.Verdict = v
	} else {
		e.mu.Lock()
		e.mergePending(req.TripID, applied)
		e.mu.Unlock()
	}
	rec := ports.AuditRecord{
		TenantID: e.tenant, Actor: actor.ID, Role: actor.Role, Action: ports.AuditRecomputeTrip, TripID: req.TripID,
		Reason: reason, Revised: []string{}, Detail: recomputeDetail(stage, applied.Count, rerr),
	}
	if out.Revised {
		rec.Revised, rec.Revision = []string{req.TripID}, out.Verdict.Revision
	}
	if _, err := e.recordChange(ctx, rec); err != nil && rerr == nil {
		rerr = err
	}
	if rerr != nil {
		return ports.TripRecomputeOutcome{Stage: stage}, rerr
	}
	return out, nil
}

// RecomputeRangeAs пересчитывает от имени человека рейсы арендатора, окна
// которых пересекают [from, to] (не длиннее 31 суток), с правилами окон
// пересчёта для каждого рейса: пересчитать интервал может только инженер
// (иначе ErrRecomputeWindowClosed), рейсы после горизонта исправлений
// пересчитываются только с причиной, без неё пропускаются и остаются с
// ожидающими данными. Пересчёт применяет ожидающие данные, как
// RecomputeTripAs. Запись аудита recompute.range называет число рейсов,
// пересчитанных и пропущенных. Ошибка ErrInvalid - неверные границы или
// непечатная причина.
func (e *Engine) RecomputeRangeAs(ctx context.Context, tenantID string, from, to time.Time, reason string, actor ports.Actor) (ports.RecomputeResult, error) {
	res := ports.RecomputeResult{Trips: []string{}, Revised: []string{}}
	if from.IsZero() || to.IsZero() || !from.Before(to) || to.Sub(from) > maxRecomputeSpan {
		return res, fmt.Errorf("%w: нужен интервал from < to длиной не больше 31 суток", ports.ErrInvalid)
	}
	reason, err := optionalReason(reason)
	if err != nil {
		return res, err
	}
	if actor.Role != "" && actor.Role != roleEngineer {
		return res, fmt.Errorf("%w: пересчёт интервала запускает только инженер данных", ports.ErrRecomputeWindowClosed)
	}
	now := e.clock().UTC()
	var skipped []string
	applied := map[string]domain.PendingData{}
	if tenantID == e.tenant {
		e.mu.Lock()
		for _, id := range e.tripsOverlapping(from, to) {
			if personMay(e.stageAt(id, now), actor, reason) != nil {
				skipped = append(skipped, id)
				continue
			}
			res.Trips = append(res.Trips, id)
			applied[id] = e.takePending(id)
		}
		e.mu.Unlock()
	}
	var revised []string
	var rerr error
	for _, id := range res.Trips {
		mark := dirtyMark{requested: true, full: true, person: actor.ID, reason: reason, applied: applied[id].Count}
		got, err := e.recomputeMarked(ctx, []string{id}, mark)
		revised = append(revised, got...)
		if err != nil {
			rerr = err
			break
		}
		e.publish(e.resolvePendingAlerts(id, now))
		delete(applied, id)
	}
	e.mu.Lock()
	for id, p := range applied {
		e.mergePending(id, p)
	}
	e.mu.Unlock()
	for _, id := range slices.Compact(slices.Sorted(slices.Values(revised))) {
		if slices.Contains(res.Trips, id) {
			res.Revised = append(res.Revised, id)
		}
	}
	f, t := from.UTC(), to.UTC()
	detail := fmt.Sprintf("trips=%d revised=%d skipped_after_horizon=%d", len(res.Trips), len(res.Revised), len(skipped))
	if rerr != nil {
		detail += "; " + failureDetail(rerr)
	}
	_, err = e.recordChange(ctx, ports.AuditRecord{
		TenantID: tenantID, Actor: actor.ID, Role: actor.Role, Action: ports.AuditRecomputeRange,
		From: &f, To: &t, Reason: reason, Revised: slices.Clone(res.Revised), Detail: detail,
	})
	if rerr != nil {
		return res, rerr
	}
	return res, err
}

// personMay проверяет, может ли исполнитель actor пересчитать рейс на
// этапе stage с причиной reason: на этапах AUTO и MANUAL - да, на этапе
// ENGINEER - только инженер и только с причиной.
func personMay(stage domain.RecomputeStage, actor ports.Actor, reason string) error {
	if stage != domain.RecomputeEngineer {
		return nil
	}
	if actor.Role != roleEngineer {
		return fmt.Errorf("%w: горизонт исправлений рейса закончился, пересчитать рейс может только инженер данных", ports.ErrRecomputeWindowClosed)
	}
	if reason == "" {
		return fmt.Errorf("%w: после горизонта исправлений пересчёт требует причины", ports.ErrReasonRequired)
	}
	return nil
}

// optionalReason нормализует необязательную причину действия: пустая
// остаётся пустой, непустая проверяется как причина ручного решения.
func optionalReason(s string) (string, error) {
	if s == "" {
		return "", nil
	}
	r, ok := cleanReason(s)
	if !ok {
		if r == "" {
			return "", nil
		}
		return "", fmt.Errorf("%w: причина - от 1 до %d печатных символов (переводы строк и табуляция допустимы)", ports.ErrInvalid, maxReasonRunes)
	}
	return r, nil
}

// recomputeDetail - пояснение записи аудита пересчёта рейса: этап, число
// применённых ожидающих данных и, если пересчёт не завершился, ошибка.
func recomputeDetail(stage domain.RecomputeStage, applied int, err error) string {
	s := fmt.Sprintf("stage=%s applied_pending=%d", stage, applied)
	if err != nil {
		s += "; " + failureDetail(err)
	}
	return s
}

// tripsOverlapping возвращает рейсы плана, окна назначения которых
// пересекают [from, to], по возрастанию идентификатора.
func (e *Engine) tripsOverlapping(from, to time.Time) []string {
	table := e.table()
	out := []string{}
	for _, id := range e.order {
		w, ok := table.Window(id)
		if ok && !w.End.Before(from) && !w.Start.After(to) {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}
