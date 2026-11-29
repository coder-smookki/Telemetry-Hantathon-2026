package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Срок хранения треков и доказательств (решение заказчика 7, чат
// 28.11.2026 21:04: от года до бессрочного, настройка хранилища, а не
// политики зачёта): DefaultRetentionDays действует, пока настройка не
// записана; MinRetentionDays - наименьший допустимый срок; 0 - без срока.
const (
	DefaultRetentionDays = 365
	MinRetentionDays     = 365
)

const insertRetentionSQL = `INSERT INTO storage_settings (track_retention_days, set_by) VALUES ($1, $2) RETURNING set_at`

const selectRetentionSQL = `SELECT track_retention_days, set_by, set_at FROM storage_settings ORDER BY id DESC LIMIT 1`

// Retention - действующая настройка срока хранения: сутки (0 - без
// срока), кто и когда её записал (пусто и нулевое время - настройка не
// записана, действует DefaultRetentionDays).
type Retention struct {
	Days  int       `json:"track_retention_days"`
	SetBy string    `json:"set_by,omitempty"`
	SetAt time.Time `json:"set_at,omitzero"`
}

// ValidRetentionDays сообщает, допустим ли срок хранения days: 0 (без
// срока) или не меньше MinRetentionDays.
func ValidRetentionDays(days int) bool {
	return days == 0 || days >= MinRetentionDays
}

// Retention возвращает действующий срок хранения: последнюю запись истории
// storage_settings или DefaultRetentionDays, если записей нет. Удаления по
// сроку в продукте нет: срок - нижняя граница для будущей очистки и срок
// хранения мёртвых писем брокера.
func (s *Store) Retention(ctx context.Context) (Retention, error) {
	var r Retention
	err := s.pool.QueryRow(ctx, selectRetentionSQL).Scan(&r.Days, &r.SetBy, &r.SetAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Retention{Days: DefaultRetentionDays}, nil
	}
	if err != nil {
		return Retention{}, fmt.Errorf("postgres: retention: %w", err)
	}
	r.SetAt = r.SetAt.UTC()
	return r, nil
}

// SetRetention записывает срок хранения days от имени by и возвращает
// действующую настройку; та же настройка повторно не записывается.
// ErrInvalidInput - срок меньше MinRetentionDays и не 0 или пустой автор.
func (s *Store) SetRetention(ctx context.Context, days int, by string) (Retention, error) {
	if !ValidRetentionDays(days) || by == "" {
		return Retention{}, invalid("retention %d days by %q: need 0 (no limit) or at least %d days and an author", days, by, MinRetentionDays)
	}
	cur, err := s.Retention(ctx)
	if err != nil {
		return Retention{}, err
	}
	if !cur.SetAt.IsZero() && cur.Days == days {
		return cur, nil
	}
	r := Retention{Days: days, SetBy: by}
	if err := s.pool.QueryRow(ctx, insertRetentionSQL, days, by).Scan(&r.SetAt); err != nil {
		return Retention{}, fmt.Errorf("postgres: set retention: %w", err)
	}
	r.SetAt = r.SetAt.UTC()
	return r, nil
}
