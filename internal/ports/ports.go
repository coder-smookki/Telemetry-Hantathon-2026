// Package ports задаёт контракты между бизнес-ядром Transit Lab,
// хранилищами и внешними адаптерами (API, симулятор, импорт). Реализации
// находятся в пакетах ядра (память) и хранилища (PostgreSQL); API зависит
// только от этих интерфейсов.
package ports

import (
	"context"
	"errors"
	"time"

	"transitlab/internal/domain"
)

// ErrRevisionConflict возвращается RevisionStore.Commit, если последняя
// ревизия рейса отличается от ожидаемой (compare-and-swap не прошёл).
var ErrRevisionConflict = errors.New("ports: revision conflict")

// ErrNotSupported оборачивает ошибку операции Engine, которую реализация не
// выполняет в своём режиме работы (например, Advance в режиме брокера, где
// рейсы завершает рабочий процесс приёма). Это ожидаемый отказ, а не сбой.
var ErrNotSupported = errors.New("ports: operation not supported in this mode")

// LedgerOutcome - результат записи в журнал дедупликации.
type LedgerOutcome string

// Результаты записи в журнал дедупликации.
const (
	LedgerNew       LedgerOutcome = "NEW"
	LedgerDuplicate LedgerOutcome = "DUPLICATE"
	LedgerConflict  LedgerOutcome = "CONFLICT"
)

// LedgerEntry - запись журнала дедупликации по ключу (TenantID, SourceID,
// EventID). FirstReceivedAt - время первого приёма; повторная доставка его не
// меняет. IngestOffset - позиция первого приёма в потоке.
type LedgerEntry struct {
	TenantID        string    `json:"tenant_id"`
	SourceID        string    `json:"source_id"`
	EventID         string    `json:"event_id"`
	PayloadSHA256   string    `json:"payload_sha256"`
	FirstReceivedAt time.Time `json:"first_received_at"`
	IngestOffset    int64     `json:"ingest_offset"`
}

// Ledger - долговременный журнал дедупликации и неизменяемое хранилище
// сырых сообщений, независимое от окна дедупликации брокера.
type Ledger interface {
	// Record атомарно сохраняет сырое сообщение raw и запись журнала для
	// наблюдения obs. Повтор того же ключа с тем же payloadSHA256 возвращает
	// LedgerDuplicate и исходную запись. Тот же ключ с другим payload
	// сохраняется в карантин и возвращает LedgerConflict; исходная запись не
	// заменяется. Ошибка означает, что сообщение не принято и не должно
	// подтверждаться источнику.
	Record(ctx context.Context, obs domain.Observation, payloadSHA256 string, raw []byte) (LedgerOutcome, LedgerEntry, error)
}

// ObservationStore - история принятых уникальных наблюдений по времени измерения.
type ObservationStore interface {
	// Append сохраняет наблюдения; повтор EventID в рамках источника игнорируется.
	Append(ctx context.Context, obs []domain.Observation) error
	// Range возвращает наблюдения устройства с EventTime в [from, to],
	// упорядоченные по EventTime. Порядок наблюдений с равным EventTime
	// контрактом не задан (хранилища по-разному ставят отсутствующий
	// SourceSeq): ядро само упорядочивает их полным порядком memstore.Less.
	Range(ctx context.Context, tenantID, deviceID string, from, to time.Time) ([]domain.Observation, error)
}

// RevisionStore - хранилище неизменяемых ревизий вердиктов. Цепочка
// ревизий принадлежит паре (арендатор, рейс): рейсы разных арендаторов с
// одним идентификатором в одном хранилище не мешают друг другу.
type RevisionStore interface {
	// Commit сохраняет v как ревизию expectedLatest+1 цепочки (v.TenantID,
	// v.TripID), если последняя сохранённая ревизия этой цепочки равна
	// expectedLatest (0 - ревизий нет), и возвращает сохранённую ревизию с
	// заполненными Revision и Supersedes. Иначе возвращает
	// ErrRevisionConflict. Пустые TenantID или TripID - ошибка. Прошлые
	// ревизии не изменяются.
	Commit(ctx context.Context, v domain.Verdict, expectedLatest int) (domain.Verdict, error)
	// Latest возвращает последнюю ревизию рейса арендатора; второе значение
	// false, если ревизий нет.
	Latest(ctx context.Context, tenantID, tripID string) (domain.Verdict, bool, error)
	// History возвращает все ревизии рейса арендатора по возрастанию номера.
	History(ctx context.Context, tenantID, tripID string) ([]domain.Verdict, error)
}

// RawMessage - входящее сообщение источника до нормализации. Format:
// "point-json" (объект формата точки vehicle_id, timestamp, latitude,
// longitude, speed_kmh, course и необязательные event_id, source_seq) или
// "ctrl-csv-row" (строка CSV профиля CTRL-RZV с заголовком источника).
type RawMessage struct {
	TenantID string `json:"tenant_id"`
	SourceID string `json:"source_id"`
	Format   string `json:"format"`
	Payload  []byte `json:"payload"`
}

// IngestResult - итог приёма пачки сообщений. LiveAdvanced - устройства, у
// которых продвинулась live-позиция; Revised - рейсы, получившие новую
// ревизию вердикта.
type IngestResult struct {
	Accepted     int      `json:"accepted"`
	Duplicates   int      `json:"duplicates"`
	Conflicts    int      `json:"conflicts"`
	Rejected     int      `json:"rejected"`
	LiveAdvanced []string `json:"live_advanced"`
	Revised      []string `json:"revised"`
}

// LivePosition - актуальное положение ТС в live-проекции. Version - версия
// записи устройства: растёт на 1 при каждом продвижении позиции (только
// более новым валидным временем измерения) и при каждой смене признака
// Stale. Stale - данных нет дольше StaleAfterS по времени приёма; переход в
// Stale публикуется при Engine.Advance, возврат - при следующем приёме.
type LivePosition struct {
	TenantID   string        `json:"tenant_id"`
	DeviceID   string        `json:"device_id"`
	EventID    string        `json:"event_id"`
	EventTime  time.Time     `json:"event_time"`
	ReceivedAt time.Time     `json:"received_at"`
	Pos        domain.LatLon `json:"pos"`
	SpeedMps   *float64      `json:"speed_mps,omitempty"`
	BearingDeg *float64      `json:"bearing_deg,omitempty"`
	Version    int64         `json:"version"`
	Stale      bool          `json:"stale"`
}

// TripSummary - сводка рейса для списков и мониторинга. TenantID - арендатор
// рейса: API отдаёт сводку только ключам этого арендатора.
type TripSummary struct {
	TripID       string               `json:"trip_id"`
	TenantID     string               `json:"tenant_id"`
	PatternID    string               `json:"pattern_id"`
	VehicleID    string               `json:"vehicle_id"`
	PlannedStart time.Time            `json:"planned_start"`
	PlannedEnd   time.Time            `json:"planned_end"`
	Lifecycle    domain.Lifecycle     `json:"lifecycle"`
	Status       domain.VerdictStatus `json:"status"`
	Result       domain.Tri           `json:"result"`
	Revision     int                  `json:"revision"`
	ReasonCodes  []string             `json:"reason_codes"`
}

// Notification - событие для подписчиков (WebSocket): Kind = "position.delta"
// (Version - версия live-записи устройства, Payload - LivePosition) или
// "trip.revised" (Version - номер новой ревизии рейса, Payload -
// domain.Verdict). TenantID - арендатор, которому принадлежит событие (API
// рассылает его только подписчикам этого арендатора). Seq - номер
// уведомления в пределах ядра: растёт на 1 с каждым опубликованным
// уведомлением, все подписчики получают одно и то же значение; пропуск
// номера означает, что подписчик потерял уведомления и должен заново
// получить состояние (снимок). Seq = 0 - номер не задан.
type Notification struct {
	Kind     string `json:"kind"`
	TenantID string `json:"tenant_id,omitempty"`
	Seq      uint64 `json:"seq"`
	DeviceID string `json:"device_id,omitempty"`
	TripID   string `json:"trip_id,omitempty"`
	Version  int64  `json:"version"`
	Payload  any    `json:"payload"`
}

// Исходы назначения наблюдения в ReviewItem.Outcome.
const (
	ReviewUnassigned = "UNASSIGNED"
	ReviewAmbiguous  = "AMBIGUOUS"
)

// ReviewItem - наблюдение, которое не назначено ни одному рейсу
// (ReviewUnassigned) или назначено неоднозначно (ReviewAmbiguous,
// Candidates - рейсы-кандидаты). Наблюдение сохранено в истории и ждёт
// разбора; Reason - причина для человека.
type ReviewItem struct {
	TenantID   string    `json:"tenant_id"`
	SourceID   string    `json:"source_id"`
	DeviceID   string    `json:"device_id"`
	EventID    string    `json:"event_id"`
	EventTime  time.Time `json:"event_time"`
	ReceivedAt time.Time `json:"received_at"`
	Outcome    string    `json:"outcome"`
	Candidates []string  `json:"candidates,omitempty"`
	Reason     string    `json:"reason"`
}

// Engine - бизнес-ядро, используемое API и адаптерами источников.
type Engine interface {
	// Ingest нормализует, проверяет и дедуплицирует сообщения, обновляет
	// live- и историческую проекции и пересчитывает затронутые рейсы.
	Ingest(ctx context.Context, msgs []RawMessage, receivedAt time.Time) (IngestResult, error)
	// Advance продвигает зависящее от времени состояние ядра к моменту
	// asOf: переводит рейсы в FINISHED по плановому окончанию с допуском
	// FinalizeGraceS, публикует переход ТС в Stale и возвращает рейсы с
	// новой ревизией.
	Advance(ctx context.Context, asOf time.Time) ([]string, error)
	// Trips возвращает сводки всех известных рейсов.
	Trips(ctx context.Context) ([]TripSummary, error)
	// Trip возвращает последнюю ревизию вердикта рейса.
	Trip(ctx context.Context, tripID string) (domain.Verdict, bool, error)
	// Revisions возвращает все ревизии вердикта рейса.
	Revisions(ctx context.Context, tripID string) ([]domain.Verdict, error)
	// Live возвращает live-позицию устройства.
	Live(ctx context.Context, tenantID, deviceID string) (LivePosition, bool, error)
	// Fleet возвращает live-позиции всех устройств.
	Fleet(ctx context.Context) ([]LivePosition, error)
	// LinkOutages возвращает интервалы потери связи устройства арендатора
	// (LINK_OUTAGE по времени приёма) по возрастанию начала.
	LinkOutages(ctx context.Context, tenantID, deviceID string) ([]domain.Event, error)
	// Review возвращает наблюдения арендатора, ожидающие разбора, в порядке
	// приёма.
	Review(ctx context.Context, tenantID string) ([]ReviewItem, error)
	// Subscribe возвращает канал уведомлений до отмены ctx.
	Subscribe(ctx context.Context) (<-chan Notification, error)
}
