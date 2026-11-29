//go:build postgres

package main

import (
	"context"
	"fmt"
	"log/slog"

	"transitlab/internal/store/postgres"
)

// openStores возвращает хранилища PostgreSQL (включая наряд и реестр
// политик), если задана строка подключения cfg.DatabaseURL, иначе
// хранилища памяти (memoryStores). При cfg.Migrate
// перед запуском применяются встроенные миграции схемы. Готовность
// проверяется запросом ping к пулу. Ошибка возвращается при недоступной
// базе и сбое миграции; пул при этом закрывается.
func openStores(ctx context.Context, cfg config, logger *slog.Logger) (storeSet, error) {
	if cfg.DatabaseURL == "" {
		if cfg.Migrate {
			return storeSet{}, fmt.Errorf("%w: -migrate requires -database-url", errConfig)
		}
		return memoryStores(), nil
	}
	pool, err := postgres.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return storeSet{}, err
	}
	if cfg.Migrate {
		migrations, err := postgres.Migrations()
		if err != nil {
			pool.Close()
			return storeSet{}, err
		}
		applied, err := postgres.NewMigrator(pool, migrations).Up(ctx)
		if err != nil {
			pool.Close()
			return storeSet{}, fmt.Errorf("migrate: %w", err)
		}
		logger.Info("migrations applied", "count", len(applied))
	}
	st := postgres.New(pool)
	return storeSet{
		Ledger: st, Observations: st, Revisions: st, Zones: st, Audit: st, Beacons: st, Assignments: st, Policies: st,
		Ready:      func(ctx context.Context) error { return pool.Ping(ctx) },
		Close:      pool.Close,
		Kind:       "postgres",
		Persistent: true,
	}, nil
}
