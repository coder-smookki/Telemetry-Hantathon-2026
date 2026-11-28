package memstore

import (
	"context"
	"sync"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// Revisions - хранилище неизменяемых ревизий вердиктов в памяти. Ревизии
// рейса нумеруются с 1 без пропусков; сохраняются и возвращаются глубокие
// копии, поэтому изменение полученного значения не затрагивает хранилище.
// Безопасно для конкурентного использования.
type Revisions struct {
	mu     sync.RWMutex
	byTrip map[string][]domain.Verdict
}

// NewRevisions создаёт пустое хранилище ревизий.
func NewRevisions() *Revisions {
	return &Revisions{byTrip: map[string][]domain.Verdict{}}
}

// Commit реализует ports.RevisionStore: сохраняет копию v как ревизию
// expectedLatest+1 с Supersedes = expectedLatest (nil для первой ревизии),
// если последняя ревизия рейса равна expectedLatest; иначе возвращает
// ports.ErrRevisionConflict. Возвращает ошибку при отменённом ctx или пустом
// TripID.
func (s *Revisions) Commit(ctx context.Context, v domain.Verdict, expectedLatest int) (domain.Verdict, error) {
	if err := ctx.Err(); err != nil {
		return domain.Verdict{}, err
	}
	if v.TripID == "" {
		return domain.Verdict{}, ErrEmptyKey
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.byTrip[v.TripID]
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
	s.byTrip[v.TripID] = append(list, c)
	return CloneVerdict(c), nil
}

// Latest реализует ports.RevisionStore: копия последней ревизии рейса.
func (s *Revisions) Latest(ctx context.Context, tripID string) (domain.Verdict, bool, error) {
	if err := ctx.Err(); err != nil {
		return domain.Verdict{}, false, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	list := s.byTrip[tripID]
	if len(list) == 0 {
		return domain.Verdict{}, false, nil
	}
	return CloneVerdict(list[len(list)-1]), true, nil
}

// History реализует ports.RevisionStore: копии всех ревизий рейса по
// возрастанию номера.
func (s *Revisions) History(ctx context.Context, tripID string) ([]domain.Verdict, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	list := s.byTrip[tripID]
	out := make([]domain.Verdict, len(list))
	for i, v := range list {
		out[i] = CloneVerdict(v)
	}
	return out, nil
}
