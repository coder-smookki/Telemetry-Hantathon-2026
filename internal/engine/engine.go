// Package engine реализует ports.Engine - бизнес-ядро Transit Lab в памяти
// процесса: приём и нормализация сообщений, журнал дедупликации, live- и
// историческая проекции, назначение рейсам, пересчёт контроля трассы,
// остановок и критериев, неизменяемые ревизии вердиктов и уведомления.
// Хранилища подключаются через контракты ports; по умолчанию используются
// хранилища memstore. Время задаётся явно (receivedAt, asOf, Config.Clock),
// поэтому одинаковая история даёт одинаковый итог.
package engine

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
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
// ГЛОНАСС/GPS и посещения Bluetooth-маяков входят в расчёт рейса.
const Version = "engine-3"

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
// решения диспетчера хранятся в цепочке ревизий (Revisions).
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
	Clock            func() time.Time
	MaxBurstS        float64
	KinematicMarginS float64
	NotifyBuffer     int
	ReviewLimit      int
}

type deviceKey struct {
	tenant, device string
}

// dirtyMark - причины пересчёта рейса: data - новое наблюдение рейса, late
// - наблюдение старше уже виденного водяного знака рейса, finish -
// завершение по плановому времени, context - наблюдение того же
// устройства в запасе окна рейса (контекст кинематического фильтра),
// requested - пересчёт по запросу инженера, zone - изменение зон помех.
type dirtyMark struct {
	data, late, finish, context, requested, zone bool
}

// merge возвращает объединение причин m и o.
func (m dirtyMark) merge(o dirtyMark) dirtyMark {
	return dirtyMark{
		data: m.data || o.data, late: m.late || o.late, finish: m.finish || o.finish, context: m.context || o.context,
		requested: m.requested || o.requested, zone: m.zone || o.zone,
	}
}

// contextOnly сообщает, что рейс отмечен только наблюдением в запасе окна:
// такая отметка не создаёт первую ревизию рейса, потому что без своих
// наблюдений контекст фильтра на решение не влияет.
func (m dirtyMark) contextOnly() bool {
	return m.context && !m.data && !m.late && !m.finish && !m.requested && !m.zone
}

// withoutOwnData сообщает, что рейс отмечен без новых данных и без
// завершения (пересчёт по запросу, зона помех, контекст): такая отметка не
// создаёт первую ревизию рейса без собственных наблюдений.
func (m dirtyMark) withoutOwnData() bool {
	return !m.data && !m.late && !m.finish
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
	assigner  *assign.Assigner
	patterns  map[string]domain.RoutePattern
	lines     map[string]*geo.Polyline
	trips     map[string]domain.TripInstance
	order     []string

	ledger  ports.Ledger
	store   ports.ObservationStore
	revs    ports.RevisionStore
	zones   ports.ZoneStore
	audit   ports.AuditLog
	beacons ports.BeaconStore
	loc     *time.Location
	stopOf  map[string]string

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

	zoneCache  []domain.InterferenceZone
	zoneLoaded bool
	zoneGen    uint64

	suggestMu    sync.Mutex
	suggestAt    time.Time
	suggestFound []routecontrol.SpoofSuggestion

	reviewMu    sync.Mutex
	review      map[string]*reviewQueue
	reviewLimit int

	subMu   sync.Mutex
	subs    map[int]subscription
	nextSub int
	seqs    map[string]uint64
	dropped int64
}

var _ ports.Engine = (*Engine)(nil)

// New проверяет конфигурацию и создаёт ядро. Ошибка ErrConfig возвращается,
// если геометрия варианта некорректна, рейс ссылается на неизвестный вариант,
// идентификаторы рейсов повторяются или политика недопустима (оба критерия
// выключены, неверные параметры). Отсутствие КП при включённом критерии A не
// ошибка ядра: вердикты получают причину NO_CHECKPOINTS_CONFIGURED.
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
		ledger:      cfg.Ledger,
		store:       cfg.Observations,
		revs:        cfg.Revisions,
		zones:       cfg.Zones,
		audit:       cfg.Audit,
		beacons:     cfg.Beacons,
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
	}
	sort.Slice(e.order, func(i, j int) bool {
		a, b := e.trips[e.order[i]], e.trips[e.order[j]]
		if !a.PlannedStart.Equal(b.PlannedStart) {
			return a.PlannedStart.Before(b.PlannedStart)
		}
		return a.TripID < b.TripID
	})
	e.assigner = assign.New(cfg.Plan, assign.Config{
		EarlyToleranceS: cfg.Policy.EarlyToleranceS,
		LateToleranceS:  cfg.Policy.LateToleranceS,
		DevicePatterns:  cfg.DevicePatterns,
	})
	return e, nil
}

// Ingest реализует ports.Engine. Сообщения обрабатываются в порядке пачки:
// разбор и нормализация, запись в журнал, добавление новых наблюдений в
// историю, продвижение live-позиции только более новым пригодным временем
// измерения, учёт потерь связи по receivedAt, возврат ТС из Stale и
// отметка затронутых рейсов. Затем пересчитываются все отмеченные рейсы.
// Возврат без ошибки означает, что каждый рейс, отмеченный этой пачкой,
// пересчитан с её данными и решение сохранено: если отметку забрал
// конкурентный вызов, Ingest ждёт окончания его пересчёта (settle), поэтому
// вызывающий может удалить долговременную работу пачки и подтвердить её
// брокеру. Revised содержит рейсы плана, только если в пачке есть сообщения
// арендатора плана: пачка другого арендатора не узнаёт рейсы плана,
// пересчитанные по чужим данным. Неразобранные сообщения считаются
// Rejected. Ошибка хранилища прерывает пачку: уже принятые сообщения
// остаются принятыми, их рейсы остаются отмеченными для следующего
// пересчёта.
func (e *Engine) Ingest(ctx context.Context, msgs []ports.RawMessage, receivedAt time.Time) (ports.IngestResult, error) {
	res := ports.IngestResult{LiveAdvanced: []string{}, Revised: []string{}}
	var notes []ports.Notification
	advanced := map[string]bool{}
	marked := map[string]bool{}
	planTenant := false
	defer func() { e.publish(notes) }()
	for _, m := range msgs {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		if m.Format == telemetry.FormatBeaconJSON {
			outcome, ids, err := e.ingestBeacon(ctx, m, receivedAt)
			switch {
			case errors.Is(err, errRejected):
				res.Rejected++
			case err != nil:
				return res, err
			case outcome == ports.LedgerDuplicate:
				res.Duplicates++
			default:
				res.Accepted++
				for _, id := range ids {
					marked[id], planTenant = true, true
				}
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
		e.noteLink(obs.TenantID, obs.DeviceID, receivedAt)
		switch outcome {
		case ports.LedgerDuplicate:
			res.Duplicates++
		case ports.LedgerConflict:
			res.Conflicts++
		case ports.LedgerNew:
			obs.IngestOffset = entry.IngestOffset
			obs.ReceivedAt = entry.FirstReceivedAt
			if err := e.store.Append(ctx, []domain.Observation{obs}); err != nil {
				return res, fmt.Errorf("engine: history: %w", err)
			}
			res.Accepted++
			if n, ok := e.advanceLive(obs); ok {
				notes = append(notes, n)
				if !advanced[obs.DeviceID] {
					advanced[obs.DeviceID] = true
					res.LiveAdvanced = append(res.LiveAdvanced, obs.DeviceID)
				}
			}
			for _, id := range e.markObservation(obs) {
				marked[id] = true
			}
		}
		if n, ok := e.freshen(deviceKey{obs.TenantID, obs.DeviceID}); ok {
			notes = append(notes, n)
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
	return res, err
}

// settle ждёт, пока рейсы ids не будут пересчитаны: ни один не
// пересчитывается другим вызовом и не отмечен для пересчёта. Отметку
// пачки может забрать конкурентный вызов (Ingest, Advance, Recompute
// другой горутины): тогда settle ждёт окончания его пересчёта, а рейс,
// снова отмеченный после сбоя чужого пересчёта, пересчитывает сам.
// Возвращает рейсы с новой ревизией и уведомления собственных пересчётов.
func (e *Engine) settle(ctx context.Context, ids map[string]bool) ([]string, []ports.Notification, error) {
	var revised []string
	var notes []ports.Notification
	for len(ids) > 0 {
		if err := ctx.Err(); err != nil {
			return revised, notes, err
		}
		e.mu.Lock()
		for e.busy(ids) {
			e.idle.Wait()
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
	return revised, notes, nil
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
// окончанию) и пересчитываются вместе с остальными отмеченными рейсами;
// ТС без приёма дольше StaleAfterS на момент asOf получают Stale и
// уведомление position.delta. Возвращает рейсы с новой ревизией по
// возрастанию идентификатора.
func (e *Engine) Advance(ctx context.Context, asOf time.Time) ([]string, error) {
	grace := time.Duration(e.pol.FinalizeGraceS) * time.Second
	e.mu.Lock()
	for _, id := range e.order {
		if e.finished[id] {
			continue
		}
		if t := e.trips[id]; !asOf.Before(t.PlannedEnd.Add(grace)) {
			e.finished[id] = true
			m := e.dirty[id]
			m.finish = true
			e.dirty[id] = m
		}
	}
	e.mu.Unlock()
	notes := e.markStale(asOf)
	revised, revNotes, err := e.recomputeDirty(ctx)
	e.publish(append(notes, revNotes...))
	if revised == nil {
		revised = []string{}
	}
	return revised, err
}

// Recompute отмечает для пересчёта рейсы tripIDs (все рейсы плана, если
// список пуст) и пересчитывает их по истории из хранилища; используется
// после перезапуска процесса над теми же хранилищами и для повторного
// воспроизведения. Неизвестные идентификаторы пропускаются. Возвращает
// рейсы с новой ревизией по возрастанию идентификатора.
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
// Revision 0.
func (e *Engine) Trips(ctx context.Context) ([]ports.TripSummary, error) {
	out := make([]ports.TripSummary, 0, len(e.order))
	for _, id := range e.order {
		t := e.trips[id]
		s := ports.TripSummary{
			TripID: id, TenantID: e.tenant, PatternID: t.PatternID, VehicleID: e.vehicleOf(t),
			PlannedStart: t.PlannedStart, PlannedEnd: t.PlannedEnd,
			Lifecycle: domain.LifecycleScheduled, Status: domain.StatusProvisional,
			Result: domain.TriUnknown, ReasonCodes: []string{},
		}
		v, ok, err := e.revs.Latest(ctx, e.tenant, id)
		if err != nil {
			return nil, err
		}
		if ok {
			s.Lifecycle, s.Status, s.Result, s.Revision = v.Lifecycle, v.Status, v.Result, v.Revision
			s.ReasonCodes = append(s.ReasonCodes, v.ReasonCodes...)
		} else {
			e.mu.Lock()
			if e.finished[id] {
				s.Lifecycle = domain.LifecycleFinished
			}
			e.mu.Unlock()
		}
		out = append(out, s)
	}
	return out, nil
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
	w, ok := e.assigner.Window(tripID)
	d, _ := e.assigner.Device(tripID)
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

// advanceLive продвигает live-позицию устройства наблюдением obs, если оно
// пригодно как доказательство положения и строго новее текущей позиции по
// времени измерения. Новая запись свежая (Stale = false). Возвращает
// уведомление position.delta и true при продвижении.
func (e *Engine) advanceLive(obs domain.Observation) (ports.Notification, bool) {
	if !obs.UsableForGeometry() {
		return ports.Notification{}, false
	}
	k := deviceKey{obs.TenantID, obs.DeviceID}
	e.mu.Lock()
	defer e.mu.Unlock()
	cur, ok := e.live[k]
	if ok && !obs.EventTime.After(cur.EventTime) {
		return ports.Notification{}, false
	}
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
	}
	e.live[k] = p
	return positionNote(p), true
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

// markObservation назначает новое наблюдение рейсу и отмечает для пересчёта
// этот рейс и рейсы того же устройства, в окрестность окна которых
// (KinematicMarginS) попадает наблюдение: оно входит в контекст их
// кинематического фильтра. Наблюдение без рейса или с неоднозначным рейсом
// попадает в список разбора.
func (e *Engine) markObservation(obs domain.Observation) []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	item := ports.ReviewItem{TenantID: obs.TenantID, SourceID: obs.SourceID, DeviceID: obs.DeviceID, EventID: obs.EventID, EventTime: obs.EventTime, ReceivedAt: obs.ReceivedAt}
	switch {
	case obs.EventTime.IsZero():
		item.Outcome, item.Reason = ports.ReviewUnassigned, "no confirmed event time"
		e.addReview(item)
		return nil
	case obs.TenantID != e.tenant:
		item.Outcome, item.Reason = ports.ReviewUnassigned, "tenant without plan"
		e.addReview(item)
		return nil
	}
	var marked []string
	for _, id := range e.assigner.Near(obs.DeviceID, obs.EventTime, e.margin) {
		m := e.dirty[id]
		m.context = true
		e.dirty[id] = m
		marked = append(marked, id)
	}
	a := e.assigner.Assign(obs.DeviceID, obs.EventTime)
	if a.Outcome != assign.Assigned {
		item.Outcome, item.Candidates = ports.ReviewUnassigned, a.Candidates
		item.Reason = "outside planned trip windows"
		if a.Outcome == assign.Ambiguous {
			item.Outcome, item.Reason = ports.ReviewAmbiguous, "several candidate trips"
		}
		e.addReview(item)
		return marked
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
	return append(marked, a.TripID)
}

// withStale возвращает копию позиции p с признаком Stale на момент now:
// опубликованный переход в Stale или вычисленный по времени приёма.
// Вызывается под e.mu.
func (e *Engine) withStale(k deviceKey, p ports.LivePosition, now time.Time) ports.LivePosition {
	p.SpeedMps, p.BearingDeg = cloneFloat(p.SpeedMps), cloneFloat(p.BearingDeg)
	p.Stale = p.Stale || e.isStale(k, p, now)
	return p
}

// vehicleOf возвращает ТС рейса t: VehicleID плана или единственное
// устройство, обслуживающее рейс по DevicePatterns; пусто, если его нет.
func (e *Engine) vehicleOf(t domain.TripInstance) string {
	if t.VehicleID != "" {
		return t.VehicleID
	}
	d, _ := e.assigner.Device(t.TripID)
	return d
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
