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
	"transitlab/internal/telemetry"
)

// Version - версия логики ядра; входит в AlgorithmVersion вердиктов вместе с
// версиями контроля трассы и правил качества.
const Version = "engine-1"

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

// defaultNotifyBuffer - ёмкость канала уведомлений одного подписчика.
const defaultNotifyBuffer = 1024

// ErrConfig возвращается New при недопустимой конфигурации плана или политики.
var ErrConfig = errors.New("engine: invalid configuration")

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
// выброса для кинематического фильтра, секунды (0 - 120). NotifyBuffer -
// ёмкость канала подписчика (0 - 1024).
type Config struct {
	TenantID       string
	Plan           domain.Plan
	Policy         domain.Policy
	Sources        map[string]SourceConfig
	DevicePatterns map[string][]string
	Ledger         ports.Ledger
	Observations   ports.ObservationStore
	Revisions      ports.RevisionStore
	Clock          func() time.Time
	MaxBurstS      float64
	NotifyBuffer   int
}

// ReviewItem - наблюдение, которое не назначено ни одному рейсу или
// назначено неоднозначно. Наблюдение сохранено в истории и ждёт разбора.
type ReviewItem struct {
	TenantID   string         `json:"tenant_id"`
	SourceID   string         `json:"source_id"`
	DeviceID   string         `json:"device_id"`
	EventID    string         `json:"event_id"`
	EventTime  time.Time      `json:"event_time"`
	ReceivedAt time.Time      `json:"received_at"`
	Outcome    assign.Outcome `json:"outcome"`
	Candidates []string       `json:"candidates,omitempty"`
	Reason     string         `json:"reason"`
}

type deviceKey struct {
	tenant, device string
}

type dirtyMark struct {
	data, late, finish bool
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
	notifyBuf int
	assigner  *assign.Assigner
	patterns  map[string]domain.RoutePattern
	lines     map[string]*geo.Polyline
	trips     map[string]domain.TripInstance
	order     []string

	ledger ports.Ledger
	store  ports.ObservationStore
	revs   ports.RevisionStore

	mu        sync.Mutex
	live      map[deviceKey]ports.LivePosition
	lastRecv  map[deviceKey]time.Time
	outages   map[deviceKey][]domain.Event
	finished  map[string]bool
	dirty     map[string]dirtyMark
	watermark map[string]time.Time
	review    []ReviewItem
	tripLocks map[string]*sync.Mutex

	subMu   sync.Mutex
	subs    map[int]chan ports.Notification
	nextSub int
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
		tenant:    cfg.TenantID,
		pol:       cfg.Policy,
		plan:      cfg.Plan,
		sources:   map[string]SourceConfig{},
		clock:     cfg.Clock,
		maxBurstS: cfg.MaxBurstS,
		notifyBuf: cfg.NotifyBuffer,
		patterns:  map[string]domain.RoutePattern{},
		lines:     map[string]*geo.Polyline{},
		trips:     map[string]domain.TripInstance{},
		ledger:    cfg.Ledger,
		store:     cfg.Observations,
		revs:      cfg.Revisions,
		live:      map[deviceKey]ports.LivePosition{},
		lastRecv:  map[deviceKey]time.Time{},
		outages:   map[deviceKey][]domain.Event{},
		finished:  map[string]bool{},
		dirty:     map[string]dirtyMark{},
		watermark: map[string]time.Time{},
		tripLocks: map[string]*sync.Mutex{},
		subs:      map[int]chan ports.Notification{},
	}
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
	if e.notifyBuf <= 0 {
		e.notifyBuf = defaultNotifyBuffer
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
// измерения, учёт потерь связи по receivedAt и отметка затронутых рейсов.
// Затем пересчитываются все отмеченные рейсы. Неразобранные сообщения
// считаются Rejected. Ошибка хранилища прерывает пачку: уже принятые
// сообщения остаются принятыми, их рейсы остаются отмеченными для
// следующего пересчёта.
func (e *Engine) Ingest(ctx context.Context, msgs []ports.RawMessage, receivedAt time.Time) (ports.IngestResult, error) {
	res := ports.IngestResult{LiveAdvanced: []string{}, Revised: []string{}}
	var notes []ports.Notification
	advanced := map[string]bool{}
	defer func() { e.publish(notes) }()
	for _, m := range msgs {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		p, err := e.parse(m, receivedAt)
		if err != nil {
			res.Rejected++
			continue
		}
		obs := p.Observation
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
			e.markObservation(obs)
		}
	}
	revised, revNotes, err := e.recomputeDirty(ctx)
	res.Revised = append(res.Revised, revised...)
	notes = append(notes, revNotes...)
	return res, err
}

// Advance реализует ports.Engine: рейсы, у которых asOf не раньше
// PlannedEnd + FinalizeGraceS, переводятся в FINISHED (fallback по плановому
// окончанию) и пересчитываются вместе с остальными отмеченными рейсами.
// Возвращает рейсы с новой ревизией по возрастанию идентификатора.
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
	revised, notes, err := e.recomputeDirty(ctx)
	e.publish(notes)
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
// Рейс без ревизий имеет Lifecycle SCHEDULED (или FINISHED после Advance),
// Result UNKNOWN и Revision 0.
func (e *Engine) Trips(ctx context.Context) ([]ports.TripSummary, error) {
	out := make([]ports.TripSummary, 0, len(e.order))
	for _, id := range e.order {
		t := e.trips[id]
		s := ports.TripSummary{
			TripID: id, PatternID: t.PatternID, VehicleID: t.VehicleID,
			PlannedStart: t.PlannedStart, PlannedEnd: t.PlannedEnd,
			Lifecycle: domain.LifecycleScheduled, Status: domain.StatusProvisional,
			Result: domain.TriUnknown, ReasonCodes: []string{},
		}
		if s.VehicleID == "" {
			if d, ok := e.assigner.Device(id); ok {
				s.VehicleID = d
			}
		}
		v, ok, err := e.revs.Latest(ctx, id)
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

// Trip реализует ports.Engine: последняя ревизия вердикта рейса.
func (e *Engine) Trip(ctx context.Context, tripID string) (domain.Verdict, bool, error) {
	return e.revs.Latest(ctx, tripID)
}

// Revisions реализует ports.Engine: все ревизии рейса по возрастанию номера.
func (e *Engine) Revisions(ctx context.Context, tripID string) ([]domain.Verdict, error) {
	return e.revs.History(ctx, tripID)
}

// Live реализует ports.Engine. Stale вычисляется на момент Clock: от
// последнего приёма любого разобранного сообщения устройства прошло больше
// StaleAfterS секунд.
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

// LinkOutages возвращает интервалы потери связи устройства (LINK_OUTAGE):
// разрывы по времени приёма длиннее LinkAlertS. Восстановленная история не
// удаляет эти интервалы.
func (e *Engine) LinkOutages(tenantID, deviceID string) []domain.Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	src := e.outages[deviceKey{tenantID, deviceID}]
	out := make([]domain.Event, len(src))
	for i, ev := range src {
		out[i] = memstore.CloneEvent(ev)
	}
	return out
}

// Review возвращает наблюдения, ожидающие разбора (не назначены рейсу или
// назначены неоднозначно), в порядке приёма.
func (e *Engine) Review() []ReviewItem {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]ReviewItem, len(e.review))
	for i, r := range e.review {
		r.Candidates = append([]string(nil), r.Candidates...)
		out[i] = r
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
// после предыдущего приёма длиннее LinkAlertS записывается как LINK_OUTAGE.
// Время приёма раньше уже учтённого не меняет состояние.
func (e *Engine) noteLink(tenantID, deviceID string, receivedAt time.Time) {
	k := deviceKey{tenantID, deviceID}
	e.mu.Lock()
	defer e.mu.Unlock()
	last, ok := e.lastRecv[k]
	if ok && receivedAt.Sub(last) > time.Duration(e.pol.LinkAlertS)*time.Second {
		dur := receivedAt.Sub(last).Seconds()
		e.outages[k] = append(e.outages[k], domain.Event{
			ID:                fmt.Sprintf("%s/%s/link/%d", tenantID, deviceID, len(e.outages[k])+1),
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
// времени измерения. Возвращает уведомление position.delta и true при
// продвижении.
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
	payload := p
	payload.SpeedMps, payload.BearingDeg = cloneFloat(p.SpeedMps), cloneFloat(p.BearingDeg)
	return ports.Notification{Kind: NotifyPositionDelta, DeviceID: obs.DeviceID, Version: p.Version, Payload: payload}, true
}

// markObservation назначает новое наблюдение рейсу и отмечает рейс для
// пересчёта; наблюдение без рейса или с неоднозначным рейсом попадает в
// список разбора.
func (e *Engine) markObservation(obs domain.Observation) {
	e.mu.Lock()
	defer e.mu.Unlock()
	item := ReviewItem{TenantID: obs.TenantID, SourceID: obs.SourceID, DeviceID: obs.DeviceID, EventID: obs.EventID, EventTime: obs.EventTime, ReceivedAt: obs.ReceivedAt}
	switch {
	case obs.EventTime.IsZero():
		item.Outcome, item.Reason = assign.Unassigned, "no confirmed event time"
		e.review = append(e.review, item)
		return
	case obs.TenantID != e.tenant:
		item.Outcome, item.Reason = assign.Unassigned, "tenant without plan"
		e.review = append(e.review, item)
		return
	}
	a := e.assigner.Assign(obs.DeviceID, obs.EventTime)
	if a.Outcome != assign.Assigned {
		item.Outcome, item.Candidates = a.Outcome, a.Candidates
		item.Reason = "outside planned trip windows"
		if a.Outcome == assign.Ambiguous {
			item.Reason = "several candidate trips"
		}
		e.review = append(e.review, item)
		return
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
}

// withStale возвращает копию позиции p с признаком Stale на момент now.
// Вызывается под e.mu.
func (e *Engine) withStale(k deviceKey, p ports.LivePosition, now time.Time) ports.LivePosition {
	p.SpeedMps, p.BearingDeg = cloneFloat(p.SpeedMps), cloneFloat(p.BearingDeg)
	last := p.ReceivedAt
	if r, ok := e.lastRecv[k]; ok && r.After(last) {
		last = r
	}
	p.Stale = now.Sub(last) > time.Duration(e.pol.StaleAfterS)*time.Second
	return p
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

func cloneFloat(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
