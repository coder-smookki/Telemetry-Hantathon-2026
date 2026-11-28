package memstore

import (
	"context"
	"sync"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// Revisions - хранилище неизменяемых ревизий вердиктов в памяти. Цепочка
// ревизий принадлежит паре (арендатор, рейс) и нумеруется с 1 без
// пропусков; сохраняются и возвращаются глубокие копии, поэтому изменение
// полученного значения не затрагивает хранилище. Безопасно для
// конкурентного использования.
type Revisions struct {
	mu     sync.RWMutex
	byTrip map[tripKey][]domain.Verdict
}

// tripKey - ключ цепочки ревизий: арендатор и рейс.
type tripKey struct {
	tenant, trip string
}

// NewRevisions создаёт пустое хранилище ревизий.
func NewRevisions() *Revisions {
	return &Revisions{byTrip: map[tripKey][]domain.Verdict{}}
}

// Commit реализует ports.RevisionStore: сохраняет копию v как ревизию
// expectedLatest+1 с Supersedes = expectedLatest (nil для первой ревизии),
// если последняя ревизия цепочки (v.TenantID, v.TripID) равна
// expectedLatest; иначе возвращает ports.ErrRevisionConflict. Возвращает
// ошибку при отменённом ctx, пустом TenantID или пустом TripID.
func (s *Revisions) Commit(ctx context.Context, v domain.Verdict, expectedLatest int) (domain.Verdict, error) {
	if err := ctx.Err(); err != nil {
		return domain.Verdict{}, err
	}
	if v.TripID == "" || v.TenantID == "" {
		return domain.Verdict{}, ErrEmptyKey
	}
	key := tripKey{v.TenantID, v.TripID}
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.byTrip[key]
	latest := 0
	if n := len(list); n > 0 {
		latest = list[n-1].Revision
	}
	if latest != expectedLatest {
		return domain.Verdict{}, ports.ErrRevisionConflict
	}
	c := CloneVerdict(v)
	c.Revision = latest + 1
	c.Supersedes = nil
	if latest > 0 {
		prev := latest
		c.Supersedes = &prev
	}
	s.byTrip[key] = append(list, c)
	return CloneVerdict(c), nil
}

// Latest реализует ports.RevisionStore: копия последней ревизии рейса
// арендатора.
func (s *Revisions) Latest(ctx context.Context, tenantID, tripID string) (domain.Verdict, bool, error) {
	if err := ctx.Err(); err != nil {
		return domain.Verdict{}, false, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	list := s.byTrip[tripKey{tenantID, tripID}]
	if len(list) == 0 {
		return domain.Verdict{}, false, nil
	}
	return CloneVerdict(list[len(list)-1]), true, nil
}

// History реализует ports.RevisionStore: копии всех ревизий рейса
// арендатора по возрастанию номера.
func (s *Revisions) History(ctx context.Context, tenantID, tripID string) ([]domain.Verdict, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	list := s.byTrip[tripKey{tenantID, tripID}]
	out := make([]domain.Verdict, len(list))
	for i, v := range list {
		out[i] = CloneVerdict(v)
	}
	return out, nil
}
