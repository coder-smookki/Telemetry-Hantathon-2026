package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/engine"
)

// errConfig возвращается (в обёртке с подробностями) при недопустимых
// флагах и файлах настроек.
var errConfig = errors.New("transitlab-ingest: invalid configuration")

// config - настройки рабочего процесса из флагов. Batch - наибольший размер
// пачки одной транзакции, Linger - сколько ждать дополнения неполной пачки,
// LiveWorkers и LateWorkers - число параллельных обработчиков полос,
// IsolateAfter - число доставок, после которого сбойное сообщение
// обрабатывается отдельно (для поиска «ядовитого»), DrainEvery и DrainAge -
// период и возраст подбора зависшей работы, FaultExitAfterCommit и
// FaultExitAfterIngest - внедрение сбоя для проверки L09: завершить процесс
// кодом 75 после N-й фиксации пачки или N-го пересчёта до подтверждения
// брокеру (0 - выключено). PolicyVersion - версия политики в реестре
// политик (тот же идентификатор и версия с другими настройками - отказ
// запуска), CorrectionHorizonDays - горизонт исправлений региона в сутках
// (1-31), RelayTimeout - срок публикации страницы outbox, OrderPath - файл
// суточного наряда, который загружается в ядро при запуске.
type config struct {
	PlanPath              string
	OrderPath             string
	TenantID              string
	PolicyID              string
	PolicyVersion         int
	ThresholdM            float64
	HoldS                 int
	FinalizeGraceS        int
	CorrectionHorizonDays int
	SourceTZ              listFlag
	DevicePatterns        listFlag
	DatabaseURL           string
	NatsURL               string
	Migrate               bool
	PoolSize              int
	Batch                 int
	Linger                time.Duration
	LiveWorkers           int
	LateWorkers           int
	AckWait               time.Duration
	MaxAckPending         int
	RawMaxBytes           int64
	RawMaxAge             time.Duration
	IsolateAfter          int
	AdvanceEvery          time.Duration
	DrainEvery            time.Duration
	DrainAge              time.Duration
	Relay                 bool
	RelayEvery            time.Duration
	RelayTimeout          time.Duration
	StatsOut              string
	StatsEvery            time.Duration
	ShutdownTimeout       time.Duration
	FaultExitAfterCommit  int
	FaultExitAfterIngest  int
}

// listFlag - повторяемый строковый флаг.
type listFlag []string

// String возвращает значения флага через запятую.
func (l *listFlag) String() string { return strings.Join(*l, ",") }

// Set добавляет значение флага.
func (l *listFlag) Set(v string) error {
	*l = append(*l, v)
	return nil
}

// validate проверяет числовые настройки и обязательные строки
// подключения. Ошибка errConfig перечисляет первое нарушение.
func (c config) validate() error {
	switch {
	case c.DatabaseURL == "":
		return fmt.Errorf("%w: -database-url or DATABASE_URL is required", errConfig)
	case c.NatsURL == "":
		return fmt.Errorf("%w: -nats-url or NATS_URL is required", errConfig)
	case c.Batch < 1 || c.Batch > 10000:
		return fmt.Errorf("%w: -batch must be 1-10000", errConfig)
	case c.LiveWorkers < 1 || c.LateWorkers < 1:
		return fmt.Errorf("%w: -live-workers and -late-workers must be at least 1", errConfig)
	case c.PoolSize < 2:
		return fmt.Errorf("%w: -pool must be at least 2", errConfig)
	case c.MaxAckPending < c.Batch:
		return fmt.Errorf("%w: -max-ack-pending must be at least -batch", errConfig)
	case c.AckWait < time.Second:
		return fmt.Errorf("%w: -ack-wait must be at least 1s", errConfig)
	case c.IsolateAfter < 1:
		return fmt.Errorf("%w: -isolate-after must be at least 1", errConfig)
	case c.FaultExitAfterCommit < 0 || c.FaultExitAfterIngest < 0:
		return fmt.Errorf("%w: fault counters must not be negative", errConfig)
	case c.PolicyVersion < 1:
		return fmt.Errorf("%w: -policy-version must be at least 1", errConfig)
	case c.CorrectionHorizonDays < domain.MinCorrectionHorizonDays || c.CorrectionHorizonDays > domain.MaxCorrectionHorizonDays:
		return fmt.Errorf("%w: -correction-horizon-days must be %d-%d", errConfig, domain.MinCorrectionHorizonDays, domain.MaxCorrectionHorizonDays)
	case c.RelayTimeout < 100*time.Millisecond:
		return fmt.Errorf("%w: -relay-timeout must be at least 100ms", errConfig)
	}
	return nil
}

// readPlan читает опубликованный план из path. Ошибка errConfig - путь не
// задан, JSON не разбирается или в плане нет вариантов маршрута.
func readPlan(path string) (domain.Plan, error) {
	if path == "" {
		return domain.Plan{}, fmt.Errorf("%w: flag -plan is required", errConfig)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return domain.Plan{}, err
	}
	var p domain.Plan
	if err := json.Unmarshal(raw, &p); err != nil {
		return domain.Plan{}, fmt.Errorf("%w: %s: %v", errConfig, path, err)
	}
	if len(p.Patterns) == 0 {
		return domain.Plan{}, fmt.Errorf("%w: %s: plan has no route patterns", errConfig, path)
	}
	return p, nil
}

// buildPolicy возвращает политику по умолчанию с идентификатором и
// версией из cfg, порогом схода -threshold (м), удержанием -hold (с),
// допуском FINISHED -finalize-grace (с; отрицательное значение оставляет
// значение по умолчанию) и горизонтом исправлений
// -correction-horizon-days, как transitlab-api. Ошибка errConfig - порог
// не положителен, удержание отрицательно, версия меньше 1 или горизонт вне
// 1-31 суток.
func buildPolicy(cfg config) (domain.Policy, error) {
	switch {
	case cfg.ThresholdM <= 0 || cfg.HoldS < 0:
		return domain.Policy{}, fmt.Errorf("%w: -threshold must be positive and -hold non-negative", errConfig)
	case cfg.PolicyVersion < 1:
		return domain.Policy{}, fmt.Errorf("%w: -policy-version must be at least 1", errConfig)
	case cfg.CorrectionHorizonDays < domain.MinCorrectionHorizonDays || cfg.CorrectionHorizonDays > domain.MaxCorrectionHorizonDays:
		return domain.Policy{}, fmt.Errorf("%w: -correction-horizon-days must be %d-%d", errConfig, domain.MinCorrectionHorizonDays, domain.MaxCorrectionHorizonDays)
	}
	pol := domain.DefaultPolicy(cfg.PolicyID, cfg.ThresholdM)
	pol.Version = cfg.PolicyVersion
	pol.TraceHoldS = cfg.HoldS
	pol.CorrectionHorizonDays = cfg.CorrectionHorizonDays
	if cfg.FinalizeGraceS >= 0 {
		pol.FinalizeGraceS = cfg.FinalizeGraceS
	}
	return pol, nil
}

// parseSources разбирает значения -source-tz вида source=пояс в настройки
// источников ядра с арендатором tenant. Ошибка errConfig - нет знака "=",
// пустой источник или нераспознанный пояс.
func parseSources(values []string, tenant string) (map[string]engine.SourceConfig, error) {
	out := map[string]engine.SourceConfig{}
	for _, v := range values {
		src, tz, ok := strings.Cut(v, "=")
		src, tz = strings.TrimSpace(src), strings.TrimSpace(tz)
		if !ok || src == "" || tz == "" {
			return nil, fmt.Errorf("%w: -source-tz %q must be source=timezone", errConfig, v)
		}
		loc, err := parseLocation(tz)
		if err != nil {
			return nil, err
		}
		out[src] = engine.SourceConfig{TenantID: tenant, Location: loc}
	}
	return out, nil
}

// parseDevicePatterns разбирает значения -device-patterns вида
// device=pattern1,pattern2 или device=* (все варианты плана p). Ошибка
// errConfig - нет знака "=", пустое устройство или неизвестный вариант.
func parseDevicePatterns(values []string, p domain.Plan) (map[string][]string, error) {
	out := map[string][]string{}
	for _, v := range values {
		dev, list, ok := strings.Cut(v, "=")
		dev = strings.TrimSpace(dev)
		if !ok || dev == "" || strings.TrimSpace(list) == "" {
			return nil, fmt.Errorf("%w: -device-patterns %q must be device=pattern1,pattern2 or device=*", errConfig, v)
		}
		if strings.TrimSpace(list) == "*" {
			for _, pat := range p.Patterns {
				out[dev] = append(out[dev], pat.PatternID)
			}
			continue
		}
		for _, id := range strings.Split(list, ",") {
			id = strings.TrimSpace(id)
			if _, ok := p.Pattern(id); !ok {
				return nil, fmt.Errorf("%w: -device-patterns: unknown pattern %q", errConfig, id)
			}
			out[dev] = append(out[dev], id)
		}
	}
	for dev := range out {
		sort.Strings(out[dev])
	}
	return out, nil
}

// parseLocation разбирает часовой пояс: "UTC", смещение вида +05:00 или
// IANA-имя. Ошибка errConfig - значение не распознано.
func parseLocation(tz string) (*time.Location, error) {
	switch tz {
	case "UTC", "Z", "+00:00":
		return time.UTC, nil
	}
	if strings.HasPrefix(tz, "+") || strings.HasPrefix(tz, "-") {
		t, err := time.Parse("-07:00", tz)
		if err != nil {
			return nil, fmt.Errorf("%w: timezone %q: %v", errConfig, tz, err)
		}
		_, off := t.Zone()
		return time.FixedZone(tz, off), nil
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return nil, fmt.Errorf("%w: timezone %q: %v", errConfig, tz, err)
	}
	return loc, nil
}
