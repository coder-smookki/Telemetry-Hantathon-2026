package domain

import "time"

// DeviceRole - роль бортового устройства на ТС.
type DeviceRole string

// Роли устройства: основное и запасное (telemetry-18). Точки запасного
// устройства закрывают только разрывы основного дольше ObservationGapS;
// одновременные точки обоих, расходящиеся больше 50 м дольше 60 с, не
// используются на этом отрезке.
const (
	DevicePrimary   DeviceRole = "primary"
	DeviceSecondary DeviceRole = "secondary"
)

// DeviceBinding - привязка бортового устройства к ТС с периодом действия
// [ValidFrom, ValidTo) (нулевой ValidTo - без конца; telemetry-17):
// наблюдение назначается ТС по привязке на момент своего EventTime. Запись
// только добавляется: перенос трекера - новая привязка, закрывающая
// прежнюю. Reason, CreatedBy и CreatedAt - причина, автор (имя ключа) и
// время записи.
type DeviceBinding struct {
	ID        string     `json:"id"`
	TenantID  string     `json:"tenant_id"`
	DeviceID  string     `json:"device_id"`
	VehicleID string     `json:"vehicle_id"`
	Role      DeviceRole `json:"role"`
	ValidFrom time.Time  `json:"valid_from"`
	ValidTo   time.Time  `json:"valid_to,omitzero"`
	Reason    string     `json:"reason,omitempty"`
	CreatedBy string     `json:"created_by"`
	CreatedAt time.Time  `json:"created_at"`
}

// ActiveAt сообщает, действует ли привязка в момент t: ValidFrom не позже
// t и t раньше ValidTo (нулевой ValidTo не ограничивает).
func (b DeviceBinding) ActiveAt(t time.Time) bool {
	if t.Before(b.ValidFrom) {
		return false
	}
	return b.ValidTo.IsZero() || t.Before(b.ValidTo)
}

// AssignmentSource - происхождение назначения ТС.
type AssignmentSource string

// Происхождение назначения: суточный наряд (загружен из системы
// перевозчика), решение диспетчера, решение инженера и принятое
// диспетчером предложение по совпадению трека.
const (
	AssignmentOrder      AssignmentSource = "ORDER"
	AssignmentDispatcher AssignmentSource = "DISPATCHER"
	AssignmentEngineer   AssignmentSource = "ENGINEER"
	AssignmentSuggested  AssignmentSource = "SUGGESTION"
)

// VehicleAssignment - назначение ТС рейсу (TripID) или выходу (BlockID, все
// рейсы выхода) на дату обслуживания ServiceDate (решение заказчика 4,
// бэклог 3). Ровно одно из TripID и BlockID задано. EffectiveFrom - с
// какого момента ТС выполняет рейсы (подмена во время выхода; нулевой -
// с начала суток). Записи только добавляются: последнее по CreatedAt
// назначение того же рейса или выхода заменяет прежнее (Supersedes -
// идентификатор заменённого). Подмена, записанная до окончания рейса
// (рейс не FINISHED на момент CreatedAt), пересчитывает рейс
// автоматически; записанная после - ставит рейсу PendingData с причиной
// ASSIGNMENT_AFTER_TRIP, и пересчёт запускает человек, иначе рейс не
// засчитывается.
type VehicleAssignment struct {
	ID            string           `json:"id"`
	TenantID      string           `json:"tenant_id"`
	ServiceDate   string           `json:"service_date"`
	TripID        string           `json:"trip_id,omitempty"`
	BlockID       string           `json:"block_id,omitempty"`
	VehicleID     string           `json:"vehicle_id"`
	EffectiveFrom time.Time        `json:"effective_from,omitzero"`
	Source        AssignmentSource `json:"source"`
	Reason        string           `json:"reason"`
	CreatedBy     string           `json:"created_by"`
	CreatedAt     time.Time        `json:"created_at"`
	Supersedes    string           `json:"supersedes,omitempty"`
}

// AssignmentSuggestion - предложение ТС для рейса по совпадению трека
// (пункт разбора диспетчеру, решение заказчика 4): никогда не назначает ТС
// само, пока не включён Policy.AssignAutoAccept. Code - повод:
// ASSIGNMENT_PENDING (у рейса нет ТС по наряду), SUBSTITUTION_SUSPECTED
// (рейс, похоже, выполнило другое ТС, чем назначено; CurrentVehicleID -
// назначенное) или DEVICE_ID_COLLISION (под кодом устройства два трека).
// Score - совпадение трека устройства DeviceID с рейсом в [0, 1] (доля
// вхождений остановок рейса, посещённых по порядку в окне допуска, при доле
// пригодных точек в коридоре трассы не ниже 75 % между первым и последним
// посещением, assign.FitMinCorridorShare; подмена ТС требует 90 %),
// Margin - разница с лучшим другим кандидатом (1, если
// кандидат один). Предложение показывается, если Score и Margin не ниже
// AssignSuggestMinScore и AssignSuggestMinMargin.
type AssignmentSuggestion struct {
	ID               string    `json:"id"`
	TenantID         string    `json:"tenant_id"`
	ServiceDate      string    `json:"service_date"`
	TripID           string    `json:"trip_id"`
	BlockID          string    `json:"block_id,omitempty"`
	VehicleID        string    `json:"vehicle_id"`
	DeviceID         string    `json:"device_id"`
	Code             string    `json:"code"`
	Score            float64   `json:"score"`
	Margin           float64   `json:"margin"`
	CurrentVehicleID string    `json:"current_vehicle_id,omitempty"`
	Note             string    `json:"note,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
}
