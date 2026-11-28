package postgres

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"transitlab/internal/domain"
)

const insertDirtySQL = `
INSERT INTO dirty_ranges (tenant_id, device_id, from_time, to_time, batch_id)
VALUES ($1, $2, $3, $4, $5)`

const selectDirtySQL = `
SELECT id, tenant_id, device_id, from_time, to_time, batch_id, created_at
FROM dirty_ranges
WHERE $1::timestamptz IS NULL OR created_at <= $1::timestamptz
ORDER BY id
LIMIT $2`

const deleteDirtyByIDSQL = `DELETE FROM dirty_ranges WHERE id = ANY($1)`

const deleteDirtyByBatchSQL = `DELETE FROM dirty_ranges WHERE batch_id = $1`

const dirtyBacklogSQL = `SELECT count(*), min(created_at) FROM dirty_ranges`

// DirtyRange - долговременная работа пересчёта: у устройства DeviceID
// арендатора TenantID приняты новые наблюдения с временем измерения в
// [From, To]. Строка записана в одной транзакции с этими наблюдениями;
// BatchID - пачка приёма из WithIngestBatch (пусто, если не задана),
// CreatedAt - время записи по часам базы.
type DirtyRange struct {
	ID        int64     `json:"id"`
	TenantID  string    `json:"tenant_id"`
	DeviceID  string    `json:"device_id"`
	From      time.Time `json:"from"`
	To        time.Time `json:"to"`
	BatchID   string    `json:"batch_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type ingestBatchKey struct{}

// WithIngestBatch возвращает контекст, помеченный идентификатором пачки
// приёма batchID. Record и RecordBatch с этим контекстом записывают batchID в
// строки dirty_ranges, чтобы рабочий процесс удалил работу своей пачки
// (CompleteBatch) после пересчёта. Идентификатор должен быть уникален для
// каждой попытки обработки пачки.
func WithIngestBatch(ctx context.Context, batchID string) context.Context {
	return context.WithValue(ctx, ingestBatchKey{}, batchID)
}

// IngestBatch возвращает идентификатор пачки приёма из ctx; пусто, если он
// не задан.
func IngestBatch(ctx context.Context) string {
	id, _ := ctx.Value(ingestBatchKey{}).(string)
	return id
}

// PendingDirtyRanges возвращает до limit строк долговременной работы по
// возрастанию идентификатора; при ненулевом createdBefore - только строки,
// записанные не позже этого момента (зависшая работа завершившихся
// процессов). ErrInvalidInput - при limit <= 0.
func (s *Store) PendingDirtyRanges(ctx context.Context, createdBefore time.Time, limit int) ([]DirtyRange, error) {
	if limit <= 0 {
		return nil, invalid("limit %d must be positive", limit)
	}
	rows, err := s.pool.Query(ctx, selectDirtySQL, nullTime(createdBefore), limit)
	if err != nil {
		return nil, fmt.Errorf("postgres: pending dirty ranges: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (DirtyRange, error) {
		var d DirtyRange
		err := row.Scan(&d.ID, &d.TenantID, &d.DeviceID, &d.From, &d.To, &d.BatchID, &d.CreatedAt)
		d.From, d.To, d.CreatedAt = d.From.UTC(), d.To.UTC(), d.CreatedAt.UTC()
		return d, err
	})
	if err != nil {
		return nil, fmt.Errorf("postgres: pending dirty ranges: %w", err)
	}
	return out, nil
}

// CompleteDirtyRanges удаляет выполненную работу с идентификаторами ids и
// возвращает число удалённых строк; неизвестные идентификаторы пропускаются.
func (s *Store) CompleteDirtyRanges(ctx context.Context, ids []int64) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	tag, err := s.pool.Exec(ctx, deleteDirtyByIDSQL, ids)
	if err != nil {
		return 0, fmt.Errorf("postgres: complete dirty ranges: %w", err)
	}
	return tag.RowsAffected(), nil
}

// CompleteBatch удаляет работу пачки приёма batchID после пересчёта её
// рейсов и возвращает число удалённых строк. ErrInvalidInput - при пустом
// batchID (иначе были бы удалены строки без пачки).
func (s *Store) CompleteBatch(ctx context.Context, batchID string) (int64, error) {
	if batchID == "" {
		return 0, invalid("empty batch id")
	}
	tag, err := s.pool.Exec(ctx, deleteDirtyByBatchSQL, batchID)
	if err != nil {
		return 0, fmt.Errorf("postgres: complete batch %s: %w", batchID, err)
	}
	return tag.RowsAffected(), nil
}

// DirtyBacklog возвращает число строк невыполненной работы и время записи
// самой старой из них (нулевое, если работы нет).
func (s *Store) DirtyBacklog(ctx context.Context) (int64, time.Time, error) {
	var n int64
	var oldest *time.Time
	if err := s.pool.QueryRow(ctx, dirtyBacklogSQL).Scan(&n, &oldest); err != nil {
		return 0, time.Time{}, fmt.Errorf("postgres: dirty backlog: %w", err)
	}
	return n, fromNullTime(oldest), nil
}

// coalesceDirty объединяет новые наблюдения obs с подтверждённым временем
// измерения в интервалы по (TenantID, DeviceID): один интервал [min, max]
// на устройство, в побайтовом порядке ключа. Наблюдения без времени
// измерения не назначаются рейсам и работы не создают.
func coalesceDirty(obs []domain.Observation) []DirtyRange {
	type key struct{ tenant, device string }
	byKey := map[key]*DirtyRange{}
	var keys []key
	for _, o := range obs {
		if o.EventTime.IsZero() {
			continue
		}
		t := o.EventTime.UTC()
		k := key{o.TenantID, o.DeviceID}
		d, ok := byKey[k]
		if !ok {
			byKey[k] = &DirtyRange{TenantID: o.TenantID, DeviceID: o.DeviceID, From: t, To: t}
			keys = append(keys, k)
			continue
		}
		if t.Before(d.From) {
			d.From = t
		}
		if t.After(d.To) {
			d.To = t
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].tenant != keys[j].tenant {
			return keys[i].tenant < keys[j].tenant
		}
		return keys[i].device < keys[j].device
	})
	out := make([]DirtyRange, 0, len(keys))
	for _, k := range keys {
		out = append(out, *byKey[k])
	}
	return out
}

// insertDirty записывает в транзакции tx интервалы работы ranges с
// идентификатором пачки batchID.
func insertDirty(ctx context.Context, tx pgx.Tx, ranges []DirtyRange, batchID string) error {
	for _, d := range ranges {
		if _, err := tx.Exec(ctx, insertDirtySQL, d.TenantID, d.DeviceID, d.From, d.To, batchID); err != nil {
			return fmt.Errorf("insert dirty range %s/%s: %w", d.TenantID, d.DeviceID, err)
		}
	}
	return nil
}
