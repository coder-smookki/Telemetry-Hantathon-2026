package memstore

import (
	"context"
	"fmt"
	"sync"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// Revisions - хранилище неизменяемых ревизий вердиктов в памяти. Цепочка
// ревизий принадлежит паре (арендатор, рейс) и нумеруется с 1 без
// пропусков; сохраняются и возвращаются глубокие копии, поэтому изменение
// полученного значения не затрагивает хранилище. Ревизии связаны
// хеш-цепочкой (PrevSHA256 и ContentSHA256, бэклог 22). Безопасно для
// конкурентного использования.
type Revisions struct {
	mu     sync.RWMutex
	byTrip map[tripKey][]domain.Verdict
	now    func() time.Time
}

// tripKey - ключ цепочки ревизий: арендатор и рейс.
type tripKey struct {
	tenant, trip string
}

// NewRevisions создаёт пустое хранилище ревизий; момент записи ревизии
// (CommittedAt) берётся по time.Now.
func NewRevisions() *Revisions {
	return NewRevisionsClock(nil)
}

// NewRevisionsClock создаёт пустое хранилище ревизий, которое ставит
// CommittedAt по часам now (nil - time.Now): так тесты получают
// воспроизводимые хеши ревизий.
func NewRevisionsClock(now func() time.Time) *Revisions {
	if now == nil {
		now = time.Now
	}
	return &Revisions{byTrip: map[tripKey][]domain.Verdict{}, now: now}
}

// Commit реализует ports.RevisionStore: сохраняет копию v как ревизию
// expectedLatest+1 с Supersedes = expectedLatest (nil для первой ревизии),
// если последняя ревизия цепочки (v.TenantID, v.TripID) равна
// expectedLatest; иначе возвращает ports.ErrRevisionConflict. Ревизия,
// построенная по более старому набору наблюдений (InputMaxOffset меньше,
// чем у последней), отклоняется с ports.ErrStaleInput, предварительная
// ревизия после окончательной - с ports.ErrLifecycleRegression. Хранилище
// ставит CommittedAt (UTC), PrevSHA256 = ContentSHA256 предыдущей ревизии
// (пусто для первой) и затем ContentSHA256 = domain.RevisionDigest.
// Возвращает ошибку при отменённом ctx, пустом TenantID или пустом TripID.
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
	latest, prevSHA := 0, ""
	if n := len(list); n > 0 {
		last := list[n-1]
		latest, prevSHA = last.Revision, last.ContentSHA256
		if latest == expectedLatest {
			switch {
			case v.InputMaxOffset < last.InputMaxOffset:
				return domain.Verdict{}, fmt.Errorf("%w: input offset %d < %d of revision %d", ports.ErrStaleInput, v.InputMaxOffset, last.InputMaxOffset, latest)
			case last.Status == domain.StatusFinal && v.Status == domain.StatusProvisional:
				return domain.Verdict{}, fmt.Errorf("%w: revision %d is final", ports.ErrLifecycleRegression, latest)
			}
		}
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
	c.CommittedAt = s.now().UTC()
	c.PrevSHA256 = prevSHA
	sum, err := domain.RevisionDigest(c)
	if err != nil {
		return domain.Verdict{}, fmt.Errorf("memstore: revision digest: %w", err)
	}
	c.ContentSHA256 = sum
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

// VerifyChain проверяет хеш-цепочку ревизий revs одного рейса (по
// возрастанию номера): номера идут с 1 без пропусков, PrevSHA256 каждой
// ревизии равен ContentSHA256 предыдущей (пусто у первой), а ContentSHA256
// совпадает с domain.RevisionDigest ревизии. Возвращает номер первой
// ревизии с нарушением и описание; 0 - цепочка цела.
func VerifyChain(revs []domain.Verdict) (int, string) {
	prev := ""
	for i, v := range revs {
		sum, err := domain.RevisionDigest(v)
		switch {
		case v.Revision != i+1:
			return v.Revision, fmt.Sprintf("revision number %d at position %d", v.Revision, i+1)
		case v.PrevSHA256 != prev:
			return v.Revision, "prev_sha256 does not match the previous revision"
		case err != nil:
			return v.Revision, err.Error()
		case sum != v.ContentSHA256:
			return v.Revision, "content_sha256 does not match the revision content"
		}
		prev = v.ContentSHA256
	}
	return 0, ""
}
