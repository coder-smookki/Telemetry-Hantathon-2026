package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"transitlab/internal/api"
	"transitlab/internal/domain"
	"transitlab/internal/engine"
	"transitlab/internal/ports"
)

// storeSet - хранилища ядра: Ledger, Observations, Revisions, Zones, Audit
// и Beacons (nil - хранилища памяти ядра), наряд и привязки Assignments и
// реестр политик Policies (всегда заданы: в памяти процесса без базы),
// проверка готовности Ready (nil - всегда готов), закрытие Close, вид Kind
// для журнала и признак Persistent - история переживает перезапуск
// процесса.
type storeSet struct {
	Ledger       ports.Ledger
	Observations ports.ObservationStore
	Revisions    ports.RevisionStore
	Zones        ports.ZoneStore
	Audit        ports.AuditLog
	Beacons      ports.BeaconStore
	Assignments  ports.AssignmentStore
	Policies     ports.PolicyRegistry
	Ready        func(context.Context) error
	Close        func()
	Kind         string
	Persistent   bool
}

// run собирает ядро и API по настройкам cfg, слушает cfg.Listen и
// обслуживает запросы до отмены ctx. Если ready не nil, в него один раз
// передаётся фактический адрес слушателя после начала приёма соединений.
// Политика регистрируется в реестре политик до сборки ядра: та же пара
// идентификатора и версии с другим содержанием отклоняет запуск
// (stream-05). Файл наряда (cfg.OrderPath) загружается в ядро до приёма
// запросов. Периодически (cfg.AdvanceEvery) и один раз при запуске
// вызывает engine.Advance с текущим временем: рейсы переходят в FINISHED по
// плану, ТС без данных получают признак stale. При постоянных хранилищах
// после начала приёма соединений в фоне сначала переводит в FINISHED
// рейсы, завершённые по плану (чтобы перезапуск не создавал ревизий
// IN_PROGRESS для уже завершённых рейсов), затем пересчитывает рейсы плана
// по сохранённой истории (stream-06: порт открыт сразу, /readyz сообщает о
// восстановлении до его окончания; сбой восстановления останавливает
// сервис). После отмены ctx закрывает соединения WebSocket и завершает
// HTTP-сервер в пределах cfg.ShutdownTimeout. В режиме приёма bus
// (cfg.IngestMode) пачки публикуются в NATS JetStream, шаг по времени,
// пересчёт при запуске и загрузка наряда не выполняются (их ведёт
// transitlab-ingest), а готовность включает состояние соединения с NATS.
// С cfg.WebDir запросы вне API обслуживаются файлами веб-клиента. Ошибка
// возвращается при недопустимой конфигурации, недоступном хранилище или
// брокере, занятом адресе и сбое сервера.
func run(ctx context.Context, cfg config, logger *slog.Logger, ready chan<- string) error {
	if err := checkIngestMode(cfg); err != nil {
		return err
	}
	plan, err := readPlan(cfg.PlanPath, cfg.ServiceDates)
	if err != nil {
		return err
	}
	web, err := openWeb(cfg.WebDir)
	if err != nil {
		return err
	}
	keys, err := readKeys(cfg.KeysPath)
	if err != nil {
		return err
	}
	apiOpts, err := apiOptions(cfg, keys)
	if err != nil {
		return err
	}
	if w := keysFileWarning(cfg.KeysPath, keys); w != "" {
		logger.Warn(w, "keys", cfg.KeysPath)
	}
	pol, err := buildPolicy(cfg)
	if err != nil {
		return err
	}
	sources, err := parseSources(cfg.SourceTZ, cfg.TenantID)
	if err != nil {
		return err
	}
	devices, err := parseDevicePatterns(cfg.DevicePatterns, plan)
	if err != nil {
		return err
	}
	for _, k := range keys {
		if k.TenantID != cfg.TenantID {
			logger.Warn("api key tenant differs from the plan tenant; its telemetry is stored but not assigned to trips", "key_tenant", k.TenantID, "plan_tenant", cfg.TenantID, "role", k.Role)
		}
	}
	var order orderFile
	if cfg.OrderPath != "" {
		if order, err = readOrder(cfg.OrderPath); err != nil {
			return err
		}
	}
	stores, err := openStores(ctx, cfg, logger)
	if err != nil {
		return err
	}
	defer stores.Close()
	if err := registerPolicy(ctx, stores.Policies, pol, logger); err != nil {
		return err
	}
	eng, err := engine.New(engine.Config{
		TenantID: cfg.TenantID, Plan: plan, Policy: pol, Sources: sources, DevicePatterns: devices,
		Ledger: stores.Ledger, Observations: stores.Observations, Revisions: stores.Revisions,
		Zones: stores.Zones, Audit: stores.Audit, Beacons: stores.Beacons, Assignments: stores.Assignments,
		KinematicMarginS: cfg.KinematicMarginS,
	})
	if err != nil {
		return err
	}
	if cfg.OrderPath != "" {
		res, err := loadOrder(ctx, eng, stores.Assignments, cmp.Or(cfg.TenantID, engine.DefaultTenant), order)
		if err != nil {
			return err
		}
		logger.Info("daily order loaded", "order", cfg.OrderPath, "assigned", res.Assigned, "skipped_assignments", res.SkippedAssignments,
			"bound", res.Bound, "skipped_bindings", res.SkippedBindings, "revised", len(res.Revised), "pending", len(res.Pending))
	}
	var served ports.Engine = eng
	readyCheck := stores.Ready
	if cfg.IngestMode == ingestModeBus {
		link, err := connectBus(ctx, cfg.NatsURL, cfg.TenantID)
		if err != nil {
			return err
		}
		defer link.close()
		served = link.wrap(eng)
		readyCheck = joinReady(stores.Ready, link.ready)
		if cfg.AdvanceEvery > 0 {
			logger.Info("bus mode: periodic advance is disabled, transitlab-ingest finishes trips", "advance_every", cfg.AdvanceEvery)
		}
		cfg.AdvanceEvery = 0
	}
	recovery := newRecovery(stores.Persistent && cfg.IngestMode != ingestModeBus)
	readyCheck = joinReady(readyCheck, recovery.ready)
	if host, _, err := net.SplitHostPort(cfg.Listen); err == nil {
		if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			logger.Warn("listen address is not a loopback address; put the service behind a proxy or a firewall", "listen", cfg.Listen)
		}
	}
	baseCtx, cancelBase := context.WithCancel(context.Background())
	defer cancelBase()
	apiOpts.Ready, apiOpts.BaseContext, apiOpts.Logger = readyCheck, baseCtx, logger
	handler := withWeb(api.New(served, apiOpts), web)
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	srv := api.NewServer(cfg.Listen, handler)
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()
	loopCtx, stopLoop := context.WithCancel(ctx)
	loopDone := make(chan struct{})
	recoveryErr := make(chan error, 1)
	go func() {
		defer close(loopDone)
		if err := recovery.run(loopCtx, eng, logger); err != nil {
			recoveryErr <- err
			return
		}
		advanceLoop(loopCtx, eng, cfg.AdvanceEvery, time.Now, logger)
	}()
	logger.Info("transitlab-api started", "listen", ln.Addr().String(), "plan", plan.PlanVersion, "trips", len(plan.Trips),
		"store", stores.Kind, "ingest_mode", cmp.Or(cfg.IngestMode, ingestModeEngine), "web", web != nil,
		"policy_id", pol.PolicyID, "policy_version", pol.Version, "threshold_m", pol.TraceThresholdM, "hold_s", pol.TraceHoldS,
		"correction_horizon_days", pol.CorrectionHorizonDays, "keys", len(keys),
		"rate_limit", apiOpts.RateLimit, "allowed_origins", len(apiOpts.AllowedOrigins))
	if ready != nil {
		ready <- ln.Addr().String()
	}
	var runErr error
	select {
	case <-ctx.Done():
	case err := <-serveErr:
		runErr = err
	case err := <-recoveryErr:
		runErr = err
	}
	stopLoop()
	<-loopDone
	cancelBase()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		runErr = errors.Join(runErr, fmt.Errorf("shutdown: %w", err))
	}
	if errors.Is(runErr, http.ErrServerClosed) {
		runErr = nil
	}
	logger.Info("transitlab-api stopped")
	return runErr
}

// advanceLoop вызывает eng.Advance с моментом clock() сразу и затем каждые
// every до отмены ctx; every <= 0 выключает вызовы. Ошибки и рейсы с новой
// ревизией пишутся в журнал; ошибка не останавливает цикл. Переход ТС в
// stale ядро публикует подписчикам само.
func advanceLoop(ctx context.Context, eng ports.Engine, every time.Duration, clock func() time.Time, logger *slog.Logger) {
	if every <= 0 {
		return
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	for {
		revised, err := eng.Advance(ctx, clock().UTC())
		switch {
		case err != nil && ctx.Err() == nil:
			logger.Error("advance failed", "error", err)
		case len(revised) > 0:
			logger.Info("trips finished by planned end", "revised", len(revised))
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// recovery - восстановление рейсов из сохранённой истории после запуска
// с постоянными хранилищами (stream-06): выполняется в фоне после начала
// приёма соединений, а до его окончания проверка готовности сообщает о
// восстановлении. Без постоянных хранилищ восстановления нет. Безопасен
// для конкурентного использования.
type recovery struct {
	needed bool
	done   atomic.Bool
}

// newRecovery возвращает восстановление; needed - false, если оно не
// нужно (хранилища в памяти или режим брокера).
func newRecovery(needed bool) *recovery {
	r := &recovery{needed: needed}
	r.done.Store(!needed)
	return r
}

// errRecovering возвращается проверкой готовности, пока идёт
// восстановление рейсов после запуска.
var errRecovering = errors.New("recovering trips from stored history")

// ready возвращает errRecovering до окончания восстановления.
func (r *recovery) ready(context.Context) error {
	if !r.done.Load() {
		return errRecovering
	}
	return nil
}

// run переводит в FINISHED рейсы, завершённые по плану, и пересчитывает
// рейсы плана по сохранённой истории, затем отмечает восстановление
// законченным. Ошибка ядра возвращается, если ctx не отменён.
func (r *recovery) run(ctx context.Context, eng *engine.Engine, logger *slog.Logger) error {
	if !r.needed {
		return nil
	}
	started := time.Now()
	finished, err := eng.Advance(ctx, time.Now().UTC())
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("advance after start: %w", err)
	}
	revised, err := eng.Recompute(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("recompute after start: %w", err)
	}
	r.done.Store(true)
	logger.Info("trips recomputed from stored history", "finished_revised", len(finished), "revised", len(revised),
		"ms", time.Since(started).Milliseconds())
	return nil
}

// registerPolicy записывает политику pol в реестр политик reg и
// возвращает ошибку errConfig с подсказкой, если та же пара (PolicyID,
// Version) уже записана с другим содержанием: перезапуск с другими
// настройками под той же версией переписал бы окончательные вердикты.
func registerPolicy(ctx context.Context, reg ports.PolicyRegistry, pol domain.Policy, logger *slog.Logger) error {
	rec, created, err := reg.RegisterPolicy(ctx, pol)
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
