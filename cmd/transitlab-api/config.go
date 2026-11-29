package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"transitlab/internal/api"
	"transitlab/internal/domain"
	"transitlab/internal/engine"
	"transitlab/internal/plan"
)

// errConfig возвращается (в обёртке с подробностями) при недопустимых
// флагах и файлах настроек.
var errConfig = errors.New("transitlab-api: invalid configuration")

// defaultAdvanceEvery - период шага ядра по времени по умолчанию: ТС
// получает признак stale не позже чем через stale_after_s + 5 с после
// последнего приёма, а рейс переходит в FINISHED с той же задержкой.
const defaultAdvanceEvery = 5 * time.Second

// config - настройки сервиса из флагов командной строки. ThresholdM - порог
// схода в метрах, HoldS - минимальная длительность схода в секундах,
// FinalizeGraceS - допуск FINISHED в секундах (отрицательное значение -
// из политики по умолчанию), AdvanceEvery - период шага ядра по времени
// (перевод рейсов в FINISHED, переход ТС в stale; 0 - выключено),
// ShutdownTimeout - срок корректного завершения. KinematicMarginS - запас
// истории устройства вокруг окна рейса для кинематического фильтра в
// секундах (0 - по умолчанию ядра, отрицательное - без запаса). WebDir -
// каталог собранного веб-клиента (пусто - клиент не обслуживается),
// IngestMode - режим приёма телематики (engine или bus), NatsURL - адрес
// NATS для режима bus (учётные данные NATS - только в окружении, см.
// bus.AuthOptions). AllowedOrigins - шаблоны хостов других адресов, с
// которых браузеру разрешены запросы к API и WebSocket (пусто - только
// собственный адрес). RateLimit и RateBurst - частота запросов одного
// ключа в секунду и наибольший всплеск (0 у RateLimit - без ограничения).
// Limits - пределы приёма и потоков WebSocket (0 - значение по умолчанию
// API). PolicyVersion - версия политики в реестре политик (0 - 1),
// CorrectionHorizonDays - горизонт исправлений региона в сутках (0 - 7).
// ServiceDates - даты обслуживания, на которые рейсы плана материализуются
// по календарю и расписанию плана (пусто - рейсы плана как есть),
// OrderPath - файл суточного наряда (назначения ТС и привязки устройств),
// который загружается в ядро при запуске.
type config struct {
	Listen                string
	PlanPath              string
	KeysPath              string
	TenantID              string
	PolicyID              string
	PolicyVersion         int
	ThresholdM            float64
	HoldS                 int
	FinalizeGraceS        int
	CorrectionHorizonDays int
	KinematicMarginS      float64
	SourceTZ              listFlag
	DevicePatterns        listFlag
	ServiceDates          listFlag
	OrderPath             string
	AdvanceEvery          time.Duration
	ShutdownTimeout       time.Duration
	DatabaseURL           string
	Migrate               bool
	WebDir                string
	IngestMode            string
	NatsURL               string
	AllowedOrigins        listFlag
	RateLimit             float64
	RateBurst             int
	Limits                limits
}

// limits - пределы API из флагов: тело запроса телематики в байтах, число
// записей в пачке, пачки в обработке на ключ и на сервис, открытые потоки
// WebSocket на ключ, на арендатора и на сервис (0 - значение по умолчанию
// internal/api).
type limits struct {
	MaxBodyBytes    int64
	MaxRecords      int
	MaxIngestPerKey int
	MaxIngest       int
	WSMaxPerKey     int
	WSMaxPerTenant  int
	WSMax           int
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

// readPlan читает опубликованный план из path и, если заданы даты
// обслуживания dates, материализует его рейсы на эти даты по календарю и
// расписанию плана (plan.Materialize; рейсы самого плана с этими датами
// сохраняются): рейсы всех дат объединяются по плановому началу. Ошибка
// errConfig - путь не задан, в плане нет вариантов маршрута, дата не в
// формате YYYY-MM-DD, рейсы не материализуются или ни на одну дату нет
// рейсов.
func readPlan(path string, dates []string) (domain.Plan, error) {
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
	if len(dates) == 0 {
		return p, nil
	}
	return materializeDates(p, dates)
}

// materializeDates возвращает план p с рейсами дат обслуживания dates
// (plan.Materialize для каждой даты, без повторов дат), упорядоченными по
// плановому началу и идентификатору. Ошибка errConfig - неверная дата,
// рейсы не материализуются, повтор идентификатора рейса между датами или
// ни одного рейса.
func materializeDates(p domain.Plan, dates []string) (domain.Plan, error) {
	out := p
	out.Trips = nil
	seen := map[string]bool{}
	ids := map[string]bool{}
	for _, d := range dates {
		d = strings.TrimSpace(d)
		if seen[d] {
			continue
		}
		seen[d] = true
		day, _, err := plan.Materialize(p, d)
		if err != nil {
			return domain.Plan{}, fmt.Errorf("%w: -service-date %s: %v", errConfig, d, err)
		}
		for _, t := range day.Trips {
			if ids[t.TripID] {
				return domain.Plan{}, fmt.Errorf("%w: -service-date %s: trip %s is planned on several dates", errConfig, d, t.TripID)
			}
			ids[t.TripID] = true
			if t.ServiceDate == "" {
				t.ServiceDate = d
			}
			out.Trips = append(out.Trips, t)
		}
	}
	if len(out.Trips) == 0 {
		return domain.Plan{}, fmt.Errorf("%w: no trips on the service dates %v", errConfig, dates)
	}
	sort.SliceStable(out.Trips, func(i, j int) bool {
		a, b := out.Trips[i], out.Trips[j]
		if !a.PlannedStart.Equal(b.PlannedStart) {
			return a.PlannedStart.Before(b.PlannedStart)
		}
		return a.TripID < b.TripID
	})
	if len(seen) == 1 {
		out.ServiceDate = strings.TrimSpace(dates[0])
	}
	return out, nil
}

// readKeys читает ключи доступа из JSON-файла path (объект «значение ключа
// или sha256:<hex значения> -> описание») и проверяет их через
// api.Options.Validate. Ошибка errConfig - путь не задан, файл пуст или
// ключи недопустимы; значения ключей в сообщения об ошибках не попадают.
func readKeys(path string) (map[string]api.Key, error) {
	if path == "" {
		return nil, fmt.Errorf("%w: flag -keys is required", errConfig)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	keys := map[string]api.Key{}
	if err := json.Unmarshal(raw, &keys); err != nil {
		return nil, fmt.Errorf("%w: %s: keys file must be a JSON object of key or sha256:<hex> -> {role, tenant_id, source_id, devices, name}", errConfig, path)
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("%w: %s: no API keys", errConfig, path)
	}
	if err := (api.Options{Keys: keys}).Validate(); err != nil {
		return nil, fmt.Errorf("%w: %v", errConfig, err)
	}
	return keys, nil
}

// keysFileWarning возвращает предупреждение для журнала, если файл ключей
// path читается группой или всеми пользователями и хранит хотя бы один
// ключ открытым значением (не sha256:<hex>); иначе - пустую строку.
// Значения ключей в предупреждение не попадают.
func keysFileWarning(path string, keys map[string]api.Key) string {
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm()&0o077 == 0 {
		return ""
	}
	for value := range keys {
		if !strings.HasPrefix(value, api.HashedKeyPrefix) {
			return "keys file is readable by other users and holds plain keys; restrict it to 0600 or store keys as sha256:<hex>"
		}
	}
	return ""
}

// apiOptions возвращает настройки API по флагам cfg: ключи keys, шаблоны
// разрешённых адресов браузера, частоту запросов ключа (0 у -rate-limit -
// без ограничения) и пределы приёма и потоков WebSocket. Ошибка errConfig
// - шаблон адреса недопустим, всплеск или предел отрицателен.
func apiOptions(cfg config, keys map[string]api.Key) (api.Options, error) {
	l := cfg.Limits
	o := api.Options{Keys: keys, AllowedOrigins: []string(cfg.AllowedOrigins), RateLimit: cfg.RateLimit, RateBurst: cfg.RateBurst,
		MaxBodyBytes: l.MaxBodyBytes, MaxRecords: l.MaxRecords, MaxIngestPerKey: l.MaxIngestPerKey, MaxIngest: l.MaxIngest,
		WSMaxPerKey: l.WSMaxPerKey, WSMaxPerTenant: l.WSMaxPerTenant, WSMax: l.WSMax}
	if cfg.RateLimit <= 0 {
		o.RateLimit = -1
	}
	if err := o.Validate(); err != nil {
		return api.Options{}, fmt.Errorf("%w: %v", errConfig, err)
	}
	return o, nil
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

// buildPolicy возвращает политику по умолчанию с идентификатором
// -policy-id и версией -policy-version (0 - 1), порогом схода -threshold
// (м), удержанием -hold (с), допуском FINISHED -finalize-grace (с;
// отрицательное значение оставляет значение по умолчанию) и горизонтом
// исправлений -correction-horizon-days (0 - 7 суток). Ошибка errConfig -
// порог не положителен, удержание или версия отрицательны, горизонт вне
// 1-31 суток.
func buildPolicy(cfg config) (domain.Policy, error) {
	horizon := cfg.CorrectionHorizonDays
	if horizon == 0 {
		horizon = domain.DefaultCorrectionHorizonDays
	}
	switch {
	case cfg.ThresholdM <= 0 || cfg.HoldS < 0:
		return domain.Policy{}, fmt.Errorf("%w: -threshold must be positive and -hold non-negative", errConfig)
	case cfg.PolicyVersion < 0:
		return domain.Policy{}, fmt.Errorf("%w: -policy-version must be at least 1", errConfig)
	case horizon < domain.MinCorrectionHorizonDays || horizon > domain.MaxCorrectionHorizonDays:
		return domain.Policy{}, fmt.Errorf("%w: -correction-horizon-days must be %d-%d", errConfig, domain.MinCorrectionHorizonDays, domain.MaxCorrectionHorizonDays)
	}
	pol := domain.DefaultPolicy(cfg.PolicyID, cfg.ThresholdM)
	if cfg.PolicyVersion > 0 {
		pol.Version = cfg.PolicyVersion
	}
	pol.TraceHoldS = cfg.HoldS
	pol.CorrectionHorizonDays = horizon
	if cfg.FinalizeGraceS >= 0 {
		pol.FinalizeGraceS = cfg.FinalizeGraceS
	}
	return pol, nil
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
