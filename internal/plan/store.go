package plan

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// Store - реестр версий плана в памяти (ports.PlanStore, бэклог 4):
// версии только добавляются, читатели получают копии. Безопасен для
// конкурентного использования.
type Store struct {
	mu       sync.Mutex
	now      func() time.Time
	versions map[string][]storedPlan
}

// storedPlan - сохранённая версия плана: версия, дата обслуживания,
// состояние и начало действия для отбора без разбора JSON, сам план в JSON
// и SHA-256 содержимого в том виде, в каком его передали в PublishPlan (до
// значений по умолчанию).
type storedPlan struct {
	version   string
	date      string
	status    domain.PlanStatus
	effective time.Time
	plan      []byte
	digest    [32]byte
}

// NewStore создаёт пустой реестр планов; now - часы реестра (nil - время
// системы в UTC): ими ставится PublishedAt и проверяется, вступила ли
// версия в действие.
func NewStore(now func() time.Time) *Store {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &Store{now: now, versions: map[string][]storedPlan{}}
}

var _ ports.PlanStore = (*Store)(nil)

// PublishPlan реализует ports.PlanStore. Обязательны TenantID, ServiceDate
// (ГГГГ-ММ-ДД) и PlanVersion; версия с ошибками в Issues - ErrInvalid.
// Пустой Status становится PUBLISHED, нулевой PublishedAt - временем
// реестра, нулевой EffectiveFrom - PublishedAt. Повтор той же PlanVersion
// арендатора с тем же содержанием возвращает сохранённую версию, с другим
// содержанием - ErrInvalid.
func (s *Store) PublishPlan(ctx context.Context, p domain.Plan) (domain.Plan, error) {
	if err := ctx.Err(); err != nil {
		return domain.Plan{}, err
	}
	switch {
	case p.TenantID == "" || p.PlanVersion == "":
		return domain.Plan{}, fmt.Errorf("%w: plan tenant and version are required", ports.ErrInvalid)
	case p.Status != "" && p.Status != domain.PlanDraft && p.Status != domain.PlanPublished:
		return domain.Plan{}, fmt.Errorf("%w: plan status %q", ports.ErrInvalid, p.Status)
	case HasErrors(p.Issues):
		return domain.Plan{}, fmt.Errorf("%w: plan %s has validation errors", ports.ErrInvalid, p.PlanVersion)
	}
	if _, err := time.Parse(time.DateOnly, p.ServiceDate); err != nil {
		return domain.Plan{}, fmt.Errorf("%w: service date %q", ports.ErrInvalid, p.ServiceDate)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return domain.Plan{}, fmt.Errorf("%w: %v", ports.ErrInvalid, err)
	}
	digest := sha256.Sum256(raw)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range s.versions[p.TenantID] {
		if v.version != p.PlanVersion {
			continue
		}
		if v.digest != digest {
			return domain.Plan{}, fmt.Errorf("%w: plan version %s is already published with other content", ports.ErrInvalid, p.PlanVersion)
		}
		return decodePlan(v.plan)
	}
	if p.Status == "" {
		p.Status = domain.PlanPublished
	}
	if p.PublishedAt.IsZero() {
		p.PublishedAt = s.now().UTC()
	}
	if p.EffectiveFrom.IsZero() {
		p.EffectiveFrom = p.PublishedAt
	}
	stored, err := json.Marshal(p)
	if err != nil {
		return domain.Plan{}, err
	}
	s.versions[p.TenantID] = append(s.versions[p.TenantID], storedPlan{
		version: p.PlanVersion, date: p.ServiceDate, status: p.Status, effective: p.EffectiveFrom, plan: stored, digest: digest,
	})
	return decodePlan(stored)
}

// PlanFor реализует ports.PlanStore: опубликованная версия арендатора на
// дату serviceDate, которая уже вступила в действие по часам реестра
// (EffectiveFrom не позже текущего момента), с наибольшим EffectiveFrom; из
// версий с одинаковым EffectiveFrom - опубликованная позже. Черновики не
// возвращаются. false - плана на дату нет (ядро ставит PLAN_MISSING).
func (s *Store) PlanFor(ctx context.Context, tenantID, serviceDate string) (domain.Plan, bool, error) {
	if err := ctx.Err(); err != nil {
		return domain.Plan{}, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	var best []byte
	var bestFrom time.Time
	for _, v := range s.versions[tenantID] {
		if v.date != serviceDate || v.status != domain.PlanPublished || v.effective.After(now) {
			continue
		}
		if best == nil || !v.effective.Before(bestFrom) {
			best, bestFrom = v.plan, v.effective
		}
	}
	if best == nil {
		return domain.Plan{}, false, nil
	}
	p, err := decodePlan(best)
	return p, err == nil, err
}

// PlanVersions реализует ports.PlanStore: все версии арендатора на дату
// serviceDate (пусто - все даты) в порядке публикации, включая черновики и
// ещё не вступившие в действие версии.
func (s *Store) PlanVersions(ctx context.Context, tenantID, serviceDate string) ([]ports.PlanVersionInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []ports.PlanVersionInfo{}
	for _, v := range s.versions[tenantID] {
		if serviceDate != "" && v.date != serviceDate {
			continue
		}
		p, err := decodePlan(v.plan)
		if err != nil {
			return nil, err
		}
		warnings := 0
		for _, is := range p.Issues {
			if is.Severity == domain.IssueWarning {
				warnings++
			}
		}
		out = append(out, ports.PlanVersionInfo{
			PlanVersion: p.PlanVersion, ServiceDate: p.ServiceDate, Status: p.Status, EffectiveFrom: p.EffectiveFrom,
			PublishedAt: p.PublishedAt, PublishedBy: p.PublishedBy, Trips: len(p.Trips), Warnings: warnings,
		})
	}
	return out, nil
}

// decodePlan восстанавливает копию сохранённого плана.
func decodePlan(raw []byte) (domain.Plan, error) {
	var p domain.Plan
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&p); err != nil {
		return domain.Plan{}, fmt.Errorf("plan store: %w", err)
	}
	return p, nil
}
