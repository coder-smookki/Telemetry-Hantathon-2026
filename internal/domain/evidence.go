package domain

import "time"

// StopBeaconVisit - посещение остановки, доказанное Bluetooth-маяком:
// бортовое устройство DeviceID установило связь с маяком BeaconID в момент
// EventTime (UTC). StopID - остановка, за которой закреплён маяк (по
// StopOccurrence.BeaconID плана; пусто - не определена при приёме).
// ReceivedAt - время приёма сообщения сервером. IngestOffset - номер
// сохранения посещения в хранилище маяков, растущий в порядке записи (0 -
// не сохранено; заполняет хранилище): по нему пересчёт отличает посещения,
// уже учтённые ревизией (Verdict.BeaconMaxOffset), от сохранённых позже, так
// же точно, как наблюдения по Observation.IngestOffset (решение заказчика
// 2). Посещение по маяку доказывает факт и время посещения остановки, но
// ничего не говорит о сходах между остановками.
type StopBeaconVisit struct {
	TenantID     string    `json:"tenant_id"`
	SourceID     string    `json:"source_id"`
	DeviceID     string    `json:"device_id"`
	BeaconID     string    `json:"beacon_id"`
	StopID       string    `json:"stop_id,omitempty"`
	EventTime    time.Time `json:"event_time"`
	ReceivedAt   time.Time `json:"received_at"`
	IngestOffset int64     `json:"ingest_offset,omitempty"`
}

// InterferenceZone - зона помех ГЛОНАСС/GPS: круг радиусом RadiusM метров
// вокруг Center, действующий в интервале [From, To] (нулевая граница -
// интервал не ограничен с этой стороны). Спутниковые точки внутри
// действующей зоны не используются как доказательство положения: участок
// без других доказательств оценивается как разрыв наблюдений, и если он
// делает критерий C неизвестным, причина - код зоны, а не незачёт. Kind -
// вид зоны (ZoneKindInterference или ZoneKindGroupSpoof; пусто - помехи),
// он задаёт код причины GNSS_INTERFERENCE или GNSS_GROUP_SPOOF. Reason -
// текст диспетчера о причине зоны. CreatedBy - автор (для предложенной
// зоны - "auto"), CreatedAt - время создания.
type InterferenceZone struct {
	ID        string    `json:"id"`
	TenantID  string    `json:"tenant_id"`
	Kind      string    `json:"kind"`
	Center    LatLon    `json:"center"`
	RadiusM   float64   `json:"radius_m"`
	From      time.Time `json:"from"`
	To        time.Time `json:"to"`
	Reason    string    `json:"reason"`
	CreatedBy string    `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
}

// Виды зон помех (InterferenceZone.Kind): помехи ГЛОНАСС/GPS, отмеченные
// диспетчером, и подтверждённая диспетчером групповая подмена (несколько ТС
// одновременно в одной точке вдали от своих трасс).
const (
	ZoneKindInterference = "interference"
	ZoneKindGroupSpoof   = "group_spoof"
)

// ReasonCode возвращает код причины критерия C для участка в зоне:
// ReasonGNSSGroupSpoof для зоны групповой подмены, ReasonGNSSInterference
// для остальных.
func (z InterferenceZone) ReasonCode() string {
	if z.Kind == ZoneKindGroupSpoof {
		return ReasonGNSSGroupSpoof
	}
	return ReasonGNSSInterference
}

// ValidZoneKind сообщает, допустим ли вид зоны k (пусто - помехи).
func ValidZoneKind(k string) bool {
	return k == "" || k == ZoneKindInterference || k == ZoneKindGroupSpoof
}

// ActiveAt сообщает, действует ли зона в момент t (границы включительно).
func (z InterferenceZone) ActiveAt(t time.Time) bool {
	if !z.From.IsZero() && t.Before(z.From) {
		return false
	}
	return z.To.IsZero() || !t.After(z.To)
}

// ZoneCreatedByAuto - автор зоны, предложенной автоматическим обнаружением.
const ZoneCreatedByAuto = "auto"

// ManualDecision - ручное решение диспетчера по рейсу («ручной зачёт»):
// итог Result (только PASS или FAIL), обязательная причина Reason, автор
// DecidedBy и момент DecidedAt. Решение создаёт новую ревизию и действует
// поверх последующих автоматических пересчётов, пока его не отменят.
//
// Поля волны 5 (решение заказчика 3, бэклог 2): Kind - вид решения (пусто -
// по Result: PASS - DecisionCredit, FAIL - DecisionFail); Scope - охват:
// нарушения ревизии BaseRevision, которые рассмотрел диспетчер (пусто при
// записи - все нарушения этой ревизии); BaseRevision - ревизия, по которой
// принято решение (expected_revision запроса; если её нет, ядро ставит
// последнюю ревизию на момент решения и возвращает ErrRevisionChanged,
// когда последняя ревизия уже другая); BaseAutoResult - автоматический итог
// этой ревизии; IdempotencyKey - значение заголовка Idempotency-Key
// запроса: повтор с тем же ключом и тем же содержанием возвращает прежнюю
// ревизию, с другим содержанием - ErrIdempotencyConflict. Решение никогда
// не снимается автоматикой: новые нарушения вне Scope или другой
// автоматический итог в окне автоматического пересчёта поднимают
// Verdict.NeedsDecision.
type ManualDecision struct {
	TripID    string    `json:"trip_id"`
	TenantID  string    `json:"tenant_id"`
	Result    Tri       `json:"result"`
	Reason    string    `json:"reason"`
	DecidedBy string    `json:"decided_by"`
	DecidedAt time.Time `json:"decided_at"`

	Kind           DecisionKind `json:"kind,omitempty"`
	Scope          EventScope   `json:"scope,omitempty"`
	BaseRevision   int          `json:"base_revision,omitempty"`
	BaseAutoResult Tri          `json:"base_auto_result,omitempty"`
	IdempotencyKey string       `json:"idempotency_key,omitempty"`
}
