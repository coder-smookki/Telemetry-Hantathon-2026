package ports

import (
	"context"
	"time"

	"transitlab/internal/domain"
)

// Коды оповещений, которых нет среди причин и признаков domain:
// AlertTripNotStarted - рейс не начат через Policy.NoShowAfterS после
// планового начала (нет пригодных точек назначенного ТС; product-07);
// AlertNeedsDecision - при действующем ручном решении нужно повторное
// решение (domain.NeedsDecision). Остальные коды оповещений совпадают с
// причинами domain (NO_ROUTE_MOVEMENT, LATE_DATA_PENDING,
// LATE_DATA_AFTER_HORIZON, ASSIGNMENT_PENDING, ASSIGNMENT_AFTER_TRIP,
// SUBSTITUTION_SUSPECTED, DEVICE_ID_COLLISION, PLAN_MISSING) и состояниями
// часов и признаками источника (CLOCK_SKEW, TZ_SUSPECT, GPS_WEEK_ROLLOVER,
// AXIS_SWAPPED, SPEED_UNITS_SUSPECT).
const (
	AlertTripNotStarted = "TRIP_NOT_STARTED"
	AlertNeedsDecision  = "NEEDS_NEW_DECISION"
)

// Состояния оповещения: новое, подтверждено человеком (взято в работу),
// разрешено (условие исчезло или принято решение). Переходы только вперёд:
// NEW -> ACK -> RESOLVED или NEW -> RESOLVED.
const (
	AlertNew      = "NEW"
	AlertAcked    = "ACK"
	AlertResolved = "RESOLVED"
)

// Адресаты оповещения (Alert.Audience): диспетчер или инженер данных.
const (
	AudienceDispatcher = "dispatcher"
	AudienceEngineer   = "engineer"
)

// Приоритеты оповещения: высокий (звук и уведомление браузера в клиенте)
// и обычный.
const (
	PriorityHigh   = "HIGH"
	PriorityNormal = "NORMAL"
)

// Alert - оповещение или пункт разбора для человека (волна 5, бэклог 23):
// одно на условие, ID - ключ дедупликации (код и объект), поэтому
// повторное срабатывание того же условия обновляет UpdatedAt и Count, а
// не создаёт второе оповещение. Code - код условия, Audience - кто
// разбирает, State и Priority - состояние и приоритет; TripID, DeviceID,
// VehicleID и ServiceDate - объект (пусто - не относится), EventIDs -
// события, к которым относится оповещение (например, новые нарушения вне
// охвата ручного решения); RaisedAt - первое срабатывание, AckedBy и
// AckedAt - кто и когда подтвердил, ResolvedAt - когда разрешено; Count -
// число срабатываний или ожидающих точек; Note - пояснение для человека
// на русском языке.
type Alert struct {
	ID          string    `json:"id"`
	TenantID    string    `json:"tenant_id"`
	Code        string    `json:"code"`
	Audience    string    `json:"audience"`
	State       string    `json:"state"`
	Priority    string    `json:"priority"`
	TripID      string    `json:"trip_id,omitempty"`
	DeviceID    string    `json:"device_id,omitempty"`
	VehicleID   string    `json:"vehicle_id,omitempty"`
	ServiceDate string    `json:"service_date,omitempty"`
	EventIDs    []string  `json:"event_ids,omitempty"`
	RaisedAt    time.Time `json:"raised_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	AckedBy     string    `json:"acked_by,omitempty"`
	AckedAt     time.Time `json:"acked_at,omitzero"`
	ResolvedAt  time.Time `json:"resolved_at,omitzero"`
	Count       int       `json:"count,omitempty"`
	Note        string    `json:"note,omitempty"`
}

// AlertQuery - отбор оповещений: состояние State, адресат Audience, код
// Code, рейс TripID и идентификатор ID (пусто - любые), не больше Limit
// записей (0 - без предела), по убыванию RaisedAt, затем по ID.
type AlertQuery struct {
	State    string
	Audience string
	Code     string
	TripID   string
	ID       string
	Limit    int
}

// AlertSource - оповещения арендатора (волна 5): реализует ядро, API
// отдаёт их в GET /api/v1/alerts и подтверждает через POST
// /api/v1/alerts/{alertId}/ack (диспетчер и инженер). Новое оповещение и
// смена состояния публикуются уведомлением NotifyAlert.
type AlertSource interface {
	// Alerts возвращает оповещения арендатора по отбору q.
	Alerts(ctx context.Context, tenantID string, q AlertQuery) ([]Alert, error)
	// AckAlert переводит оповещение в ACK от имени actor и пишет запись
	// аудита alert.ack; повтор возвращает прежнее состояние (и дописывает
	// запись, если её нет). Диспетчер подтверждает только оповещения
	// диспетчера, инженер - оповещения обоих адресатов (то же правило, что у
	// чтения). Ошибка ErrNotFound - оповещения нет у арендатора или его
	// адресат закрыт роли actor.
	AckAlert(ctx context.Context, tenantID, alertID string, actor Actor) (Alert, error)
}

// ClockOffsetReader - оценки смещения часов устройств (волна 5,
// telemetry-01): оценку считает область качества доказательств
// (internal/telemetry), хранит ядро, API может показать её инженеру.
type ClockOffsetReader interface {
	// ClockOffset возвращает последнюю оценку часов устройства арендатора;
	// false - оценки нет.
	ClockOffset(ctx context.Context, tenantID, deviceID string) (domain.ClockOffsetEstimate, bool, error)
}
