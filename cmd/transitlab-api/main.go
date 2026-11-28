// Команда transitlab-api запускает HTTP- и WebSocket-сервис Transit Lab:
// бизнес-ядро (internal/engine) с опубликованным планом (-plan) и политикой
// зачёта, обработчик API (internal/api) с ключами доступа из файла (-keys)
// и периодический перевод рейсов в FINISHED по плановому окончанию
// (-advance-every). Хранилища по умолчанию находятся в памяти процесса;
// при сборке с тегом postgres и заданной строке подключения (-database-url
// или DATABASE_URL) используются хранилища PostgreSQL. По сигналу SIGINT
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
)

func main() {
	cfg := config{}
	flag.StringVar(&cfg.Listen, "listen", "127.0.0.1:8080", "адрес HTTP-сервиса")
	flag.StringVar(&cfg.PlanPath, "plan", "", "JSON опубликованного плана domain.Plan")
	flag.StringVar(&cfg.KeysPath, "keys", "", "JSON ключей доступа: {\"<ключ>\": {\"role\": \"viewer|dispatcher|ingest\", \"tenant_id\": \"...\", \"source_id\": \"...\"}}")
	flag.StringVar(&cfg.TenantID, "tenant", "default", "арендатор плана")
	flag.StringVar(&cfg.PolicyID, "policy-id", "default", "идентификатор политики зачёта")
	flag.Float64Var(&cfg.ThresholdM, "threshold", 100, "порог схода с трассы, м (строго больше)")
	flag.IntVar(&cfg.HoldS, "hold", 15, "минимальная длительность схода, с")
	flag.IntVar(&cfg.FinalizeGraceS, "finalize-grace", -1, "допуск перевода рейса в FINISHED после планового окончания, с; -1 - из политики по умолчанию")
	flag.Var(&cfg.SourceTZ, "source-tz", "часовой пояс DeviceTime источника формата ctrl-csv-row: source=UTC, source=+05:00 или source=<IANA>; можно повторять")
	flag.Var(&cfg.DevicePatterns, "device-patterns", "варианты маршрута, рейсы которых без VehicleID обслуживает устройство: device=pattern1,pattern2 или device=*; можно повторять")
	flag.DurationVar(&cfg.AdvanceEvery, "advance-every", 30*time.Second, "период перевода рейсов в FINISHED; 0 - выключено")
	flag.DurationVar(&cfg.ShutdownTimeout, "shutdown-timeout", 10*time.Second, "срок корректного завершения")
	flag.StringVar(&cfg.DatabaseURL, "database-url", os.Getenv("DATABASE_URL"), "строка подключения PostgreSQL; пусто - хранилища в памяти")
	flag.BoolVar(&cfg.Migrate, "migrate", false, "применить миграции схемы PostgreSQL перед запуском")
	flag.Parse()
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, cfg, logger, nil); err != nil {
		fmt.Fprintln(os.Stderr, "transitlab-api:", err)
		os.Exit(1)
	}
}
