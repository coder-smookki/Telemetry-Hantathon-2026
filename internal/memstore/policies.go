package memstore

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// Policies - реестр неизменяемых версий политики в памяти процесса
// (ports.PolicyRegistry, бэклог 1): процесс без базы данных регистрирует в
// нём свою политику при запуске, чтобы та же пара (PolicyID, Version) с
// другим содержанием была отклонена (ports.ErrPolicyConflict). Записи
// хранятся до остановки процесса. Безопасен для конкурентного
// использования.
type Policies struct {
	mu   sync.RWMutex
	byID map[policyKey]ports.PolicyRecord
	now  func() time.Time
}

// policyKey - ключ записи реестра политик.
type policyKey struct {
	id      string
	version int
}

var _ ports.PolicyRegistry = (*Policies)(nil)

// NewPolicies создаёт пустой реестр политик; момент регистрации берётся по
// часам now (nil - time.Now).
func NewPolicies(now func() time.Time) *Policies {
	if now == nil {
		now = time.Now
	}
	return &Policies{byID: map[policyKey]ports.PolicyRecord{}, now: now}
}

// RegisterPolicy реализует ports.PolicyRegistry: новая пара (PolicyID,
// Version) записывается с хешем domain.Policy.ContentSHA256; повтор с тем
// же хешем возвращает прежнюю запись и false, с другим хешем -
// ports.ErrPolicyConflict. Пустой PolicyID - ErrEmptyKey, политика, которую
// нельзя закодировать, - ports.ErrInvalid.
func (s *Policies) RegisterPolicy(ctx context.Context, p domain.Policy) (ports.PolicyRecord, bool, error) {
	if err := ctx.Err(); err != nil {
		return ports.PolicyRecord{}, false, err
	}
	if p.PolicyID == "" {
		return ports.PolicyRecord{}, false, ErrEmptyKey
	}
	sum, err := p.ContentSHA256()
	if err != nil {
		return ports.PolicyRecord{}, false, fmt.Errorf("%w: policy %s v%d: %v", ports.ErrInvalid, p.PolicyID, p.Version, err)
	}
	k := policyKey{p.PolicyID, p.Version}
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec, ok := s.byID[k]; ok {
		if rec.SHA256 != sum {
			return ports.PolicyRecord{}, false, fmt.Errorf("%w: policy %s v%d is registered with sha256 %s, got %s", ports.ErrPolicyConflict, p.PolicyID, p.Version, rec.SHA256, sum)
		}
		return clonePolicyRecord(rec), false, nil
	}
	rec := ports.PolicyRecord{PolicyID: p.PolicyID, Version: p.Version, SHA256: sum, RegisteredAt: s.now().UTC(), Policy: p}
	rec = clonePolicyRecord(rec)
	s.byID[k] = rec
	return clonePolicyRecord(rec), true, nil
}

// Policy реализует ports.PolicyRegistry: копия записи версии политики;
// false - версии нет.
func (s *Policies) Policy(ctx context.Context, policyID string, version int) (ports.PolicyRecord, bool, error) {
	if err := ctx.Err(); err != nil {
		return ports.PolicyRecord{}, false, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.byID[policyKey{policyID, version}]
	if !ok {
		return ports.PolicyRecord{}, false, nil
	}
	return clonePolicyRecord(rec), true, nil
}

// clonePolicyRecord возвращает копию записи, список видов альтернативных
// доказательств которой не разделяется с исходным значением.
func clonePolicyRecord(r ports.PolicyRecord) ports.PolicyRecord {
	if r.Policy.AltAutoPassKinds != nil {
		r.Policy.AltAutoPassKinds = slices.Clone(r.Policy.AltAutoPassKinds)
	}
	return r
}
