package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
)

// ErrPoisonMessage помечает ошибку публикации сообщения outbox, вызванную
// самим сообщением (брокер или проверка отклонили именно его: payload не
// разбирается, тема недопустима, сообщение больше предела брокера).
// Функция публикации RelayOutbox оборачивает такие ошибки в
// ErrPoisonMessage; сообщение становится мёртвым письмом outbox и больше не
// публикуется, а остальные сообщения страницы публикуются дальше.
var ErrPoisonMessage = errors.New("postgres: outbox message rejected permanently")

// Настройки ретрансляции outbox по умолчанию: срок публикации страницы
// (failure-modes stream-20: 10 с вне долгой транзакции), срок аренды
// строк (больше срока публикации с запасом на отметку) и наибольшая пауза
// повтора после временной ошибки.
const (
	DefaultRelayPublishTimeout = 10 * time.Second
	DefaultRelayLease          = 30 * time.Second
	maxRelayBackoff            = 5 * time.Minute
	relaySettleTimeout         = 5 * time.Second
	maxRelayErrorBytes         = 1024
)

const selectPendingOutboxSQL = `
SELECT id, topic, payload, created_at, attempts
FROM outbox
WHERE published_at IS NULL AND dead_at IS NULL
ORDER BY id
LIMIT $1`

const markPublishedSQL = `
UPDATE outbox SET published_at = $2, claimed_by = NULL, claimed_until = NULL, last_error = ''
WHERE id = ANY($1) AND published_at IS NULL`

const claimOutboxSQL = `
UPDATE outbox SET claimed_by = $2, claimed_until = clock_timestamp() + $3::bigint * interval '1 millisecond'
WHERE id IN (
    SELECT id FROM outbox
    WHERE published_at IS NULL AND dead_at IS NULL
        AND (claimed_until IS NULL OR claimed_until < clock_timestamp())
        AND (next_attempt_at IS NULL OR next_attempt_at <= clock_timestamp())
    ORDER BY id
    LIMIT $1
    FOR UPDATE SKIP LOCKED)
RETURNING id, topic, payload, created_at, attempts`

const retryOutboxSQL = `
UPDATE outbox AS o SET attempts = o.attempts + 1, last_error = d.err, claimed_by = NULL, claimed_until = NULL,
    next_attempt_at = clock_timestamp() + LEAST($3::bigint * interval '1 millisecond',
        interval '500 milliseconds' * power(2, LEAST(o.attempts, 20)))
FROM unnest($1::bigint[], $2::text[]) AS d(id, err)
WHERE o.id = d.id AND o.published_at IS NULL AND o.dead_at IS NULL`

const deadOutboxSQL = `
UPDATE outbox AS o SET attempts = o.attempts + 1, last_error = d.err, claimed_by = NULL, claimed_until = NULL,
    dead_at = clock_timestamp()
FROM unnest($1::bigint[], $2::text[]) AS d(id, err)
WHERE o.id = d.id AND o.published_at IS NULL AND o.dead_at IS NULL`

const selectDeadOutboxSQL = `
SELECT id, topic, payload, created_at, attempts, last_error, dead_at
FROM outbox
WHERE dead_at IS NOT NULL
ORDER BY id
LIMIT $1`

const outboxBacklogSQL = `
SELECT count(*) FILTER (WHERE published_at IS NULL AND dead_at IS NULL),
    min(created_at) FILTER (WHERE published_at IS NULL AND dead_at IS NULL),
    count(*) FILTER (WHERE dead_at IS NOT NULL)
FROM outbox`

// OutboxMessage - сообщение outbox, записанное в одной транзакции с
// изменением и ожидающее публикации в брокер. Payload - JSON; для темы
// TopicTripRevised это ports.Notification. Attempts - число неудачных
// попыток публикации до этой.
type OutboxMessage struct {
	ID        int64           `json:"id"`
	Topic     string          `json:"topic"`
	Payload   json.RawMessage `json:"payload"`
	CreatedAt time.Time       `json:"created_at"`
	Attempts  int             `json:"attempts"`
}

// DeadOutboxMessage - мёртвое письмо outbox: сообщение, которое брокер или
// проверка отклонили навсегда (ErrPoisonMessage), с текстом ошибки и
// моментом перевода в мёртвые.
type DeadOutboxMessage struct {
	OutboxMessage
	LastError string    `json:"last_error"`
	DeadAt    time.Time `json:"dead_at"`
}

// RelayOptions - настройки RelayOutbox. Owner - идентификатор
// ретранслятора (экземпляр процесса) в аренде строк. PublishTimeout - срок
// публикации страницы (0 - DefaultRelayPublishTimeout), Lease - срок аренды
// строк (0 - DefaultRelayLease; не меньше срока публикации): после него
// неотмеченную строку берёт другой ретранслятор.
type RelayOptions struct {
	Owner          string
	PublishTimeout time.Duration
	Lease          time.Duration
}

// RelayResult - итог одного вызова RelayOutbox: число взятых сообщений,
// опубликованных, оставленных для повтора после временной ошибки и
// переведённых в мёртвые письма; Errors - тексты ошибок повторов и
// мёртвых писем по идентификатору сообщения.
type RelayResult struct {
	Claimed   int
	Published int
	Retried   int
	Dead      int
	Errors    map[int64]string
}

// PendingOutbox возвращает до limit неопубликованных и не мёртвых
// сообщений outbox в порядке записи (без аренды). ErrInvalidInput - при
// limit <= 0.
func (s *Store) PendingOutbox(ctx context.Context, limit int) ([]OutboxMessage, error) {
	if limit <= 0 {
		return nil, invalid("limit %d must be positive", limit)
	}
	rows, err := s.pool.Query(ctx, selectPendingOutboxSQL, limit)
	if err != nil {
		return nil, fmt.Errorf("postgres: pending outbox: %w", err)
	}
	out, err := pgx.CollectRows(rows, scanOutbox)
	if err != nil {
		return nil, fmt.Errorf("postgres: pending outbox: %w", err)
	}
	return out, nil
}

// RelayOutbox ретранслирует до limit сообщений outbox в порядке записи без
// долгой транзакции (stream-20): (1) одним оператором берёт в аренду строки,
// которые не опубликованы, не мёртвые, не арендованы другим
// ретранслятором и не ждут паузы повтора (FOR UPDATE SKIP LOCKED только на
// время этого оператора), с владельцем opt.Owner и сроком opt.Lease; (2)
// вызывает publish вне транзакции с контекстом, ограниченным
// opt.PublishTimeout; publish возвращает ошибку для каждого сообщения
// (nil - брокер подтвердил); (3) отмечает строки опубликованными в момент
// publishedAt, ошибки с ErrPoisonMessage переводит в мёртвые письма
// (dead_at, last_error), остальные ошибки оставляет для повтора с паузой
// 500 мс, удваивающейся до 5 мин. Отметка выполняется с контекстом, не
// зависящим от отмены ctx, со сроком 5 с, поэтому подтверждённая
// публикация не повторяется из-за остановки процесса. Сбой процесса после
// публикации и до отметки приводит к повторной публикации после срока
// аренды (at-least-once), поэтому получатели устраняют повторы по ключу
// события. Ошибка - сбой базы при взятии или отметке, неверные аргументы
// (ErrInvalidInput: limit <= 0, нулевой publishedAt, пустой владелец,
// publish вернул не по ошибке на сообщение).
func (s *Store) RelayOutbox(ctx context.Context, limit int, publishedAt time.Time, opt RelayOptions, publish func(context.Context, []OutboxMessage) []error) (RelayResult, error) {
	switch {
	case limit <= 0:
		return RelayResult{}, invalid("limit %d must be positive", limit)
	case publishedAt.IsZero():
		return RelayResult{}, invalid("zero published_at")
	case opt.Owner == "":
		return RelayResult{}, invalid("empty relay owner")
	}
	timeout := opt.PublishTimeout
	if timeout <= 0 {
		timeout = DefaultRelayPublishTimeout
	}
	lease := max(opt.Lease, timeout+relaySettleTimeout)
	if opt.Lease <= 0 {
		lease = max(DefaultRelayLease, timeout+relaySettleTimeout)
	}
	rows, err := s.pool.Query(ctx, claimOutboxSQL, limit, opt.Owner, lease.Milliseconds())
	if err != nil {
		return RelayResult{}, fmt.Errorf("postgres: claim outbox: %w", err)
	}
	msgs, err := pgx.CollectRows(rows, scanOutbox)
	if err != nil {
		return RelayResult{}, fmt.Errorf("postgres: claim outbox: %w", err)
	}
	res := RelayResult{Claimed: len(msgs), Errors: map[int64]string{}}
	if len(msgs) == 0 {
		return res, nil
	}
	sort.Slice(msgs, func(i, j int) bool { return msgs[i].ID < msgs[j].ID })
	pctx, cancel := context.WithTimeout(ctx, timeout)
	errs := publish(pctx, msgs)
	cancel()
	if len(errs) != len(msgs) {
		return res, invalid("publish returned %d results for %d messages", len(errs), len(msgs))
	}
	var published, retryIDs, deadIDs []int64
	var retryErrs, deadErrs []string
	for i, m := range msgs {
		switch e := errs[i]; {
		case e == nil:
			published = append(published, m.ID)
		case errors.Is(e, ErrPoisonMessage):
			deadIDs, deadErrs = append(deadIDs, m.ID), append(deadErrs, errorText(e))
			res.Errors[m.ID] = errorText(e)
		default:
			retryIDs, retryErrs = append(retryIDs, m.ID), append(retryErrs, errorText(e))
			res.Errors[m.ID] = errorText(e)
		}
	}
	sctx, scancel := context.WithTimeout(context.WithoutCancel(ctx), relaySettleTimeout)
	defer scancel()
	if len(published) > 0 {
		tag, err := s.pool.Exec(sctx, markPublishedSQL, published, publishedAt.UTC())
		if err != nil {
			return res, fmt.Errorf("postgres: mark outbox published: %w", err)
		}
		res.Published = int(tag.RowsAffected())
	}
	if len(deadIDs) > 0 {
		tag, err := s.pool.Exec(sctx, deadOutboxSQL, deadIDs, deadErrs)
		if err != nil {
			return res, fmt.Errorf("postgres: mark outbox dead letters: %w", err)
		}
		res.Dead = int(tag.RowsAffected())
	}
	if len(retryIDs) > 0 {
		tag, err := s.pool.Exec(sctx, retryOutboxSQL, retryIDs, retryErrs, maxRelayBackoff.Milliseconds())
		if err != nil {
			return res, fmt.Errorf("postgres: schedule outbox retries: %w", err)
		}
		res.Retried = int(tag.RowsAffected())
	}
	return res, nil
}

// DeadOutbox возвращает до limit мёртвых писем outbox в порядке записи.
// ErrInvalidInput - при limit <= 0.
func (s *Store) DeadOutbox(ctx context.Context, limit int) ([]DeadOutboxMessage, error) {
	if limit <= 0 {
		return nil, invalid("limit %d must be positive", limit)
	}
	rows, err := s.pool.Query(ctx, selectDeadOutboxSQL, limit)
	if err != nil {
		return nil, fmt.Errorf("postgres: dead outbox: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (DeadOutboxMessage, error) {
		var (
			m       DeadOutboxMessage
			payload []byte
		)
		err := row.Scan(&m.ID, &m.Topic, &payload, &m.CreatedAt, &m.Attempts, &m.LastError, &m.DeadAt)
		m.Payload, m.CreatedAt, m.DeadAt = json.RawMessage(payload), m.CreatedAt.UTC(), m.DeadAt.UTC()
		return m, err
	})
	if err != nil {
		return nil, fmt.Errorf("postgres: dead outbox: %w", err)
	}
	return out, nil
}

// OutboxBacklog возвращает число сообщений outbox, ожидающих публикации,
// время записи самого старого из них (нулевое, если очередь пуста) и
// число мёртвых писем.
func (s *Store) OutboxBacklog(ctx context.Context) (pending int64, oldest time.Time, dead int64, err error) {
	var first *time.Time
	if err := s.pool.QueryRow(ctx, outboxBacklogSQL).Scan(&pending, &first, &dead); err != nil {
		return 0, time.Time{}, 0, fmt.Errorf("postgres: outbox backlog: %w", err)
	}
	return pending, fromNullTime(first), dead, nil
}

// scanOutbox читает строку outbox (id, topic, payload, created_at,
// attempts) в OutboxMessage; время переводится в UTC.
func scanOutbox(row pgx.CollectableRow) (OutboxMessage, error) {
	var m OutboxMessage
	var payload []byte
	err := row.Scan(&m.ID, &m.Topic, &payload, &m.CreatedAt, &m.Attempts)
	m.Payload = json.RawMessage(payload)
	m.CreatedAt = m.CreatedAt.UTC()
	return m, err
}

// errorText возвращает текст ошибки err не длиннее maxRelayErrorBytes байт
// с допустимым UTF-8 для столбца last_error.
func errorText(err error) string {
	s := []rune(err.Error())
	out := make([]rune, 0, len(s))
	n := 0
	for _, r := range s {
		if r == 0 {
			r = '�'
		}
		n += len(string(r))
		if n > maxRelayErrorBytes {
			break
		}
		out = append(out, r)
	}
	return string(out)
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
