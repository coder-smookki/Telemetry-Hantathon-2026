// Команда transitlab-migrate применяет, откатывает и показывает миграции
// схемы PostgreSQL/PostGIS Transit Lab, встроенные в бинарный файл.
//
// Использование:
//
//	transitlab-migrate [-database-url URL] [-timeout 2m] up
//	transitlab-migrate [-database-url URL] down [-steps 1]
//	transitlab-migrate [-database-url URL] status
//
// Строка подключения берётся из флага -database-url, иначе из переменной
// окружения DATABASE_URL. up применяет все неприменённые миграции, down
// откатывает -steps последних, status печатает состояние каждой версии.
// Каждая команда выполняется одной транзакцией под рекомендательной
// блокировкой. Код выхода: 0 - успех, 1 - ошибка выполнения, 2 - ошибка
// аргументов.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"transitlab/internal/store/postgres"
)

func main() {
	os.Exit(run(os.Args[1:], os.Getenv("DATABASE_URL"), os.Stdout, os.Stderr))
}

// run разбирает аргументы args (флаги допускаются до и после команды),
// подключается к базе по -database-url или envURL, выполняет команду и
// печатает результат в stdout, ошибки - в stderr. Строка подключения из
// окружения не служит значением флага по умолчанию, поэтому справка и
// ошибка разбора флагов не печатают пароль. Возвращает код выхода.
func run(args []string, envURL string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("transitlab-migrate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dbURL := fs.String("database-url", "", "строка подключения PostgreSQL; пусто - переменная окружения DATABASE_URL")
	steps := fs.Int("steps", 1, "число откатываемых миграций для down")
	timeout := fs.Duration("timeout", 2*time.Minute, "предельное время выполнения команды")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: transitlab-migrate [-database-url URL] [-timeout D] up|down [-steps N]|status")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() < 1 {
		fs.Usage()
		return 2
	}
	command := fs.Arg(0)
	if err := fs.Parse(fs.Args()[1:]); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(stderr, "transitlab-migrate: unexpected arguments %q\n", fs.Args())
		return 2
	}
	switch command {
	case "up", "status":
	case "down":
		if *steps < 1 {
			fmt.Fprintln(stderr, "transitlab-migrate: -steps must be at least 1")
			return 2
		}
	default:
		fmt.Fprintf(stderr, "transitlab-migrate: unknown command %q\n", command)
		fs.Usage()
		return 2
	}
	if *dbURL == "" {
		*dbURL = envURL
	}
	if *dbURL == "" {
		fmt.Fprintln(stderr, "transitlab-migrate: set -database-url or DATABASE_URL")
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	if err := execute(ctx, command, *dbURL, *steps, stdout); err != nil {
		fmt.Fprintln(stderr, "transitlab-migrate:", err)
		return 1
	}
	return 0
}

// execute подключается к базе databaseURL и выполняет команду command
// ("up", "down" с числом steps или "status"), печатая затронутые версии в
// out. Возвращает ошибку подключения или миграции.
func execute(ctx context.Context, command, databaseURL string, steps int, out io.Writer) error {
	migrations, err := postgres.Migrations()
	if err != nil {
		return err
	}
	pool, err := postgres.Open(ctx, databaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	m := postgres.NewMigrator(pool, migrations)
	switch command {
	case "up":
		done, err := m.Up(ctx)
		if err != nil {
			return err
		}
		for _, mig := range done {
			fmt.Fprintf(out, "applied %04d_%s\n", mig.Version, mig.Name)
		}
		if len(done) == 0 {
			fmt.Fprintln(out, "schema is up to date")
		}
	case "down":
		done, err := m.Down(ctx, steps)
		if err != nil {
			return err
		}
		for _, mig := range done {
			fmt.Fprintf(out, "reverted %04d_%s\n", mig.Version, mig.Name)
		}
		if len(done) == 0 {
			fmt.Fprintln(out, "nothing to revert")
		}
	case "status":
		status, err := m.Status(ctx)
		if err != nil {
			return err
		}
		for _, s := range status {
			state := "pending"
			if !s.AppliedAt.IsZero() {
				state = "applied " + s.AppliedAt.Format(time.RFC3339)
			}
			fmt.Fprintf(out, "%04d_%s %s\n", s.Version, s.Name, state)
		}
	}
	return nil
}
