//go:build !postgres

package main

import (
	"context"
	"fmt"
	"log/slog"
)

// openStores возвращает хранилища памяти ядра. Сборка без тега postgres не
// подключает PostgreSQL: заданная строка подключения - ошибка errConfig,
// чтобы сервис не работал молча без долговременного хранения.
func openStores(_ context.Context, cfg config, _ *slog.Logger) (storeSet, error) {
	if cfg.DatabaseURL != "" {
		return storeSet{}, fmt.Errorf("%w: -database-url is set, but this binary is built without PostgreSQL support (build with -tags postgres)", errConfig)
	}
	if cfg.Migrate {
		return storeSet{}, fmt.Errorf("%w: -migrate requires -database-url", errConfig)
	}
	return storeSet{Close: func() {}, Kind: "memory"}, nil
}
