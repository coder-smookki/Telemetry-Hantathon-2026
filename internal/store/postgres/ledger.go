package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

const insertRawSQL = `
INSERT INTO raw_telemetry (tenant_id, source_id, device_id, event_id, received_at, ingest_offset,
    payload_sha256, raw_sha256, payload)
VALUES ($1, $2, $3, $4, $5,
    CASE WHEN $6::bigint > 0 THEN $6::bigint ELSE nextval('ingest_offset_seq') END,
    $7, $8, $9)
RETURNING id, ingest_offset`

const insertLedgerSQL = `
INSERT INTO dedup_ledger (tenant_id, source_id, event_id, device_id, payload_sha256, first_received_at,
    ingest_offset, raw_id)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (tenant_id, source_id, event_id) DO NOTHING
RETURNING payload_sha256, first_received_at, ingest_offset`

const selectLedgerSQL = `
SELECT payload_sha256, first_received_at, ingest_offset
FROM dedup_ledger
WHERE tenant_id = $1 AND source_id = $2 AND event_id = $3`

const insertConflictSQL = `
INSERT INTO ledger_conflicts (tenant_id, source_id, event_id, payload_sha256, original_payload_sha256,
    raw_id, received_at, ingest_offset)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
ON CONFLICT (tenant_id, source_id, event_id, payload_sha256) DO NOTHING`

const selectSameSecondSQL = `
SELECT event_time, ST_Y(geom), ST_X(geom)
FROM observations
WHERE tenant_id = $1 AND device_id = $2 AND event_time >= $3 AND event_time < $4 AND source_id <> $5 AND geom IS NOT NULL`

const selectOpenConflictsSQL = `
SELECT id, tenant_id, source_id, event_id, payload_sha256, original_payload_sha256, raw_id,
    received_at, ingest_offset, status, detected_at
FROM ledger_conflicts
WHERE status = 'OPEN'
ORDER BY id
LIMIT $1`

// LedgerConflict - запись карантина журнала: ключ (TenantID, SourceID,
// EventID) повторно получен с другим хешем payload. OriginalPayloadSHA256 -
// хеш исходной записи журнала, RawID - сырое сообщение первой конфликтующей
// доставки, ReceivedAt и IngestOffset - её время и позиция приёма. Status -
// "OPEN" до разбора или "RESOLVED".
type LedgerConflict struct {
	ID                    int64     `json:"id"`
	TenantID              string    `json:"tenant_id"`
	SourceID              string    `json:"source_id"`
	EventID               string    `json:"event_id"`
	PayloadSHA256         string    `json:"payload_sha256"`
	OriginalPayloadSHA256 string    `json:"original_payload_sha256"`
	RawID                 int64     `json:"raw_id"`
	ReceivedAt            time.Time `json:"received_at"`
	IngestOffset          int64     `json:"ingest_offset"`
	Status                string    `json:"status"`
	DetectedAt            time.Time `json:"detected_at"`
}

// LedgerItem - сообщение пачки RecordBatch: нормализованное наблюдение,
// хеш канонического payload и сырое сообщение, как аргументы Record.
type LedgerItem struct {
	Observation   domain.Observation
	PayloadSHA256 string
	Raw           []byte
}

// LedgerResult - итог записи одного сообщения: результат журнала и запись
// журнала (исходная для повтора и конфликта).
type LedgerResult struct {
	Outcome ports.LedgerOutcome
	Entry   ports.LedgerEntry
}

// Record реализует ports.Ledger. В одной транзакции READ COMMITTED:
// сохраняет raw в raw_telemetry (каждую доставку, включая повторы и
// конфликты); пытается вставить запись журнала по ключу (TenantID, SourceID,
// EventID) с временем первого приёма obs.ReceivedAt; для нового ключа
// добавляет obs в историю observations, поэтому сбой между фиксацией и
// подтверждением источнику не теряет принятое уникальное наблюдение, а
// последующий Append того же наблюдения ничего не меняет. Существующий ключ
// с тем же payloadSHA256 даёт ports.LedgerDuplicate и исходную запись; с
// другим хешем конфликт сохраняется в ledger_conflicts (один раз на пару
// ключ и хеш) и возвращается ports.LedgerConflict с исходной записью; ни
// исходная запись, ни наблюдение не заменяются. Конкурентные вызовы с одним
// ключом дают ровно один ports.LedgerNew.
//
// Новый ключ, чьё измерение (domain.MeasurementKey: арендатор, устройство, время
// до целой секунды, координаты до 1e-5 градуса) уже есть в истории от
// другого источника, даёт ports.LedgerCrossSource (telemetry-08): сырьё и
// запись журнала сохраняются (повторная доставка - LedgerDuplicate), а
// история наблюдений не пополняется. Измерения того же источника с другим
// event_id остаются отдельными наблюдениями. Проверка видит наблюдения,
// зафиксированные до начала оператора, и наблюдения той же транзакции
// (RecordBatch); две конкурентные транзакции разных источников с одним
// измерением могут обе получить LedgerNew.
//
// obs.IngestOffset <= 0 заменяется следующим значением последовательности
// ingest_offset_seq; итоговая позиция возвращается в записи журнала.
// Признаки качества, добавленные к наблюдению после Record, последующим
// Append не сохраняются. С настройкой WithDirtyRanges новое наблюдение с
// временем измерения создаёт в той же транзакции строку dirty_ranges с
// пачкой из WithIngestBatch. Ошибка означает откат всей транзакции:
// сообщение не принято и не должно подтверждаться источнику;
// ErrInvalidInput - при пустых TenantID, SourceID, DeviceID, EventID,
// payloadSHA256 или нулевом ReceivedAt.
func (s *Store) Record(ctx context.Context, obs domain.Observation, payloadSHA256 string, raw []byte) (ports.LedgerOutcome, ports.LedgerEntry, error) {
	if err := validateLedgerItem(obs, payloadSHA256); err != nil {
		return "", ports.LedgerEntry{}, err
	}
	var res LedgerResult
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		res, err = recordOne(ctx, tx, obs, payloadSHA256, raw)
		if err != nil || !s.dirty || res.Outcome != ports.LedgerNew {
			return err
		}
		return insertDirty(ctx, tx, coalesceDirty([]domain.Observation{obs}), IngestBatch(ctx))
	})
	if err != nil {
		return "", ports.LedgerEntry{}, fmt.Errorf("postgres: record %s/%s/%s: %w", obs.TenantID, obs.SourceID, obs.EventID, err)
	}
	return res.Outcome, res.Entry, nil
}

// RecordBatch выполняет действия Record для каждого элемента items в одной
// транзакции READ COMMITTED, то есть с одной фиксацией журнала на пачку, и
// возвращает итоги в порядке items. Элементы обрабатываются в побайтовом
// порядке ключа (TenantID, SourceID, EventID), а равные ключи - в порядке
// items, поэтому конкурентные пачки с пересекающимися ключами не
// взаимоблокируются, а повтор ключа внутри пачки обрабатывается как
// повторная доставка (ports.LedgerDuplicate или ports.LedgerConflict).
// С настройкой WithDirtyRanges новые наблюдения пачки дают в той же
// транзакции по одной строке dirty_ranges на устройство (интервал от
// наименьшего до наибольшего времени измерения) с пачкой из
// WithIngestBatch. Ошибка любого элемента откатывает всю пачку: ни одно
// сообщение пачки не принято и не должно подтверждаться источнику;
// ErrInvalidInput - при нарушении контракта Record любым элементом (до
// обращения к базе).
func (s *Store) RecordBatch(ctx context.Context, items []LedgerItem) ([]LedgerResult, error) {
	if len(items) == 0 {
		return []LedgerResult{}, nil
	}
	for _, it := range items {
		if err := validateLedgerItem(it.Observation, it.PayloadSHA256); err != nil {
			return nil, err
		}
	}
	order := make([]int, len(items))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		x, y := items[order[a]].Observation, items[order[b]].Observation
		if x.TenantID != y.TenantID {
			return x.TenantID < y.TenantID
		}
		if x.SourceID != y.SourceID {
			return x.SourceID < y.SourceID
		}
		return x.EventID < y.EventID
	})
	results := make([]LedgerResult, len(items))
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var fresh []domain.Observation
		for _, i := range order {
			it := items[i]
			res, err := recordOne(ctx, tx, it.Observation, it.PayloadSHA256, it.Raw)
			if err != nil {
				return fmt.Errorf("item %d %s/%s/%s: %w", i, it.Observation.TenantID, it.Observation.SourceID, it.Observation.EventID, err)
			}
			results[i] = res
			if res.Outcome == ports.LedgerNew {
				fresh = append(fresh, it.Observation)
			}
		}
		if !s.dirty {
			return nil
		}
		return insertDirty(ctx, tx, coalesceDirty(fresh), IngestBatch(ctx))
	})
	if err != nil {
		return nil, fmt.Errorf("postgres: record batch of %d: %w", len(items), err)
	}
	return results, nil
}

// recordOne выполняет в транзакции tx шаги Record для одного сообщения:
// вставляет сырьё, затем запись журнала; для нового ключа добавляет
// наблюдение в историю, для существующего сравнивает хеш payload и при
// расхождении пишет карантин. Возвращает итог и запись журнала (исходную для
// повтора и конфликта) или ошибку оператора SQL.
func recordOne(ctx context.Context, tx pgx.Tx, obs domain.Observation, payloadSHA256 string, raw []byte) (LedgerResult, error) {
	if raw == nil {
		raw = []byte{}
	}
	rawSum := sha256.Sum256(raw)
	var rawID, offset int64
	if err := tx.QueryRow(ctx, insertRawSQL,
		obs.TenantID, obs.SourceID, obs.DeviceID, obs.EventID, obs.ReceivedAt.UTC(), obs.IngestOffset,
		payloadSHA256, hex.EncodeToString(rawSum[:]), raw,
	).Scan(&rawID, &offset); err != nil {
		return LedgerResult{}, fmt.Errorf("insert raw: %w", err)
	}
	inserted, err := scanLedgerEntry(obs, tx.QueryRow(ctx, insertLedgerSQL,
		obs.TenantID, obs.SourceID, obs.EventID, obs.DeviceID, payloadSHA256, obs.ReceivedAt.UTC(), offset, rawID,
	))
	switch {
	case err == nil:
		cross, err := crossSourceDuplicate(ctx, tx, obs)
		if err != nil {
			return LedgerResult{}, err
		}
		if cross {
			return LedgerResult{Outcome: ports.LedgerCrossSource, Entry: inserted}, nil
		}
		obs.IngestOffset = offset
		if _, err := tx.Exec(ctx, insertObservationSQL, observationArgs(obs)...); err != nil {
			return LedgerResult{}, fmt.Errorf("insert observation: %w", err)
		}
		return LedgerResult{Outcome: ports.LedgerNew, Entry: inserted}, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return LedgerResult{}, fmt.Errorf("insert ledger: %w", err)
	}
	existing, err := scanLedgerEntry(obs, tx.QueryRow(ctx, selectLedgerSQL, obs.TenantID, obs.SourceID, obs.EventID))
	if err != nil {
		return LedgerResult{}, fmt.Errorf("select ledger: %w", err)
	}
	if existing.PayloadSHA256 == payloadSHA256 {
		return LedgerResult{Outcome: ports.LedgerDuplicate, Entry: existing}, nil
	}
	if _, err := tx.Exec(ctx, insertConflictSQL,
		obs.TenantID, obs.SourceID, obs.EventID, payloadSHA256, existing.PayloadSHA256, rawID, obs.ReceivedAt.UTC(), offset,
	); err != nil {
		return LedgerResult{}, fmt.Errorf("insert conflict: %w", err)
	}
	return LedgerResult{Outcome: ports.LedgerConflict, Entry: existing}, nil
}

// crossSourceDuplicate сообщает, есть ли в истории (в том числе в
// транзакции tx) наблюдение другого источника с тем же ключом измерения,
// что у obs. Кандидаты той же секунды отбираются индексом устройства и
// времени, совпадение ключа проверяется domain.MeasurementOf.
func crossSourceDuplicate(ctx context.Context, tx pgx.Tx, obs domain.Observation) (bool, error) {
	key, ok := domain.MeasurementOf(obs)
	if !ok {
		return false, nil
	}
	from := time.Unix(key.UnixS, 0).UTC()
	rows, err := tx.Query(ctx, selectSameSecondSQL, obs.TenantID, obs.DeviceID, from, from.Add(time.Second), obs.SourceID)
	if err != nil {
		return false, fmt.Errorf("cross-source lookup: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var other domain.Observation
		var lat, lon float64
		if err := rows.Scan(&other.EventTime, &lat, &lon); err != nil {
			return false, fmt.Errorf("cross-source lookup: %w", err)
		}
		other.TenantID, other.DeviceID, other.Pos = obs.TenantID, obs.DeviceID, &domain.LatLon{Lat: lat, Lon: lon}
		if k, ok := domain.MeasurementOf(other); ok && k == key {
			return true, nil
		}
	}
	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("cross-source lookup: %w", err)
	}
	return false, nil
}

// OpenConflicts возвращает до limit неразобранных конфликтов журнала в
// порядке обнаружения. ErrInvalidInput - при limit <= 0.
func (s *Store) OpenConflicts(ctx context.Context, limit int) ([]LedgerConflict, error) {
	if limit <= 0 {
		return nil, invalid("limit %d must be positive", limit)
	}
	rows, err := s.pool.Query(ctx, selectOpenConflictsSQL, limit)
	if err != nil {
		return nil, fmt.Errorf("postgres: open conflicts: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (LedgerConflict, error) {
		var c LedgerConflict
		err := row.Scan(&c.ID, &c.TenantID, &c.SourceID, &c.EventID, &c.PayloadSHA256, &c.OriginalPayloadSHA256,
			&c.RawID, &c.ReceivedAt, &c.IngestOffset, &c.Status, &c.DetectedAt)
		c.ReceivedAt = c.ReceivedAt.UTC()
		c.DetectedAt = c.DetectedAt.UTC()
		return c, err
	})
	if err != nil {
		return nil, fmt.Errorf("postgres: open conflicts: %w", err)
	}
	return out, nil
}

// scanLedgerEntry читает из row хеш, время первого приёма и позицию записи
// журнала и дополняет их ключом наблюдения obs. Возвращает pgx.ErrNoRows,
// если строки нет.
func scanLedgerEntry(obs domain.Observation, row pgx.Row) (ports.LedgerEntry, error) {
	e := ports.LedgerEntry{TenantID: obs.TenantID, SourceID: obs.SourceID, EventID: obs.EventID}
	if err := row.Scan(&e.PayloadSHA256, &e.FirstReceivedAt, &e.IngestOffset); err != nil {
		return ports.LedgerEntry{}, err
	}
	e.FirstReceivedAt = e.FirstReceivedAt.UTC()
	return e, nil
}

// validateLedgerItem проверяет аргументы Record: ключ и время приёма
// наблюдения obs и непустой хеш payloadSHA256. Возвращает ErrInvalidInput.
func validateLedgerItem(obs domain.Observation, payloadSHA256 string) error {
	if err := validateObservationKey(obs); err != nil {
		return err
	}
	if payloadSHA256 == "" {
		return invalid("empty payload_sha256 for event %q", obs.EventID)
	}
	return nil
}

// validateObservationKey проверяет поля, без которых наблюдение нельзя
// сохранить: ключ журнала, устройство и время приёма. Возвращает
// ErrInvalidInput с описанием первого нарушения.
func validateObservationKey(o domain.Observation) error {
	switch {
	case o.TenantID == "":
		return invalid("empty tenant_id for event %q", o.EventID)
	case o.SourceID == "":
		return invalid("empty source_id for event %q", o.EventID)
	case o.EventID == "":
		return invalid("empty event_id for device %q", o.DeviceID)
	case o.DeviceID == "":
		return invalid("empty device_id for event %q", o.EventID)
	case o.ReceivedAt.IsZero():
		return invalid("zero received_at for event %q", o.EventID)
	}
	return nil
}
