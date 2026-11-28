package postgres

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var embeddedMigrations embed.FS

// migrationLockKey - ключ рекомендательной блокировки транзакции, под
// которой выполняются Up и Down; конкурентные запуски миграций одной базы
// выполняются по очереди.
const migrationLockKey int64 = 7_411_932_100_421

const createSchemaMigrationsSQL = `
CREATE TABLE IF NOT EXISTS schema_migrations (
    version    bigint PRIMARY KEY,
    name       text NOT NULL,
    checksum   text NOT NULL,
    applied_at timestamptz NOT NULL DEFAULT now()
)`

const selectAppliedSQL = `SELECT version, name, checksum, applied_at FROM schema_migrations ORDER BY version`

const insertAppliedSQL = `INSERT INTO schema_migrations (version, name, checksum) VALUES ($1, $2, $3)`

const deleteAppliedSQL = `DELETE FROM schema_migrations WHERE version = $1`

// migrationFile - шаблон имени файла миграции: версия, имя и направление.
var migrationFile = regexp.MustCompile(`^(\d{4,})_([a-z0-9_]+)\.(up|down)\.sql$`)

// ErrMigrationDrift возвращается, если в базе применена миграция, которой
// нет во встроенном наборе, или её контрольная сумма отличается от
// встроенной: схема изменена вне этого набора и требует разбора.
var ErrMigrationDrift = errors.New("postgres: migration drift")

// Migration - версия схемы из пары файлов NNNN_name.up.sql и
// NNNN_name.down.sql. Checksum - SHA-256 текста Up (с переводами строк LF)
// в hex; по нему обнаруживается изменение уже применённой миграции.
type Migration struct {
	Version  int64
	Name     string
	Up       string
	Down     string
	Checksum string
}

// MigrationStatus - состояние версии схемы в базе. AppliedAt нулевое, если
// миграция не применена.
type MigrationStatus struct {
	Version   int64
	Name      string
	AppliedAt time.Time
}

// appliedMigration - строка schema_migrations.
type appliedMigration struct {
	version   int64
	name      string
	checksum  string
	appliedAt time.Time
}

// Migrations возвращает встроенный в бинарный файл набор миграций по
// возрастанию версии.
func Migrations() ([]Migration, error) {
	return LoadMigrations(embeddedMigrations, "migrations")
}

// LoadMigrations читает миграции из каталога dir файловой системы fsys и
// возвращает их по возрастанию версии. Каждая версия должна иметь оба файла
// up и down с одинаковым именем. Ошибка возвращается при файле с
// неподходящим именем, повторе версии, расхождении имён или отсутствии
// одного из направлений.
func LoadMigrations(fsys fs.FS, dir string) ([]Migration, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("postgres: read migrations: %w", err)
	}
	byVersion := map[int64]*Migration{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		m := migrationFile.FindStringSubmatch(e.Name())
		if m == nil {
			return nil, fmt.Errorf("postgres: unexpected migration file %q", e.Name())
		}
		version, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil || version <= 0 {
			return nil, fmt.Errorf("postgres: invalid migration version in %q", e.Name())
		}
		body, err := fs.ReadFile(fsys, path.Join(dir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("postgres: read migration %q: %w", e.Name(), err)
		}
		text := strings.ReplaceAll(string(body), "\r\n", "\n")
		mig, ok := byVersion[version]
		if !ok {
			mig = &Migration{Version: version, Name: m[2]}
			byVersion[version] = mig
		}
		if mig.Name != m[2] {
			return nil, fmt.Errorf("postgres: migration %d has names %q and %q", version, mig.Name, m[2])
		}
		target := &mig.Up
		if m[3] == "down" {
			target = &mig.Down
		}
		if *target != "" {
			return nil, fmt.Errorf("postgres: duplicate %s migration %d", m[3], version)
		}
		if strings.TrimSpace(text) == "" {
			return nil, fmt.Errorf("postgres: empty migration file %q", e.Name())
		}
		*target = text
	}
	out := make([]Migration, 0, len(byVersion))
	for _, mig := range byVersion {
		if mig.Up == "" || mig.Down == "" {
			return nil, fmt.Errorf("postgres: migration %d_%s needs both up and down files", mig.Version, mig.Name)
		}
		sum := sha256.Sum256([]byte(mig.Up))
		mig.Checksum = hex.EncodeToString(sum[:])
		out = append(out, *mig)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	return out, nil
}

// Migrator применяет и откатывает набор миграций в базе пула pool. Каждый
// вызов Up или Down выполняется одной транзакцией под рекомендательной
// блокировкой migrationLockKey: при ошибке схема остаётся в исходном
// состоянии, конкурентные вызовы выполняются по очереди. Таблица
// schema_migrations создаётся в первой схеме search_path.
type Migrator struct {
	pool       *pgxpool.Pool
	migrations []Migration
}

// NewMigrator возвращает Migrator для пула pool и набора migrations
// (обычно результат Migrations). Набор копируется и упорядочивается по
// версии.
func NewMigrator(pool *pgxpool.Pool, migrations []Migration) *Migrator {
	ms := append([]Migration(nil), migrations...)
	sort.Slice(ms, func(i, j int) bool { return ms[i].Version < ms[j].Version })
	return &Migrator{pool: pool, migrations: ms}
}

// Up применяет все неприменённые миграции по возрастанию версии вместе с
// записями в schema_migrations и возвращает применённые (пустой список, если
// схема актуальна). ErrMigrationDrift - если база содержит неизвестную или
// изменённую миграцию; ошибка SQL откатывает весь вызов.
func (m *Migrator) Up(ctx context.Context) ([]Migration, error) {
	var done []Migration
	err := m.locked(ctx, func(tx pgx.Tx, applied []appliedMigration) error {
		if err := m.checkDrift(applied); err != nil {
			return err
		}
		have := map[int64]bool{}
		for _, a := range applied {
			have[a.version] = true
		}
		for _, mig := range m.migrations {
			if have[mig.Version] {
				continue
			}
			if _, err := tx.Exec(ctx, mig.Up); err != nil {
				return fmt.Errorf("apply %04d_%s: %w", mig.Version, mig.Name, err)
			}
			if _, err := tx.Exec(ctx, insertAppliedSQL, mig.Version, mig.Name, mig.Checksum); err != nil {
				return fmt.Errorf("record %04d_%s: %w", mig.Version, mig.Name, err)
			}
			done = append(done, mig)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("postgres: migrate up: %w", err)
	}
	return done, nil
}

// Down откатывает steps последних применённых миграций (steps >= 1, не
// больше числа применённых) по убыванию версии и возвращает откаченные.
// ErrInvalidInput - при steps < 1; ErrMigrationDrift - если откатываемой
// миграции нет во встроенном наборе или она изменена.
func (m *Migrator) Down(ctx context.Context, steps int) ([]Migration, error) {
	if steps < 1 {
		return nil, invalid("down steps %d must be at least 1", steps)
	}
	var done []Migration
	err := m.locked(ctx, func(tx pgx.Tx, applied []appliedMigration) error {
		if err := m.checkDrift(applied); err != nil {
			return err
		}
		for i := len(applied) - 1; i >= 0 && len(done) < steps; i-- {
			mig, _ := m.find(applied[i].version)
			if _, err := tx.Exec(ctx, mig.Down); err != nil {
				return fmt.Errorf("revert %04d_%s: %w", mig.Version, mig.Name, err)
			}
			if _, err := tx.Exec(ctx, deleteAppliedSQL, mig.Version); err != nil {
				return fmt.Errorf("unrecord %04d_%s: %w", mig.Version, mig.Name, err)
			}
			done = append(done, mig)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("postgres: migrate down: %w", err)
	}
	return done, nil
}

// Status возвращает состояние каждой встроенной миграции по возрастанию
// версии; в пустой базе создаёт только таблицу schema_migrations.
// ErrMigrationDrift - если база содержит неизвестную или изменённую
// миграцию.
func (m *Migrator) Status(ctx context.Context) ([]MigrationStatus, error) {
	var out []MigrationStatus
	err := m.locked(ctx, func(_ pgx.Tx, applied []appliedMigration) error {
		if err := m.checkDrift(applied); err != nil {
			return err
		}
		at := map[int64]time.Time{}
		for _, a := range applied {
			at[a.version] = a.appliedAt
		}
		for _, mig := range m.migrations {
			out = append(out, MigrationStatus{Version: mig.Version, Name: mig.Name, AppliedAt: at[mig.Version]})
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("postgres: migrate status: %w", err)
	}
	return out, nil
}

// locked открывает транзакцию, берёт блокировку migrationLockKey, создаёт
// schema_migrations при отсутствии и вызывает fn с применёнными миграциями
// по возрастанию версии. Транзакция фиксируется, если fn вернула nil.
func (m *Migrator) locked(ctx context.Context, fn func(pgx.Tx, []appliedMigration) error) error {
	return pgx.BeginTxFunc(ctx, m.pool, readCommitted, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", migrationLockKey); err != nil {
			return fmt.Errorf("lock: %w", err)
		}
		if _, err := tx.Exec(ctx, createSchemaMigrationsSQL); err != nil {
			return fmt.Errorf("create schema_migrations: %w", err)
		}
		rows, err := tx.Query(ctx, selectAppliedSQL)
		if err != nil {
			return fmt.Errorf("read schema_migrations: %w", err)
		}
		applied, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (appliedMigration, error) {
			var a appliedMigration
			err := row.Scan(&a.version, &a.name, &a.checksum, &a.appliedAt)
			a.appliedAt = a.appliedAt.UTC()
			return a, err
		})
		if err != nil {
			return fmt.Errorf("read schema_migrations: %w", err)
		}
		return fn(tx, applied)
	})
}

// checkDrift сверяет применённые миграции applied со встроенным набором и
// возвращает ErrMigrationDrift при неизвестной версии или другой
// контрольной сумме.
func (m *Migrator) checkDrift(applied []appliedMigration) error {
	for _, a := range applied {
		mig, ok := m.find(a.version)
		if !ok {
			return fmt.Errorf("%w: database has migration %04d_%s unknown to this build", ErrMigrationDrift, a.version, a.name)
		}
		if mig.Checksum != a.checksum {
			return fmt.Errorf("%w: migration %04d_%s checksum %s differs from applied %s", ErrMigrationDrift, a.version, a.name, mig.Checksum, a.checksum)
		}
	}
	return nil
}

// find возвращает встроенную миграцию версии version; второе значение
// false, если её нет в наборе.
func (m *Migrator) find(version int64) (Migration, bool) {
	for _, mig := range m.migrations {
		if mig.Version == version {
			return mig, true
		}
	}
	return Migration{}, false
}
