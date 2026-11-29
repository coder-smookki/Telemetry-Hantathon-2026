// Команда transitlab-ingest - рабочий процесс долговременного приёма
// телематики Transit Lab: читает полосы live и late потока сырья NATS
// JetStream (internal/bus) долговременными pull-потребителями, пишет каждую
// пачку одной транзакцией PostgreSQL (сырьё, журнал дедупликации, новые
// наблюдения и долговременная работа пересчёта), передаёт её ядру
// (internal/engine) с хранилищами PostgreSQL и подтверждает сообщения
// брокеру только после фиксации. Повторная доставка устраняется журналом;
// неразбираемые и «ядовитые» сообщения уходят в поток мёртвых писем. При
// запуске пересчитывается вся оставшаяся работа (восстановление после
// падения), затем периодически - зависшая работа; рейсы переводятся в
// FINISHED по плановому окончанию; outbox ревизий ретранслируется в поток
// событий для экземпляров API.
//
// Использование:
//
//	transitlab-ingest -plan plan.json -database-url URL -nats-url URL [-migrate] [-stats-out stats.json]
//
// Строки подключения можно задать переменными DATABASE_URL и NATS_URL;
// учётные данные NATS - только переменными NATS_USER и NATS_PASSWORD или
// NATS_CREDS (пользователь рабочего процесса с минимальными правами, см.
// deploy/nats/nats.conf), не в адресе. По
// сигналу SIGINT или SIGTERM процесс прекращает чтение, завершает начатые
// пачки и пишет отчёт. Код выхода: 0 - успех, 1 - ошибка, 75 - внедрённый
// сбой (-fault-exit-after-commit, -fault-exit-after-ingest).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"transitlab/internal/bus"
	"transitlab/internal/domain"
	"transitlab/internal/ports"
	"transitlab/internal/store/postgres"
)

// exitProcess завершает процесс с кодом; точка внедрения сбоя вызывает её
// без отложенных действий, как при падении.
var exitProcess = os.Exit

func main() {
	cfg := defaultConfig()
	fs := newFlags(&cfg)
	if err := fs.Parse(os.Args[1:]); err != nil {
		os.Exit(2)
	}
	connFromEnv(&cfg, os.Getenv)
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, cfg, logger); err != nil {
		fmt.Fprintln(os.Stderr, "transitlab-ingest:", err)
		os.Exit(1)
	}
}

// newFlags регистрирует флаги команды для настроек cfg в новом наборе с
// выходом при ошибке разбора. Строки подключения (-database-url,
// -nats-url) не имеют значений по умолчанию из окружения: справка и
// сообщение об ошибке флага печатают значения по умолчанию, и пароль из
// DATABASE_URL или NATS_URL попал бы в stderr и журналы контейнера.
// Переменные окружения применяет connFromEnv после разбора.
func newFlags(cfg *config) *flag.FlagSet {
	fs := flag.NewFlagSet(os.Args[0], flag.ExitOnError)
	fs.StringVar(&cfg.PlanPath, "plan", "", "JSON опубликованного плана domain.Plan")
	fs.StringVar(&cfg.OrderPath, "order", "", "JSON суточного наряда {\"service_date\": ..., \"assignments\": [...], \"bindings\": [...]}: назначения ТС рейсам и выходам и привязки устройств загружаются при запуске (повтор того же наряда ничего не меняет)")
	fs.StringVar(&cfg.TenantID, "tenant", cfg.TenantID, "арендатор плана")
	fs.StringVar(&cfg.PolicyID, "policy-id", cfg.PolicyID, "идентификатор политики зачёта")
	fs.IntVar(&cfg.PolicyVersion, "policy-version", cfg.PolicyVersion, "версия политики в реестре политик: другие настройки под той же парой идентификатора и версии отклоняют запуск, для новых настроек увеличьте версию")
	fs.IntVar(&cfg.CorrectionHorizonDays, "correction-horizon-days", cfg.CorrectionHorizonDays, "горизонт исправлений региона в сутках после конца даты суточного наряда (1-31): после него пересчёт запускает только инженер с причиной")
	fs.Float64Var(&cfg.ThresholdM, "threshold", cfg.ThresholdM, "порог схода с трассы, м (строго больше)")
	fs.IntVar(&cfg.HoldS, "hold", cfg.HoldS, "минимальная длительность схода, с")
	fs.IntVar(&cfg.FinalizeGraceS, "finalize-grace", cfg.FinalizeGraceS, "допуск перевода рейса в FINISHED после планового окончания, с; -1 - из политики по умолчанию")
	fs.Var(&cfg.SourceTZ, "source-tz", "часовой пояс DeviceTime источника формата ctrl-csv-row: source=UTC, source=+05:00 или source=<IANA>; можно повторять")
	fs.Var(&cfg.DevicePatterns, "device-patterns", "варианты маршрута, рейсы которых без VehicleID обслуживает устройство: device=pattern1,pattern2 или device=*; можно повторять")
	fs.StringVar(&cfg.DatabaseURL, "database-url", "", "строка подключения PostgreSQL; пусто - переменная окружения DATABASE_URL")
	fs.StringVar(&cfg.NatsURL, "nats-url", "", "адрес NATS, например nats://127.0.0.1:4222; пусто - переменная окружения NATS_URL")
	fs.BoolVar(&cfg.Migrate, "migrate", false, "применить миграции схемы перед запуском")
	fs.IntVar(&cfg.PoolSize, "pool", cfg.PoolSize, "наибольшее число соединений с PostgreSQL")
	fs.IntVar(&cfg.Batch, "batch", cfg.Batch, "наибольший размер пачки одной транзакции")
	fs.DurationVar(&cfg.Linger, "linger", cfg.Linger, "ожидание дополнения неполной пачки")
	fs.IntVar(&cfg.LiveWorkers, "live-workers", cfg.LiveWorkers, "параллельные обработчики полосы live")
	fs.IntVar(&cfg.LateWorkers, "late-workers", cfg.LateWorkers, "параллельные обработчики полосы late (досылка)")
	fs.DurationVar(&cfg.AckWait, "ack-wait", cfg.AckWait, "срок подтверждения сообщения брокеру до повторной доставки")
	fs.IntVar(&cfg.MaxAckPending, "max-ack-pending", cfg.MaxAckPending, "наибольшее число неподтверждённых сообщений потребителя полосы")
	fs.Int64Var(&cfg.RawMaxBytes, "raw-max-bytes", cfg.RawMaxBytes, "предел объёма потока сырья, байт (DiscardNew)")
	fs.DurationVar(&cfg.RawMaxAge, "raw-max-age", cfg.RawMaxAge, "срок хранения необработанных сообщений потока сырья; 0 - без срока (объём ограничивает -raw-max-bytes)")
	fs.IntVar(&cfg.IsolateAfter, "isolate-after", cfg.IsolateAfter, "число доставок сбойного сообщения до отправки в мёртвые письма")
	fs.DurationVar(&cfg.AdvanceEvery, "advance-every", cfg.AdvanceEvery, "период перевода рейсов в FINISHED; 0 - выключено")
	fs.DurationVar(&cfg.DrainEvery, "drain-every", cfg.DrainEvery, "период подбора зависшей работы; 0 - выключено")
	fs.DurationVar(&cfg.DrainAge, "drain-age", cfg.DrainAge, "возраст работы, после которого она считается зависшей")
	fs.BoolVar(&cfg.Relay, "relay", cfg.Relay, "ретранслировать outbox ревизий в поток событий")
	fs.DurationVar(&cfg.RelayEvery, "relay-every", cfg.RelayEvery, "период ретрансляции outbox")
	fs.DurationVar(&cfg.RelayTimeout, "relay-timeout", cfg.RelayTimeout, "срок публикации страницы outbox вне транзакции: без подтверждения брокера за этот срок сообщения публикуются повторно")
	fs.StringVar(&cfg.StatsOut, "stats-out", "", "файл JSON-отчёта (счётчики, задержки p50/p95/p99)")
	fs.DurationVar(&cfg.StatsEvery, "stats-every", cfg.StatsEvery, "период записи отчёта и строки журнала")
	fs.DurationVar(&cfg.ShutdownTimeout, "shutdown-timeout", cfg.ShutdownTimeout, "срок завершения начатой пачки")
	fs.IntVar(&cfg.FaultExitAfterCommit, "fault-exit-after-commit", 0, "внедрение сбоя: выход с кодом 75 после N-й фиксации пачки, до пересчёта и ACK")
	fs.IntVar(&cfg.FaultExitAfterIngest, "fault-exit-after-ingest", 0, "внедрение сбоя: выход с кодом 75 после N-го пересчёта, до ACK")
	return fs
}

// connFromEnv заполняет незаданные флагами строки подключения cfg из
// переменных окружения DATABASE_URL и NATS_URL (getenv).
func connFromEnv(cfg *config, getenv func(string) string) {
	if cfg.DatabaseURL == "" {
		cfg.DatabaseURL = getenv("DATABASE_URL")
	}
	if cfg.NatsURL == "" {
		cfg.NatsURL = getenv("NATS_URL")
	}
}

// defaultConfig возвращает настройки по умолчанию (стартовые, не
// измеренные): пачка 128 и ожидание 5 мс, 4 обработчика live и 16 досылки,
// AckWait 30 с, MaxAckPending 8192, 32 соединения с базой, политика версии
// 1 с горизонтом исправлений 7 суток, срок публикации outbox 10 с.
func defaultConfig() config {
	topo := bus.DefaultTopology()
	return config{
		TenantID: "default", PolicyID: "default", PolicyVersion: 1, ThresholdM: 100, HoldS: 15, FinalizeGraceS: -1,
		CorrectionHorizonDays: domain.DefaultCorrectionHorizonDays, RelayTimeout: postgres.DefaultRelayPublishTimeout,
		PoolSize: 32, Batch: 128, Linger: 5 * time.Millisecond, LiveWorkers: 4, LateWorkers: 16,
		AckWait: topo.AckWait, MaxAckPending: topo.MaxAckPending, RawMaxBytes: topo.RawMaxBytes, RawMaxAge: topo.RawMaxAge,
		IsolateAfter: 3, AdvanceEvery: 30 * time.Second, DrainEvery: 10 * time.Second, DrainAge: 2 * time.Minute,
		Relay: true, RelayEvery: 200 * time.Millisecond, StatsEvery: 10 * time.Second, ShutdownTimeout: 30 * time.Second,
	}
}

// topology возвращает настройки потоков и потребителей из cfg.
func (c config) topology() bus.Topology {
	t := bus.DefaultTopology()
	t.AckWait, t.MaxAckPending, t.RawMaxBytes, t.RawMaxAge = c.AckWait, c.MaxAckPending, c.RawMaxBytes, c.RawMaxAge
	return t
}

// run проверяет настройки, подключается к NATS с учётными данными из
// окружения (bus.AuthOptions) и приставкой ответов bus.InboxIngest и к
// PostgreSQL, при cfg.Migrate применяет миграции, создаёт потоки (мёртвые
// письма хранятся не меньше срока хранения треков из настроек хранилища)
// и потребителей, регистрирует политику в реестре политик (та же пара
// идентификатора и версии с другим содержанием - отказ запуска,
// stream-05), загружает файл наряда (cfg.OrderPath) через ядро и
// выполняет рабочий процесс до отмены ctx.
func run(ctx context.Context, cfg config, logger *slog.Logger) error {
	if err := cfg.validate(); err != nil {
		return err
	}
	auth, err := bus.AuthOptions(cfg.NatsURL, os.Getenv)
	if err != nil {
		return err
	}
	opts := append([]nats.Option{nats.Name("transitlab-ingest"), nats.CustomInboxPrefix(bus.InboxIngest), nats.MaxReconnects(-1), nats.ReconnectWait(time.Second)}, auth...)
	nc, err := nats.Connect(cfg.NatsURL, opts...)
	if err != nil {
		return fmt.Errorf("connect nats: %w", err)
	}
	defer nc.Close()
	js, err := jetstream.New(nc, jetstream.WithPublishAsyncMaxPending(4096), jetstream.WithPublishAsyncTimeout(cfg.RelayTimeout))
	if err != nil {
		return err
	}
	st, closeDB, err := openStore(ctx, cfg, logger)
	if err != nil {
		return err
	}
	defer closeDB()
	topo, err := retainedTopology(ctx, cfg, st, logger)
	if err != nil {
		return err
	}
	if err := bus.Setup(ctx, js, topo); err != nil {
		return err
	}
	w, err := newWorker(cfg, logger, st, js, topo)
	if err != nil {
		return err
	}
	if err := registerPolicy(ctx, st, w.pol, logger); err != nil {
		return err
	}
	if cfg.OrderPath != "" {
		order, err := readOrder(cfg.OrderPath)
		if err != nil {
			return err
		}
		res, err := loadOrder(ctx, w.eng, st, w.tenant, order)
		if err != nil {
			return err
		}
		logger.Info("daily order loaded", "order", cfg.OrderPath, "assigned", res.Assigned, "skipped_assignments", res.SkippedAssignments,
			"bound", res.Bound, "skipped_bindings", res.SkippedBindings, "revised", len(res.Revised), "pending", len(res.Pending))
	}
	logger.Info("transitlab-ingest started", "instance", w.instance, "trips", len(w.byDevice), "batch", cfg.Batch,
		"live_workers", cfg.LiveWorkers, "late_workers", cfg.LateWorkers, "relay", cfg.Relay,
		"policy_id", w.pol.PolicyID, "policy_version", w.pol.Version, "correction_horizon_days", w.pol.CorrectionHorizonDays)
	err = w.run(ctx)
	logger.Info("transitlab-ingest stopped", "error", err)
	return err
}

// retainedTopology возвращает топологию потоков по cfg, в которой мёртвые
// письма хранятся не меньше срока хранения треков из настроек хранилища
// st (0 - без срока): письмо - сырьё сообщения, которое не дошло до базы.
func retainedTopology(ctx context.Context, cfg config, st *postgres.Store, logger *slog.Logger) (bus.Topology, error) {
	topo := cfg.topology()
	ret, err := st.Retention(ctx)
	if err != nil {
		return bus.Topology{}, err
	}
	topo.DeadMaxAge = time.Duration(ret.Days) * 24 * time.Hour
	logger.Info("track retention", "days", ret.Days, "set_by", ret.SetBy, "dead_letter_max_age", topo.DeadMaxAge.String())
	return topo, nil
}

// registerPolicy записывает политику pol в реестр политик st и
// возвращает ошибку errConfig с подсказкой, если та же пара (PolicyID,
// Version) уже записана с другим содержанием: перезапуск с другими
// настройками под той же версией переписал бы окончательные вердикты.
func registerPolicy(ctx context.Context, st ports.PolicyRegistry, pol domain.Policy, logger *slog.Logger) error {
	rec, created, err := st.RegisterPolicy(ctx, pol)
	if errors.Is(err, ports.ErrPolicyConflict) {
		return fmt.Errorf("%w: %w; start with a new -policy-version for changed settings", errConfig, err)
	}
	if err != nil {
		return fmt.Errorf("register policy: %w", err)
	}
	logger.Info("policy registered", "policy_id", rec.PolicyID, "policy_version", rec.Version, "policy_sha256", rec.SHA256,
		"new", created, "registered_at", rec.RegisteredAt)
	return nil
}

// openStore открывает пул PostgreSQL на cfg.PoolSize соединений, при
// cfg.Migrate применяет встроенные миграции и возвращает хранилище с
// долговременной работой пересчёта и функцию закрытия пула.
func openStore(ctx context.Context, cfg config, logger *slog.Logger) (*postgres.Store, func(), error) {
	pcfg, err := pgxpoolConfig(cfg.DatabaseURL, cfg.PoolSize)
	if err != nil {
		return nil, nil, err
	}
	pool, err := postgres.OpenConfig(ctx, pcfg)
	if err != nil {
		return nil, nil, err
	}
	if cfg.Migrate {
		migs, err := postgres.Migrations()
		if err != nil {
			pool.Close()
			return nil, nil, err
		}
		applied, err := postgres.NewMigrator(pool, migs).Up(ctx)
		if err != nil {
			pool.Close()
			return nil, nil, fmt.Errorf("migrate: %w", err)
		}
		logger.Info("migrations applied", "count", len(applied))
	}
	return postgres.New(pool, postgres.WithDirtyRanges()), pool.Close, nil
}
