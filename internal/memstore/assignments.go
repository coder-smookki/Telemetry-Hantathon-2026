package memstore

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// Assignments - наряд (назначения ТС рейсам и выходам) и привязки
// устройств к ТС в памяти (ports.AssignmentStore, бэклог 3): записи только
// добавляются, последнее назначение того же рейса или выхода на ту же дату
// заменяет прежнее. Безопасно для конкурентного использования.
type Assignments struct {
	mu       sync.RWMutex
	bindings []domain.DeviceBinding
	assigns  []domain.VehicleAssignment
	seq      int
	now      func() time.Time
}

var _ ports.AssignmentStore = (*Assignments)(nil)

// NewAssignments создаёт пустое хранилище наряда; время записи, если оно
// не задано, берётся по часам now (nil - time.Now).
func NewAssignments(now func() time.Time) *Assignments {
	if now == nil {
		now = time.Now
	}
	return &Assignments{now: now}
}

// AddBinding реализует ports.AssignmentStore: пустые арендатор, устройство
// или ТС, роль кроме primary и secondary (пустая роль - primary), нулевой
// ValidFrom или ValidTo не позже ValidFrom - ports.ErrInvalid. Времена
// сохраняются в UTC.
func (s *Assignments) AddBinding(ctx context.Context, b domain.DeviceBinding) (domain.DeviceBinding, error) {
	if err := ctx.Err(); err != nil {
		return domain.DeviceBinding{}, err
	}
	b.DeviceID, b.VehicleID = strings.TrimSpace(b.DeviceID), strings.TrimSpace(b.VehicleID)
	if b.Role == "" {
		b.Role = domain.DevicePrimary
	}
	switch {
	case b.TenantID == "" || b.DeviceID == "" || b.VehicleID == "":
		return domain.DeviceBinding{}, fmt.Errorf("%w: привязке нужны арендатор, устройство и ТС", ports.ErrInvalid)
	case b.Role != domain.DevicePrimary && b.Role != domain.DeviceSecondary:
		return domain.DeviceBinding{}, fmt.Errorf("%w: роль устройства должна быть primary или secondary", ports.ErrInvalid)
	case b.ValidFrom.IsZero():
		return domain.DeviceBinding{}, fmt.Errorf("%w: у привязки нет начала действия", ports.ErrInvalid)
	case !b.ValidTo.IsZero() && !b.ValidTo.After(b.ValidFrom):
		return domain.DeviceBinding{}, fmt.Errorf("%w: конец действия привязки должен быть позже начала", ports.ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b.ID = s.nextID("bind")
	if b.CreatedAt.IsZero() {
		b.CreatedAt = s.now()
	}
	b.ValidFrom, b.ValidTo, b.CreatedAt = b.ValidFrom.UTC(), utcOrZero(b.ValidTo), b.CreatedAt.UTC()
	s.bindings = append(s.bindings, b)
	return b, nil
}

// Bindings реализует ports.AssignmentStore: привязки арендатора по отбору q
// (устройство, ТС, момент действия) по возрастанию (ValidFrom, ID).
func (s *Assignments) Bindings(ctx context.Context, tenantID string, q ports.AssignmentQuery) ([]domain.DeviceBinding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []domain.DeviceBinding{}
	for _, b := range s.bindings {
		switch {
		case b.TenantID != tenantID,
			q.DeviceID != "" && b.DeviceID != q.DeviceID,
			q.VehicleID != "" && b.VehicleID != q.VehicleID,
			!q.At.IsZero() && !b.ActiveAt(q.At):
			continue
		}
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].ValidFrom.Equal(out[j].ValidFrom) {
			return out[i].ValidFrom.Before(out[j].ValidFrom)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// AddAssignment реализует ports.AssignmentStore: не задано ровно одно из
// TripID и BlockID, пустые арендатор, ТС или причина, дата не в формате
// YYYY-MM-DD - ports.ErrInvalid. Supersedes - идентификатор последнего
// назначения того же рейса или выхода на ту же дату.
func (s *Assignments) AddAssignment(ctx context.Context, a domain.VehicleAssignment) (domain.VehicleAssignment, error) {
	if err := ctx.Err(); err != nil {
		return domain.VehicleAssignment{}, err
	}
	a.TripID, a.BlockID, a.VehicleID = strings.TrimSpace(a.TripID), strings.TrimSpace(a.BlockID), strings.TrimSpace(a.VehicleID)
	if _, err := time.Parse(time.DateOnly, a.ServiceDate); err != nil {
		return domain.VehicleAssignment{}, fmt.Errorf("%w: дата наряда должна быть в формате ГГГГ-ММ-ДД", ports.ErrInvalid)
	}
	switch {
	case a.TenantID == "" || a.VehicleID == "":
		return domain.VehicleAssignment{}, fmt.Errorf("%w: назначению нужны арендатор и ТС", ports.ErrInvalid)
	case (a.TripID == "") == (a.BlockID == ""):
		return domain.VehicleAssignment{}, fmt.Errorf("%w: укажите либо рейс, либо выход", ports.ErrInvalid)
	case strings.TrimSpace(a.Reason) == "":
		return domain.VehicleAssignment{}, fmt.Errorf("%w: у назначения нет причины", ports.ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a.ID = s.nextID("asg")
	if a.CreatedAt.IsZero() {
		a.CreatedAt = s.now()
	}
	a.CreatedAt, a.EffectiveFrom = a.CreatedAt.UTC(), utcOrZero(a.EffectiveFrom)
	a.Supersedes = ""
	for i := len(s.assigns) - 1; i >= 0; i-- {
		p := s.assigns[i]
		if p.TenantID == a.TenantID && p.ServiceDate == a.ServiceDate && p.TripID == a.TripID && p.BlockID == a.BlockID {
			a.Supersedes = p.ID
			break
		}
	}
	s.assigns = append(s.assigns, a)
	return a, nil
}

// Assignments реализует ports.AssignmentStore: назначения арендатора по
// отбору q (дата, рейс, выход, ТС), включая заменённые, по возрастанию
// (CreatedAt, ID).
func (s *Assignments) Assignments(ctx context.Context, tenantID string, q ports.AssignmentQuery) ([]domain.VehicleAssignment, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []domain.VehicleAssignment{}
	for _, a := range s.assigns {
		switch {
		case a.TenantID != tenantID,
			q.ServiceDate != "" && a.ServiceDate != q.ServiceDate,
			q.TripID != "" && a.TripID != q.TripID,
			q.BlockID != "" && a.BlockID != q.BlockID,
			q.VehicleID != "" && a.VehicleID != q.VehicleID:
			continue
		}
		out = append(out, a)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// nextID возвращает следующий идентификатор записи вида
// "<prefix>-000000000001": номера растут с каждой записью хранилища,
// поэтому порядок (CreatedAt, ID) при равном времени записи совпадает с
// порядком добавления. Вызывается под s.mu.
func (s *Assignments) nextID(prefix string) string {
	s.seq++
	return fmt.Sprintf("%s-%012d", prefix, s.seq)
}

// utcOrZero возвращает t в UTC; нулевой момент остаётся нулевым.
func utcOrZero(t time.Time) time.Time {
	if t.IsZero() {
		return t
	}
	return t.UTC()
}
