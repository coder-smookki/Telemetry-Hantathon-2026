package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/nats-io/nats.go/jetstream"

	"transitlab/internal/bus"
	"transitlab/internal/domain"
	"transitlab/internal/engine"
	"transitlab/internal/ports"
	"transitlab/internal/store/postgres"
	"transitlab/internal/telemetry"
)

// errCrash возвращается точкой внедрения сбоя: обработчик прекращает
// работу без подтверждений и записей, как упавший процесс.
var errCrash = errors.New("transitlab-ingest: injected crash")

// recoveryPage - число строк долговременной работы, пересчитываемых за один
// шаг восстановления.
const recoveryPage = 1000

// relayPage - число сообщений outbox за одну транзакцию ретрансляции.
const relayPage = 256

// hooks - точки внедрения сбоя для проверки L09: afterRecord - после
// фиксации пачки в журнале (до пересчёта и ACK), afterIngest - после
// пересчёта (до удаления работы пачки и ACK), afterRecompute - после
// пересчёта шага восстановления (до удаления его работы). Ошибка точки
// останавливает рабочий процесс как сбой.
type hooks struct {
	afterRecord    func(b batchInfo) error
	afterIngest    func(b batchInfo) error
	afterRecompute func() error
}

// batchInfo - сведения о пачке для точек внедрения сбоя: идентификатор,
// полоса, число сообщений и наибольшая позиция в потоке сырья.
type batchInfo struct {
	ID      string
	Lane    bus.Lane
	Size    int
	LastSeq uint64
}

// tripSpan - окно назначения рейса для поиска рейсов по интервалу работы.
type tripSpan struct {
	id         string
	start, end time.Time
}

// worker - рабочий процесс приёма: читает полосы потока сырья, пишет пачку
// одной транзакцией (сырьё, журнал, наблюдения, работа), передаёт её ядру,
// подтверждает брокеру после фиксации, пересчитывает зависшую работу и
// ретранслирует outbox.
type worker struct {
	cfg      config
	log      *slog.Logger
	js       jetstream.JetStream
	topo     bus.Topology
	st       *postgres.Store
	eng      *engine.Engine
	tenant   string
	pol      domain.Policy
	sources  map[string]engine.SourceConfig
	byDevice map[string][]tripSpan
	instance string
	batchSeq atomic.Uint64
	commits  atomic.Int64
	ingests  atomic.Int64
	crashed  atomic.Bool
	stats    *stats
	hooks    hooks
	clock    func() time.Time
}

// newWorker собирает рабочий процесс по настройкам cfg поверх хранилища st
// и JetStream js: план, политика, ядро со своими адаптерами хранилищ (зоны
// помех, журнал аудита и посещения маяков - в той же базе) и индекс окон
// рейсов по устройствам.
func newWorker(cfg config, logger *slog.Logger, st *postgres.Store, js jetstream.JetStream, topo bus.Topology) (*worker, error) {
	plan, err := readPlan(cfg.PlanPath)
	if err != nil {
		return nil, err
	}
	pol, err := buildPolicy(cfg)
	if err != nil {
		return nil, err
	}
	sources, err := parseSources(cfg.SourceTZ, cfg.TenantID)
	if err != nil {
		return nil, err
	}
	devices, err := parseDevicePatterns(cfg.DevicePatterns, plan)
	if err != nil {
		return nil, err
	}
	eng, err := engine.New(engine.Config{
		TenantID: cfg.TenantID, Plan: plan, Policy: pol, Sources: sources, DevicePatterns: devices,
		Ledger: batchLedger{st}, Observations: batchObservations{st}, Revisions: st,
		Zones: st, Audit: st, Beacons: st, Assignments: st,
	})
	if err != nil {
		return nil, err
	}
	suffix := make([]byte, 6)
	if _, err := rand.Read(suffix); err != nil {
		return nil, err
	}
	tenant := cfg.TenantID
	if tenant == "" {
		tenant = engine.DefaultTenant
	}
	w := &worker{
		cfg: cfg, log: logger, js: js, topo: topo, st: st, eng: eng, tenant: tenant, pol: pol, sources: sources,
		byDevice: tripSpans(plan, eng), instance: hex.EncodeToString(suffix), stats: newStats(time.Now().UTC()), clock: time.Now,
	}
	return w, nil
}

// tripSpans возвращает по устройствам окна рейсов плана, расширенные на
// запас кинематического фильтра ядра в обе стороны: наблюдение в запасе
// меняет контекст фильтра рейса, и ядро на живом пути отмечает такой рейс
// для пересчёта, поэтому восстановление по долговременной работе
// пересчитывает тот же набор рейсов.
func tripSpans(plan domain.Plan, eng *engine.Engine) map[string][]tripSpan {
	out := map[string][]tripSpan{}
	margin := eng.KinematicMargin()
	for _, t := range plan.Trips {
		win, dev, ok := eng.TripWindow(t.TripID)
		if ok && dev != "" {
			out[dev] = append(out[dev], tripSpan{id: t.TripID, start: win.Start.Add(-margin), end: win.End.Add(margin)})
		}
	}
	return out
}

// run запускает рабочий процесс до отмены ctx: перевод завершённых по плану
// рейсов в FINISHED, пересчёт всей оставшейся работы (восстановление после
// перезапуска), затем обработчики полос, подбор зависшей работы, перевод в
// FINISHED, ретрансляцию outbox и запись отчёта. Возвращает errCrash после
// внедрённого сбоя и ошибку восстановления или потребителя.
func (w *worker) run(ctx context.Context) error {
	advanced, err := w.eng.Advance(ctx, w.clock().UTC())
	if err != nil {
		return fmt.Errorf("advance after start: %w", err)
	}
	w.stats.add(&w.stats.Advanced, len(advanced))
	started := time.Now()
	ranges, trips, revised, err := w.recompute(ctx, time.Time{})
	w.stats.work(&w.stats.Recovery, ranges, trips, revised, time.Since(started))
	if err != nil {
		return fmt.Errorf("recover pending work: %w", err)
	}
	w.log.Info("pending work recomputed", "ranges", ranges, "trips", trips, "revised", revised, "ms", time.Since(started).Milliseconds())
	runCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var wg sync.WaitGroup
	for _, lane := range bus.Lanes {
		cons, err := bus.Consumer(ctx, w.js, w.topo, lane)
		if err != nil {
			return err
		}
		n := w.cfg.LateWorkers
		if lane == bus.LaneLive {
			n = w.cfg.LiveWorkers
		}
		ch := make(chan jetstream.Msg, w.cfg.Batch*n)
		cc, err := cons.Consume(func(m jetstream.Msg) {
			select {
			case ch <- m:
			case <-runCtx.Done():
			}
		}, jetstream.PullMaxMessages(w.cfg.Batch*n))
		if err != nil {
			return fmt.Errorf("consume %s: %w", lane, err)
		}
		defer cc.Stop()
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := w.laneLoop(runCtx, lane, ch); err != nil {
					cancel(err)
				}
			}()
		}
	}
	loops := []struct {
		every time.Duration
		fn    func(context.Context)
	}{
		{w.cfg.AdvanceEvery, w.advanceOnce},
		{w.cfg.DrainEvery, w.drainOnce},
		{w.cfg.StatsEvery, w.statsOnce},
	}
	if w.cfg.Relay {
		loops = append(loops, struct {
			every time.Duration
			fn    func(context.Context)
		}{w.cfg.RelayEvery, w.relayOnce})
	}
	for _, l := range loops {
		if l.every <= 0 {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			tick := time.NewTicker(l.every)
			defer tick.Stop()
			for {
				select {
				case <-runCtx.Done():
					return
				case <-tick.C:
					l.fn(runCtx)
				}
			}
		}()
	}
	<-runCtx.Done()
	cause := context.Cause(runCtx)
	wg.Wait()
	if errors.Is(cause, errCrash) {
		return errCrash
	}
	w.statsOnce(context.Background())
	if cause != nil && !errors.Is(cause, context.Canceled) {
		return cause
	}
	return nil
}

// laneLoop собирает пачки полосы lane из ch: первое сообщение ждёт без
// ограничения, затем добирает до cfg.Batch сообщений, пока они приходят в
// пределах cfg.Linger, и обрабатывает пачку. Завершается при отмене ctx
// (необработанные сообщения будут доставлены снова) или errCrash.
func (w *worker) laneLoop(ctx context.Context, lane bus.Lane, ch <-chan jetstream.Msg) error {
	for {
		var first jetstream.Msg
		select {
		case <-ctx.Done():
			return nil
		case first = <-ch:
		}
		msgs := []jetstream.Msg{first}
		linger := time.NewTimer(w.cfg.Linger)
	fill:
		for len(msgs) < w.cfg.Batch {
			select {
			case m := <-ch:
				msgs = append(msgs, m)
			case <-linger.C:
				break fill
			case <-ctx.Done():
				break fill
			}
		}
		linger.Stop()
		workCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), w.cfg.ShutdownTimeout)
		err := w.process(workCtx, lane, msgs, false)
		cancel()
		if err != nil {
			return err
		}
	}
}

// item - сообщение пачки после разбора: доставка, нормализованная точка
// (или посещение маяка при beacon) и метаданные брокера.
type item struct {
	msg    jetstream.Msg
	meta   *jetstream.MsgMetadata
	d      bus.Delivery
	p      telemetry.ParsedPoint
	beacon bool
	visit  telemetry.ParsedBeacon
}

// process обрабатывает пачку msgs полосы lane: неразбираемые сообщения
// уходят в мёртвые письма; посещения маяков обрабатывает processBeacons;
// точки пишутся одной транзакцией RecordBatch
// (сырьё, журнал, новые наблюдения и работа пачки), затем ядро получает их
// одним вызовом IngestTimed со временем приёма каждого сообщения (каждый
// затронутый рейс пересчитывается один раз на пачку, бэклог 19), работа
// пачки удаляется и каждое
// сообщение подтверждается. Временная ошибка записи даёт NAK с задержкой,
// постоянная - отдельную обработку каждого сообщения (isolated), в которой
// сбойное сообщение уходит в мёртвые письма. Ошибка пересчёта после
// фиксации не отменяет подтверждения: данные и работа сохранены, пересчёт
// повторит подбор зависшей работы.
func (w *worker) process(ctx context.Context, lane bus.Lane, msgs []jetstream.Msg, isolated bool) error {
	if w.crashed.Load() {
		return errCrash
	}
	items := make([]item, 0, len(msgs))
	var beacons []item
	dead := 0
	for _, m := range msgs {
		it, reason := w.decode(m)
		if reason != "" {
			if err := bus.DeadLetter(ctx, w.js, m, reason); err != nil {
				w.log.Error("dead letter failed", "error", err)
				if !errors.Is(err, bus.ErrDeadLetterDropped) {
					_ = m.NakWithDelay(time.Second)
				}
				continue
			}
			dead++
			continue
		}
		if it.beacon {
			beacons = append(beacons, it)
			continue
		}
		items = append(items, it)
	}
	w.stats.dead(lane, dead, 0)
	w.processBeacons(ctx, lane, beacons)
	if len(items) == 0 {
		return nil
	}
	batchID := fmt.Sprintf("%s-%s-%d", w.instance, lane, w.batchSeq.Add(1))
	info := batchInfo{ID: batchID, Lane: lane, Size: len(items)}
	bctx := postgres.WithIngestBatch(ctx, batchID)
	ledgerItems := make([]postgres.LedgerItem, len(items))
	for i, it := range items {
		ledgerItems[i] = postgres.LedgerItem{Observation: it.p.Observation, PayloadSHA256: it.p.PayloadSHA256, Raw: it.d.Message.Payload}
		info.LastSeq = max(info.LastSeq, it.meta.Sequence.Stream)
	}
	recStart := time.Now()
	results, err := w.st.RecordBatch(bctx, ledgerItems)
	recDur := time.Since(recStart)
	if err != nil {
		return w.recordFailed(ctx, lane, items, err, isolated)
	}
	if err := w.fault(w.hooks.afterRecord, info, &w.commits, w.cfg.FaultExitAfterCommit); err != nil {
		return err
	}
	pre := newPrerecorded(ledgerItems, results)
	pctx := withPrerecorded(bctx, pre)
	ingStart := time.Now()
	timed := make([]engine.TimedMessage, len(items))
	for i, it := range items {
		timed[i] = engine.TimedMessage{Message: it.d.Message, ReceivedAt: it.d.ReceivedAt}
	}
	res, ingestErr := w.eng.IngestTimed(pctx, timed)
	accepted, dups, conflicts, rejected := res.Accepted, res.Duplicates, res.Conflicts, res.Rejected
	ingDur := time.Since(ingStart)
	if err := w.fault(w.hooks.afterIngest, info, &w.ingests, w.cfg.FaultExitAfterIngest); err != nil {
		return err
	}
	if ingestErr != nil {
		w.stats.add(&w.stats.Errors, 1)
		w.log.Error("recompute after commit failed; durable work stays pending", "batch", batchID, "error", ingestErr)
	} else if _, err := w.st.CompleteBatch(ctx, batchID); err != nil {
		w.log.Warn("complete batch failed; work will be recomputed again", "batch", batchID, "error", err)
	}
	unclaimed := pre.unclaimed()
	if unclaimed > 0 && ingestErr == nil {
		w.log.Warn("engine did not claim prerecorded messages", "batch", batchID, "unclaimed", unclaimed)
	}
	done := w.clock()
	lags := make([]time.Duration, 0, len(items))
	for _, it := range items {
		if w.crashed.Load() {
			return errCrash
		}
		if err := it.msg.Ack(); err != nil {
			w.log.Warn("ack failed; message will be redelivered and deduplicated", "error", err)
		}
		lags = append(lags, done.Sub(it.d.ReceivedAt))
	}
	w.stats.batch(lane, done.UTC(), recDur, ingDur, accepted, dups, conflicts, rejected, unclaimed, lags)
	return nil
}

// decode разбирает доставку m и нормализует точку так же, как ядро.
// Возвращает непустую причину, если сообщение нельзя обработать никогда
// (мёртвое письмо): нет метаданных, неверная тема или заголовки, точка или
// посещение маяка не разбирается. Позиция приёма наблюдения - позиция
// сообщения в потоке. Посещение маяка (beacon-json) возвращается с
// признаком beacon: его обрабатывает ядро, а не журнал приёма точек.
func (w *worker) decode(m jetstream.Msg) (item, string) {
	meta, err := m.Metadata()
	if err != nil {
		return item{}, "metadata: " + err.Error()
	}
	d, err := bus.DecodeDelivery(m.Subject(), m.Headers(), m.Data())
	if err != nil {
		return item{}, "decode: " + err.Error()
	}
	if d.Message.Format == telemetry.FormatBeaconJSON {
		v, err := w.parseBeacon(d.Message, d.ReceivedAt)
		if err != nil {
			return item{}, "parse: " + err.Error()
		}
		return item{msg: m, meta: meta, d: d, beacon: true, visit: v}, ""
	}
	p, err := w.parse(d.Message, d.ReceivedAt)
	if err != nil {
		return item{}, "parse: " + err.Error()
	}
	p.Observation.IngestOffset = int64(meta.Sequence.Stream)
	return item{msg: m, meta: meta, d: d, p: p}, ""
}

// parse нормализует сообщение m по правилам ядра (арендатор из сообщения
// или настроек источника, пояс времени источника, политика), чтобы ключ и
// хеш совпали с теми, что получит ядро.
func (w *worker) parse(m ports.RawMessage, receivedAt time.Time) (telemetry.ParsedPoint, error) {
	opt, err := w.pointOptions(m, receivedAt)
	if err != nil {
		return telemetry.ParsedPoint{}, err
	}
	switch m.Format {
	case telemetry.FormatPointJSON:
		return telemetry.ParsePointJSON(m.Payload, opt)
	case telemetry.FormatCtrlCSVRow:
		return telemetry.ParseCtrlRow(m.Payload, opt)
	}
	return telemetry.ParsedPoint{}, fmt.Errorf("unknown format %q", m.Format)
}

// parseBeacon разбирает посещение маяка m по правилам ядра
// (telemetry.ParseBeaconJSON с арендатором из сообщения или настроек
// источника): неразбираемое посещение ядро отклонило бы, поэтому оно
// уходит в мёртвые письма.
func (w *worker) parseBeacon(m ports.RawMessage, receivedAt time.Time) (telemetry.ParsedBeacon, error) {
	opt, err := w.pointOptions(m, receivedAt)
	if err != nil {
		return telemetry.ParsedBeacon{}, err
	}
	return telemetry.ParseBeaconJSON(m.Payload, opt)
}

// pointOptions возвращает параметры разбора сообщения m: арендатор из
// сообщения или настроек источника (источник другого арендатора -
// ошибка), пояс времени источника, время приёма и политика.
func (w *worker) pointOptions(m ports.RawMessage, receivedAt time.Time) (telemetry.PointOptions, error) {
	src := w.sources[m.SourceID]
	tenant := m.TenantID
	switch {
	case tenant == "" && src.TenantID != "":
		tenant = src.TenantID
	case tenant == "":
		tenant = w.tenant
	case src.TenantID != "" && src.TenantID != tenant:
		return telemetry.PointOptions{}, fmt.Errorf("source %s belongs to another tenant", m.SourceID)
	}
	return telemetry.PointOptions{TenantID: tenant, SourceID: m.SourceID, Location: src.Location, ReceivedAt: receivedAt, Policy: w.pol}, nil
}

// processBeacons передаёт посещения маяков пачки ядру группами с одинаковым
// временем приёма: ядро сохраняет новое посещение в хранилище маяков
// (повтор ключа хранилище не сохраняет) и пересчитывает рейс устройства.
// Повторно доставленное сообщение могло сохранить посещение до сбоя без
// пересчёта рейса, поэтому для него рейсы устройства с окном вокруг
// момента посещения пересчитываются явно. Сообщения подтверждаются после
// пересчёта; ошибка ядра даёт NAK с задержкой (повтор безопасен).
func (w *worker) processBeacons(ctx context.Context, lane bus.Lane, items []item) {
	var accepted, dups, rejected int
	var lags []time.Duration
	started := time.Now()
	for start := 0; start < len(items); {
		end := start + 1
		for end < len(items) && items[end].d.ReceivedAt.Equal(items[start].d.ReceivedAt) {
			end++
		}
		group := items[start:end]
		start = end
		raw := make([]ports.RawMessage, len(group))
		for i, it := range group {
			raw[i] = it.d.Message
		}
		res, err := w.eng.Ingest(ctx, raw, group[0].d.ReceivedAt)
		if err == nil {
			err = w.recomputeRedelivered(ctx, group)
		}
		if err != nil {
			w.stats.add(&w.stats.Errors, 1)
			w.log.Error("beacon visits not processed; redelivery scheduled", "lane", lane, "messages", len(group), "error", err)
			for _, it := range group {
				_ = it.msg.NakWithDelay(backoff(it.meta.NumDelivered))
			}
			continue
		}
		accepted, dups, rejected = accepted+res.Accepted, dups+res.Duplicates, rejected+res.Rejected
		done := w.clock()
		for _, it := range group {
			if err := it.msg.Ack(); err != nil {
				w.log.Warn("ack failed; message will be redelivered and deduplicated", "error", err)
			}
			lags = append(lags, done.Sub(it.d.ReceivedAt))
		}
	}
	if len(items) > 0 {
		w.stats.batch(lane, w.clock().UTC(), 0, time.Since(started), accepted, dups, 0, rejected, 0, lags)
	}
}

// recomputeRedelivered пересчитывает рейсы, окна которых содержат момент
// посещения маяка из повторно доставленных сообщений group.
func (w *worker) recomputeRedelivered(ctx context.Context, group []item) error {
	set := map[string]bool{}
	for _, it := range group {
		if it.meta.NumDelivered <= 1 || it.visit.Visit.TenantID != w.tenant {
			continue
		}
		v := it.visit.Visit
		for _, s := range w.byDevice[v.DeviceID] {
			if !v.EventTime.Before(s.start) && !v.EventTime.After(s.end) {
				set[s.id] = true
			}
		}
	}
	if len(set) == 0 {
		return nil
	}
	ids := make([]string, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	_, err := w.eng.Recompute(ctx, ids...)
	return err
}

// recordFailed обрабатывает ошибку RecordBatch: при остановке процесса
// сообщения остаются неподтверждёнными; временная ошибка даёт NAK с
// задержкой по числу доставок; постоянная (недопустимые данные) -
// отдельную обработку каждого сообщения, а для одиночного или уже
// отдельного сообщения, доставленного не меньше cfg.IsolateAfter раз, -
// мёртвое письмо.
func (w *worker) recordFailed(ctx context.Context, lane bus.Lane, items []item, err error, isolated bool) error {
	if ctx.Err() != nil || w.crashed.Load() {
		return nil
	}
	if !permanent(err) {
		w.log.Warn("batch not recorded; redelivery scheduled", "lane", lane, "messages", len(items), "error", err)
		for _, it := range items {
			_ = it.msg.NakWithDelay(backoff(it.meta.NumDelivered))
		}
		w.stats.dead(lane, 0, len(items))
		return nil
	}
	if !isolated && len(items) > 1 {
		for _, it := range items {
			if err := w.process(ctx, lane, []jetstream.Msg{it.msg}, true); err != nil {
				return err
			}
		}
		return nil
	}
	it := items[0]
	if int(it.meta.NumDelivered) < w.cfg.IsolateAfter {
		_ = it.msg.NakWithDelay(backoff(it.meta.NumDelivered))
		w.stats.dead(lane, 0, 1)
		return nil
	}
	if derr := bus.DeadLetter(ctx, w.js, it.msg, "record: "+err.Error()); derr != nil {
		w.log.Error("dead letter failed", "error", derr)
		if !errors.Is(derr, bus.ErrDeadLetterDropped) {
			_ = it.msg.NakWithDelay(backoff(it.meta.NumDelivered))
		}
		return nil
	}
	w.stats.dead(lane, 1, 0)
	return nil
}

// fault вызывает точку внедрения сбоя h для пачки b и проверяет счётчик
// фиксаций n для флага limit: при достижении limit процесс завершается кодом 75 без
// подтверждений (настоящее падение для сценария L09), ошибка h помечает
// рабочий процесс упавшим.
func (w *worker) fault(h func(batchInfo) error, b batchInfo, n *atomic.Int64, limit int) error {
	if c := n.Add(1); limit > 0 && c == int64(limit) {
		w.log.Warn("fault injection: exiting before ack", "batch", b.ID, "count", c)
		exitProcess(75)
	}
	if h == nil {
		return nil
	}
	if err := h(b); err != nil {
		w.crashed.Store(true)
		return errCrash
	}
	return nil
}

// recompute пересчитывает долговременную работу, записанную не позже
// createdBefore (нулевое - всю): рейсы, окна которых пересекают интервалы
// работы устройств арендатора ядра, пересчитываются через
// engine.Recompute, после чего строки работы удаляются. Строки работы без
// рейсов (чужой арендатор, точки вне окон) удаляются без пересчёта.
// Возвращает число строк, рейсов и рейсов с новой ревизией.
func (w *worker) recompute(ctx context.Context, createdBefore time.Time) (int, int, int, error) {
	var ranges, trips, revised int
	for {
		page, err := w.st.PendingDirtyRanges(ctx, createdBefore, recoveryPage)
		if err != nil {
			return ranges, trips, revised, err
		}
		if len(page) == 0 {
			return ranges, trips, revised, nil
		}
		ids := w.tripsFor(page)
		if len(ids) > 0 {
			rev, err := w.eng.Recompute(ctx, ids...)
			if err != nil {
				return ranges, trips, revised, err
			}
			revised += len(rev)
		}
		if w.hooks.afterRecompute != nil {
			if err := w.hooks.afterRecompute(); err != nil {
				w.crashed.Store(true)
				return ranges, trips, revised, errCrash
			}
		}
		done := make([]int64, len(page))
		for i, d := range page {
			done[i] = d.ID
		}
		if _, err := w.st.CompleteDirtyRanges(ctx, done); err != nil {
			return ranges, trips, revised, err
		}
		ranges += len(page)
		trips += len(ids)
		if len(page) < recoveryPage {
			return ranges, trips, revised, nil
		}
	}
}

// tripsFor возвращает рейсы (по возрастанию идентификатора), окна которых
// пересекают интервалы работы ranges устройств арендатора ядра.
func (w *worker) tripsFor(ranges []postgres.DirtyRange) []string {
	set := map[string]bool{}
	for _, r := range ranges {
		if r.TenantID != w.tenant {
			continue
		}
		for _, s := range w.byDevice[r.DeviceID] {
			if !r.To.Before(s.start) && !r.From.After(s.end) {
				set[s.id] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// advanceOnce переводит в FINISHED рейсы, завершённые по плану.
func (w *worker) advanceOnce(ctx context.Context) {
	revised, err := w.eng.Advance(ctx, w.clock().UTC())
	if err != nil && ctx.Err() == nil {
		w.stats.add(&w.stats.Errors, 1)
		w.log.Error("advance failed", "error", err)
		return
	}
	w.stats.add(&w.stats.Advanced, len(revised))
}

// drainOnce пересчитывает работу старше cfg.DrainAge: её пачка не
// завершилась (сбой пересчёта или падение другого процесса).
func (w *worker) drainOnce(ctx context.Context) {
	started := time.Now()
	ranges, trips, revised, err := w.recompute(ctx, w.clock().Add(-w.cfg.DrainAge))
	if ranges > 0 || err != nil {
		w.stats.work(&w.stats.Drain, ranges, trips, revised, time.Since(started))
	}
	if err != nil && !errors.Is(err, errCrash) && ctx.Err() == nil {
		w.stats.add(&w.stats.Errors, 1)
		w.log.Error("drain of stale work failed", "error", err)
	}
}

// relayOnce публикует неопубликованные сообщения outbox в поток событий
// страницами relayPage, пока очередь не опустеет (stream-20): строки
// берутся в аренду на имя экземпляра, публикация идёт вне транзакции со
// сроком cfg.RelayTimeout, сообщение, отклонённое брокером навсегда
// (bus.ErrRejected), становится мёртвым письмом outbox, а временная ошибка
// откладывает сообщение с паузой повтора и завершает этот проход.
func (w *worker) relayOnce(ctx context.Context) {
	opt := postgres.RelayOptions{Owner: w.instance, PublishTimeout: w.cfg.RelayTimeout}
	for ctx.Err() == nil {
		res, err := w.st.RelayOutbox(ctx, relayPage, w.clock(), opt, w.publishOutbox)
		if err != nil {
			if ctx.Err() == nil {
				w.stats.add(&w.stats.RelayErrs, 1)
				w.log.Error("outbox relay failed", "error", err)
			}
			return
		}
		w.stats.add(&w.stats.Relayed, res.Published)
		if res.Dead > 0 {
			w.stats.add(&w.stats.RelayDead, res.Dead)
			w.log.Error("outbox messages rejected by the broker became dead letters", "count", res.Dead, "errors", res.Errors)
		}
		if res.Retried > 0 {
			w.stats.add(&w.stats.RelayErrs, res.Retried)
			w.log.Warn("outbox messages not acknowledged; retry scheduled", "count", res.Retried, "errors", res.Errors)
			return
		}
		if res.Claimed < relayPage {
			return
		}
	}
}

// publishOutbox публикует сообщения outbox msgs в поток событий и
// возвращает результат каждого: отказ брокера, который не исчезнет при
// повторе, помечается postgres.ErrPoisonMessage.
func (w *worker) publishOutbox(ctx context.Context, msgs []postgres.OutboxMessage) []error {
	payloads := make([][]byte, len(msgs))
	for i, m := range msgs {
		payloads[i] = m.Payload
	}
	errs := bus.PublishNotificationsEach(ctx, w.js, payloads)
	for i, err := range errs {
		if errors.Is(err, bus.ErrRejected) {
			errs[i] = fmt.Errorf("%w: %w", postgres.ErrPoisonMessage, err)
		}
	}
	return errs
}

// statsOnce пишет отчёт в cfg.StatsOut (если задан) и строку журнала.
func (w *worker) statsOnce(ctx context.Context) {
	now := time.Now().UTC()
	sum := w.stats.snapshot(now, w.eng.DroppedNotifications())
	if n, oldest, err := w.st.DirtyBacklog(ctx); err == nil {
		sum.Backlog = n
		if !oldest.IsZero() {
			sum.BacklogOldestS = round(now.Sub(oldest).Seconds())
		}
	} else if ctx.Err() == nil {
		w.log.Warn("work backlog query failed", "error", err)
	}
	if pending, oldest, dead, err := w.st.OutboxBacklog(ctx); err == nil {
		sum.OutboxPending, sum.OutboxDead = pending, dead
		if !oldest.IsZero() {
			sum.OutboxOldestS = round(now.Sub(oldest).Seconds())
		}
	} else if ctx.Err() == nil {
		w.log.Warn("outbox backlog query failed", "error", err)
	}
	live, late := sum.Lanes[bus.LaneLive], sum.Lanes[bus.LaneLate]
	w.log.Info("ingest progress", "live", live.Messages, "late", late.Messages, "accepted", live.Accepted+late.Accepted,
		"duplicates", live.Duplicates+late.Duplicates, "dead", live.Dead+late.Dead, "relayed", sum.Relayed,
		"work_backlog", sum.Backlog, "work_backlog_oldest_s", sum.BacklogOldestS,
		"outbox_pending", sum.OutboxPending, "outbox_oldest_s", sum.OutboxOldestS, "outbox_dead", sum.OutboxDead)
	if w.cfg.StatsOut == "" {
		return
	}
	if err := writeSummary(w.cfg.StatsOut, sum); err != nil {
		w.log.Error("write stats failed", "error", err)
	}
}

// permanent сообщает, вызвана ли ошибка записи данными сообщения, а не
// состоянием базы: нарушение контракта хранилища или ошибка PostgreSQL
// классов 22 (данные), 23 (ограничения) и 54 (пределы).
func permanent(err error) bool {
	if errors.Is(err, postgres.ErrInvalidInput) {
		return true
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) && len(pg.Code) >= 2 {
		switch pg.Code[:2] {
		case "22", "23", "54":
			return true
		}
	}
	return false
}

// backoff возвращает задержку повторной доставки после delivered доставок:
// 500 мс, удваиваясь, не больше 30 с.
func backoff(delivered uint64) time.Duration {
	d := 500 * time.Millisecond
	for i := uint64(1); i < delivered && d < 30*time.Second; i++ {
		d *= 2
	}
	return min(d, 30*time.Second)
}
