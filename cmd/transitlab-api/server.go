package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"

	"transitlab/internal/api"
	"transitlab/internal/engine"
	"transitlab/internal/ports"
)

// storeSet - хранилища ядра: Ledger, Observations и Revisions (nil -
// хранилища памяти ядра), проверка готовности Ready (nil - всегда готов),
// закрытие Close, вид Kind для журнала и признак Persistent - история
// переживает перезапуск процесса.
type storeSet struct {
	Ledger       ports.Ledger
	Observations ports.ObservationStore
	Revisions    ports.RevisionStore
	Ready        func(context.Context) error
	Close        func()
	Kind         string
	Persistent   bool
}

// run собирает ядро и API по настройкам cfg, слушает cfg.Listen и
// обслуживает запросы до отмены ctx. Если ready не nil, в него один раз
// передаётся фактический адрес слушателя после начала приёма соединений.
// Периодически (cfg.AdvanceEvery) и один раз при запуске вызывает
// engine.Advance с текущим временем. При постоянных хранилищах перед
// запуском сначала переводит в FINISHED рейсы, завершённые по плану (чтобы
// перезапуск не создавал ревизий IN_PROGRESS для уже завершённых рейсов),
// затем пересчитывает все рейсы плана по сохранённой истории. После
// отмены ctx закрывает соединения WebSocket и завершает HTTP-сервер в
// пределах cfg.ShutdownTimeout. Ошибка возвращается при недопустимой
// конфигурации, недоступном хранилище, занятом адресе и сбое сервера.
func run(ctx context.Context, cfg config, logger *slog.Logger, ready chan<- string) error {
	plan, err := readPlan(cfg.PlanPath)
	if err != nil {
		return err
	}
	keys, err := readKeys(cfg.KeysPath)
	if err != nil {
		return err
	}
	pol, err := buildPolicy(cfg.PolicyID, cfg.ThresholdM, cfg.HoldS, cfg.FinalizeGraceS)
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
	stores, err := openStores(ctx, cfg, logger)
	if err != nil {
		return err
	}
	defer stores.Close()
	eng, err := engine.New(engine.Config{
		TenantID: cfg.TenantID, Plan: plan, Policy: pol, Sources: sources, DevicePatterns: devices,
		Ledger: stores.Ledger, Observations: stores.Observations, Revisions: stores.Revisions,
	})
	if err != nil {
		return err
	}
	if stores.Persistent {
		finished, err := eng.Advance(ctx, time.Now().UTC())
		if err != nil {
			return fmt.Errorf("advance after start: %w", err)
		}
		revised, err := eng.Recompute(ctx)
		if err != nil {
			return fmt.Errorf("recompute after start: %w", err)
		}
		logger.Info("trips recomputed from stored history", "finished_revised", len(finished), "revised", len(revised))
	}
	if host, _, err := net.SplitHostPort(cfg.Listen); err == nil {
		if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			logger.Warn("listen address is not a loopback address; put the service behind a proxy or a firewall", "listen", cfg.Listen)
		}
	}
	baseCtx, cancelBase := context.WithCancel(context.Background())
	defer cancelBase()
	handler := api.New(eng, api.Options{Keys: keys, Ready: stores.Ready, BaseContext: baseCtx, Logger: logger})
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	srv := api.NewServer(cfg.Listen, handler)
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()
	loopCtx, stopLoop := context.WithCancel(ctx)
	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		advanceLoop(loopCtx, eng, cfg.AdvanceEvery, time.Now, logger)
	}()
	logger.Info("transitlab-api started", "listen", ln.Addr().String(), "plan", plan.PlanVersion, "trips", len(plan.Trips),
		"store", stores.Kind, "threshold_m", pol.TraceThresholdM, "hold_s", pol.TraceHoldS, "keys", len(keys))
	if ready != nil {
		ready <- ln.Addr().String()
	}
	var runErr error
	select {
	case <-ctx.Done():
	case err := <-serveErr:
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
// ревизией пишутся в журнал; ошибка не останавливает цикл.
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
