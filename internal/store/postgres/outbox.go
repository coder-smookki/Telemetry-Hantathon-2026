package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

const selectPendingOutboxSQL = `
SELECT id, topic, payload, created_at
FROM outbox
WHERE published_at IS NULL
ORDER BY id
LIMIT $1`

const markPublishedSQL = `
UPDATE outbox SET published_at = $2
WHERE id = ANY($1) AND published_at IS NULL`

// OutboxMessage - сообщение outbox, записанное в одной транзакции с
// изменением и ожидающее публикации в брокер. Payload - JSON; для темы
// TopicTripRevised это ports.Notification.
type OutboxMessage struct {
	ID        int64           `json:"id"`
	Topic     string          `json:"topic"`
	Payload   json.RawMessage `json:"payload"`
	CreatedAt time.Time       `json:"created_at"`
}

// PendingOutbox возвращает до limit неопубликованных сообщений outbox в
// порядке записи. Публикатор отправляет их в брокер и затем вызывает
// MarkPublished; повторная отправка после сбоя допустима (at-least-once).
// ErrInvalidInput - при limit <= 0.
func (s *Store) PendingOutbox(ctx context.Context, limit int) ([]OutboxMessage, error) {
	if limit <= 0 {
		return nil, invalid("limit %d must be positive", limit)
	}
	rows, err := s.pool.Query(ctx, selectPendingOutboxSQL, limit)
	if err != nil {
		return nil, fmt.Errorf("postgres: pending outbox: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (OutboxMessage, error) {
		var m OutboxMessage
		var payload []byte
		err := row.Scan(&m.ID, &m.Topic, &payload, &m.CreatedAt)
		m.Payload = json.RawMessage(payload)
		m.CreatedAt = m.CreatedAt.UTC()
		return m, err
	})
	if err != nil {
		return nil, fmt.Errorf("postgres: pending outbox: %w", err)
	}
	return out, nil
}

// MarkPublished отмечает сообщения outbox с идентификаторами ids
// опубликованными в момент publishedAt и возвращает число отмеченных.
// Уже отмеченные сообщения не меняются, неизвестные идентификаторы
// пропускаются. ErrInvalidInput - при нулевом publishedAt.
func (s *Store) MarkPublished(ctx context.Context, ids []int64, publishedAt time.Time) (int64, error) {
	if publishedAt.IsZero() {
		return 0, invalid("zero published_at")
	}
	if len(ids) == 0 {
		return 0, nil
	}
	tag, err := s.pool.Exec(ctx, markPublishedSQL, ids, publishedAt.UTC())
	if err != nil {
		return 0, fmt.Errorf("postgres: mark outbox published: %w", err)
	}
	return tag.RowsAffected(), nil
}
