package engine

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// defaultAlertLimit - наибольшее число оповещений одного арендатора в
// памяти по умолчанию.
const defaultAlertLimit = 10000

// alertBook - оповещения по арендаторам в памяти процесса (бэклог 23): одно
// оповещение на условие (ID - ключ дедупликации), переходы только вперёд
// NEW -> ACK -> RESOLVED или NEW -> RESOLVED. При переполнении вытесняются
// самые старые разрешённые оповещения, затем самые старые. Безопасна для
// конкурентного использования; блокировка не берётся под e.mu наоборот,
// поэтому её можно вызывать и под e.mu.
type alertBook struct {
	mu    sync.Mutex
	limit int
	by    map[string]map[string]ports.Alert
}

// newAlertBook создаёт пустую книгу оповещений с пределом limit на
// арендатора (0 - defaultAlertLimit).
func newAlertBook(limit int) *alertBook {
	if limit <= 0 {
		limit = defaultAlertLimit
	}
	return &alertBook{limit: limit, by: map[string]map[string]ports.Alert{}}
}

// alertID - ключ дедупликации оповещения: код условия и объект.
func alertID(code, object string) string {
	return code + ":" + object
}

// raise создаёт оповещение a или обновляет действующее с тем же ID: у
// действующего растёт Count, обновляются UpdatedAt, Note и EventIDs, а
// разрешённое оповещение снова становится NEW. Возвращает итоговое
// оповещение и признак изменения для уведомления.
func (b *alertBook) raise(a ports.Alert) (ports.Alert, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	list := b.by[a.TenantID]
	if list == nil {
		list = map[string]ports.Alert{}
		b.by[a.TenantID] = list
	}
	cur, ok := list[a.ID]
	switch {
	case !ok:
		a.State = ports.AlertNew
		if a.Count == 0 {
			a.Count = 1
		}
		b.evict(list)
	case cur.State == ports.AlertResolved:
		a.State, a.RaisedAt = ports.AlertNew, cur.RaisedAt
		if a.Count == 0 {
			a.Count = cur.Count + 1
		}
	default:
		cur.UpdatedAt, cur.Note = a.UpdatedAt, a.Note
		if a.Count > 0 {
			cur.Count = a.Count
		} else {
			cur.Count++
		}
		if a.EventIDs != nil {
			cur.EventIDs = a.EventIDs
		}
		a = cur
	}
	list[a.ID] = cloneAlert(a)
	return cloneAlert(a), true
}

// raiseOnce создаёт оповещение a, если его нет или оно разрешено, а у
// действующего только увеличивает Count и UpdatedAt. Возвращает оповещение
// и признак, что оно создано или открыто снова (только тогда нужно
// уведомление: повторные срабатывания частого условия не засыпают поток).
func (b *alertBook) raiseOnce(a ports.Alert) (ports.Alert, bool) {
	b.mu.Lock()
	cur, ok := b.by[a.TenantID][a.ID]
	if ok && cur.State != ports.AlertResolved {
		cur.Count++
		cur.UpdatedAt = a.UpdatedAt
		b.by[a.TenantID][a.ID] = cur
		b.mu.Unlock()
		return cloneAlert(cur), false
	}
	b.mu.Unlock()
	return b.raise(a)
}

// resolve разрешает действующее оповещение id арендатора в момент at;
// false - оповещения нет или оно уже разрешено.
func (b *alertBook) resolve(tenantID, id string, at time.Time) (ports.Alert, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	a, ok := b.by[tenantID][id]
	if !ok || a.State == ports.AlertResolved {
		return ports.Alert{}, false
	}
	a.State, a.ResolvedAt, a.UpdatedAt = ports.AlertResolved, at.UTC(), at.UTC()
	b.by[tenantID][id] = a
	return cloneAlert(a), true
}

// ack подтверждает оповещение id арендатора исполнителем by в момент at.
// Повтор и подтверждение разрешённого оповещения возвращают прежнее
// состояние без изменения (changed = false); false во втором значении -
// оповещения нет.
func (b *alertBook) ack(tenantID, id, by string, at time.Time) (ports.Alert, bool, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	a, ok := b.by[tenantID][id]
	if !ok {
		return ports.Alert{}, false, false
	}
	if a.State != ports.AlertNew {
		return cloneAlert(a), true, false
	}
	a.State, a.AckedBy, a.AckedAt, a.UpdatedAt = ports.AlertAcked, by, at.UTC(), at.UTC()
	b.by[tenantID][id] = a
	return cloneAlert(a), true, true
}

// list возвращает оповещения арендатора по отбору q по убыванию RaisedAt,
// затем по ID.
func (b *alertBook) list(tenantID string, q ports.AlertQuery) []ports.Alert {
	b.mu.Lock()
	out := make([]ports.Alert, 0, len(b.by[tenantID]))
	for _, a := range b.by[tenantID] {
		switch {
		case q.State != "" && a.State != q.State,
			q.Audience != "" && a.Audience != q.Audience,
			q.Code != "" && a.Code != q.Code,
			q.TripID != "" && a.TripID != q.TripID:
			continue
		}
		out = append(out, cloneAlert(a))
	}
	b.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if !out[i].RaisedAt.Equal(out[j].RaisedAt) {
			return out[i].RaisedAt.After(out[j].RaisedAt)
		}
		return out[i].ID < out[j].ID
	})
	if q.Limit > 0 && len(out) > q.Limit {
		out = out[:q.Limit]
	}
	return out
}

// evict освобождает место под новое оповещение, если у арендатора уже
// limit оповещений: удаляется самое старое разрешённое, а без разрешённых -
// самое старое. Вызывается под b.mu.
func (b *alertBook) evict(list map[string]ports.Alert) {
	if len(list) < b.limit {
		return
	}
	victim, resolved := "", false
	var at time.Time
	for id, a := range list {
		r := a.State == ports.AlertResolved
		if victim == "" || (r && !resolved) || (r == resolved && a.RaisedAt.Before(at)) {
			victim, resolved, at = id, r, a.RaisedAt
		}
	}
	delete(list, victim)
}

// cloneAlert возвращает копию оповещения со своим списком событий.
func cloneAlert(a ports.Alert) ports.Alert {
	if a.EventIDs != nil {
		a.EventIDs = append([]string(nil), a.EventIDs...)
	}
	return a
}

// alertNote возвращает уведомление о новом оповещении или смене его
// состояния.
func alertNote(a ports.Alert) ports.Notification {
	return ports.Notification{Kind: ports.NotifyAlert, TenantID: a.TenantID, TripID: a.TripID, DeviceID: a.DeviceID, Payload: a}
}

// Alerts реализует ports.AlertSource: оповещения арендатора по отбору q.
func (e *Engine) Alerts(ctx context.Context, tenantID string, q ports.AlertQuery) ([]ports.Alert, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return e.alerts.list(tenantID, q), nil
}

// AckAlert реализует ports.AlertSource: перевод оповещения в ACK от имени
// actor, запись аудита alert.ack и уведомление о смене состояния; повтор
// возвращает прежнее состояние без новой записи. Ошибки: ErrNotFound
// (оповещения нет у арендатора), ErrInvalid (пустой исполнитель).
func (e *Engine) AckAlert(ctx context.Context, tenantID, alertID string, actor ports.Actor) (ports.Alert, error) {
	if actor.ID == "" {
		return ports.Alert{}, fmt.Errorf("%w: не указан исполнитель", ports.ErrInvalid)
	}
	a, ok, changed := e.alerts.ack(tenantID, alertID, actor.ID, e.clock())
	if !ok {
		return ports.Alert{}, fmt.Errorf("%w: оповещение %s", ports.ErrNotFound, alertID)
	}
	if !changed {
		return a, nil
	}
	e.publish([]ports.Notification{alertNote(a)})
	_, err := e.recordChange(ctx, ports.AuditRecord{
		TenantID: tenantID, Actor: actor.ID, Role: actor.Role, Action: ports.AuditAlertAcknowledged, TripID: a.TripID,
		Detail: "alert=" + a.ID + " code=" + a.Code,
	})
	return a, err
}

// noShowAlerts проверяет рейсы quiet (с планового начала прошло больше
// NoShowAfterS, пригодных точек рейса в памяти нет): рейс без ревизии
// получает оповещение TRIP_NOT_STARTED (product-07), закрываемое первой
// пригодной точкой; рейс с ревизией (например, после перезапуска)
// считается начатым. Каждый рейс проверяется по хранилищу один раз.
func (e *Engine) noShowAlerts(ctx context.Context, quiet []string, asOf time.Time) ([]ports.Notification, error) {
	var notes []ports.Notification
	for _, id := range quiet {
		_, had, err := e.revs.Latest(ctx, e.tenant, id)
		if err != nil {
			return notes, err
		}
		e.mu.Lock()
		e.checked[id] = true
		started := e.started[id] || had
		e.started[id] = started
		e.mu.Unlock()
		if started {
			continue
		}
		t := e.trips[id]
		local := t.PlannedStart.In(e.loc).Format("15:04")
		a := ports.Alert{
			ID: alertID(ports.AlertTripNotStarted, id), TenantID: e.tenant, Code: ports.AlertTripNotStarted,
			Audience: ports.AudienceDispatcher, Priority: ports.PriorityHigh, TripID: id, VehicleID: e.vehicleOf(t),
			ServiceDate: e.dates[id], RaisedAt: asOf.UTC(), UpdatedAt: asOf.UTC(),
			Note: fmt.Sprintf("Рейс не начат: нет пригодных точек ГЛОНАСС/GPS от ТС с %s (план по местному времени маршрута).", local),
		}
		if n, ok := e.alerts.raise(a); ok {
			notes = append(notes, alertNote(n))
		}
	}
	return notes, nil
}

// reasonAlerts - причины вердикта, по которым ядро поднимает оповещение
// диспетчеру, и пояснения к ним.
var reasonAlerts = map[string]string{
	domain.ReasonNoRouteMovement:       "Движения вдоль трассы не наблюдалось: трек рядом с линией всё время рейса. Это не сход, нужен разбор диспетчером.",
	domain.ReasonSubstitutionSuspected: "Рейс, похоже, выполнило другое ТС: проверьте наряд и подмену ТС.",
	domain.ReasonDeviceIDCollision:     "Под одним кодом устройства два трека: критерий C не определён, нужен разбор.",
	domain.ReasonAssignmentPending:     "У рейса нет ТС по наряду: назначьте ТС или примите предложение.",
}

// reasonAlertCodes - коды reasonAlerts в порядке проверки (уведомления
// одной ревизии идут в постоянном порядке).
var reasonAlertCodes = []string{
	domain.ReasonAssignmentPending, domain.ReasonDeviceIDCollision, domain.ReasonNoRouteMovement, domain.ReasonSubstitutionSuspected,
}

// alertCondition сообщает, есть ли среди причин codes условие оповещения
// code: оповещение ASSIGNMENT_PENDING держится и после завершения рейса
// без ТС (причина ASSIGNMENT_UNRESOLVED), пока ТС не назначено.
func alertCondition(codes []string, code string) bool {
	return hasCode(codes, code) || (code == domain.ReasonAssignmentPending && hasCode(codes, domain.ReasonAssignmentUnresolved))
}

// revisionAlerts возвращает уведомления об оповещениях по новой ревизии v
// рейса (prev - предыдущая, had = false - ревизий не было): поднятое
// состояние «нужно повторное решение» (NEEDS_NEW_DECISION) и причины из
// reasonAlerts поднимают оповещение, исчезнувшая причина разрешает его.
func (e *Engine) revisionAlerts(prev domain.Verdict, had bool, v domain.Verdict) []ports.Notification {
	var notes []ports.Notification
	at := v.EvaluatedAt
	if at.IsZero() {
		at = e.clock().UTC()
	}
	base := ports.Alert{TenantID: e.tenant, Audience: ports.AudienceDispatcher, Priority: ports.PriorityNormal,
		TripID: v.TripID, VehicleID: v.VehicleID, ServiceDate: v.ServiceDate, RaisedAt: at, UpdatedAt: at}
	raised := !v.NeedsDecision.Since.IsZero()
	grew := !had || prev.NeedsDecision.Since.IsZero() || len(v.NeedsDecision.Events) > len(prev.NeedsDecision.Events)
	if raised && grew {
		a := base
		a.ID, a.Code, a.Priority = alertID(ports.AlertNeedsDecision, v.TripID), ports.AlertNeedsDecision, ports.PriorityHigh
		a.EventIDs = scopeIDs(v.NeedsDecision.Events)
		a.Note = "Есть ручное решение, но новые данные изменили автоматический расчёт: нужно повторное решение диспетчера."
		if n, ok := e.alerts.raise(a); ok {
			notes = append(notes, alertNote(n))
		}
	}
	for _, code := range reasonAlertCodes {
		note := reasonAlerts[code]
		now, before := alertCondition(v.ReasonCodes, code), had && alertCondition(prev.ReasonCodes, code)
		switch {
		case now && !before:
			a := base
			a.ID, a.Code, a.Note = alertID(code, v.TripID), code, note
			if n, ok := e.alerts.raise(a); ok {
				notes = append(notes, alertNote(n))
			}
		case !now && before:
			if n, ok := e.alerts.resolve(e.tenant, alertID(code, v.TripID), at); ok {
				notes = append(notes, alertNote(n))
			}
		}
	}
	return notes
}

// resolveDecisionAlert разрешает оповещение NEEDS_NEW_DECISION рейса после
// нового решения или отмены и возвращает уведомления о смене.
func (e *Engine) resolveDecisionAlert(tripID string, at time.Time) []ports.Notification {
	if n, ok := e.alerts.resolve(e.tenant, alertID(ports.AlertNeedsDecision, tripID), at); ok {
		return []ports.Notification{alertNote(n)}
	}
	return nil
}
