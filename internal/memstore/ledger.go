// Package memstore реализует потокобезопасные хранилища в памяти процесса для
// контрактов ports: журнал дедупликации с неизменяемым сырьём и карантином
// конфликтов, историю уникальных наблюдений и неизменяемые ревизии
// вердиктов с compare-and-swap. Используется ядром по умолчанию, в тестах и в
// демонстрационном режиме без базы данных; данные теряются при остановке.
package memstore

import (
	"context"
	"errors"
	"sync"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// ErrEmptyKey возвращается, если у наблюдения или вердикта не задан ключ
// (EventID или TripID).
var ErrEmptyKey = errors.New("memstore: empty key")

type eventKey struct {
	tenant, source, event string
}

// Conflict - запись карантина: сообщение с уже известным ключом журнала и
// другим содержимым. Original - исходная запись журнала (не заменяется),
// PayloadSHA256 и Raw - содержимое отклонённого сообщения, ReceivedAt - время
// его приёма.
type Conflict struct {
	Original      ports.LedgerEntry `json:"original"`
	PayloadSHA256 string            `json:"payload_sha256"`
	ReceivedAt    time.Time         `json:"received_at"`
	Raw           []byte            `json:"raw"`
}

// Ledger - журнал дедупликации в памяти по ключу (TenantID, SourceID,
// EventID). Хранит копию сырого сообщения первого приёма; повтор с тем же
// содержимым возвращает исходную запись без изменения FirstReceivedAt, повтор
// с другим содержимым попадает в карантин. measured - источник, от которого
// измерение (domain.MeasurementKey) впервые принято как новое. Безопасен для
// конкурентного использования.
type Ledger struct {
	mu         sync.Mutex
	entries    map[eventKey]ports.LedgerEntry
	raw        map[eventKey][]byte
	measured   map[domain.MeasurementKey]string
	quarantine []Conflict
	next       int64
}

// NewLedger создаёт пустой журнал.
func NewLedger() *Ledger {
	return &Ledger{entries: map[eventKey]ports.LedgerEntry{}, raw: map[eventKey][]byte{}, measured: map[domain.MeasurementKey]string{}}
}

// Record реализует ports.Ledger. Для нового ключа сохраняет копию raw и
// запись с FirstReceivedAt = obs.ReceivedAt и IngestOffset = obs.IngestOffset
// (при нулевом - следующий номер журнала). Новый ключ, измерение которого
// (domain.MeasurementOf) уже принято как новое от другого источника, даёт
// ports.LedgerCrossSource (telemetry-08, то же правило, что у журнала
// PostgreSQL): запись и сырьё сохраняются (повторная доставка -
// LedgerDuplicate), а ядро не пополняет историю наблюдений. Возвращает
// ошибку при отменённом ctx или пустом EventID; в этом случае ничего не
// сохраняется.
func (l *Ledger) Record(ctx context.Context, obs domain.Observation, payloadSHA256 string, raw []byte) (ports.LedgerOutcome, ports.LedgerEntry, error) {
	if err := ctx.Err(); err != nil {
		return "", ports.LedgerEntry{}, err
	}
	if obs.EventID == "" {
		return "", ports.LedgerEntry{}, ErrEmptyKey
	}
	k := eventKey{obs.TenantID, obs.SourceID, obs.EventID}
	l.mu.Lock()
	defer l.mu.Unlock()
	if e, ok := l.entries[k]; ok {
		if e.PayloadSHA256 == payloadSHA256 {
			return ports.LedgerDuplicate, e, nil
		}
		l.quarantine = append(l.quarantine, Conflict{Original: e, PayloadSHA256: payloadSHA256, ReceivedAt: obs.ReceivedAt, Raw: cloneBytes(raw)})
		return ports.LedgerConflict, e, nil
	}
	l.next++
	offset := obs.IngestOffset
	if offset <= 0 {
		offset = l.next
	}
	e := ports.LedgerEntry{
		TenantID:        obs.TenantID,
		SourceID:        obs.SourceID,
		EventID:         obs.EventID,
		PayloadSHA256:   payloadSHA256,
		FirstReceivedAt: obs.ReceivedAt,
		IngestOffset:    offset,
	}
	l.entries[k] = e
	l.raw[k] = cloneBytes(raw)
	if mk, ok := domain.MeasurementOf(obs); ok {
		if src, seen := l.measured[mk]; seen && src != obs.SourceID {
			return ports.LedgerCrossSource, e, nil
		}
		l.measured[mk] = obs.SourceID
	}
	return ports.LedgerNew, e, nil
}

// Entry возвращает запись журнала по ключу; второе значение false, если
// ключ неизвестен.
func (l *Ledger) Entry(tenantID, sourceID, eventID string) (ports.LedgerEntry, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[eventKey{tenantID, sourceID, eventID}]
	return e, ok
}

// Raw возвращает копию сырого сообщения первого приёма по ключу журнала.
func (l *Ledger) Raw(tenantID, sourceID, eventID string) ([]byte, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.raw[eventKey{tenantID, sourceID, eventID}]
	return cloneBytes(b), ok
}

// Conflicts возвращает копию карантина конфликтов в порядке поступления.
func (l *Ledger) Conflicts() []Conflict {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]Conflict, len(l.quarantine))
	for i, c := range l.quarantine {
		c.Raw = cloneBytes(c.Raw)
		out[i] = c
	}
	return out
}

// Len возвращает число уникальных ключей журнала.
func (l *Ledger) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.entries)
}

func cloneBytes(b []byte) []byte {
	if b == nil {
		return nil
	}
	return append([]byte(nil), b...)
}
