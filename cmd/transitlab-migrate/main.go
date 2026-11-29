// Команда transitlab-migrate применяет, откатывает и показывает миграции
// схемы PostgreSQL/PostGIS Transit Lab, встроенные в бинарный файл,
// проверяет хеш-цепочки ревизий вердиктов и задаёт срок хранения треков.
//
// Использование:
//
//	transitlab-migrate [-database-url URL] [-timeout 2m] up
//	transitlab-migrate [-database-url URL] down [-steps 1]
//	transitlab-migrate [-database-url URL] status
//	transitlab-migrate [-database-url URL] verify [-tenant T] [-trip ID]
//	transitlab-migrate [-database-url URL] retention [-days N -by NAME]
//
// Строка подключения берётся из флага -database-url, иначе из переменной
// окружения DATABASE_URL. up применяет все неприменённые миграции, down
// откатывает -steps последних, status печатает состояние каждой версии
// (каждая из этих команд выполняется одной транзакцией под
// рекомендательной блокировкой). verify проверяет хеш-цепочки ревизий
// (бэклог 22: изменённый байт ревизии, разрыв prev_sha256, предварительная
// ревизия после окончательной) арендатора -tenant и рейса -trip (пусто -
// все) и печатает нарушения. retention печатает действующий срок хранения
// треков, а с -days записывает новый (0 - без срока, иначе не меньше 365
// суток) от имени -by; удаления по сроку нет. Код выхода: 0 - успех, 1 -
// ошибка выполнения или найденные нарушения цепочек, 2 - ошибка аргументов.
package main

import (
	"context"
	"errors"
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

// options - разобранные аргументы команды: команда, строка подключения,
// число откатываемых миграций, отбор проверки цепочек, срок хранения
// (отрицательный - не задан) и его автор, предельное время выполнения.
type options struct {
	command string
	dbURL   string
	steps   int
	tenant  string
	trip    string
	days    int
	by      string
	timeout time.Duration
}

// errChainBreaks возвращается командой verify, если найдены нарушения
// хеш-цепочек: код выхода 1, как у ошибки выполнения.
var errChainBreaks = errors.New("revision chains have breaks")

// run разбирает аргументы args (флаги допускаются до и после команды),
// подключается к базе по -database-url или envURL, выполняет команду и
// печатает результат в stdout, ошибки - в stderr. Строка подключения из
// окружения не служит значением флага по умолчанию, поэтому справка и
// ошибка разбора флагов не печатают пароль. Возвращает код выхода.
func run(args []string, envURL string, stdout, stderr io.Writer) int {
	o, code := parse(args, stderr)
	if code != 0 {
		return code
	}
	if o.dbURL == "" {
		o.dbURL = envURL
	}
	if o.dbURL == "" {
		fmt.Fprintln(stderr, "transitlab-migrate: set -database-url or DATABASE_URL")
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), o.timeout)
	defer cancel()
	if err := execute(ctx, o, stdout); err != nil {
		fmt.Fprintln(stderr, "transitlab-migrate:", err)
		return 1
	}
	return 0
}

// parse разбирает аргументы и проверяет их сочетание с командой;
// возвращает 2 при ошибке аргументов (сообщение уже напечатано в stderr).
func parse(args []string, stderr io.Writer) (options, int) {
	o := options{}
	fs := flag.NewFlagSet("transitlab-migrate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&o.dbURL, "database-url", "", "строка подключения PostgreSQL; пусто - переменная окружения DATABASE_URL")
	fs.IntVar(&o.steps, "steps", 1, "число откатываемых миграций для down")
	fs.StringVar(&o.tenant, "tenant", "", "арендатор для verify; пусто - все")
	fs.StringVar(&o.trip, "trip", "", "рейс для verify; пусто - все")
	fs.IntVar(&o.days, "days", -1, "новый срок хранения треков для retention, сутки: 0 - без срока, иначе не меньше 365")
	fs.StringVar(&o.by, "by", "", "кто задаёт срок хранения (обязателен с -days)")
	fs.DurationVar(&o.timeout, "timeout", 2*time.Minute, "предельное время выполнения команды")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: transitlab-migrate [-database-url URL] [-timeout D] up|down [-steps N]|status|verify [-tenant T] [-trip ID]|retention [-days N -by NAME]")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return o, 2
	}
	if fs.NArg() < 1 {
		fs.Usage()
		return o, 2
	}
	o.command = fs.Arg(0)
	if err := fs.Parse(fs.Args()[1:]); err != nil {
		return o, 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(stderr, "transitlab-migrate: unexpected arguments %q\n", fs.Args())
		return o, 2
	}
	switch o.command {
	case "up", "status", "verify":
	case "down":
		if o.steps < 1 {
			fmt.Fprintln(stderr, "transitlab-migrate: -steps must be at least 1")
			return o, 2
		}
	case "retention":
		if o.days >= 0 && (!postgres.ValidRetentionDays(o.days) || o.by == "") {
			fmt.Fprintf(stderr, "transitlab-migrate: -days must be 0 (no limit) or at least %d, and -by must name who sets it\n", postgres.MinRetentionDays)
			return o, 2
		}
	default:
		fmt.Fprintf(stderr, "transitlab-migrate: unknown command %q\n", o.command)
		fs.Usage()
		return o, 2
	}
	return o, 0
}

// execute подключается к базе и выполняет команду o.command, печатая
// затронутые версии, нарушения цепочек или настройку хранения в out.
// Возвращает ошибку подключения, миграции или errChainBreaks.
func execute(ctx context.Context, o options, out io.Writer) error {
	migrations, err := postgres.Migrations()
	if err != nil {
		return err
	}
	pool, err := postgres.Open(ctx, o.dbURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	m := postgres.NewMigrator(pool, migrations)
	switch o.command {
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
		done, err := m.Down(ctx, o.steps)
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
	case "verify":
		return verify(ctx, postgres.New(pool), o, out)
	case "retention":
		return retention(ctx, postgres.New(pool), o, out)
	}
	return nil
}

// verify проверяет хеш-цепочки ревизий и печатает итог и нарушения;
// errChainBreaks - найдено хотя бы одно нарушение.
func verify(ctx context.Context, st *postgres.Store, o options, out io.Writer) error {
	rep, err := st.VerifyChains(ctx, o.tenant, o.trip)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "chains %d, revisions %d, verified %d, without hash %d, breaks %d\n",
		rep.Trips, rep.Revisions, rep.Verified, rep.Legacy, len(rep.Breaks))
	for _, b := range rep.Breaks {
		fmt.Fprintf(out, "break %s/%s revision %d: %s\n", b.TenantID, b.TripID, b.Revision, b.Reason)
	}
	if len(rep.Breaks) > 0 {
		return errChainBreaks
	}
	return nil
}

// retention печатает действующий срок хранения или, при o.days >= 0,
// записывает новый.
func retention(ctx context.Context, st *postgres.Store, o options, out io.Writer) error {
	r, err := st.Retention(ctx)
	if o.days >= 0 {
		r, err = st.SetRetention(ctx, o.days, o.by)
	}
	if err != nil {
		return err
	}
	switch {
	case r.SetAt.IsZero():
		fmt.Fprintf(out, "track retention %d days (default, not set)\n", r.Days)
	case r.Days == 0:
		fmt.Fprintf(out, "track retention unlimited, set by %s at %s\n", r.SetBy, r.SetAt.Format(time.RFC3339))
	default:
		fmt.Fprintf(out, "track retention %d days, set by %s at %s\n", r.Days, r.SetBy, r.SetAt.Format(time.RFC3339))
	}
	return nil
}
