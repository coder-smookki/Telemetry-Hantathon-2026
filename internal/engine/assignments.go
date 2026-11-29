package engine

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"transitlab/internal/assign"
	"transitlab/internal/domain"
	"transitlab/internal/memstore"
	"transitlab/internal/ports"
	"transitlab/internal/telemetry"
)

// assignState - таблица назначения наблюдений рейсам с учётом наряда:
// окна по устройствам (table), устройство рейса в таблице (device), ТС и
// назначение рейса по наряду (vehicle, assignment; рейсы без назначения в
// эти карты не входят). Значение неизменяемо: изменение наряда строит новое
// состояние, которое атомарно заменяет прежнее.
type assignState struct {
	table      *assign.Assigner
	device     map[string]string
	vehicle    map[string]string
	assignment map[string]string
	loaded     bool
	any        bool
}

// tripVehicle - ТС рейса для одного расчёта: ТС (пусто - по шаблону
// устройств плана), устройство, наблюдения которого назначаются рейсу, и
// запись наряда, по которой выбрано ТС (пусто - ТС из плана).
type tripVehicle struct {
	vehicle, device, assignmentID string
}

// planState возвращает состояние назначения по плану без наряда.
func (e *Engine) planState() *assignState {
	st := &assignState{device: map[string]string{}, vehicle: map[string]string{}, assignment: map[string]string{}}
	st.table = assign.New(e.plan, e.asgCfg)
	for _, t := range e.plan.Trips {
		if d, ok := st.table.Device(t.TripID); ok {
			st.device[t.TripID] = d
		}
	}
	return st
}

// table возвращает действующую таблицу окон назначения.
func (e *Engine) table() *assign.Assigner {
	return e.current.Load().table
}

// vehicleOf возвращает ТС рейса t: ТС по наряду, VehicleID плана или
// единственное устройство, обслуживающее рейс по DevicePatterns; пусто,
// если его нет.
func (e *Engine) vehicleOf(t domain.TripInstance) string {
	st := e.current.Load()
	if v, ok := st.vehicle[t.TripID]; ok {
		return v
	}
	if t.VehicleID != "" {
		return t.VehicleID
	}
	d, _ := st.table.Device(t.TripID)
	return d
}

// ensureAssignments один раз читает наряд и привязки из хранилища и строит
// по ним таблицу назначения (после перезапуска процесса над теми же
// хранилищами).
func (e *Engine) ensureAssignments(ctx context.Context) error {
	if e.current.Load().loaded {
		return nil
	}
	return e.rebuildAssignments(ctx)
}

// seedApplied один раз после запуска процесса восстанавливает по
// хранилищу ревизий записи наряда, которые применил пересчёт человека
// (подмена ТС после окончания рейса, решение заказчика 4): для каждого
// рейса, к которому относится запись из list, назначение последней ревизии
// (AssignmentID) записывается в e.applied, если его там нет. Без этого
// таблица назначения после перезапуска снова отдавала бы наблюдения рейса
// плановому ТС, а поздние данные заменяющего ТС уходили бы в разбор
// (R5-02). Вызывается под e.asgMu.
func (e *Engine) seedApplied(ctx context.Context, list []domain.VehicleAssignment) error {
	if e.seeded {
		return nil
	}
	targets := map[string]bool{}
	for _, a := range list {
		if t, ok := e.trips[a.TripID]; ok && appliesTo(a, t, e.dates[t.TripID]) {
			targets[t.TripID] = true
		}
		for _, id := range e.blocks[a.BlockID] {
			if a.BlockID != "" && appliesTo(a, e.trips[id], e.dates[id]) {
				targets[id] = true
			}
		}
	}
	for _, id := range slices.Sorted(maps.Keys(targets)) {
		e.mu.Lock()
		_, known := e.applied[id]
		e.mu.Unlock()
		if known {
			continue
		}
		v, had, err := e.revs.Latest(ctx, e.tenant, id)
		if err != nil {
			return err
		}
		if had && v.AssignmentID != "" {
			e.mu.Lock()
			if _, known := e.applied[id]; !known {
				e.applied[id] = v.AssignmentID
			}
			e.mu.Unlock()
		}
	}
	e.seeded = true
	return nil
}

// appliesTo сообщает, относится ли запись наряда a к рейсу t с датой
// обслуживания date: та же дата, запись рейса или его выхода, вступает в
// силу не позже планового окончания рейса.
func appliesTo(a domain.VehicleAssignment, t domain.TripInstance, date string) bool {
	if a.ServiceDate != date || !(a.TripID == t.TripID || (a.BlockID != "" && a.BlockID == t.BlockID)) {
		return false
	}
	return a.EffectiveFrom.IsZero() || !a.EffectiveFrom.After(t.PlannedEnd)
}

// lateAssignment возвращает последнюю применимую к рейсу t запись наряда из
// list (по времени записи), если она записана после окончания рейса
// (PlannedEnd + FinalizeGraceS) и последняя ревизия latest её не применила:
// такая подмена ждёт пересчёта по действию человека (ASSIGNMENT_AFTER_TRIP,
// решение заказчика 4); false - такой записи нет.
func (e *Engine) lateAssignment(t domain.TripInstance, list []domain.VehicleAssignment, latest domain.Verdict) (domain.VehicleAssignment, bool) {
	date := e.dates[t.TripID]
	var newest *domain.VehicleAssignment
	for i := range list {
		if appliesTo(list[i], t, date) {
			newest = &list[i]
		}
	}
	if newest == nil || newest.ID == latest.AssignmentID || newest.CreatedAt.Before(t.PlannedEnd.Add(e.grace)) {
		return domain.VehicleAssignment{}, false
	}
	return *newest, true
}

// rebuildAssignments строит таблицу назначения по плану и наряду: у рейса
// с назначением ТС (последняя по времени записи применимая запись наряда,
// записанная до окончания рейса или применённая пересчётом человека)
// наблюдения берутся от устройства этого ТС (привязка устройства на
// плановое начало рейса; без привязки код устройства равен ТС).
func (e *Engine) rebuildAssignments(ctx context.Context) error {
	e.asgMu.Lock()
	defer e.asgMu.Unlock()
	list, err := e.asg.Assignments(ctx, e.tenant, ports.AssignmentQuery{})
	if err != nil {
		return err
	}
	binds, err := e.asg.Bindings(ctx, e.tenant, ports.AssignmentQuery{})
	if err != nil {
		return err
	}
	if len(list) == 0 && len(binds) == 0 {
		st := e.planState()
		st.loaded = true
		e.current.Store(st)
		return nil
	}
	if err := e.seedApplied(ctx, list); err != nil {
		return err
	}
	st := &assignState{device: map[string]string{}, vehicle: map[string]string{}, assignment: map[string]string{}, loaded: true, any: true}
	plan := e.plan
	plan.Trips = slices.Clone(e.plan.Trips)
	e.mu.Lock()
	applied := maps.Clone(e.applied)
	e.mu.Unlock()
	for i, t := range plan.Trips {
		id, had := applied[t.TripID]
		tv := e.pickVehicle(t, list, binds, domain.Verdict{AssignmentID: id}, had, false)
		if tv.assignmentID != "" {
			st.vehicle[t.TripID], st.assignment[t.TripID] = tv.vehicle, tv.assignmentID
		}
		if tv.device != "" {
			plan.Trips[i].VehicleID = tv.device
		}
	}
	st.table = assign.New(plan, e.asgCfg)
	for _, t := range plan.Trips {
		if d, ok := st.table.Device(t.TripID); ok {
			st.device[t.TripID] = d
		}
	}
	e.current.Store(st)
	return nil
}

// pickVehicle выбирает ТС рейса t по записям наряда list и привязкам binds.
// Запись применима, если она относится к рейсу или его выходу на дату
// обслуживания рейса и вступает в силу не позже планового окончания рейса.
// Из применимых берётся последняя по времени записи среди записанных до
// окончания рейса (PlannedEnd + FinalizeGraceS), уже применённой ревизией
// latest (AssignmentID; had = false - ревизий нет) и, при full (пересчёт
// человеком), всех записей: подмена ТС после окончания рейса применяется
// только по действию человека (решение заказчика 4).
func (e *Engine) pickVehicle(t domain.TripInstance, list []domain.VehicleAssignment, binds []domain.DeviceBinding, latest domain.Verdict, had, full bool) tripVehicle {
	date := e.dates[t.TripID]
	finishAt := t.PlannedEnd.Add(e.grace)
	var pick *domain.VehicleAssignment
	for i := range list {
		a := &list[i]
		if !appliesTo(*a, t, date) {
			continue
		}
		if full || a.CreatedAt.Before(finishAt) || (had && a.ID == latest.AssignmentID) {
			pick = a
		}
	}
	tv := tripVehicle{vehicle: t.VehicleID}
	if pick != nil {
		tv.vehicle, tv.assignmentID = pick.VehicleID, pick.ID
	}
	if tv.vehicle == "" {
		return tv
	}
	tv.device = tv.vehicle
	var best *domain.DeviceBinding
	for i := range binds {
		b := &binds[i]
		if b.VehicleID == tv.vehicle && b.Role != domain.DeviceSecondary && b.ActiveAt(t.PlannedStart) && (best == nil || !b.ValidFrom.Before(best.ValidFrom)) {
			best = b
		}
	}
	if best != nil {
		tv.device = best.DeviceID
	}
	return tv
}

// tripTable возвращает ТС рейса tripID для расчёта с последней ревизией
// latest (had = false - ревизий нет) и таблицу окон, по которой его
// наблюдения выбираются: действующую таблицу, если устройство рейса в ней
// то же, иначе таблицу, построенную для этого расчёта (подмена ТС после
// окончания рейса при пересчёте человеком).
func (e *Engine) tripTable(ctx context.Context, tripID string, latest domain.Verdict, had, full bool) (tripVehicle, *assign.Assigner, error) {
	st := e.current.Load()
	t := e.trips[tripID]
	if !st.any {
		d, _ := st.table.Device(tripID)
		return tripVehicle{vehicle: e.vehicleOf(t), device: d}, st.table, nil
	}
	list, err := e.asg.Assignments(ctx, e.tenant, ports.AssignmentQuery{ServiceDate: e.dates[tripID]})
	if err != nil {
		return tripVehicle{}, nil, err
	}
	binds, err := e.asg.Bindings(ctx, e.tenant, ports.AssignmentQuery{})
	if err != nil {
		return tripVehicle{}, nil, err
	}
	tv := e.pickVehicle(t, list, binds, latest, had, full)
	if tv.device == "" || tv.device == st.device[tripID] {
		if tv.device == "" {
			tv.device = st.device[tripID]
			tv.vehicle = e.vehicleOf(t)
		}
		return tv, st.table, nil
	}
	plan := e.plan
	plan.Trips = slices.Clone(e.plan.Trips)
	for i, p := range plan.Trips {
		if d, ok := st.device[p.TripID]; ok {
			plan.Trips[i].VehicleID = d
		}
		if p.TripID == tripID {
			plan.Trips[i].VehicleID = tv.device
		}
	}
	return tv, assign.New(plan, e.asgCfg), nil
}

// Assignments реализует ports.Assigner: назначения ТС арендатора на дату
// serviceDate (пусто - дата обслуживания плана на текущий момент) и
// привязки устройств, действующие в эти сутки. Ошибка ErrInvalid - дата не
// в формате YYYY-MM-DD.
func (e *Engine) Assignments(ctx context.Context, tenantID, serviceDate string) (ports.AssignmentList, error) {
	if serviceDate == "" {
		serviceDate = domain.ServiceDateOf(e.clock(), e.loc, e.plan.ServiceDayStartS)
	}
	start, err := domain.ServiceDayInstant(serviceDate, e.loc, e.plan.ServiceDayStartS)
	if err != nil {
		return ports.AssignmentList{}, fmt.Errorf("%w: дата наряда должна быть в формате ГГГГ-ММ-ДД", ports.ErrInvalid)
	}
	end := start.Add(24 * time.Hour)
	out := ports.AssignmentList{ServiceDate: serviceDate, Items: []domain.VehicleAssignment{}, Bindings: []domain.DeviceBinding{}}
	list, err := e.asg.Assignments(ctx, tenantID, ports.AssignmentQuery{ServiceDate: serviceDate})
	if err != nil {
		return out, err
	}
	out.Items = append(out.Items, list...)
	binds, err := e.asg.Bindings(ctx, tenantID, ports.AssignmentQuery{})
	if err != nil {
		return out, err
	}
	for _, b := range binds {
		if b.ValidFrom.Before(end) && (b.ValidTo.IsZero() || b.ValidTo.After(start)) {
			out.Bindings = append(out.Bindings, b)
		}
	}
	return out, nil
}

// Assign реализует ports.Assigner: запись назначения ТС рейсу или выходу от
// имени диспетчера или инженера (автор, время и, если не задан, источник
// ставит ядро; пустая дата - дата рейса или текущая дата плана). Рейсы,
// которые на момент записи ещё не завершены, пересчитываются автоматически
// с новым ТС; завершённые получают ожидающие данные ASSIGNMENT_AFTER_TRIP
// и оповещение: подмену применяет пересчёт по действию человека, без него
// рейс не засчитывается (решение заказчика 4). Пишется запись аудита
// assignment.set. Ошибки: ErrReasonRequired (нет причины), ErrInvalid
// (неверные поля), ErrNotFound (нет рейса или выхода на дату).
func (e *Engine) Assign(ctx context.Context, a domain.VehicleAssignment, actor ports.Actor) (ports.AssignmentChange, error) {
	out := ports.AssignmentChange{Revised: []string{}, Pending: []string{}}
	if actor.ID == "" {
		return out, fmt.Errorf("%w: не указан исполнитель", ports.ErrInvalid)
	}
	if strings.TrimSpace(a.Reason) == "" {
		return out, fmt.Errorf("%w: назначению ТС нужна причина", ports.ErrReasonRequired)
	}
	reason, ok := cleanReason(a.Reason)
	if !ok {
		return out, fmt.Errorf("%w: причина - от 1 до %d печатных символов (переводы строк и табуляция допустимы)", ports.ErrInvalid, maxReasonRunes)
	}
	trips, err := e.assignmentTrips(&a)
	if err != nil {
		return out, err
	}
	if err := e.ensureAssignments(ctx); err != nil {
		return out, err
	}
	now := e.clock().UTC()
	a.Reason, a.CreatedBy, a.CreatedAt = reason, actor.ID, now
	if a.Source == "" {
		a.Source = domain.AssignmentDispatcher
		if actor.Role == roleEngineer {
			a.Source = domain.AssignmentEngineer
		}
	}
	saved, err := e.asg.AddAssignment(ctx, a)
	if err != nil {
		return out, err
	}
	out.Assignment = saved
	if err := e.rebuildAssignments(ctx); err != nil {
		return out, err
	}
	var live []string
	for _, id := range trips {
		t := e.trips[id]
		if now.Before(t.PlannedEnd.Add(e.grace)) {
			live = append(live, id)
			continue
		}
		e.mu.Lock()
		e.mergePending(id, domain.PendingData{Count: 1, Since: now, NewestEventTime: now, Reason: domain.ReasonAssignmentAfterTrip})
		e.mu.Unlock()
		out.Pending = append(out.Pending, id)
	}
	revised, rerr := e.recomputeMarked(ctx, live, dirtyMark{assignment: true, person: actor.ID, reason: reason})
	for _, id := range revised {
		if slices.Contains(live, id) {
			out.Revised = append(out.Revised, id)
		}
	}
	if len(out.Pending) > 0 {
		e.publish(e.pendingNotes(ctx, out.Pending))
	}
	detail := fmt.Sprintf("vehicle=%s source=%s", saved.VehicleID, saved.Source)
	if saved.BlockID != "" {
		detail += " block=" + saved.BlockID
	}
	detail += fmt.Sprintf(" revised=%d pending=%d", len(out.Revised), len(out.Pending))
	if rerr != nil {
		detail += "; " + failureDetail(rerr)
	}
	rec := ports.AuditRecord{TenantID: e.tenant, Actor: actor.ID, Role: actor.Role, Action: ports.AuditAssignmentSet, TripID: saved.TripID,
		Reason: reason, Revised: slices.Clone(out.Revised), Detail: detail}
	if _, err := e.recordChange(ctx, rec); err != nil && rerr == nil {
		rerr = err
	}
	return out, rerr
}

// assignmentTrips проверяет адресата назначения a (рейс или выход
// арендатора плана на дату обслуживания; пустая дата заполняется) и
// возвращает затронутые рейсы по возрастанию идентификатора: рейсы,
// плановое окончание которых не раньше EffectiveFrom (рейс, закончившийся
// до подмены, остаётся за прежним ТС).
func (e *Engine) assignmentTrips(a *domain.VehicleAssignment) ([]string, error) {
	a.TripID, a.BlockID, a.VehicleID = strings.TrimSpace(a.TripID), strings.TrimSpace(a.BlockID), strings.TrimSpace(a.VehicleID)
	switch {
	case a.VehicleID == "":
		return nil, fmt.Errorf("%w: не указано ТС", ports.ErrInvalid)
	case (a.TripID == "") == (a.BlockID == ""):
		return nil, fmt.Errorf("%w: укажите либо рейс, либо выход", ports.ErrInvalid)
	case a.TenantID != "" && a.TenantID != e.tenant:
		return nil, fmt.Errorf("%w: рейс или выход %s%s", ports.ErrNotFound, a.TripID, a.BlockID)
	}
	a.TenantID = e.tenant
	if a.ServiceDate == "" {
		if t, ok := e.trips[a.TripID]; ok {
			a.ServiceDate = e.dates[t.TripID]
		} else {
			a.ServiceDate = domain.ServiceDateOf(e.clock(), e.loc, e.plan.ServiceDayStartS)
		}
	}
	if _, err := time.Parse(time.DateOnly, a.ServiceDate); err != nil {
		return nil, fmt.Errorf("%w: дата наряда должна быть в формате ГГГГ-ММ-ДД", ports.ErrInvalid)
	}
	var found []string
	if a.TripID != "" {
		if _, ok := e.trips[a.TripID]; ok && e.dates[a.TripID] == a.ServiceDate {
			found = append(found, a.TripID)
		}
	} else {
		for _, id := range e.blocks[a.BlockID] {
			if e.dates[id] == a.ServiceDate {
				found = append(found, id)
			}
		}
	}
	if len(found) == 0 {
		return nil, fmt.Errorf("%w: рейс или выход %s%s на %s", ports.ErrNotFound, a.TripID, a.BlockID, a.ServiceDate)
	}
	out := []string{}
	for _, id := range found {
		if a.EffectiveFrom.IsZero() || !a.EffectiveFrom.After(e.trips[id].PlannedEnd) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out, nil
}

// Bind реализует ports.Assigner: запись привязки устройства к ТС от имени
// инженера (автор и время записи ставит ядро). Привязка меняет, от какого
// устройства берутся наблюдения рейсов ТС на её интервале, поэтому рейсы
// этого ТС и рейсы, которые обслуживало устройство, с окнами внутри
// интервала привязки пересчитываются как действие инженера с его причиной
// (по тем же данным, что автоматический пересчёт, с правилами этапов
// пересчёта; ожидающие данные применяет пересчёт рейса). Пишется запись
// аудита binding.set. Ошибки: ErrReasonRequired (нет причины), ErrInvalid
// (неверные поля).
func (e *Engine) Bind(ctx context.Context, b domain.DeviceBinding, actor ports.Actor) (ports.BindingChange, error) {
	out := ports.BindingChange{Revised: []string{}}
	if actor.ID == "" {
		return out, fmt.Errorf("%w: не указан исполнитель", ports.ErrInvalid)
	}
	if strings.TrimSpace(b.Reason) == "" {
		return out, fmt.Errorf("%w: привязке устройства нужна причина", ports.ErrReasonRequired)
	}
	reason, ok := cleanReason(b.Reason)
	if !ok {
		return out, fmt.Errorf("%w: причина - от 1 до %d печатных символов (переводы строк и табуляция допустимы)", ports.ErrInvalid, maxReasonRunes)
	}
	if b.TenantID != "" && b.TenantID != e.tenant {
		return out, fmt.Errorf("%w: привязка другого арендатора", ports.ErrInvalid)
	}
	if err := e.ensureAssignments(ctx); err != nil {
		return out, err
	}
	before := e.current.Load()
	b.TenantID, b.Reason, b.CreatedBy, b.CreatedAt = e.tenant, reason, actor.ID, e.clock().UTC()
	saved, err := e.asg.AddBinding(ctx, b)
	if err != nil {
		return out, err
	}
	out.Binding = saved
	if err := e.rebuildAssignments(ctx); err != nil {
		return out, err
	}
	after := e.current.Load()
	now := e.clock().UTC()
	var ids []string
	for _, id := range e.order {
		t := e.trips[id]
		touched := before.device[id] == saved.DeviceID || after.device[id] == saved.DeviceID || e.vehicleOf(t) == saved.VehicleID
		if touched && !t.PlannedEnd.Before(saved.ValidFrom) && (saved.ValidTo.IsZero() || t.PlannedStart.Before(saved.ValidTo)) &&
			personMay(e.stageAt(id, now), actor, reason) == nil {
			ids = append(ids, id)
		}
	}
	revised, rerr := e.recomputeMarked(ctx, ids, dirtyMark{assignment: true, person: actor.ID, reason: reason})
	for _, id := range revised {
		if slices.Contains(ids, id) {
			out.Revised = append(out.Revised, id)
		}
	}
	detail := fmt.Sprintf("device=%s vehicle=%s role=%s revised=%d", saved.DeviceID, saved.VehicleID, saved.Role, len(out.Revised))
	if rerr != nil {
		detail += "; " + failureDetail(rerr)
	}
	rec := ports.AuditRecord{TenantID: e.tenant, Actor: actor.ID, Role: actor.Role, Action: ports.AuditBindingSet,
		Reason: reason, Revised: slices.Clone(out.Revised), Detail: detail}
	if _, err := e.recordChange(ctx, rec); err != nil && rerr == nil {
		rerr = err
	}
	return out, rerr
}

// AssignmentSuggestions реализует ports.Assigner: предложения ТС по
// совпадению трека на дату serviceDate (пусто - текущая дата плана) для
// начавшихся рейсов арендатора (решение заказчика 4: без наряда - только
// предложение, ТС не назначается автоматически). Формула оценки -
// internal/assign (assign.Suggest, assign.DetectSubstitution): рейс без ТС,
// заявленный несколькими устройствами по вариантам, получает предложение
// ASSIGNMENT_PENDING лучшего из них; у рейса с ТС, которое не подходило к
// трассе ближе assign.SubstitutionAwayM, ищется устройство без своего
// рейса, выполнившее рейс (SUBSTITUTION_SUSPECTED). Треки - сохранённые
// точки устройств в окне допуска рейса после кинематического фильтра.
// Принять предложение - записать назначение (Assign) с источником
// SUGGESTION. Ошибка ErrInvalid - дата не в формате YYYY-MM-DD.
func (e *Engine) AssignmentSuggestions(ctx context.Context, tenantID, serviceDate string) ([]domain.AssignmentSuggestion, error) {
	out := []domain.AssignmentSuggestion{}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if serviceDate != "" {
		if _, err := time.Parse(time.DateOnly, serviceDate); err != nil {
			return nil, fmt.Errorf("%w: дата наряда должна быть в формате ГГГГ-ММ-ДД", ports.ErrInvalid)
		}
	}
	if tenantID != e.tenant {
		return out, nil
	}
	if err := e.ensureAssignments(ctx); err != nil {
		return nil, err
	}
	now := e.clock().UTC()
	if serviceDate == "" {
		serviceDate = domain.ServiceDateOf(now, e.loc, e.plan.ServiceDayStartS)
	}
	st := e.current.Load()
	for _, id := range e.order {
		t := e.trips[id]
		if e.dates[id] != serviceDate || now.Before(t.PlannedStart) {
			continue
		}
		if t.ServiceDate == "" {
			t.ServiceDate = serviceDate
		}
		fit := assign.FitInput{Trip: t, Pattern: e.patterns[t.PatternID], Line: e.lines[t.PatternID], Policy: e.pol}
		if dev, ok := st.table.Device(id); ok {
			s, found, err := e.substitution(ctx, st, fit, dev, now)
			if err != nil {
				return nil, err
			}
			if found {
				out = append(out, s)
			}
			continue
		}
		claims := st.table.Claims(id)
		if len(claims) < 2 {
			continue
		}
		cands := make([]assign.Track, 0, len(claims))
		for _, d := range claims {
			tr, err := e.track(ctx, d, t)
			if err != nil {
				return nil, err
			}
			cands = append(cands, tr)
		}
		if _, s, ok := assign.Suggest(assign.SuggestInput{FitInput: fit, TenantID: e.tenant, Code: domain.ReasonAssignmentPending, Candidates: cands, Now: now}); ok {
			out = append(out, s)
		}
	}
	return out, nil
}

// substitution проверяет подмену ТС на рейсе fit.Trip с устройством dev
// (telemetry-17): только если назначенное ТС не подходило к трассе ближе
// assign.SubstitutionAwayM, читаются треки устройств арендатора, от которых
// приходили данные и у которых в плановое начало и окончание рейса нет
// своего рейса.
func (e *Engine) substitution(ctx context.Context, st *assignState, fit assign.FitInput, dev string, now time.Time) (domain.AssignmentSuggestion, bool, error) {
	t := fit.Trip
	assigned, err := e.track(ctx, dev, t)
	if err != nil {
		return domain.AssignmentSuggestion{}, false, err
	}
	assigned.VehicleID = e.vehicleOf(t)
	if assign.TripFit(fit, assigned).NearestLineM <= assign.SubstitutionAwayM {
		return domain.AssignmentSuggestion{}, false, nil
	}
	e.mu.Lock()
	var devices []string
	for k := range e.lastRecv {
		if k.tenant == e.tenant && k.device != dev {
			devices = append(devices, k.device)
		}
	}
	e.mu.Unlock()
	slices.Sort(devices)
	var free []assign.Track
	for _, d := range devices {
		if len(st.table.Candidates(d, t.PlannedStart)) > 0 || len(st.table.Candidates(d, t.PlannedEnd)) > 0 {
			continue
		}
		tr, err := e.track(ctx, d, t)
		if err != nil {
			return domain.AssignmentSuggestion{}, false, err
		}
		if len(tr.Obs) > 0 {
			free = append(free, tr)
		}
	}
	s, ok := assign.DetectSubstitution(assign.SubstitutionInput{FitInput: fit, TenantID: e.tenant, Assigned: assigned, Free: free, Now: now})
	return s, ok, nil
}

// track возвращает трек устройства d для оценки совпадения с рейсом t:
// сохранённые точки в окне допуска рейса (с запасом кинематического
// фильтра) после кинематического фильтра, в порядке memstore.Less.
func (e *Engine) track(ctx context.Context, d string, t domain.TripInstance) (assign.Track, error) {
	from := t.PlannedStart.Add(-time.Duration(e.pol.EarlyToleranceS) * time.Second)
	to := t.PlannedEnd.Add(time.Duration(e.pol.LateToleranceS) * time.Second)
	got, err := e.store.Range(ctx, e.tenant, d, from.Add(-e.margin), to.Add(e.margin))
	if err != nil {
		return assign.Track{}, err
	}
	obs := make([]domain.Observation, len(got))
	for i, o := range got {
		obs[i] = memstore.CloneObservation(o)
	}
	sort.Slice(obs, func(i, j int) bool { return memstore.Less(obs[i], obs[j]) })
	telemetry.FlagKinematics(obs, e.pol.ImpliedSpeedMaxKmh, e.maxBurstS)
	return assign.Track{DeviceID: d, VehicleID: d, Obs: obs}, nil
}

// noteApplied запоминает запись наряда, которую применила сохранённая
// ревизия v, если таблица назначения её ещё не учитывает (подмена ТС после
// окончания рейса, применённая человеком), и перестраивает таблицу, чтобы
// следующие данные нового ТС назначались рейсу. Ошибка чтения наряда не
// отменяет уже сохранённую ревизию: таблица помечается непрочитанной и
// перестраивается при следующем Advance, а расчёт рейса и до этого
// выбирает ТС по хранилищу (tripTable).
func (e *Engine) noteApplied(ctx context.Context, v domain.Verdict) {
	st := e.current.Load()
	if v.AssignmentID == "" || st.assignment[v.TripID] == v.AssignmentID {
		return
	}
	e.mu.Lock()
	e.applied[v.TripID] = v.AssignmentID
	e.mu.Unlock()
	if err := e.rebuildAssignments(ctx); err != nil {
		stale := *e.current.Load()
		stale.loaded = false
		e.current.Store(&stale)
	}
}
