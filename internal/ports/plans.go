package ports

import (
	"context"
	"time"

	"transitlab/internal/domain"
)

// PlanVersionInfo - сведения о версии плана в реестре без вариантов и
// рейсов: версия, дата обслуживания, состояние, начало действия, кто и
// когда опубликовал, число рейсов и предупреждений проверки.
type PlanVersionInfo struct {
	PlanVersion   string            `json:"plan_version"`
	ServiceDate   string            `json:"service_date,omitempty"`
	Status        domain.PlanStatus `json:"status"`
	EffectiveFrom time.Time         `json:"effective_from,omitzero"`
	PublishedAt   time.Time         `json:"published_at,omitzero"`
	PublishedBy   string            `json:"published_by,omitempty"`
	Trips         int               `json:"trips"`
	Warnings      int               `json:"warnings"`
}

// PlanStore - реестр версий плана по дате обслуживания (волна 5, бэклог
// 4): версии только добавляются. Реализации: память (область плана) и
// PostgreSQL (область эксплуатации). Ядро держит планы всех дат горизонта
// исправлений и назначает точку рейсам плана её даты; без опубликованного
// плана на дату точки идут в разбор с кодом PLAN_MISSING, окончательный
// вердикт не создаётся.
type PlanStore interface {
	// PublishPlan сохраняет версию плана арендатора p.TenantID на дату
	// p.ServiceDate. Версия с ошибками проверки (Issues с IssueError) или
	// повтор PlanVersion с другим содержанием - ErrInvalid.
	PublishPlan(ctx context.Context, p domain.Plan) (domain.Plan, error)
	// PlanFor возвращает опубликованную версию плана арендатора, которая
	// действует на дату serviceDate: последняя по EffectiveFrom среди
	// версий, EffectiveFrom которых не позже часов хранилища (версия,
	// вступающая в силу позже, ещё не действует); false - плана на дату
	// нет (PLAN_MISSING).
	PlanFor(ctx context.Context, tenantID, serviceDate string) (domain.Plan, bool, error)
	// PlanVersions возвращает все версии плана арендатора на дату по
	// возрастанию публикации (пустая дата - все даты).
	PlanVersions(ctx context.Context, tenantID, serviceDate string) ([]PlanVersionInfo, error)
}
