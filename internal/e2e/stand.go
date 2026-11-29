package e2e

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"sync"
	"time"

	"transitlab/internal/api"
	"transitlab/internal/domain"
	"transitlab/internal/engine"
	"transitlab/internal/ports"
	"transitlab/internal/sim"
)

// Ключи доступа испытательного сервера, его арендатор и источник:
// диспетчер, руководитель (прежнее имя роли viewer), инженер данных и приём
// телематики живого потока (роль ingest источника StandSource для любого
// устройства арендатора).
const (
	StandDispatcherKey = "e2e-dispatcher-key-0001"
	StandViewerKey     = "e2e-viewer-key-000000001"
	StandEngineerKey   = "e2e-engineer-key-0000001"
	StandIngestKey     = "e2e-ingest-key-000000001"
	StandTenant        = engine.DefaultTenant
	StandSource        = "sim"
)

// Предел частоты запросов ключа испытательного сервера: стенд проигрывает
// часы телематики за секунды, поэтому предел выше предела службы по
// умолчанию (api.DefaultRateLimit), но ограничение остаётся включённым.
const (
	standRateLimit = 20_000.0
	standRateBurst = 40_000
)

// ManualClock - часы испытательного стенда. Доставка выставляет их на
// время приёма очередной пачки, поэтому время приёма в ядре совпадает с
// моделью транспорта симулятора. Безопасны для конкурентного вызова.
type ManualClock struct {
	mu sync.Mutex
	t  time.Time
}

// NewManualClock возвращает часы, показывающие t.
func NewManualClock(t time.Time) *ManualClock { return &ManualClock{t: t} }

// Now возвращает текущее показание часов.
func (c *ManualClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

// Set переводит часы на t, если t позже текущего показания: время приёма
// не идёт назад.
func (c *ManualClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if t.After(c.t) {
		c.t = t
	}
}

// Stand - испытательный сервер в процессе: ядро и обработчик API на
// httptest.Server с часами Clock и ключами StandDispatcherKey,
// StandViewerKey, StandEngineerKey и StandIngestKey. Close останавливает
// сервер.
type Stand struct {
	Server *httptest.Server
	Engine *engine.Engine
	Clock  *ManualClock
	cancel context.CancelFunc
}

// NewStand запускает испытательный сервер с планом p, политикой pol,
// часами clock, настройками источников sources и устройствами вариантов
// devices. Ошибка возвращается при недопустимой конфигурации ядра.
func NewStand(p domain.Plan, pol domain.Policy, clock *ManualClock, sources map[string]engine.SourceConfig, devices map[string][]string) (*Stand, error) {
	eng, err := engine.New(engine.Config{Plan: p, Policy: pol, Clock: clock.Now, Sources: sources, DevicePatterns: devices})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	h := api.New(eng, api.Options{
		Keys: map[string]api.Key{
			StandDispatcherKey: {Role: api.RoleDispatcher, TenantID: StandTenant, Name: "e2e-dispatcher"},
			StandViewerKey:     {Role: api.RoleViewer, TenantID: StandTenant},
			StandEngineerKey:   {Role: api.RoleEngineer, TenantID: StandTenant, Name: "e2e-engineer"},
			StandIngestKey:     {Role: api.RoleIngest, TenantID: StandTenant, SourceID: StandSource, Name: "e2e-ingest", Devices: []string{"*"}},
		},
		Now: clock.Now, BaseContext: ctx, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		RateLimit: standRateLimit, RateBurst: standRateBurst,
	})
	return &Stand{Server: httptest.NewServer(h), Engine: eng, Clock: clock, cancel: cancel}, nil
}

// Before выставляет часы стенда на время приёма пачки b; передаётся в
// Deliver и RunSim.
func (s *Stand) Before(b Batch) { s.Clock.Set(b.ReceivedAt) }

// AdvanceAt выставляет часы стенда на момент t и возвращает его как момент
// перевода рейсов в FINISHED; передаётся в RunSim.
func (s *Stand) AdvanceAt(t time.Time) time.Time {
	s.Clock.Set(t)
	return s.Clock.Now()
}

// Client возвращает клиент сервера стенда: телематику передаёт ключом
// приёма живого потока (StandIngestKey; ключ инженера сделал бы её
// загрузкой истории, которая не двигает live-позицию), пересчёт - ключом
// инженера, остальные запросы - ключом диспетчера.
func (s *Stand) Client() *Client {
	c := NewClient(s.Server.URL, StandDispatcherKey)
	c.IngestKey, c.EngineerKey = StandIngestKey, StandEngineerKey
	return c
}

// Close останавливает сервер стенда и подписки API.
func (s *Stand) Close() {
	s.cancel()
	s.Server.Close()
}

// Reference вычисляет эталонные вердикты в отдельном ядре: все точки points
// одной пачкой в порядке времени измерения с временем приёма asOf, затем
// перевод рейсов в FINISHED на момент asOf. Это порядок «вся история
// сразу», с которым сравнивается доставка в порядке приёма.
func Reference(ctx context.Context, p domain.Plan, pol domain.Policy, sourceID string, points []sim.DevicePoint, asOf time.Time) (map[string]domain.Verdict, error) {
	eng, err := engine.New(engine.Config{Plan: p, Policy: pol, Clock: func() time.Time { return asOf }})
	if err != nil {
		return nil, err
	}
	msgs := make([]ports.RawMessage, 0, len(points))
	for _, pt := range points {
		b, err := json.Marshal(pt)
		if err != nil {
			return nil, err
		}
		msgs = append(msgs, ports.RawMessage{TenantID: StandTenant, SourceID: sourceID, Format: api.FormatPointJSON, Payload: b})
	}
	if _, err := eng.Ingest(ctx, msgs, asOf); err != nil {
		return nil, err
	}
	if _, err := eng.Advance(ctx, asOf); err != nil {
		return nil, err
	}
	out := map[string]domain.Verdict{}
	for _, t := range p.Trips {
		v, ok, err := eng.Trip(ctx, t.TripID)
		if err != nil {
			return nil, err
		}
		if ok {
			out[t.TripID] = v
		}
	}
	return out, nil
}

// FinishAfter возвращает момент, когда все рейсы плана p уже переводятся в
// FINISHED по плановому окончанию: наибольшее PlannedEnd + FinalizeGraceS
// политики pol плюс одна секунда.
func FinishAfter(p domain.Plan, pol domain.Policy) time.Time {
	var last time.Time
	for _, t := range p.Trips {
		if t.PlannedEnd.After(last) {
			last = t.PlannedEnd
		}
	}
	return last.Add(time.Duration(pol.FinalizeGraceS)*time.Second + time.Second)
}
