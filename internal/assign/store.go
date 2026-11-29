package assign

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

// Store - хранилище наряда и привязок устройств в памяти
// (ports.AssignmentStore, бэклог 3): записи только добавляются, читатели
// получают копии. Безопасно для конкурентного использования.
type Store struct {
	mu          sync.Mutex
	now         func() time.Time
	seq         int64
	bindings    map[string][]domain.DeviceBinding
	assignments map[string][]domain.VehicleAssignment
}

// NewStore создаёт пустое хранилище; now - часы хранилища (nil - время
// системы в UTC), ими ставится CreatedAt записей.
func NewStore(now func() time.Time) *Store {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &Store{now: now, bindings: map[string][]domain.DeviceBinding{}, assignments: map[string][]domain.VehicleAssignment{}}
}

var _ ports.AssignmentStore = (*Store)(nil)

// nextID возвращает следующий идентификатор записи с префиксом prefix.
// Вызывается под s.mu.
func (s *Store) nextID(prefix string) string {
	s.seq++
	return fmt.Sprintf("%s-%06d", prefix, s.seq)
}

// AddBinding реализует ports.AssignmentStore: ID и CreatedAt ставит
// хранилище (CreatedAt не раньше последней записи арендатора, чтобы
// порядок записей совпадал с порядком добавления). ErrInvalid - пустые
// арендатор, устройство или ТС, роль не primary и не secondary, нулевой
// ValidFrom, ValidTo не позже ValidFrom.
func (s *Store) AddBinding(ctx context.Context, b domain.DeviceBinding) (domain.DeviceBinding, error) {
	if err := ctx.Err(); err != nil {
		return domain.DeviceBinding{}, err
	}
	b.DeviceID, b.VehicleID = strings.TrimSpace(b.DeviceID), strings.TrimSpace(b.VehicleID)
	switch {
	case b.TenantID == "" || b.DeviceID == "" || b.VehicleID == "":
		return domain.DeviceBinding{}, fmt.Errorf("%w: binding tenant, device and vehicle are required", ports.ErrInvalid)
	case b.Role != domain.DevicePrimary && b.Role != domain.DeviceSecondary:
		return domain.DeviceBinding{}, fmt.Errorf("%w: device role %q", ports.ErrInvalid, b.Role)
	case b.ValidFrom.IsZero():
		return domain.DeviceBinding{}, fmt.Errorf("%w: binding valid_from is required", ports.ErrInvalid)
	case !b.ValidTo.IsZero() && !b.ValidTo.After(b.ValidFrom):
		return domain.DeviceBinding{}, fmt.Errorf("%w: binding valid_to must be after valid_from", ports.ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b.ID = s.nextID("bind")
	b.CreatedAt = s.stamp(b.TenantID)
	b.ValidFrom = b.ValidFrom.UTC()
	if !b.ValidTo.IsZero() {
		b.ValidTo = b.ValidTo.UTC()
	}
	s.bindings[b.TenantID] = append(s.bindings[b.TenantID], b)
	return b, nil
}

// stamp возвращает время записи для арендатора tenantID: время хранилища,
// но не раньше последней записи арендатора. Вызывается под s.mu.
func (s *Store) stamp(tenantID string) time.Time {
	t := s.now().UTC()
	last := time.Time{}
	for _, b := range s.bindings[tenantID] {
		if b.CreatedAt.After(last) {
			last = b.CreatedAt
		}
	}
	for _, a := range s.assignments[tenantID] {
		if a.CreatedAt.After(last) {
			last = a.CreatedAt
		}
	}
	if !t.After(last) && !last.IsZero() {
		t = last.Add(time.Nanosecond)
	}
	return t
}

// Bindings реализует ports.AssignmentStore: привязки арендатора по отбору
// q (устройство, ТС, действующие в момент q.At при ненулевом At) по
// возрастанию (ValidFrom, ID).
func (s *Store) Bindings(ctx context.Context, tenantID string, q ports.AssignmentQuery) ([]domain.DeviceBinding, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []domain.DeviceBinding{}
	for _, b := range s.bindings[tenantID] {
		if (q.DeviceID != "" && b.DeviceID != q.DeviceID) || (q.VehicleID != "" && b.VehicleID != q.VehicleID) || (!q.At.IsZero() && !b.ActiveAt(q.At)) {
			continue
		}
		out = append(out, b)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].ValidFrom.Equal(out[j].ValidFrom) {
			return out[i].ValidFrom.Before(out[j].ValidFrom)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// AddAssignment реализует ports.AssignmentStore: ID, CreatedAt и
// Supersedes (последняя запись того же рейса или выхода на ту же дату)
// ставит хранилище; Source по умолчанию не подставляется. ErrInvalid -
// пустые арендатор или ТС, не задано ровно одно из TripID и BlockID,
// неверная дата, пустая причина, неизвестный источник.
func (s *Store) AddAssignment(ctx context.Context, a domain.VehicleAssignment) (domain.VehicleAssignment, error) {
	if err := ctx.Err(); err != nil {
		return domain.VehicleAssignment{}, err
	}
	a.VehicleID = strings.TrimSpace(a.VehicleID)
	switch {
	case a.TenantID == "" || a.VehicleID == "":
		return domain.VehicleAssignment{}, fmt.Errorf("%w: assignment tenant and vehicle are required", ports.ErrInvalid)
	case (a.TripID == "") == (a.BlockID == ""):
		return domain.VehicleAssignment{}, fmt.Errorf("%w: exactly one of trip_id and block_id is required", ports.ErrInvalid)
	case strings.TrimSpace(a.Reason) == "":
		return domain.VehicleAssignment{}, fmt.Errorf("%w: assignment reason is required", ports.ErrInvalid)
	}
	switch a.Source {
	case domain.AssignmentOrder, domain.AssignmentDispatcher, domain.AssignmentEngineer, domain.AssignmentSuggested:
	default:
		return domain.VehicleAssignment{}, fmt.Errorf("%w: assignment source %q", ports.ErrInvalid, a.Source)
	}
	if _, err := time.Parse(time.DateOnly, a.ServiceDate); err != nil {
		return domain.VehicleAssignment{}, fmt.Errorf("%w: service date %q", ports.ErrInvalid, a.ServiceDate)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a.Supersedes = ""
	var last *domain.VehicleAssignment
	for i := range s.assignments[a.TenantID] {
		x := &s.assignments[a.TenantID][i]
		if x.ServiceDate == a.ServiceDate && x.TripID == a.TripID && x.BlockID == a.BlockID {
			last = x
		}
	}
	if last != nil {
		a.Supersedes = last.ID
	}
	a.ID = s.nextID("asg")
	a.CreatedAt = s.stamp(a.TenantID)
	if !a.EffectiveFrom.IsZero() {
		a.EffectiveFrom = a.EffectiveFrom.UTC()
	}
	s.assignments[a.TenantID] = append(s.assignments[a.TenantID], a)
	return a, nil
}

// Assignments реализует ports.AssignmentStore: назначения арендатора по
// отбору q (дата, рейс, выход, ТС), включая заменённые, по возрастанию
// (CreatedAt, ID).
func (s *Store) Assignments(ctx context.Context, tenantID string, q ports.AssignmentQuery) ([]domain.VehicleAssignment, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []domain.VehicleAssignment{}
	for _, a := range s.assignments[tenantID] {
		if (q.ServiceDate != "" && a.ServiceDate != q.ServiceDate) || (q.TripID != "" && a.TripID != q.TripID) ||
			(q.BlockID != "" && a.BlockID != q.BlockID) || (q.VehicleID != "" && a.VehicleID != q.VehicleID) {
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
