package ports

import (
	"context"
	"time"

	"transitlab/internal/domain"
)

// AssignmentQuery - отбор назначений ТС и привязок устройств: дата
// обслуживания ServiceDate (YYYY-MM-DD; пусто - любая), рейс TripID, выход
// BlockID, ТС VehicleID и устройство DeviceID (пусто - любые), момент At
// для привязок (нулевой - все привязки, иначе действующие в момент At).
type AssignmentQuery struct {
	ServiceDate string
	TripID      string
	BlockID     string
	VehicleID   string
	DeviceID    string
	At          time.Time
}

// AssignmentStore - хранилище наряда и привязок устройств (волна 5,
// бэклог 3): записи только добавляются. Реализации: память (область плана
// и назначения, internal/assign) и PostgreSQL (область эксплуатации).
type AssignmentStore interface {
	// AddBinding сохраняет привязку устройства к ТС и возвращает её с
	// назначенными ID и CreatedAt; ErrInvalid - пустые устройство или ТС,
	// неизвестная роль, ValidTo не позже ValidFrom.
	AddBinding(ctx context.Context, b domain.DeviceBinding) (domain.DeviceBinding, error)
	// Bindings возвращает привязки арендатора по отбору q по возрастанию
	// (ValidFrom, ID).
	Bindings(ctx context.Context, tenantID string, q AssignmentQuery) ([]domain.DeviceBinding, error)
	// AddAssignment сохраняет назначение ТС и возвращает его с назначенными
	// ID, CreatedAt и Supersedes (предыдущее назначение того же рейса или
	// выхода на ту же дату); ErrInvalid - не задано ровно одно из TripID и
	// BlockID, пустые ТС, дата или причина.
	AddAssignment(ctx context.Context, a domain.VehicleAssignment) (domain.VehicleAssignment, error)
	// Assignments возвращает назначения арендатора по отбору q по
	// возрастанию (CreatedAt, ID), включая заменённые.
	Assignments(ctx context.Context, tenantID string, q AssignmentQuery) ([]domain.VehicleAssignment, error)
}

// AssignmentList - назначения ТС на дату обслуживания и действующие в эту
// дату привязки устройств (ответ GET /api/v1/assignments).
type AssignmentList struct {
	ServiceDate string                     `json:"service_date"`
	Items       []domain.VehicleAssignment `json:"items"`
	Bindings    []domain.DeviceBinding     `json:"bindings"`
}

// AssignmentChange - итог записи назначения ТС: сохранённое назначение,
// рейсы, пересчитанные автоматически (подмена до окончания рейса), и рейсы,
// получившие PendingData с причиной ASSIGNMENT_AFTER_TRIP (подмена после
// окончания: пересчёт запускает человек).
type AssignmentChange struct {
	Assignment domain.VehicleAssignment `json:"assignment"`
	Revised    []string                 `json:"revised"`
	Pending    []string                 `json:"pending"`
}

// BindingChange - итог записи привязки устройства: сохранённая привязка и
// рейсы с новой ревизией (привязка меняет назначение точек на интервале).
type BindingChange struct {
	Binding domain.DeviceBinding `json:"binding"`
	Revised []string             `json:"revised"`
}

// Assigner - назначение ТС для API (волна 5, решение заказчика 4):
// реализует ядро поверх AssignmentStore и правил internal/assign. Все
// записи пишутся в журнал аудита (assignment.set, binding.set).
type Assigner interface {
	// Assignments возвращает назначения и привязки арендатора на дату
	// serviceDate (пусто - текущая дата обслуживания плана); ErrInvalid -
	// неверная дата.
	Assignments(ctx context.Context, tenantID, serviceDate string) (AssignmentList, error)
	// Assign записывает назначение ТС рейсу или выходу от имени actor
	// (диспетчер или инженер; автор и время ставит ядро) и пересчитывает
	// или помечает затронутые рейсы. Ошибки: ErrInvalid, ErrNotFound (нет
	// рейса или выхода на дату), ErrReasonRequired.
	Assign(ctx context.Context, a domain.VehicleAssignment, actor Actor) (AssignmentChange, error)
	// Bind записывает привязку устройства к ТС от имени actor (инженер).
	// Ошибки: ErrInvalid, ErrReasonRequired.
	Bind(ctx context.Context, b domain.DeviceBinding, actor Actor) (BindingChange, error)
	// AssignmentSuggestions возвращает предложения ТС по совпадению трека
	// на дату serviceDate (пункты разбора; на вердикты не влияют).
	AssignmentSuggestions(ctx context.Context, tenantID, serviceDate string) ([]domain.AssignmentSuggestion, error)
}
