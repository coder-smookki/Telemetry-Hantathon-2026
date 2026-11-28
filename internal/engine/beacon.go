package engine

import (
	"context"
	"fmt"
	"time"

	"transitlab/internal/assign"
	"transitlab/internal/domain"
	"transitlab/internal/ports"
	"transitlab/internal/telemetry"
)

// ingestBeacon принимает сообщение beacon-json m: разбор
// (telemetry.ParseBeaconJSON), привязка маяка к остановке плана,
// сохранение нового посещения и отметка рейса устройства для пересчёта.
// Возвращает исход (NEW, DUPLICATE) и рейсы, отмеченные посещением;
// неразобранное сообщение или источник другого арендатора - errRejected,
// ошибка хранилища возвращается как есть.
func (e *Engine) ingestBeacon(ctx context.Context, m ports.RawMessage, receivedAt time.Time) (ports.LedgerOutcome, []string, error) {
	src := e.sources[m.SourceID]
	tenant := m.TenantID
	switch {
	case tenant == "" && src.TenantID != "":
		tenant = src.TenantID
	case tenant == "":
		tenant = e.tenant
	case src.TenantID != "" && src.TenantID != tenant:
		return "", nil, errRejected
	}
	p, err := telemetry.ParseBeaconJSON(m.Payload, telemetry.PointOptions{TenantID: tenant, SourceID: m.SourceID, ReceivedAt: receivedAt, Policy: e.pol})
	if err != nil {
		return "", nil, errRejected
	}
	v := p.Visit
	v.StopID = e.stopOf[v.BeaconID]
	fresh, err := e.beacons.AddVisit(ctx, v)
	if err != nil {
		return "", nil, fmt.Errorf("engine: beacons: %w", err)
	}
	if !fresh {
		return ports.LedgerDuplicate, nil, nil
	}
	return ports.LedgerNew, e.markBeacon(v, p.EventID), nil
}

// markBeacon назначает новое посещение маяка рейсу устройства и отмечает
// рейс для пересчёта; посещение без рейса, с неоднозначным рейсом или с
// маяком вне плана попадает в очередь разбора с идентификатором eventID.
func (e *Engine) markBeacon(v domain.StopBeaconVisit, eventID string) []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	item := ports.ReviewItem{TenantID: v.TenantID, SourceID: v.SourceID, DeviceID: v.DeviceID, EventID: eventID, EventTime: v.EventTime, ReceivedAt: v.ReceivedAt}
	if v.TenantID != e.tenant {
		item.Outcome, item.Reason = ports.ReviewUnassigned, "tenant without plan"
		e.addReview(item)
		return nil
	}
	if v.StopID == "" {
		item.Outcome, item.Reason = ports.ReviewUnassigned, "beacon is not bound to a stop of the plan"
		e.addReview(item)
		return nil
	}
	a := e.assigner.Assign(v.DeviceID, v.EventTime)
	if a.Outcome != assign.Assigned {
		item.Outcome, item.Candidates, item.Reason = ports.ReviewUnassigned, a.Candidates, "beacon visit outside planned trip windows"
		if a.Outcome == assign.Ambiguous {
			item.Outcome, item.Reason = ports.ReviewAmbiguous, "several candidate trips"
		}
		e.addReview(item)
		return nil
	}
	m := e.dirty[a.TripID]
	m.data = true
	if wm, ok := e.watermark[a.TripID]; ok && v.EventTime.Before(wm) {
		m.late = true
	}
	e.dirty[a.TripID] = m
	return []string{a.TripID}
}

// tripBeacons возвращает посещения маяков устройства рейса tripID в окне
// win, назначенные этому рейсу, по возрастанию времени.
func (e *Engine) tripBeacons(ctx context.Context, tripID string, win assign.Window) ([]domain.StopBeaconVisit, error) {
	dev, ok := e.assigner.Device(tripID)
	if !ok {
		return nil, nil
	}
	got, err := e.beacons.Visits(ctx, e.tenant, dev, win.Start, win.End)
	if err != nil {
		return nil, err
	}
	var out []domain.StopBeaconVisit
	for _, v := range got {
		if a := e.assigner.Assign(dev, v.EventTime); a.Outcome == assign.Assigned && a.TripID == tripID {
			out = append(out, v)
		}
	}
	return out, nil
}
