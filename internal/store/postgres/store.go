// Package postgres реализует хранилище Transit Lab в PostgreSQL/PostGIS:
// неизменяемые сырые сообщения и долговременный журнал дедупликации
// (ports.Ledger), историю уникальных наблюдений с точкой PostGIS в SRID 4326
// (ports.ObservationStore), неизменяемые ревизии вердиктов с
// compare-and-swap (ports.RevisionStore), outbox уведомлений, долговременную
// работу пересчёта (dirty ranges) и встроенные миграции схемы.
//
// Все записи выполняются в транзакциях уровня READ COMMITTED. Времена
// хранятся в timestamptz с точностью до микросекунды и возвращаются в UTC;
// более мелкие доли секунды отбрасываются при записи.
package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"transitlab/internal/ports"
)

// ErrInvalidInput возвращается (в обёртке с подробностями), если аргументы
// операции нарушают контракт: пустой ключ или устройство, нулевое время
// приёма, отрицательная ожидаемая ревизия, недопустимые значения вердикта.
var ErrInvalidInput = errors.New("postgres: invalid input")

// Store - реализация портов хранения поверх пула соединений pgx. Безопасна
// для конкурентного использования из нескольких горутин и процессов.
type Store struct {
	pool  *pgxpool.Pool
	dirty bool
}

// Option - необязательная настройка хранилища, передаваемая в New.
type Option func(*Store)

// WithDirtyRanges включает запись долговременной работы пересчёта: для
// каждого нового наблюдения с подтверждённым временем измерения Record и
// RecordBatch в той же транзакции записывают интервал времени устройства в
// dirty_ranges (с идентификатором пачки из WithIngestBatch). Рабочий процесс
// приёма удаляет строки после пересчёта рейсов, а после перезапуска
// пересчитывает оставшиеся. Без этой настройки строки не пишутся.
func WithDirtyRanges() Option {
	return func(s *Store) { s.dirty = true }
}

var (
	_ ports.Ledger           = (*Store)(nil)
	_ ports.ObservationStore = (*Store)(nil)
	_ ports.RevisionStore    = (*Store)(nil)
)

// readCommitted - параметры транзакций хранилища. Уровень задан явно: логика
// журнала дедупликации полагается на новый снимок каждого оператора после
// ожидания конкурирующей вставки.
var readCommitted = pgx.TxOptions{IsoLevel: pgx.ReadCommitted}

// New возвращает хранилище поверх пула pool с настройками opts. Пул
// принадлежит вызывающему и закрывается им; схема базы должна быть приведена
// к актуальной версии через Migrator.Up.
func New(pool *pgxpool.Pool, opts ...Option) *Store {
	s := &Store{pool: pool}
	for _, o := range opts {
		o(s)
	}
	return s
}

// Open создаёт пул соединений по строке подключения databaseURL (URL или
// формат ключ-значение libpq) и проверяет доступность базы запросом ping.
// При ошибке разбора строки или недоступной базе пул не создаётся и
// возвращается ошибка.
func Open(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("postgres: parse database url: %w", err)
	}
	return OpenConfig(ctx, cfg)
}

// OpenConfig создаёт пул по готовой конфигурации cfg (например, с
// изменённым search_path) и проверяет доступность базы. При ошибке пул
// закрывается и возвращается ошибка.
func OpenConfig(ctx context.Context, cfg *pgxpool.Config) (*pgxpool.Pool, error) {
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("postgres: create pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("postgres: ping: %w", err)
	}
	return pool, nil
}

// inTx выполняет fn в транзакции READ COMMITTED: фиксирует её при nil и
// откатывает при ошибке fn, возвращая эту ошибку.
func (s *Store) inTx(ctx context.Context, fn func(pgx.Tx) error) error {
	return pgx.BeginTxFunc(ctx, s.pool, readCommitted, fn)
}

// invalid возвращает ErrInvalidInput с описанием нарушения.
func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidInput, fmt.Sprintf(format, args...))
}

// nullTime возвращает nil для нулевого времени, иначе указатель на время в
// UTC; используется для необязательных столбцов timestamptz.
func nullTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	u := t.UTC()
	return &u
}

// fromNullTime переводит необязательное время из базы в UTC; nil даёт
// нулевое время.
func fromNullTime(p *time.Time) time.Time {
	if p == nil {
		return time.Time{}
	}
	return p.UTC()
}
