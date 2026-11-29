package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

var (
	_ ports.PolicyRegistry = (*Store)(nil)
	_ ports.PlanStore      = (*Store)(nil)
)

const insertPolicySQL = `
INSERT INTO policy_versions (policy_id, version, sha256, policy)
VALUES ($1, $2, $3, $4::jsonb)
ON CONFLICT (policy_id, version) DO NOTHING
RETURNING registered_at`

const selectPolicySQL = `
SELECT sha256, policy, registered_at FROM policy_versions WHERE policy_id = $1 AND version = $2`

const insertPlanSQL = `
INSERT INTO plan_versions (tenant_id, plan_version, service_date, status, effective_from, published_at, published_by,
    content_sha256, trips, warnings, plan)
VALUES ($1, $2, $3::text::date, $4, $5, $6, $7, $8, $9, $10, $11::jsonb)
ON CONFLICT (tenant_id, plan_version) DO NOTHING`

const selectPlanVersionSQL = `
SELECT content_sha256, plan FROM plan_versions WHERE tenant_id = $1 AND plan_version = $2`

const selectPlanForSQL = `
SELECT plan FROM plan_versions
WHERE tenant_id = $1 AND service_date = $2::text::date AND status = 'PUBLISHED' AND effective_from <= now()
ORDER BY effective_from DESC, id DESC
LIMIT 1`

const selectPlanVersionsSQL = `
SELECT plan_version, to_char(service_date, 'YYYY-MM-DD'), status, effective_from, published_at, published_by, trips, warnings
FROM plan_versions
WHERE tenant_id = $1 AND ($2::text = '' OR service_date = NULLIF($2::text, '')::date)
ORDER BY id`

// RegisterPolicy реализует ports.PolicyRegistry: записывает политику p под
// парой (p.PolicyID, p.Version) с хешем p.ContentSHA256() и возвращает
// запись и true. Если пара уже записана с тем же хешем, возвращает прежнюю
// запись (с политикой и моментом первой регистрации) и false; с другим
// хешем - ошибку, оборачивающую ports.ErrPolicyConflict, с обоими хешами.
// Конкурентные регистрации одной пары дают ровно одну новую запись.
// ports.ErrInvalid (и ErrInvalidInput) - пустой PolicyID, версия меньше 1
// или содержание, которое не кодируется в JSON.
func (s *Store) RegisterPolicy(ctx context.Context, p domain.Policy) (ports.PolicyRecord, bool, error) {
	if p.PolicyID == "" || p.Version < 1 {
		return ports.PolicyRecord{}, false, contractInvalid("policy needs an id and a version of at least 1")
	}
	sum, err := p.ContentSHA256()
	if err != nil {
		return ports.PolicyRecord{}, false, contractInvalid("policy %s v%d: %v", p.PolicyID, p.Version, err)
	}
	payload, err := json.Marshal(p)
	if err != nil {
		return ports.PolicyRecord{}, false, contractInvalid("policy %s v%d: %v", p.PolicyID, p.Version, err)
	}
	var at time.Time
	err = s.pool.QueryRow(ctx, insertPolicySQL, p.PolicyID, p.Version, sum, payload).Scan(&at)
	if err == nil {
		return ports.PolicyRecord{PolicyID: p.PolicyID, Version: p.Version, SHA256: sum, RegisteredAt: at.UTC(), Policy: p}, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return ports.PolicyRecord{}, false, fmt.Errorf("postgres: register policy %s v%d: %w", p.PolicyID, p.Version, err)
	}
	rec, ok, err := s.Policy(ctx, p.PolicyID, p.Version)
	switch {
	case err != nil:
		return ports.PolicyRecord{}, false, err
	case !ok:
		return ports.PolicyRecord{}, false, fmt.Errorf("postgres: register policy %s v%d: record vanished after a conflict", p.PolicyID, p.Version)
	case rec.SHA256 != sum:
		return ports.PolicyRecord{}, false, fmt.Errorf("%w: policy %s v%d is registered with content %s, this process has %s",
			ports.ErrPolicyConflict, p.PolicyID, p.Version, rec.SHA256, sum)
	}
	return rec, false, nil
}

// Policy реализует ports.PolicyRegistry: запись версии version политики
// policyID; false - такой версии нет.
func (s *Store) Policy(ctx context.Context, policyID string, version int) (ports.PolicyRecord, bool, error) {
	var (
		sum     string
		payload []byte
		at      time.Time
	)
	err := s.pool.QueryRow(ctx, selectPolicySQL, policyID, version).Scan(&sum, &payload, &at)
	if errors.Is(err, pgx.ErrNoRows) {
		return ports.PolicyRecord{}, false, nil
	}
	if err != nil {
		return ports.PolicyRecord{}, false, fmt.Errorf("postgres: policy %s v%d: %w", policyID, version, err)
	}
	var p domain.Policy
	if err := json.Unmarshal(payload, &p); err != nil {
		return ports.PolicyRecord{}, false, fmt.Errorf("postgres: decode policy %s v%d: %w", policyID, version, err)
	}
	return ports.PolicyRecord{PolicyID: policyID, Version: version, SHA256: sum, RegisteredAt: at.UTC(), Policy: p}, true, nil
}

// PublishPlan реализует ports.PlanStore по тем же правилам, что реестр
// памяти (plan.Store): обязательны TenantID, PlanVersion и ServiceDate
// (YYYY-MM-DD); версия с ошибками проверки (Issues с IssueError),
// неизвестный статус - ports.ErrInvalid (и ErrInvalidInput). Пустой Status
// записывается как PlanPublished, нулевой PublishedAt - как время базы,
// нулевой EffectiveFrom - как PublishedAt. Повтор PlanVersion арендатора с
// тем же содержанием (SHA-256 JSON версии в том виде, в каком её передали,
// до значений по умолчанию) возвращает сохранённую версию без новой
// записи, поэтому повторная публикация того же файла при перезапуске
// безопасна; с другим содержанием - ports.ErrInvalid.
func (s *Store) PublishPlan(ctx context.Context, p domain.Plan) (domain.Plan, error) {
	switch {
	case p.TenantID == "" || p.PlanVersion == "":
		return domain.Plan{}, contractInvalid("plan tenant and version are required")
	case p.Status != "" && p.Status != domain.PlanDraft && p.Status != domain.PlanPublished:
		return domain.Plan{}, contractInvalid("plan %s: unknown status %q", p.PlanVersion, p.Status)
	}
	warnings := 0
	for _, is := range p.Issues {
		switch is.Severity {
		case domain.IssueError:
			return domain.Plan{}, contractInvalid("plan %s has a blocking issue %s: %s", p.PlanVersion, is.Code, is.Message)
		case domain.IssueWarning:
			warnings++
		}
	}
	if _, err := time.Parse(time.DateOnly, p.ServiceDate); err != nil {
		return domain.Plan{}, contractInvalid("plan %s: service date %q is not YYYY-MM-DD", p.PlanVersion, p.ServiceDate)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return domain.Plan{}, contractInvalid("plan %s: %v", p.PlanVersion, err)
	}
	digest := sha256.Sum256(raw)
	sum := hex.EncodeToString(digest[:])
	stored := p
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		if stored.Status == "" {
			stored.Status = domain.PlanPublished
		}
		if stored.PublishedAt.IsZero() {
			var now time.Time
			if err := tx.QueryRow(ctx, "SELECT now()").Scan(&now); err != nil {
				return fmt.Errorf("read database time: %w", err)
			}
			stored.PublishedAt = now.UTC()
		}
		if stored.EffectiveFrom.IsZero() {
			stored.EffectiveFrom = stored.PublishedAt
		}
		payload, err := json.Marshal(stored)
		if err != nil {
			return contractInvalid("plan %s: %v", stored.PlanVersion, err)
		}
		tag, err := tx.Exec(ctx, insertPlanSQL, stored.TenantID, stored.PlanVersion, stored.ServiceDate, string(stored.Status),
			stored.EffectiveFrom.UTC(), stored.PublishedAt.UTC(), stored.PublishedBy, sum, len(stored.Trips), warnings, payload)
		if err != nil {
			return fmt.Errorf("insert plan version: %w", err)
		}
		if tag.RowsAffected() == 1 {
			return nil
		}
		var (
			existingSum string
			existing    []byte
		)
		if err := tx.QueryRow(ctx, selectPlanVersionSQL, stored.TenantID, stored.PlanVersion).Scan(&existingSum, &existing); err != nil {
			return fmt.Errorf("read existing version: %w", err)
		}
		if existingSum != sum {
			return contractInvalid("plan %s/%s is already published with other content", stored.TenantID, stored.PlanVersion)
		}
		stored = domain.Plan{}
		if err := json.Unmarshal(existing, &stored); err != nil {
			return fmt.Errorf("decode existing version: %w", err)
		}
		return nil
	})
	if err != nil {
		return domain.Plan{}, fmt.Errorf("postgres: publish plan %s/%s: %w", p.TenantID, p.PlanVersion, err)
	}
	return stored, nil
}

// PlanFor реализует ports.PlanStore: опубликованная версия плана
// арендатора tenantID на дату serviceDate, уже вступившая в действие по
// часам базы (EffectiveFrom не позже текущего момента), с наибольшим
// EffectiveFrom, при равенстве - опубликованная позже. Черновики не
// возвращаются; false - плана на дату нет (ядро ставит PLAN_MISSING).
func (s *Store) PlanFor(ctx context.Context, tenantID, serviceDate string) (domain.Plan, bool, error) {
	if _, err := time.Parse(time.DateOnly, serviceDate); err != nil {
		return domain.Plan{}, false, contractInvalid("service date %q is not YYYY-MM-DD", serviceDate)
	}
	var payload []byte
	err := s.pool.QueryRow(ctx, selectPlanForSQL, tenantID, serviceDate).Scan(&payload)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Plan{}, false, nil
	}
	if err != nil {
		return domain.Plan{}, false, fmt.Errorf("postgres: plan for %s/%s: %w", tenantID, serviceDate, err)
	}
	var p domain.Plan
	if err := json.Unmarshal(payload, &p); err != nil {
		return domain.Plan{}, false, fmt.Errorf("postgres: decode plan for %s/%s: %w", tenantID, serviceDate, err)
	}
	return p, true, nil
}

// PlanVersions реализует ports.PlanStore: все версии плана арендатора
// tenantID на дату serviceDate (пусто - все даты) в порядке публикации,
// включая черновики и ещё не вступившие в действие версии.
// ports.ErrInvalid - непустая дата не в формате YYYY-MM-DD.
func (s *Store) PlanVersions(ctx context.Context, tenantID, serviceDate string) ([]ports.PlanVersionInfo, error) {
	if serviceDate != "" {
		if _, err := time.Parse(time.DateOnly, serviceDate); err != nil {
			return nil, contractInvalid("service date %q is not YYYY-MM-DD", serviceDate)
		}
	}
	rows, err := s.pool.Query(ctx, selectPlanVersionsSQL, tenantID, serviceDate)
	if err != nil {
		return nil, fmt.Errorf("postgres: plan versions %s/%s: %w", tenantID, serviceDate, err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ports.PlanVersionInfo, error) {
		var (
			info                 ports.PlanVersionInfo
			status               string
			effective, published time.Time
		)
		err := row.Scan(&info.PlanVersion, &info.ServiceDate, &status, &effective, &published, &info.PublishedBy, &info.Trips, &info.Warnings)
		info.Status, info.EffectiveFrom, info.PublishedAt = domain.PlanStatus(status), effective.UTC(), published.UTC()
		return info, err
	})
	if err != nil {
		return nil, fmt.Errorf("postgres: plan versions %s/%s: %w", tenantID, serviceDate, err)
	}
	return out, nil
}

// contractInvalid возвращает ошибку нарушения контракта портов: она
// оборачивает и ports.ErrInvalid (API и ядро переводят её в 400), и
// ErrInvalidInput хранилища.
func contractInvalid(format string, args ...any) error {
	return fmt.Errorf("%w: %w: %s", ports.ErrInvalid, ErrInvalidInput, fmt.Sprintf(format, args...))
}
