package memstore

import (
	"context"
	"sort"
	"sync"
	"time"

	"transitlab/internal/domain"
)

type deviceKey struct {
	tenant, device string
}

// Less задаёт канонический полный порядок наблюдений: время измерения, затем
// порядковый номер источника (наблюдение без номера раньше наблюдения с
// номером), затем EventID и SourceID. Порядок не зависит от порядка
// поступления, поэтому пересчёт по одной и той же истории детерминирован.
func Less(a, b domain.Observation) bool {
	if !a.EventTime.Equal(b.EventTime) {
		return a.EventTime.Before(b.EventTime)
	}
	as, bs := a.SourceSeq != nil, b.SourceSeq != nil
	if as != bs {
		return !as
	}
	if as && *a.SourceSeq != *b.SourceSeq {
		return *a.SourceSeq < *b.SourceSeq
	}
	if a.EventID != b.EventID {
		return a.EventID < b.EventID
	}
	return a.SourceID < b.SourceID
}

// Observations - история уникальных наблюдений в памяти, упорядоченная по
// устройству и Less. Повтор ключа (TenantID, SourceID, EventID) игнорируется;
// хранятся и возвращаются глубокие копии. Безопасна для конкурентного
// использования.
type Observations struct {
	mu       sync.RWMutex
	byDevice map[deviceKey][]domain.Observation
	seen     map[eventKey]struct{}
}

// NewObservations создаёт пустую историю.
func NewObservations() *Observations {
	return &Observations{byDevice: map[deviceKey][]domain.Observation{}, seen: map[eventKey]struct{}{}}
}

// Append реализует ports.ObservationStore: вставляет копии новых наблюдений
// в упорядоченную историю устройства. Возвращает ошибку при отменённом ctx
// или пустом EventID; наблюдения до ошибочного остаются сохранёнными.
func (s *Observations) Append(ctx context.Context, obs []domain.Observation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, o := range obs {
		if o.EventID == "" {
			return ErrEmptyKey
		}
		k := eventKey{o.TenantID, o.SourceID, o.EventID}
		if _, ok := s.seen[k]; ok {
			continue
		}
		s.seen[k] = struct{}{}
		dk := deviceKey{o.TenantID, o.DeviceID}
		list := s.byDevice[dk]
		c := CloneObservation(o)
		i := sort.Search(len(list), func(i int) bool { return Less(c, list[i]) })
		list = append(list, domain.Observation{})
		copy(list[i+1:], list[i:])
		list[i] = c
		s.byDevice[dk] = list
	}
	return nil
}

// Range реализует ports.ObservationStore: копии наблюдений устройства с
// EventTime в [from, to] включительно в порядке Less.
func (s *Observations) Range(ctx context.Context, tenantID, deviceID string, from, to time.Time) ([]domain.Observation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	list := s.byDevice[deviceKey{tenantID, deviceID}]
	i := sort.Search(len(list), func(i int) bool { return !list[i].EventTime.Before(from) })
	var out []domain.Observation
	for ; i < len(list) && !list[i].EventTime.After(to); i++ {
		out = append(out, CloneObservation(list[i]))
	}
	return out, nil
}

// Count возвращает число уникальных наблюдений устройства, включая
// наблюдения без подтверждённого времени измерения.
func (s *Observations) Count(tenantID, deviceID string) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.byDevice[deviceKey{tenantID, deviceID}])
}
