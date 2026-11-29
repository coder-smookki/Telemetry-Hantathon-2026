package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"transitlab/internal/bus"
	"transitlab/internal/domain"
	"transitlab/internal/ports"
)

// Режимы приёма телематики (-ingest-mode): ingestModeEngine - пачки
// обрабатывает ядро этого процесса; ingestModeBus - пачки публикуются в
// поток сырья NATS JetStream, журнал, ревизии и завершение рейсов ведёт
// рабочий процесс transitlab-ingest, а этот процесс читает рейсы и ревизии
// из PostgreSQL и получает уведомления trip.revised из потока событий.
const (
	ingestModeEngine = "engine"
	ingestModeBus    = "bus"
)

// errBusAdvance возвращается шагом по времени в режиме брокера: рейсы
// завершает рабочий процесс приёма, второе ядро фиксировало бы
// конкурирующие ревизии. Оборачивает ports.ErrNotSupported, поэтому API
// отвечает 409 NOT_SUPPORTED, а не внутренней ошибкой.
var errBusAdvance = fmt.Errorf("%w: trips are finished by transitlab-ingest in bus mode", ports.ErrNotSupported)

// busEngine - ядро API в режиме брокера. Чтение рейсов, ревизий, live-записей,
// разрывов связи и очереди разбора выполняет встроенное ядро над
// хранилищами PostgreSQL; приём - функция publish (публикация в поток
// сырья), подписка - функция subscribe (уведомления trip.revised потока
// событий). Advance всегда возвращает errBusAdvance.
type busEngine struct {
	ports.Engine
	publish   func(ctx context.Context, msgs []ports.RawMessage, receivedAt time.Time) (ports.IngestResult, error)
	subscribe func(ctx context.Context, tenantID string) (<-chan ports.Notification, error)
}

// Ingest публикует пачку в поток сырья: Accepted - число сообщений, впервые
// сохранённых брокером, Duplicates - повторы, отброшенные брокером.
func (b busEngine) Ingest(ctx context.Context, msgs []ports.RawMessage, receivedAt time.Time) (ports.IngestResult, error) {
	return b.publish(ctx, msgs, receivedAt)
}

// Subscribe возвращает уведомления trip.revised арендатора tenantID,
// ретранслированные рабочим процессом приёма из outbox: у каждого
// арендатора своя подписка на поток событий со своей нумерацией.
func (b busEngine) Subscribe(ctx context.Context, tenantID string) (<-chan ports.Notification, error) {
	return b.subscribe(ctx, tenantID)
}

// Advance не выполняется в режиме брокера и возвращает errBusAdvance.
func (b busEngine) Advance(context.Context, time.Time) ([]string, error) {
	return nil, errBusAdvance
}

// errBusRecompute возвращается пересчётом по запросу, переоценкой,
// назначением ТС и изменением зон помех в режиме брокера: пересчёт ведёт
// рабочий процесс приёма, ядро чтения этого процесса не знает завершённых
// рейсов и зафиксировало бы конкурирующие ревизии. Ручное решение в этом
// режиме выполняется: его ревизия строится из последней ревизии через
// compare-and-swap, и пересчёт рабочего процесса сохраняет решение.
var errBusRecompute = fmt.Errorf("%w: recomputes and interference zones are handled by transitlab-ingest in bus mode", ports.ErrNotSupported)

// RecomputeTrip не выполняется в режиме брокера и возвращает errBusRecompute.
func (b busEngine) RecomputeTrip(context.Context, string, string, ports.Actor) (domain.Verdict, bool, error) {
	return domain.Verdict{}, false, errBusRecompute
}

// RecomputeRange не выполняется в режиме брокера и возвращает errBusRecompute.
func (b busEngine) RecomputeRange(context.Context, string, time.Time, time.Time, ports.Actor) (ports.RecomputeResult, error) {
	return ports.RecomputeResult{}, errBusRecompute
}

// AddZone не выполняется в режиме брокера и возвращает errBusRecompute.
func (b busEngine) AddZone(context.Context, domain.InterferenceZone, ports.Actor) (domain.InterferenceZone, []string, error) {
	return domain.InterferenceZone{}, nil, errBusRecompute
}

// RemoveZone не выполняется в режиме брокера и возвращает errBusRecompute.
func (b busEngine) RemoveZone(context.Context, string, string, ports.Actor) (domain.InterferenceZone, []string, error) {
	return domain.InterferenceZone{}, nil, errBusRecompute
}

// errBusWorkerState возвращается возможностями волны 5, состояние которых в
// режиме брокера живёт в ядре рабочего процесса приёма (оповещения и
// оценки часов устройств формируются при приёме): ядро чтения этого
// процесса их не видит, и пустой ответ выдал бы себя за «проблем нет».
var errBusWorkerState = fmt.Errorf("%w: alerts and device clock estimates are kept by transitlab-ingest in bus mode", ports.ErrNotSupported)

// errBusCapability возвращается возможностью волны 5, которую ядро чтения
// не реализует.
var errBusCapability = fmt.Errorf("%w: the engine does not provide this capability", ports.ErrNotSupported)

var (
	_ ports.MapReader         = busEngine{}
	_ ports.Assigner          = busEngine{}
	_ ports.TripRecomputer    = busEngine{}
	_ ports.ReEvaluator       = busEngine{}
	_ ports.AlertSource       = busEngine{}
	_ ports.ClockOffsetReader = busEngine{}
	_ ports.DecisionRevoker   = busEngine{}
)

// Pattern передаёт чтение варианта маршрута ядру чтения (план общий).
func (b busEngine) Pattern(ctx context.Context, tenantID, patternID string) (domain.RoutePattern, bool, error) {
	if r, ok := b.Engine.(ports.MapReader); ok {
		return r.Pattern(ctx, tenantID, patternID)
	}
	return domain.RoutePattern{}, false, errBusCapability
}

// Track передаёт чтение трека рейса ядру чтения: история наблюдений общая
// (PostgreSQL рабочего процесса приёма).
func (b busEngine) Track(ctx context.Context, tenantID, tripID string) (ports.TripTrack, bool, error) {
	if r, ok := b.Engine.(ports.MapReader); ok {
		return r.Track(ctx, tenantID, tripID)
	}
	return ports.TripTrack{}, false, errBusCapability
}

// Assignments передаёт чтение наряда ядру чтения: наряд хранится в общей
// базе.
func (b busEngine) Assignments(ctx context.Context, tenantID, serviceDate string) (ports.AssignmentList, error) {
	if a, ok := b.Engine.(ports.Assigner); ok {
		return a.Assignments(ctx, tenantID, serviceDate)
	}
	return ports.AssignmentList{}, errBusCapability
}

// AssignmentSuggestions передаёт расчёт предложений ТС ядру чтения:
// предложения считаются по общей истории и на вердикты не влияют.
func (b busEngine) AssignmentSuggestions(ctx context.Context, tenantID, serviceDate string) ([]domain.AssignmentSuggestion, error) {
	if a, ok := b.Engine.(ports.Assigner); ok {
		return a.AssignmentSuggestions(ctx, tenantID, serviceDate)
	}
	return nil, errBusCapability
}

// Assign не выполняется в режиме брокера и возвращает errBusRecompute:
// назначение пересчитывает рейсы, а пересчёт ведёт рабочий процесс приёма
// (наряд загружает transitlab-ingest -order).
func (b busEngine) Assign(context.Context, domain.VehicleAssignment, ports.Actor) (ports.AssignmentChange, error) {
	return ports.AssignmentChange{}, errBusRecompute
}

// Bind не выполняется в режиме брокера и возвращает errBusRecompute.
func (b busEngine) Bind(context.Context, domain.DeviceBinding, ports.Actor) (ports.BindingChange, error) {
	return ports.BindingChange{}, errBusRecompute
}

// RecomputeTripAs не выполняется в режиме брокера и возвращает
// errBusRecompute (ports.TripRecomputer: ErrNotSupported в режиме шины).
func (b busEngine) RecomputeTripAs(context.Context, ports.TripRecomputeRequest, ports.Actor) (ports.TripRecomputeOutcome, error) {
	return ports.TripRecomputeOutcome{}, errBusRecompute
}

// ReEvaluate не выполняется в режиме брокера и возвращает errBusRecompute.
func (b busEngine) ReEvaluate(context.Context, ports.ReEvaluationRequest, ports.Actor) (ports.ReEvaluationResult, error) {
	return ports.ReEvaluationResult{}, errBusRecompute
}

// Alerts не выполняется в режиме брокера и возвращает errBusWorkerState.
func (b busEngine) Alerts(context.Context, string, ports.AlertQuery) ([]ports.Alert, error) {
	return nil, errBusWorkerState
}

// AckAlert не выполняется в режиме брокера и возвращает errBusWorkerState.
func (b busEngine) AckAlert(context.Context, string, string, ports.Actor) (ports.Alert, error) {
	return ports.Alert{}, errBusWorkerState
}

// RevokeDecisionAt передаёт отмену ручного решения с проверкой ревизии
// ядру чтения: решение и его отмена в режиме брокера выполняются, как
// Decide и RevokeDecision, через compare-and-swap цепочки ревизий.
func (b busEngine) RevokeDecisionAt(ctx context.Context, tenantID, tripID string, expected int, actor ports.Actor) (domain.Verdict, error) {
	if r, ok := b.Engine.(ports.DecisionRevoker); ok {
		return r.RevokeDecisionAt(ctx, tenantID, tripID, expected, actor)
	}
	return domain.Verdict{}, errBusCapability
}

// ClockOffset не выполняется в режиме брокера и возвращает
// errBusWorkerState.
func (b busEngine) ClockOffset(context.Context, string, string) (domain.ClockOffsetEstimate, bool, error) {
	return domain.ClockOffsetEstimate{}, false, errBusWorkerState
}

// busLink - соединение с NATS режима брокера: публикатор потока сырья и
// параметры подписки на поток событий арендатора tenant.
type busLink struct {
	nc     *nats.Conn
	js     jetstream.JetStream
	topo   bus.Topology
	pub    *bus.Publisher
	tenant string
}

// checkIngestMode проверяет режим приёма cfg.IngestMode: пустое значение и
// engine допустимы всегда; bus требует адреса NATS и строки подключения
// PostgreSQL, потому что рейсы и ревизии читаются из базы рабочего процесса
// приёма. Ошибка errConfig - неизвестный режим или нет нужных настроек.
func checkIngestMode(cfg config) error {
	switch cfg.IngestMode {
	case "", ingestModeEngine:
		return nil
	case ingestModeBus:
		if cfg.NatsURL == "" {
			return fmt.Errorf("%w: -ingest-mode bus requires -nats-url or NATS_URL", errConfig)
		}
		if cfg.DatabaseURL == "" {
			return fmt.Errorf("%w: -ingest-mode bus requires -database-url (trips and revisions are read from the ingest worker's database)", errConfig)
		}
		if cfg.OrderPath != "" {
			return fmt.Errorf("%w: -order is loaded by transitlab-ingest in bus mode (the worker recomputes trips)", errConfig)
		}
		return nil
	}
	return fmt.Errorf("%w: -ingest-mode %q must be engine or bus", errConfig, cfg.IngestMode)
}

// connectBus подключается к NATS по url (переподключение без ограничения
// числа попыток) с учётными данными пользователя API из окружения
// (bus.AuthOptions: NATS_USER и NATS_PASSWORD или NATS_CREDS, не в адресе)
// и приставкой ответов bus.InboxAPI,
// создаёт отсутствующие потоки топологии по умолчанию, не меняя настроек
// существующих (пределы потоков задаёт рабочий процесс приёма, см.
// bus.Ensure; пользователю API с минимальными правами создание потоков
// запрещено, поэтому первым запускается рабочий процесс), и возвращает
// соединение режима брокера для арендатора tenant. Ошибка возвращается,
// если учётные данные заданы неверно, сервер недоступен или потоки не
// созданы; соединение при этом закрывается.
func connectBus(ctx context.Context, url, tenant string) (*busLink, error) {
	auth, err := bus.AuthOptions(url, os.Getenv)
	if err != nil {
		return nil, err
	}
	opts := append([]nats.Option{nats.Name("transitlab-api"), nats.CustomInboxPrefix(bus.InboxAPI), nats.MaxReconnects(-1), nats.ReconnectWait(time.Second)}, auth...)
	nc, err := nats.Connect(url, opts...)
	if err != nil {
		return nil, fmt.Errorf("nats connect: %w", err)
	}
	js, err := jetstream.New(nc, jetstream.WithPublishAsyncMaxPending(4096))
	if err != nil {
		nc.Close()
		return nil, fmt.Errorf("jetstream: %w", err)
	}
	topo := bus.DefaultTopology()
	if err := bus.Ensure(ctx, js, topo); err != nil {
		nc.Close()
		return nil, err
	}
	return &busLink{nc: nc, js: js, topo: topo, pub: bus.NewPublisher(js, nil), tenant: tenant}, nil
}

// wrap возвращает ядро режима брокера поверх ядра чтения eng.
func (l *busLink) wrap(eng ports.Engine) ports.Engine {
	return busEngine{
		Engine:  eng,
		publish: l.pub.Ingest,
		subscribe: func(ctx context.Context, tenantID string) (<-chan ports.Notification, error) {
			feed, err := bus.SubscribeRevisions(ctx, l.js, l.topo, bus.FeedOptions{TenantID: tenantID})
			if err != nil {
				return nil, err
			}
			return feed.C, nil
		},
	}
}

// ready сообщает об ошибке, если соединение с NATS сейчас не установлено
// или поток сырья заполнен до предела MaxBytes: тогда каждая публикация
// отклоняется брокером, и приём телематики недоступен.
func (l *busLink) ready(ctx context.Context) error {
	if st := l.nc.Status(); st != nats.CONNECTED {
		return fmt.Errorf("nats: connection %s", st)
	}
	used, limit, fill, err := bus.RawFill(ctx, l.js, l.topo)
	if err != nil {
		return err
	}
	if limit > 0 && fill >= rawFullFill {
		return fmt.Errorf("nats: stream %s is full (%d of %d bytes)", l.topo.RawStream, used, limit)
	}
	return nil
}

// rawFullFill - доля заполнения потока сырья, с которой API считает приём
// недоступным: публикации с DiscardNew уже отклоняются или вот-вот начнут.
const rawFullFill = 0.99

// close завершает отправку начатых публикаций и закрывает соединение.
func (l *busLink) close() {
	if err := l.nc.Drain(); err != nil {
		l.nc.Close()
	}
}

// joinReady объединяет проверки готовности: nil пропускается, первая
// ошибка возвращается.
func joinReady(checks ...func(context.Context) error) func(context.Context) error {
	return func(ctx context.Context) error {
		for _, c := range checks {
			if c == nil {
				continue
			}
			if err := c(ctx); err != nil {
				return err
			}
		}
		return nil
	}
}
