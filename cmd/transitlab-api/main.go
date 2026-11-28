// Команда transitlab-api запускает HTTP- и WebSocket-сервис Transit Lab:
// бизнес-ядро (internal/engine) с опубликованным планом (-plan) и политикой
// зачёта, обработчик API (internal/api) с ключами доступа из файла (-keys)
// и периодический шаг ядра по времени (-advance-every): перевод рейсов в
// FINISHED по плановому окончанию и уведомления о ТС без данных дольше
// stale_after_s политики. Хранилища по умолчанию находятся в памяти процесса;
// при сборке с тегом postgres и заданной строке подключения (-database-url
// или DATABASE_URL) используются хранилища PostgreSQL. С -ingest-mode bus
// пачки телематики публикуются в NATS JetStream, а журнал, ревизии и
// завершение рейсов ведёт transitlab-ingest. С -web-dir сервис отдаёт
// собранный веб-клиент с того же адреса, что и API. По сигналу SIGINT
// или SIGTERM сервис прекращает приём запросов и завершает работу в
// пределах -shutdown-timeout. Без обратного прокси адрес -listen должен
// указывать на 127.0.0.1.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"transitlab/internal/api"
)

func main() {
	cfg := config{}
	fs := newFlags(&cfg)
	if err := fs.Parse(os.Args[1:]); err != nil {
		os.Exit(2)
	}
	connFromEnv(&cfg, os.Getenv)
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, cfg, logger, nil); err != nil {
		fmt.Fprintln(os.Stderr, "transitlab-api:", err)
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
	fs.StringVar(&cfg.Listen, "listen", "127.0.0.1:8080", "адрес HTTP-сервиса")
	fs.StringVar(&cfg.PlanPath, "plan", "", "JSON опубликованного плана domain.Plan")
	fs.StringVar(&cfg.KeysPath, "keys", "", "JSON ключей доступа: {\"<ключ> или sha256:<hex SHA-256 ключа>\": {\"role\": \"dispatcher|manager|engineer|ingest\", \"tenant_id\": \"...\", \"source_id\": \"...\", \"devices\": [\"BUS-1\", \"SYN-V*\"], \"name\": \"...\"}}; ключ ingest обязан иметь source_id и devices ([\"*\"] - любое устройство), viewer - прежнее имя manager")
	fs.StringVar(&cfg.TenantID, "tenant", "default", "арендатор плана")
	fs.StringVar(&cfg.PolicyID, "policy-id", "default", "идентификатор политики зачёта")
	fs.Float64Var(&cfg.ThresholdM, "threshold", 100, "порог схода с трассы, м (строго больше)")
	fs.IntVar(&cfg.HoldS, "hold", 15, "минимальная длительность схода, с")
	fs.IntVar(&cfg.FinalizeGraceS, "finalize-grace", -1, "допуск перевода рейса в FINISHED после планового окончания, с; -1 - из политики по умолчанию")
	fs.Var(&cfg.SourceTZ, "source-tz", "часовой пояс DeviceTime источника формата ctrl-csv-row: source=UTC, source=+05:00 или source=<IANA>; можно повторять")
	fs.Var(&cfg.DevicePatterns, "device-patterns", "варианты маршрута, рейсы которых без VehicleID обслуживает устройство: device=pattern1,pattern2 или device=*; можно повторять")
	fs.Float64Var(&cfg.KinematicMarginS, "kinematic-margin", 0, "запас истории устройства вокруг окна рейса для кинематического фильтра, с; 0 - по умолчанию ядра (5 x 120 с), отрицательное - без запаса")
	fs.DurationVar(&cfg.AdvanceEvery, "advance-every", defaultAdvanceEvery, "период шага ядра по времени: перевод рейсов в FINISHED и уведомления о ТС без данных (stale); 0 - выключено")
	fs.DurationVar(&cfg.ShutdownTimeout, "shutdown-timeout", 10*time.Second, "срок корректного завершения")
	fs.StringVar(&cfg.DatabaseURL, "database-url", "", "строка подключения PostgreSQL; пусто - переменная окружения DATABASE_URL, без неё - хранилища в памяти")
	fs.BoolVar(&cfg.Migrate, "migrate", false, "применить миграции схемы PostgreSQL перед запуском")
	fs.StringVar(&cfg.WebDir, "web-dir", os.Getenv("TRANSITLAB_WEB_DIR"), "каталог собранного веб-клиента (web/dist); пусто - клиент не обслуживается")
	fs.StringVar(&cfg.IngestMode, "ingest-mode", ingestModeEngine, "режим приёма телематики: engine - ядро этого процесса; bus - публикация в NATS JetStream для transitlab-ingest (нужны -nats-url и -database-url)")
	fs.StringVar(&cfg.NatsURL, "nats-url", "", "адрес NATS для -ingest-mode bus без учётных данных, например nats://127.0.0.1:4222; пусто - переменная окружения NATS_URL; пользователь и пароль - только переменные NATS_USER и NATS_PASSWORD (или файл NATS_CREDS)")
	fs.Var(&cfg.AllowedOrigins, "allowed-origin", "хост другого адреса веб-клиента, которому браузер разрешает запросы к API и WebSocket (CORS), например dispatch.example.ru или *.example.ru; можно повторять; по умолчанию - только собственный адрес")
	fs.Float64Var(&cfg.RateLimit, "rate-limit", api.DefaultRateLimit, "допустимая частота запросов одного ключа в секунду; сверх неё - 429 с Retry-After; 0 - без ограничения")
	fs.IntVar(&cfg.RateBurst, "rate-burst", api.DefaultRateBurst, "наибольший всплеск запросов одного ключа сверх частоты -rate-limit")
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
