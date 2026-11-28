package main

import (
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// pgxpoolConfig разбирает строку подключения databaseURL и задаёт
// наибольшее число соединений size.
func pgxpoolConfig(databaseURL string, size int) (*pgxpool.Config, error) {
	pcfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	pcfg.MaxConns = int32(size)
	return pcfg, nil
}
