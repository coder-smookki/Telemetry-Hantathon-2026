// Package engine реализует ports.Engine - бизнес-ядро Transit Lab в памяти
// процесса: приём и нормализация сообщений, журнал дедупликации, live- и
// историческая проекции, назначение рейсам, пересчёт контроля трассы,
// остановок и критериев, неизменяемые ревизии вердиктов и уведомления.
// Хранилища подключаются через контракты ports; по умолчанию используются
// хранилища memstore. Время задаётся явно (receivedAt, asOf, Config.Clock),
// поэтому одинаковая история даёт одинаковый итог.
//
// Кроме ports.Engine ядро реализует возможности волны 5: ports.TripRecomputer
// (пересчёт рейса человеком по окнам пересчёта), ports.ReEvaluator
// (переоценка окончательных вердиктов по новым правилам), ports.AlertSource
// (оповещения), ports.MapReader (вариант маршрута и трек рейса),
// ports.Assigner (наряд и привязки устройств) и ports.DecisionRevoker
// (отмена ручного решения с проверкой ревизии).
package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"transitlab/internal/assign"
	"transitlab/internal/domain"
	"transitlab/internal/geo"
	"transitlab/internal/memstore"
	"transitlab/internal/policy"
	"transitlab/internal/ports"
	"transitlab/internal/routecontrol"
	"transitlab/internal/telemetry"
)

// Version - версия логики ядра; входит в AlgorithmVersion вердиктов вместе с
// версиями контроля трассы и правил качества. Версия 2: кинематический
// фильтр работает по истории устройства с запасом вокруг окна рейса,
// вердикт несёт арендатора, ТС и доказательные события. Версия 3: ручное
// решение диспетчера накладывается на автоматический расчёт, зоны помех
// ГЛОНАСС/GPS и посещения Bluetooth-маяков входят в расчёт рейса. Версия 4:
// окна пересчёта по дате суточного наряда (решение заказчика 2), хеш
// политики в вердикте и неизменность окончательных вердиктов при смене
// правил без команды переоценки (бэклог 1), ключ решения без границ
// открытых разрывов и сходов (бэклог 19), охват ручного решения и
// состояние «нужно повторное решение» (решение заказчика 3), отпечаток
// входа и хеш-цепочка ревизий (бэклог 22), наряд ТС (решение заказчика 4).
const Version = "engine-4"

// Виды уведомлений подписчикам.
const (
	NotifyPositionDelta = "position.delta"
	NotifyTripRevised   = "trip.revised"
)

// DefaultTenant - арендатор плана и сообщений, если он не задан в настройках.
const DefaultTenant = "default"

// defaultMaxBurstS - наибольшая длительность кратковременного выброса для
// кинематического фильтра, секунды (то же значение, что в transitlab-eval).
const defaultMaxBurstS = 120.0

// marginBursts - запас контекста кинематического фильтра вокруг окна рейса
// по умолчанию в единицах MaxBurstS (5 x 120 с = 600 с). Решение фильтра о
// выбросе у границы окна зависит от длины соседних участков трека, а
// объединение участков после снятия выброса передаёт эту зависимость
// дальше. На выгрузке заказчика с артефактами ГЛОНАСС/GPS (case2) совпадение с
// фильтром по всему потоку устройства требует запаса больше 240 с, 300 с
// уже достаточно; 600 с дают двойной запас при ограниченной стоимости
// пересчёта.
const marginBursts = 5

// defaultNotifyBuffer - ёмкость канала уведомлений одного подписчика.
const defaultNotifyBuffer = 1024

// defaultReviewLimit - наибольшее число наблюдений в очереди разбора одного
// арендатора по умолчанию: хранятся новейшие, более старые вытесняются
// (наблюдения остаются в истории).
const defaultReviewLimit = 10000

// outageLimit - наибольшее число хранимых интервалов LINK_OUTAGE одного
// устройства: хранятся новейшие.
const outageLimit = 1000

// ErrConfig возвращается New при недопустимой конфигурации плана или политики.
var ErrConfig = errors.New("engine: invalid configuration")

// errRejected - сообщение не разобрано и считается отклонённым (Rejected),
// пачка продолжается.
var errRejected = errors.New("engine: message rejected")

// SourceConfig - настройки источника телематики. TenantID - арендатор
// сообщений источника без собственного TenantID; Location - часовой пояс
// поля DeviceTime для формата ctrl-csv-row (nil - пояс не подтверждён).
type SourceConfig struct {
	TenantID string
	Location *time.Location
}

// Config - конфигурация ядра.
//
// TenantID - арендатор плана (пусто - DefaultTenant); наблюдения других
// арендаторов хранятся, но не назначаются рейсам. Sources - настройки по
// SourceID. DevicePatterns - варианты маршрутов, рейсы которых без VehicleID
// обслуживает устройство. Ledger, Observations, Revisions - хранилища (nil -
// memstore). Clock - текущее время для EvaluatedAt, свежести live-позиции и
// провизорной оценки (nil - time.Now). MaxBurstS - предел кратковременного
// выброса для кинематического фильтра, секунды (0 - 120). KinematicMarginS -
// запас истории устройства вокруг окна рейса, на которой работает
// кинематический фильтр, секунды (0 - 5 x MaxBurstS, отрицательное - без
// запаса). NotifyBuffer - ёмкость канала подписчика (0 - 1024).
// ReviewLimit - наибольшее число наблюдений в очереди разбора одного
// арендатора (0 - 10000). Zones, Audit и Beacons - хранилища зон помех,
// журнала аудита и посещений Bluetooth-маяков (nil - memstore); ручные
// решения диспетчера хранятся в цепочке ревизий (Revisions). Assignments -
// наряд и привязки устройств (nil - memstore). AlertLimit - наибольшее
// число оповещений одного арендатора в памяти (0 - 10000; вытесняются
// самые старые разрешённые, затем самые старые).
type Config struct {
	TenantID         string
	Plan             domain.Plan
	Policy           domain.Policy
	Sources          map[string]SourceConfig
	DevicePatterns   map[string][]string
	Ledger           ports.Ledger
	Observations     ports.ObservationStore
	Revisions        ports.RevisionStore
	Zones            ports.ZoneStore
	Audit            ports.AuditLog
	Beacons          ports.BeaconStore
	Assignments      ports.AssignmentStore
	Clock            func() time.Time
	MaxBurstS        float64
	KinematicMarginS float64
	NotifyBuffer     int
	ReviewLimit      int
	AlertLimit       int
}

type deviceKey struct {
	tenant, device string
}

// Engine - реализация ports.Engine. Методы безопасны для конкурентного
// вызова; пересчёт одного рейса выполняет один владелец (мьютекс рейса).
type Engine struct {
	tenant    string
	pol       domain.Policy
	plan      domain.Plan
	sources   map[string]SourceConfig
	clock     func() time.Time
	maxBurstS float64
	margin    time.Duration
	notifyBuf int
	patterns  map[string]domain.RoutePattern
	lines     map[string]*geo.Polyline
	trips     map[string]domain.TripInstance
	order     []string
	polSHA    string
	algorithm string
	grace     time.Duration
	noShow    time.Duration
	windows   map[string]domain.RecomputeWindow
	dates     map[string]string
	planDates map[string]bool
	blocks    map[string][]string

	ledger  ports.Ledger
	store   ports.ObservationStore
	revs    ports.RevisionStore
	zones   ports.ZoneStore
	audit   ports.AuditLog
	beacons ports.BeaconStore
	loc     *time.Location
	stopOf  map[string]string

	asgCfg  assign.Config
	asg     ports.AssignmentStore
	asgMu   sync.Mutex
	seeded  bool
	current atomic.Pointer[assignState]

	mu        sync.Mutex
	live      map[deviceKey]ports.LivePosition
	lastRecv  map[deviceKey]time.Time
	outages   map[deviceKey][]domain.Event
	finished  map[string]bool
	dirty     map[string]dirtyMark
	inflight  map[string]int
	idle      *sync.Cond
	watermark map[string]time.Time
	outageSeq map[deviceKey]int
	tripLocks map[string]*sync.Mutex
	pending   map[string]domain.PendingData
	started   map[string]bool
	checked   map[string]bool
	failed    map[string]string
	applied   map[string]string
	liveCand  map[deviceKey]domain.Observation
	clocks    map[deviceKey]domain.ClockOffsetEstimate

	zoneCache  []domain.InterferenceZone
	zoneLoaded bool
	zoneGen    uint64

	suggestMu    sync.Mutex
	suggestAt    time.Time
	suggestFound []routecontrol.SpoofSuggestion

	reviewMu    sync.Mutex
	review      map[string]*reviewQueue
	reviewLimit int

	alerts *alertBook

	subMu   sync.Mutex
	subs    map[int]subscription
	nextSub int
	seqs    map[string]uint64
	dropped int64
}

var (
	_ ports.Engine            = (*Engine)(nil)
	_ ports.TripRecomputer    = (*Engine)(nil)
	_ ports.RangeRecomputer   = (*Engine)(nil)
	_ ports.ReEvaluator       = (*Engine)(nil)
	_ ports.AlertSource       = (*Engine)(nil)
	_ ports.MapReader         = (*Engine)(nil)
	_ ports.Assigner          = (*Engine)(nil)
	_ ports.ClockOffsetReader = (*Engine)(nil)
	_ ports.DecisionRevoker   = (*Engine)(nil)
)

// New проверяет конфигурацию и создаёт ядро. Ошибка ErrConfig возвращается,
// если геометрия варианта некорректна, рейс ссылается на неизвестный вариант,
// идентификаторы рейсов повторяются, политика недопустима (оба критерия
// выключены, неверные параметры, горизонт исправлений вне 1..31 суток,
// содержание не кодируется для хеша) или начало суток обслуживания плана вне
// [0, 86400) с. Отсутствие КП при включённом критерии A не ошибка ядра:
// вердикты получают причину NO_CHECKPOINTS_CONFIGURED.
func New(cfg Config) (*Engine, error) {
	e := &Engine{
		tenant:      cfg.TenantID,
		pol:         cfg.Policy,
		plan:        cfg.Plan,
		sources:     map[string]SourceConfig{},
		clock:       cfg.Clock,
		maxBurstS:   cfg.MaxBurstS,
		notifyBuf:   cfg.NotifyBuffer,
		patterns:    map[string]domain.RoutePattern{},
		lines:       map[string]*geo.Polyline{},
		trips:       map[string]domain.TripInstance{},
		windows:     map[string]domain.RecomputeWindow{},
		dates:       map[string]string{},
		planDates:   map[string]bool{},
		blocks:      map[string][]string{},
		ledger:      cfg.Ledger,
		store:       cfg.Observations,
		revs:        cfg.Revisions,
		zones:       cfg.Zones,
		audit:       cfg.Audit,
		beacons:     cfg.Beacons,
		asg:         cfg.Assignments,
		loc:         planLocation(cfg.Plan.Timezone),
		stopOf:      map[string]string{},
		live:        map[deviceKey]ports.LivePosition{},
		lastRecv:    map[deviceKey]time.Time{},
		outages:     map[deviceKey][]domain.Event{},
		finished:    map[string]bool{},
		dirty:       map[string]dirtyMark{},
		inflight:    map[string]int{},
		watermark:   map[string]time.Time{},
		outageSeq:   map[deviceKey]int{},
		review:      map[string]*reviewQueue{},
		reviewLimit: cfg.ReviewLimit,
		tripLocks:   map[string]*sync.Mutex{},
		pending:     map[string]domain.PendingData{},
		started:     map[string]bool{},
		checked:     map[string]bool{},
		failed:      map[string]string{},
		applied:     map[string]string{},
		liveCand:    map[deviceKey]domain.Observation{},
		clocks:      map[deviceKey]domain.ClockOffsetEstimate{},
		alerts:      newAlertBook(cfg.AlertLimit),
		subs:        map[int]subscription{},
		seqs:        map[string]uint64{},
	}
	e.idle = sync.NewCond(&e.mu)
	if e.tenant == "" {
		e.tenant = DefaultTenant
	}
	for k, v := range cfg.Sources {
		e.sources[k] = v
	}
	if e.clock == nil {
		e.clock = time.Now
	}
	if e.maxBurstS <= 0 {
		e.maxBurstS = defaultMaxBurstS
	}
	switch {
	case cfg.KinematicMarginS > 0:
		e.margin = time.Duration(cfg.KinematicMarginS * float64(time.Second))
	case cfg.KinematicMarginS == 0:
		e.margin = time.Duration(marginBursts * e.maxBurstS * float64(time.Second))
	}
	if e.notifyBuf <= 0 {
		e.notifyBuf = defaultNotifyBuffer
	}
	if e.reviewLimit <= 0 {
		e.reviewLimit = defaultReviewLimit
	}
	if e.ledger == nil {
		e.ledger = memstore.NewLedger()
	}
	if e.store == nil {
		e.store = memstore.NewObservations()
	}
	if e.revs == nil {
		e.revs = memstore.NewRevisions()
	}
	if e.zones == nil {
		e.zones = memstore.NewZones()
	}
	if e.audit == nil {
		e.audit = memstore.NewAudit()
	}
	if e.beacons == nil {
		e.beacons = memstore.NewBeacons()
	}
	if e.asg == nil {
		e.asg = memstore.NewAssignments(e.clock)
	}
	if err := e.initRules(); err != nil {
		return nil, err
	}
	for _, p := range cfg.Plan.Patterns {
		line, err := geo.NewPolyline(p.Shape)
		if err != nil {
			return nil, fmt.Errorf("%w: pattern %s: %v", ErrConfig, p.PatternID, err)
		}
		if err := policy.Validate(cfg.Policy, p); err != nil && !errors.Is(err, policy.ErrNoCheckpoints) {
			return nil, fmt.Errorf("%w: pattern %s: %v", ErrConfig, p.PatternID, err)
		}
		e.patterns[p.PatternID] = p
		e.lines[p.PatternID] = line
		for _, st := range p.Stops {
			if _, seen := e.stopOf[st.BeaconID]; st.BeaconID != "" && !seen {
				e.stopOf[st.BeaconID] = st.StopID
			}
		}
	}
	for _, t := range cfg.Plan.Trips {
		if _, ok := e.patterns[t.PatternID]; !ok {
			return nil, fmt.Errorf("%w: trip %s: unknown pattern %s", ErrConfig, t.TripID, t.PatternID)
		}
		if _, dup := e.trips[t.TripID]; dup || t.TripID == "" {
			return nil, fmt.Errorf("%w: duplicate or empty trip id %q", ErrConfig, t.TripID)
		}
		e.trips[t.TripID] = t
		e.order = append(e.order, t.TripID)
		if t.BlockID != "" {
			e.blocks[t.BlockID] = append(e.blocks[t.BlockID], t.TripID)
		}
	}
	if err := e.initWindows(); err != nil {
		return nil, err
	}
	sort.Slice(e.order, func(i, j int) bool {
		a, b := e.trips[e.order[i]], e.trips[e.order[j]]
		if !a.PlannedStart.Equal(b.PlannedStart) {
			return a.PlannedStart.Before(b.PlannedStart)
		}
		return a.TripID < b.TripID
	})
	e.asgCfg = assign.Config{
		EarlyToleranceS: cfg.Policy.EarlyToleranceS,
		LateToleranceS:  cfg.Policy.LateToleranceS,
		DevicePatterns:  cfg.DevicePatterns,
	}
	e.current.Store(e.planState())
	return e, nil
}

// Ingest реализует ports.Engine. Сообщения обрабатываются в порядке пачки:
// разбор и нормализация, запись в журнал, добавление новых наблюдений в
// историю, продвижение live-позиции только более новым пригодным временем
// измерения, учёт потерь связи по receivedAt, возврат ТС из Stale и
// отметка затронутых рейсов. Сообщения канала ports.ChannelHistory
// (загрузка истории, telemetry-05) пишутся в историю и пересчитывают рейсы,
// но не двигают live-позицию, не закрывают потерю связи и не снимают Stale.
// Наблюдение рейса, принятое после конца окна автоматического пересчёта
// (дата суточного наряда закончилась, решение заказчика 2), сохраняется и
// становится ожидающими данными рейса (PendingData, IngestResult.Pending,
// уведомление trip.pending и оповещение) без новой ревизии: пересчёт
// запускает человек. Затем пересчитываются все отмеченные рейсы, каждый
// один раз на вызов. Возврат без ошибки означает, что каждый рейс,
// отмеченный этой пачкой, пересчитан с её данными и решение сохранено: если
// отметку забрал конкурентный вызов, Ingest ждёт окончания его пересчёта
// (settle), поэтому вызывающий может удалить долговременную работу пачки и
// подтвердить её брокеру. Revised содержит рейсы плана, только если в пачке
// есть сообщения арендатора плана: пачка другого арендатора не узнаёт рейсы
// плана, пересчитанные по чужим данным. Неразобранные сообщения считаются
// Rejected. Ошибка хранилища прерывает пачку: уже принятые сообщения
// остаются принятыми, их рейсы остаются отмеченными для следующего
// пересчёта.
func (e *Engine) Ingest(ctx context.Context, msgs []ports.RawMessage, receivedAt time.Time) (ports.IngestResult, error) {
	return e.ingest(ctx, msgs, func(int) time.Time { return receivedAt })
}

// TimedMessage - сообщение источника со своим временем приёма для
// IngestTimed.
type TimedMessage struct {
	Message    ports.RawMessage
	ReceivedAt time.Time
}

// IngestTimed принимает пачку сообщений с разными временами приёма (пачка
// брокера, в которой каждое сообщение несёт время приёма API) по правилам
// Ingest, но пересчитывает каждый затронутый рейс один раз на весь вызов, а
// не на каждую группу сообщений с одинаковым временем приёма (бэклог 19:
// одна ревизия рейса на вызов). Окно пересчёта, потеря связи и ожидающие
// данные определяются по времени приёма каждого сообщения.
func (e *Engine) IngestTimed(ctx context.Context, msgs []TimedMessage) (ports.IngestResult, error) {
	raw := make([]ports.RawMessage, len(msgs))
	for i, m := range msgs {
		raw[i] = m.Message
	}
	return e.ingest(ctx, raw, func(i int) time.Time { return msgs[i].ReceivedAt })
}

// ingest - общая часть Ingest и IngestTimed: receivedAt(i) - время приёма
// сообщения msgs[i].
func (e *Engine) ingest(ctx context.Context, msgs []ports.RawMessage, receivedAt func(int) time.Time) (ports.IngestResult, error) {
	res := ports.IngestResult{LiveAdvanced: []string{}, Revised: []string{}}
	var notes []ports.Notification
	advanced := map[string]bool{}
	marked := map[string]bool{}
	pending := map[string]bool{}
	planTenant := false
	defer func() { e.publish(notes) }()
	for i, m := range msgs {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		receivedAt := receivedAt(i)
		history := m.Channel == ports.ChannelHistory
		if m.Format == telemetry.FormatBeaconJSON {
			outcome, mk, err := e.ingestBeacon(ctx, m, receivedAt)
			switch {
			case errors.Is(err, errRejected):
				res.Rejected++
			case err != nil:
				return res, err
			case outcome == ports.LedgerDuplicate:
				res.Duplicates++
			default:
				res.Accepted++
				planTenant = planTenant || len(mk.marked) > 0 || len(mk.pending) > 0
				mk.addTo(marked, pending, &notes)
			}
			continue
		}
		p, err := e.parse(m, receivedAt)
		if err != nil {
			res.Rejected++
			continue
		}
		obs := p.Observation
		if obs.TenantID == e.tenant {
			planTenant = true
		}
		outcome, entry, err := e.ledger.Record(ctx, obs, p.PayloadSHA256, m.Payload)
		if err != nil {
			return res, fmt.Errorf("engine: ledger: %w", err)
		}
		if !history {
			e.noteLink(obs.TenantID, obs.DeviceID, receivedAt)
		}
		switch outcome {
		case ports.LedgerDuplicate:
			res.Duplicates++
		case ports.LedgerConflict:
			res.Conflicts++
		case ports.LedgerCrossSource:
			res.CrossSourceDuplicates++
		case ports.LedgerNew:
			obs.IngestOffset = entry.IngestOffset
			obs.ReceivedAt = entry.FirstReceivedAt
			if err := e.store.Append(ctx, []domain.Observation{obs}); err != nil {
				return res, fmt.Errorf("engine: history: %w", err)
			}
			res.Accepted++
			if obs.HasFlag(domain.FlagIDReused) {
				res.IDReused++
			}
			if !history {
				if n, moved, ok := e.advanceLive(obs); ok {
					notes = append(notes, n)
					if moved && !advanced[obs.DeviceID] {
						advanced[obs.DeviceID] = true
						res.LiveAdvanced = append(res.LiveAdvanced, obs.DeviceID)
					}
				}
			}
			e.markObservation(obs).addTo(marked, pending, &notes)
		}
		if !history {
			if n, ok := e.freshen(deviceKey{obs.TenantID, obs.DeviceID}); ok {
				notes = append(notes, n)
			}
		}
	}
	revised, revNotes, err := e.recomputeDirty(ctx)
	if err == nil {
		more, moreNotes, serr := e.settle(ctx, marked)
		revised, revNotes, err = append(revised, more...), append(revNotes, moreNotes...), serr
	}
	if planTenant {
		res.Revised = append(res.Revised, revised...)
	}
	notes = append(notes, revNotes...)
	if len(pending) > 0 {
		ids := sortedKeys(pending)
		res.Pending = ids
		notes = append(notes, e.pendingNotes(ctx, ids)...)
	}
	return res, err
}

// settle ждёт, пока рейсы ids не будут пересчитаны: ни один не
// пересчитывается другим вызовом и не отмечен для пересчёта. Отметку
// пачки может забрать конкурентный вызов (Ingest, Advance, Recompute
// другой горутины): тогда settle ждёт окончания его пересчёта, а рейс,
// снова отмеченный после сбоя чужого пересчёта, пересчитывает сам. Отмена
// ctx прерывает ожидание (stream-13): settle возвращает ошибку контекста,
// а не висит на чужом пересчёте. Возвращает рейсы с новой ревизией и
// уведомления собственных пересчётов.
func (e *Engine) settle(ctx context.Context, ids map[string]bool) ([]string, []ports.Notification, error) {
	var revised []string
	var notes []ports.Notification
	if len(ids) == 0 {
		return nil, nil, nil
	}
	stop := context.AfterFunc(ctx, func() {
		e.mu.Lock()
		e.idle.Broadcast()
		e.mu.Unlock()
	})
	defer stop()
	for {
		e.mu.Lock()
		for e.busy(ids) && ctx.Err() == nil {
			e.idle.Wait()
		}
		if err := ctx.Err(); err != nil {
			e.mu.Unlock()
			return revised, notes, err
		}
		pending := false
		for id := range ids {
			if _, ok := e.dirty[id]; ok {
				pending = true
				break
			}
		}
		e.mu.Unlock()
		if !pending {
			return revised, notes, nil
		}
		r, n, err := e.recomputeDirty(ctx)
		revised, notes = append(revised, r...), append(notes, n...)
		if err != nil {
			return revised, notes, err
		}
	}
}

// busy сообщает, пересчитывается ли сейчас хотя бы один рейс из ids.
// Вызывается под e.mu.
func (e *Engine) busy(ids map[string]bool) bool {
	for id := range ids {
		if e.inflight[id] > 0 {
			return true
		}
	}
	return false
}

// Advance реализует ports.Engine: рейсы, у которых asOf не раньше
// PlannedEnd + FinalizeGraceS, переводятся в FINISHED (fallback по плановому
// окончанию) и пересчитываются вместе с остальными отмеченными рейсами.
// Рейс, последняя ревизия которого уже окончательная (FINAL, например
// после перезапуска процесса или завершённый другим процессом), получает
// FINISHED из хранилища без пересчёта (бэклог 1, stream-08): перезапуск не
// завершает прошлые рейсы заново. Рейс без пригодных точек через
// NoShowAfterS после планового начала получает оповещение TRIP_NOT_STARTED.
// ТС без приёма дольше StaleAfterS на момент asOf получают Stale и
// уведомление position.delta. Возвращает рейсы с новой ревизией по
// возрастанию идентификатора.
func (e *Engine) Advance(ctx context.Context, asOf time.Time) ([]string, error) {
	if err := e.ensureAssignments(ctx); err != nil {
		return []string{}, err
	}
	e.mu.Lock()
	var due, quiet []string
	for _, id := range e.order {
		t := e.trips[id]
		switch {
		case !e.finished[id] && !asOf.Before(t.PlannedEnd.Add(e.grace)):
			due = append(due, id)
		case !e.started[id] && !e.checked[id] && !asOf.Before(t.PlannedStart.Add(e.noShow)):
			quiet = append(quiet, id)
		}
	}
	e.mu.Unlock()
	notes, err := e.finishDue(ctx, due, asOf)
	if err != nil {
		return []string{}, err
	}
	more, err := e.noShowAlerts(ctx, quiet, asOf)
	if err != nil {
		return []string{}, err
	}
	notes = append(notes, more...)
	notes = append(notes, e.markStale(asOf)...)
	revised, revNotes, err := e.recomputeDirty(ctx)
	e.publish(append(notes, revNotes...))
	if revised == nil {
		revised = []string{}
	}
	return revised, err
}

// finishDue переводит рейсы due в FINISHED на момент asOf. Рейс с
// окончательной последней ревизией получает FINISHED без отметки пересчёта,
// а ядро восстанавливает его ожидающие данные (restorePending): точки и
// посещения маяков, принятые после окна автоматического пересчёта и не
// учтённые ревизией, и подмену ТС, записанную после окончания рейса и не
// применённую человеком. Остальные рейсы отмечаются для пересчёта с поводом
// завершения. Возвращает уведомления о восстановленных ожидающих данных
// (trip.pending и оповещения).
func (e *Engine) finishDue(ctx context.Context, due []string, asOf time.Time) ([]ports.Notification, error) {
	var restored []string
	var list []domain.VehicleAssignment
	if len(due) > 0 && e.current.Load().any {
		got, err := e.asg.Assignments(ctx, e.tenant, ports.AssignmentQuery{})
		if err != nil {
			return nil, err
		}
		list = got
	}
	for _, id := range due {
		latest, had, err := e.revs.Latest(ctx, e.tenant, id)
		if err != nil {
			return nil, err
		}
		final := had && latest.Status == domain.StatusFinal
		if final {
			ok, err := e.restorePending(ctx, id, latest, asOf, list)
			if err != nil {
				return nil, err
			}
			if ok {
				restored = append(restored, id)
			}
		}
		e.mu.Lock()
		e.finished[id] = true
		if had {
			e.started[id] = true
		}
		if !final {
			m := e.dirty[id]
			m.finish = true
			e.dirty[id] = m
		}
		e.mu.Unlock()
	}
	if len(restored) == 0 {
		return nil, nil
	}
	return e.pendingNotes(ctx, restored), nil
}

// Recompute отмечает для пересчёта рейсы tripIDs (все рейсы плана, если
// список пуст) и пересчитывает их по истории из хранилища; используется
// после перезапуска процесса над теми же хранилищами, при восстановлении
// долговременной работы и для повторного воспроизведения. Это
// автоматический пересчёт: он учитывает только данные, принятые в окне
// автоматического пересчёта или уже применённые человеком, и не меняет
// окончательный вердикт, посчитанный по другим правилам, без новых данных.
// Неизвестные идентификаторы пропускаются. Возвращает рейсы с новой
// ревизией по возрастанию идентификатора.
func (e *Engine) Recompute(ctx context.Context, tripIDs ...string) ([]string, error) {
	if len(tripIDs) == 0 {
		tripIDs = e.order
	}
	e.mu.Lock()
	for _, id := range tripIDs {
		if _, ok := e.trips[id]; ok {
			e.dirty[id] = e.dirty[id]
		}
	}
	e.mu.Unlock()
	revised, notes, err := e.recomputeDirty(ctx)
	e.publish(notes)
	if revised == nil {
		revised = []string{}
	}
	return revised, err
}

// Trips реализует ports.Engine: сводки всех рейсов плана по плановому началу.
// Все рейсы плана принадлежат арендатору плана. Рейс без ревизий имеет
// Lifecycle SCHEDULED (или FINISHED после Advance), Result UNKNOWN и
// Revision 0. Сводка несёт дату обслуживания, пояс плана, выход, корзину
// сводки, живое состояние ожидающих данных, признак «нужно повторное
// решение» и окна пересчёта рейса.
func (e *Engine) Trips(ctx context.Context) ([]ports.TripSummary, error) {
	now := e.clock().UTC()
	out := make([]ports.TripSummary, 0, len(e.order))
	for _, id := range e.order {
		s, err := e.tripSummary(ctx, id, now)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

// tripSummary возвращает сводку рейса id на момент now.
func (e *Engine) tripSummary(ctx context.Context, id string, now time.Time) (ports.TripSummary, error) {
	t := e.trips[id]
	s := ports.TripSummary{
		TripID: id, TenantID: e.tenant, PatternID: t.PatternID, VehicleID: e.vehicleOf(t),
		PlannedStart: t.PlannedStart, PlannedEnd: t.PlannedEnd,
		Lifecycle: domain.LifecycleScheduled, Status: domain.StatusProvisional,
		Result: domain.TriUnknown, ReasonCodes: []string{},
		ServiceDate: e.dates[id], Timezone: e.plan.Timezone, BlockID: t.BlockID, Window: e.windows[id],
	}
	v, had, err := e.revs.Latest(ctx, e.tenant, id)
	if err != nil {
		return ports.TripSummary{}, err
	}
	e.mu.Lock()
	finished := e.finished[id]
	e.mu.Unlock()
	if had {
		s.Lifecycle, s.Status, s.Result, s.Revision = v.Lifecycle, v.Status, v.Result, v.Revision
		s.ReasonCodes = append(s.ReasonCodes, v.ReasonCodes...)
		s.NeedsDecision = !v.NeedsDecision.Since.IsZero()
		if v.VehicleID != "" {
			s.VehicleID = v.VehicleID
		}
	} else if finished {
		s.Lifecycle = domain.LifecycleFinished
	}
	s.Pending = e.livePending(id, now)
	s.Bucket = e.bucket(t, v, had, now)
	return s, nil
}

// Trip реализует ports.Engine: последняя ревизия вердикта рейса
// арендатора плана; ревизии рейса с тем же идентификатором других
// арендаторов в общем хранилище не видны. Ревизии, сохранённые без ТС,
// получают ТС рейса.
func (e *Engine) Trip(ctx context.Context, tripID string) (domain.Verdict, bool, error) {
	v, ok, err := e.revs.Latest(ctx, e.tenant, tripID)
	if err != nil || !ok {
		return v, ok, err
	}
	return e.stamp(v), true, nil
}

// Revisions реализует ports.Engine: все ревизии рейса по возрастанию номера
// с тем же заполнением арендатора и ТС, что в Trip.
func (e *Engine) Revisions(ctx context.Context, tripID string) ([]domain.Verdict, error) {
	vs, err := e.revs.History(ctx, e.tenant, tripID)
	if err != nil {
		return nil, err
	}
	for i := range vs {
		vs[i] = e.stamp(vs[i])
	}
	return vs, nil
}

// Live реализует ports.Engine. Stale вычисляется на момент Clock: от
// последнего приёма любого разобранного сообщения устройства прошло больше
// StaleAfterS секунд, либо переход в Stale уже опубликован.
func (e *Engine) Live(ctx context.Context, tenantID, deviceID string) (ports.LivePosition, bool, error) {
	if err := ctx.Err(); err != nil {
		return ports.LivePosition{}, false, err
	}
	now := e.clock()
	e.mu.Lock()
	defer e.mu.Unlock()
	k := deviceKey{tenantID, deviceID}
	p, ok := e.live[k]
	if !ok {
		return ports.LivePosition{}, false, nil
	}
	return e.withStale(k, p, now), true, nil
}

// Fleet реализует ports.Engine: live-позиции всех устройств по возрастанию
// (TenantID, DeviceID).
func (e *Engine) Fleet(ctx context.Context) ([]ports.LivePosition, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	now := e.clock()
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]ports.LivePosition, 0, len(e.live))
	for k, p := range e.live {
		out = append(out, e.withStale(k, p, now))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].TenantID != out[j].TenantID {
			return out[i].TenantID < out[j].TenantID
		}
		return out[i].DeviceID < out[j].DeviceID
	})
	return out, nil
}

// LinkOutages реализует ports.Engine: интервалы потери связи устройства
// арендатора tenantID (LINK_OUTAGE) - разрывы по времени приёма длиннее
// LinkAlertS по возрастанию начала. Восстановленная история не удаляет эти
// интервалы. Неизвестное устройство даёт пустой список.
func (e *Engine) LinkOutages(ctx context.Context, tenantID, deviceID string) ([]domain.Event, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	src := e.outages[deviceKey{tenantID, deviceID}]
	out := make([]domain.Event, len(src))
	for i, ev := range src {
		out[i] = memstore.CloneEvent(ev)
	}
	return out, nil
}

// Review реализует ports.Engine: наблюдения арендатора tenantID, ожидающие
// разбора (не назначены рейсу или назначены неоднозначно), в порядке
// приёма; хранятся не больше Config.ReviewLimit новейших наблюдений
// арендатора. Очередь каждого арендатора отдельная и читается под своей
// блокировкой, поэтому чтение не задерживает приём и не зависит от размера
// очередей других арендаторов.
func (e *Engine) Review(ctx context.Context, tenantID string) ([]ports.ReviewItem, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	e.reviewMu.Lock()
	defer e.reviewMu.Unlock()
	q := e.review[tenantID]
	if q == nil {
		return []ports.ReviewItem{}, nil
	}
	return q.snapshot(), nil
}

// addReview добавляет наблюдение в очередь разбора его арендатора.
func (e *Engine) addReview(item ports.ReviewItem) {
	e.reviewMu.Lock()
	defer e.reviewMu.Unlock()
	q := e.review[item.TenantID]
	if q == nil {
		q = &reviewQueue{}
		e.review[item.TenantID] = q
	}
	q.push(item, e.reviewLimit)
}

// reviewQueue - очередь разбора одного арендатора: кольцо не больше limit
// новейших наблюдений в порядке приёма; head - позиция самого старого
// наблюдения заполненного кольца, dropped - число вытесненных.
type reviewQueue struct {
	items   []ports.ReviewItem
	head    int
	dropped int64
}

// push добавляет наблюдение it, вытесняя самое старое при заполненной
// очереди.
func (q *reviewQueue) push(it ports.ReviewItem, limit int) {
	if len(q.items) < limit {
		q.items = append(q.items, it)
		return
	}
	q.items[q.head] = it
	q.head = (q.head + 1) % len(q.items)
	q.dropped++
}

// snapshot возвращает копию очереди от самого старого наблюдения к новейшему.
func (q *reviewQueue) snapshot() []ports.ReviewItem {
	n := len(q.items)
	out := make([]ports.ReviewItem, 0, n)
	for i := 0; i < n; i++ {
		r := q.items[(q.head+i)%n]
		r.Candidates = append([]string(nil), r.Candidates...)
		out = append(out, r)
	}
	return out
}

// TripWindow возвращает окно назначения рейса и устройство, наблюдения
// которого ему назначаются (пусто, если устройства нет или их несколько).
func (e *Engine) TripWindow(tripID string) (assign.Window, string, bool) {
	a := e.table()
	w, ok := a.Window(tripID)
	d, _ := a.Device(tripID)
	return w, d, ok
}

// KinematicMargin возвращает запас истории устройства вокруг окна рейса, на
// которой работает кинематический фильтр: наблюдение в этом запасе меняет
// контекст фильтра и отмечает рейс для пересчёта (см. Config.KinematicMarginS).
func (e *Engine) KinematicMargin() time.Duration {
	return e.margin
}

// DroppedNotifications возвращает число уведомлений, не доставленных
// подписчикам из-за переполнения их каналов.
func (e *Engine) DroppedNotifications() int64 {
	e.subMu.Lock()
	defer e.subMu.Unlock()
	return e.dropped
}

// parse разбирает сообщение m по его формату с настройками источника.
// Возвращает ошибку для неизвестного формата, несовпадения арендатора с
// настройкой источника и неразбираемого содержимого.
func (e *Engine) parse(m ports.RawMessage, receivedAt time.Time) (telemetry.ParsedPoint, error) {
	src := e.sources[m.SourceID]
	tenant := m.TenantID
	switch {
	case tenant == "" && src.TenantID != "":
		tenant = src.TenantID
	case tenant == "":
		tenant = e.tenant
	case src.TenantID != "" && src.TenantID != tenant:
		return telemetry.ParsedPoint{}, fmt.Errorf("engine: source %s belongs to another tenant", m.SourceID)
	}
	opt := telemetry.PointOptions{TenantID: tenant, SourceID: m.SourceID, Location: src.Location, ReceivedAt: receivedAt, Policy: e.pol}
	switch m.Format {
	case telemetry.FormatPointJSON:
		return telemetry.ParsePointJSON(m.Payload, opt)
	case telemetry.FormatCtrlCSVRow:
		return telemetry.ParseCtrlRow(m.Payload, opt)
	}
	return telemetry.ParsedPoint{}, fmt.Errorf("engine: unknown format %q", m.Format)
}

// noteLink учитывает приём сообщения устройства в момент receivedAt: разрыв
// после предыдущего приёма длиннее LinkAlertS записывается как LINK_OUTAGE
// (хранятся outageLimit новейших интервалов устройства, номер в
// идентификаторе продолжает расти). Время приёма раньше уже учтённого не
// меняет состояние.
func (e *Engine) noteLink(tenantID, deviceID string, receivedAt time.Time) {
	k := deviceKey{tenantID, deviceID}
	e.mu.Lock()
	defer e.mu.Unlock()
	last, ok := e.lastRecv[k]
	if ok && receivedAt.Sub(last) > time.Duration(e.pol.LinkAlertS)*time.Second {
		dur := receivedAt.Sub(last).Seconds()
		e.outageSeq[k]++
		if list := e.outages[k]; len(list) >= outageLimit {
			e.outages[k] = append(list[:0:0], list[len(list)-outageLimit+1:]...)
		}
		e.outages[k] = append(e.outages[k], domain.Event{
			ID:                fmt.Sprintf("%s/%s/link/%d", tenantID, deviceID, e.outageSeq[k]),
			Type:              domain.EventLinkOutage,
			Start:             domain.TimeBound{Earliest: last, Latest: last},
			End:               domain.TimeBound{Earliest: receivedAt, Latest: receivedAt},
			ObservedDurationS: dur,
			MaxDurationS:      dur,
			Confirmed:         true,
			Note:              "по времени приёма",
		})
	}
	if !ok || receivedAt.After(last) {
		e.lastRecv[k] = receivedAt
	}
}

// Ворота live-позиции (telemetry-13): переход длиннее liveJumpM быстрее
// ImpliedSpeedMaxKmh или точка дальше liveFarM от линии рейса, которому
// она назначена, маркер не двигают; маркер переходит к новому положению
// после двух согласованных между собой точек, разнесённых не меньше чем на
// liveConfirm.
const (
	liveJumpM   = 30.0
	liveFarM    = 5000.0
	liveConfirm = 20 * time.Second
)

// advanceLive продвигает live-позицию устройства наблюдением obs, если оно
// пригодно как доказательство положения, строго новее текущей позиции по
// времени измерения и правдоподобно (ворота live-позиции): новая запись
// свежая (Stale = false). Неправдоподобная точка маркер не двигает: запись
// получает Suspect = true и новую версию, а точка запоминается кандидатом;
// следующая точка, согласованная с кандидатом и позже него на liveConfirm
// и больше, переносит маркер. Первая точка устройства принимается всегда
// (Suspect - если она дальше liveFarM от линии своего рейса). Возвращает
// уведомление position.delta, признак переноса маркера и признак
// уведомления.
func (e *Engine) advanceLive(obs domain.Observation) (ports.Notification, bool, bool) {
	if !obs.UsableForGeometry() {
		return ports.Notification{}, false, false
	}
	far := e.farFromTrip(obs)
	k := deviceKey{obs.TenantID, obs.DeviceID}
	e.mu.Lock()
	defer e.mu.Unlock()
	cur, ok := e.live[k]
	if ok && !obs.EventTime.After(cur.EventTime) {
		return ports.Notification{}, false, false
	}
	if ok && (far || e.implausible(cur.Pos, cur.EventTime, *obs.Pos, obs.EventTime)) {
		cand, has := e.liveCand[k]
		confirmed := has && obs.EventTime.Sub(cand.EventTime) >= liveConfirm && !e.implausible(*cand.Pos, cand.EventTime, *obs.Pos, obs.EventTime)
		if !confirmed {
			if !has || e.implausible(*cand.Pos, cand.EventTime, *obs.Pos, obs.EventTime) {
				e.liveCand[k] = obs
			}
			cur.Suspect = true
			cur.Version++
			e.live[k] = cur
			return positionNote(cur), false, true
		}
	}
	delete(e.liveCand, k)
	p := ports.LivePosition{
		TenantID:   obs.TenantID,
		DeviceID:   obs.DeviceID,
		EventID:    obs.EventID,
		EventTime:  obs.EventTime,
		ReceivedAt: obs.ReceivedAt,
		Pos:        *obs.Pos,
		SpeedMps:   cloneFloat(obs.SpeedMps),
		BearingDeg: cloneFloat(obs.BearingDeg),
		Version:    cur.Version + 1,
		Suspect:    !ok && far,
	}
	e.live[k] = p
	return positionNote(p), true, true
}

// implausible сообщает, что переход из a (момент ta) в b (момент tb)
// длиннее liveJumpM и быстрее ImpliedSpeedMaxKmh (ImpliedSpeedMaxKmh <= 0
// выключает проверку скорости).
func (e *Engine) implausible(a domain.LatLon, ta time.Time, b domain.LatLon, tb time.Time) bool {
	d := geo.DistanceM(a, b)
	if d <= liveJumpM || e.pol.ImpliedSpeedMaxKmh <= 0 {
		return false
	}
	dt := tb.Sub(ta).Seconds()
	return dt <= 0 || d/dt*3.6 > e.pol.ImpliedSpeedMaxKmh
}

// farFromTrip сообщает, что точка obs назначена рейсу плана и лежит дальше
// liveFarM от линии его варианта.
func (e *Engine) farFromTrip(obs domain.Observation) bool {
	if obs.TenantID != e.tenant {
		return false
	}
	a := e.table().Assign(obs.DeviceID, obs.EventTime)
	if a.Outcome != assign.Assigned {
		return false
	}
	line := e.lines[e.trips[a.TripID].PatternID]
	return line != nil && line.Locate(*obs.Pos).DistanceM > liveFarM
}

// freshen снимает признак Stale с live-записи устройства k после приёма
// его сообщения: версия записи растёт, подписчики получают position.delta.
// Возвращает false, если записи нет или она не была в Stale.
func (e *Engine) freshen(k deviceKey) (ports.Notification, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	p, ok := e.live[k]
	if !ok || !p.Stale {
		return ports.Notification{}, false
	}
	p.Stale = false
	p.Version++
	e.live[k] = p
	return positionNote(p), true
}

// markStale переводит в Stale live-записи устройств, у которых на момент
// asOf от последнего приёма прошло больше StaleAfterS секунд, и возвращает
// уведомления position.delta по возрастанию (TenantID, DeviceID). Обратный
// переход выполняет только приём сообщения (freshen), поэтому asOf в
// прошлом не снимает Stale. StaleAfterS <= 0 выключает проверку.
func (e *Engine) markStale(asOf time.Time) []ports.Notification {
	if e.pol.StaleAfterS <= 0 {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	keys := make([]deviceKey, 0, len(e.live))
	for k, p := range e.live {
		if !p.Stale && e.isStale(k, p, asOf) {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].tenant != keys[j].tenant {
			return keys[i].tenant < keys[j].tenant
		}
		return keys[i].device < keys[j].device
	})
	notes := make([]ports.Notification, 0, len(keys))
	for _, k := range keys {
		p := e.live[k]
		p.Stale = true
		p.Version++
		e.live[k] = p
		notes = append(notes, positionNote(p))
	}
	return notes
}

// isStale сообщает, прошло ли на момент now больше StaleAfterS секунд от
// последнего приёма сообщения устройства k (или от приёма точки позиции p).
// Вызывается под e.mu.
func (e *Engine) isStale(k deviceKey, p ports.LivePosition, now time.Time) bool {
	if e.pol.StaleAfterS <= 0 {
		return false
	}
	last := p.ReceivedAt
	if r, ok := e.lastRecv[k]; ok && r.After(last) {
		last = r
	}
	return now.Sub(last) > time.Duration(e.pol.StaleAfterS)*time.Second
}

// marks - итог назначения нового наблюдения или посещения маяка: рейсы,
// отмеченные для пересчёта, рейсы, получившие ожидающие данные (окно
// автоматического пересчёта закрыто), и уведомления об оповещениях.
type marks struct {
	marked  []string
	pending []string
	notes   []ports.Notification
}

// addTo добавляет итог назначения в множества пачки и её уведомления.
func (m marks) addTo(marked, pending map[string]bool, notes *[]ports.Notification) {
	for _, id := range m.marked {
		marked[id] = true
	}
	for _, id := range m.pending {
		pending[id] = true
	}
	*notes = append(*notes, m.notes...)
}

// markObservation назначает новое наблюдение рейсу и отмечает для пересчёта
// этот рейс и рейсы того же устройства, в окрестность окна которых
// (KinematicMarginS) попадает наблюдение: оно входит в контекст их
// кинематического фильтра. Рейс, окно автоматического пересчёта которого на
// момент приёма закрыто, не отмечается: его собственное наблюдение
// становится ожидающими данными (решение заказчика 2), а наблюдение в
// запасе окна ничего не меняет. Пригодная точка рейса закрывает оповещение
// TRIP_NOT_STARTED. Наблюдение без рейса или с неоднозначным рейсом
// попадает в список разбора; неоднозначное наблюдение рейса без ТС,
// заявленного несколькими устройствами, отмечает этот рейс, чтобы в пути
// он получил ревизию с ASSIGNMENT_PENDING (бэклог 3), хотя само
// наблюдение рейсу не назначено.
func (e *Engine) markObservation(obs domain.Observation) marks {
	table := e.table()
	e.mu.Lock()
	defer e.mu.Unlock()
	item := ports.ReviewItem{TenantID: obs.TenantID, SourceID: obs.SourceID, DeviceID: obs.DeviceID, EventID: obs.EventID, EventTime: obs.EventTime, ReceivedAt: obs.ReceivedAt}
	switch {
	case obs.EventTime.IsZero():
		item.Outcome, item.Reason = ports.ReviewUnassigned, "no confirmed event time"
		e.addReview(item)
		return marks{}
	case obs.TenantID != e.tenant:
		item.Outcome, item.Reason = ports.ReviewUnassigned, "tenant without plan"
		e.addReview(item)
		return marks{}
	}
	var out marks
	for _, id := range table.Near(obs.DeviceID, obs.EventTime, e.margin) {
		if e.stageAt(id, obs.ReceivedAt) != domain.RecomputeAuto {
			continue
		}
		m := e.dirty[id]
		m.context = true
		e.dirty[id] = m
		out.marked = append(out.marked, id)
	}
	a := table.Assign(obs.DeviceID, obs.EventTime)
	if a.Outcome != assign.Assigned {
		item.Outcome, item.Candidates = ports.ReviewUnassigned, a.Candidates
		item.Reason = "outside planned trip windows"
		if a.Outcome == assign.Ambiguous {
			item.Outcome, item.Reason = ports.ReviewAmbiguous, "several candidate trips"
		}
		if date := domain.ServiceDateOf(obs.EventTime, e.loc, e.plan.ServiceDayStartS); a.Outcome == assign.Unassigned && !e.planDates[date] {
			item.Code, item.Reason = domain.ReasonPlanMissing, "нет опубликованного плана на дату обслуживания "+date
			if n, created := e.alerts.raiseOnce(e.planMissingAlert(date, obs.ReceivedAt)); created {
				out.notes = append(out.notes, alertNote(n))
			}
		}
		for _, id := range a.Candidates {
			if _, single := table.Device(id); single || e.stageAt(id, obs.ReceivedAt) != domain.RecomputeAuto {
				continue
			}
			m := e.dirty[id]
			m.data = true
			e.dirty[id] = m
			out.marked = append(out.marked, id)
		}
		e.addReview(item)
		return out
	}
	if obs.UsableForGeometry() {
		e.started[a.TripID] = true
		if n, ok := e.alerts.resolve(e.tenant, alertID(ports.AlertTripNotStarted, a.TripID), obs.ReceivedAt); ok {
			out.notes = append(out.notes, alertNote(n))
		}
	}
	if stage := e.stageAt(a.TripID, obs.ReceivedAt); stage != domain.RecomputeAuto {
		e.addPending(a.TripID, obs.ReceivedAt, obs.EventTime, 1, stage)
		out.pending = append(out.pending, a.TripID)
		return out
	}
	m := e.dirty[a.TripID]
	m.data = true
	if wm, ok := e.watermark[a.TripID]; ok && obs.EventTime.Before(wm) {
		m.late = true
	}
	e.dirty[a.TripID] = m
	if wm := e.watermark[a.TripID]; obs.EventTime.After(wm) {
		e.watermark[a.TripID] = obs.EventTime
	}
	out.marked = append(out.marked, a.TripID)
	return out
}

// withStale возвращает копию позиции p с признаком Stale на момент now:
// опубликованный переход в Stale или вычисленный по времени приёма.
// Вызывается под e.mu.
func (e *Engine) withStale(k deviceKey, p ports.LivePosition, now time.Time) ports.LivePosition {
	p.SpeedMps, p.BearingDeg = cloneFloat(p.SpeedMps), cloneFloat(p.BearingDeg)
	p.Stale = p.Stale || e.isStale(k, p, now)
	return p
}

// stamp заполняет у ревизии v пустые TenantID и VehicleID арендатором плана
// и ТС рейса: так ревизии, сохранённые до появления этих полей, проходят
// проверку арендатора в API.
func (e *Engine) stamp(v domain.Verdict) domain.Verdict {
	if v.TenantID == "" {
		v.TenantID = e.tenant
	}
	if t, ok := e.trips[v.TripID]; ok && v.VehicleID == "" {
		v.VehicleID = e.vehicleOf(t)
	}
	return v
}

// tripLock возвращает мьютекс владельца пересчёта рейса.
func (e *Engine) tripLock(tripID string) *sync.Mutex {
	e.mu.Lock()
	defer e.mu.Unlock()
	l, ok := e.tripLocks[tripID]
	if !ok {
		l = &sync.Mutex{}
		e.tripLocks[tripID] = l
	}
	return l
}

// FailedTrips возвращает рейсы, пересчёт которых завершился паникой
// (stream-13), с текстом паники, по возрастанию идентификатора: такой рейс
// не висит и не блокирует пересчёт других рейсов, а снова пересчитывается
// при следующих данных или запросе; признак снимается успешным пересчётом.
func (e *Engine) FailedTrips() map[string]string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make(map[string]string, len(e.failed))
	for k, v := range e.failed {
		out[k] = v
	}
	return out
}

// positionNote возвращает уведомление position.delta с копией записи p.
func positionNote(p ports.LivePosition) ports.Notification {
	payload := p
	payload.SpeedMps, payload.BearingDeg = cloneFloat(p.SpeedMps), cloneFloat(p.BearingDeg)
	return ports.Notification{Kind: NotifyPositionDelta, TenantID: p.TenantID, DeviceID: p.DeviceID, Version: p.Version, Payload: payload}
}

func cloneFloat(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// sortedKeys возвращает ключи множества m по возрастанию.
func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return slices.Sorted(slices.Values(out))
}
