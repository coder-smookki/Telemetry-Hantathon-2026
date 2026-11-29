package bus

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/nats-io/nats.go/jetstream"
)

// Topology - потоки и потребители JetStream конвейера. RawStream хранит
// необработанную сырую телематику (темы tel.v1.>, файловое хранилище,
// WorkQueuePolicy: подтверждённое или завершённое потребителем полосы
// сообщение удаляется из потока, сырые байты уже сохранены в
// raw_telemetry; RawMaxAge (0 - без срока) и RawMaxBytes ограничивают
// только очередь необработанных сообщений, DiscardNew: при заполнении
// новые публикации отклоняются, а не вытесняют необработанные сообщения;
// DeadMaxAge и EventMaxAge 0 - без срока); DeadStream -
// мёртвые письма (dlq.v1.>); EventStream - уведомления outbox (evt.v1.>,
// DiscardOld: источник истины - outbox в базе). DuplicateWindow - окно
// устранения повторов по Nats-Msg-Id. ConsumerPrefix - префикс имён
// долговременных pull-потребителей полос (<префикс>-live, <префикс>-late) с
// непересекающимися фильтрами, явным подтверждением, AckWait и
// MaxAckPending; число доставок не ограничено брокером, предел доставок и
// мёртвые письма ведёт рабочий процесс.
type Topology struct {
	RawStream       string
	DeadStream      string
	EventStream     string
	ConsumerPrefix  string
	Replicas        int
	RawMaxAge       time.Duration
	RawMaxBytes     int64
	DeadMaxAge      time.Duration
	EventMaxAge     time.Duration
	DuplicateWindow time.Duration
	AckWait         time.Duration
	MaxAckPending   int
}

// DefaultTopology возвращает стартовые настройки стенда (не измеренные):
// один узел (R=1), сырьё до 8 ГиБ без срока хранения, мёртвые письма 365
// суток, события 24 часа, окно повторов 2 минуты, AckWait 30 с,
// MaxAckPending 8192. Необработанное сырьё не удаляется по возрасту
// (stream-20: остановленный на 8 суток рабочий процесс не теряет ни одного
// сообщения): обработанные сообщения уходят из потока по WorkQueuePolicy,
// а объём ограничивает MaxBytes с DiscardNew. Мёртвые письма - сырьё
// сообщений, которые не дошли до базы, поэтому хранятся не меньше срока
// хранения треков (настройка хранилища, по умолчанию год; 0 - без срока).
func DefaultTopology() Topology {
	return Topology{
		RawStream:       "TRANSIT_RAW",
		DeadStream:      "TRANSIT_DLQ",
		EventStream:     "TRANSIT_EVENTS",
		ConsumerPrefix:  "transit-ingest",
		Replicas:        1,
		RawMaxAge:       0,
		RawMaxBytes:     8 << 30,
		DeadMaxAge:      365 * 24 * time.Hour,
		EventMaxAge:     24 * time.Hour,
		DuplicateWindow: 2 * time.Minute,
		AckWait:         30 * time.Second,
		MaxAckPending:   8192,
	}
}

// ConsumerName возвращает имя долговременного потребителя полосы lane.
func (t Topology) ConsumerName(lane Lane) string {
	return t.ConsumerPrefix + "-" + string(lane)
}

// StreamConfigs возвращает конфигурации потоков сырья, мёртвых писем и
// событий в этом порядке.
func (t Topology) StreamConfigs() []jetstream.StreamConfig {
	return []jetstream.StreamConfig{
		{
			Name:        t.RawStream,
			Description: "Transit Lab raw telemetry",
			Subjects:    []string{TelemetryPrefix + ".>"},
			Retention:   jetstream.WorkQueuePolicy,
			Discard:     jetstream.DiscardNew,
			Storage:     jetstream.FileStorage,
			Replicas:    t.Replicas,
			MaxAge:      t.RawMaxAge,
			MaxBytes:    t.RawMaxBytes,
			Duplicates:  t.DuplicateWindow,
		},
		{
			Name:        t.DeadStream,
			Description: "Transit Lab dead letters",
			Subjects:    []string{DeadPrefix + ".>"},
			Retention:   jetstream.LimitsPolicy,
			Discard:     jetstream.DiscardNew,
			Storage:     jetstream.FileStorage,
			Replicas:    t.Replicas,
			MaxAge:      t.DeadMaxAge,
			Duplicates:  t.DuplicateWindow,
		},
		{
			Name:        t.EventStream,
			Description: "Transit Lab outbox events",
			Subjects:    []string{EventPrefix + ".>"},
			Retention:   jetstream.LimitsPolicy,
			Discard:     jetstream.DiscardOld,
			Storage:     jetstream.FileStorage,
			Replicas:    t.Replicas,
			MaxAge:      t.EventMaxAge,
			Duplicates:  t.DuplicateWindow,
		},
	}
}

// ConsumerConfig возвращает конфигурацию долговременного pull-потребителя
// полосы lane: фильтр LaneFilter, доставка с начала потока, явное
// подтверждение, AckWait и MaxAckPending из Topology, без ограничения числа
// доставок.
func (t Topology) ConsumerConfig(lane Lane) jetstream.ConsumerConfig {
	return jetstream.ConsumerConfig{
		Durable:       t.ConsumerName(lane),
		Description:   "Transit Lab ingest worker, lane " + string(lane),
		FilterSubject: LaneFilter(lane),
		DeliverPolicy: jetstream.DeliverAllPolicy,
		AckPolicy:     jetstream.AckExplicitPolicy,
		AckWait:       t.AckWait,
		MaxDeliver:    -1,
		MaxAckPending: t.MaxAckPending,
		ReplayPolicy:  jetstream.ReplayInstantPolicy,
	}
}

// ErrRetention возвращается Setup, если поток существует с другим режимом
// хранения и его нельзя пересоздать: у потребителя есть необработанные или
// неподтверждённые сообщения.
var ErrRetention = errors.New("bus: stream retention differs")

// Setup создаёт или обновляет потоки StreamConfigs; вызывает его только
// владелец настроек потоков (рабочий процесс приёма). Повторный вызов с той
// же конфигурацией ничего не меняет. Режим хранения существующего потока
// брокер не меняет; поток с другим режимом (сырьё прежних версий с
// LimitsPolicy) пересоздаётся, только если все его потребители обработали
// и подтвердили все сообщения (сырые байты сохранены в базе), иначе
// возвращается ErrRetention с числом необработанных сообщений.
func Setup(ctx context.Context, js jetstream.JetStream, t Topology) error {
	for _, cfg := range t.StreamConfigs() {
		if err := migrateRetention(ctx, js, cfg); err != nil {
			return err
		}
		if _, err := js.CreateOrUpdateStream(ctx, cfg); err != nil {
			return fmt.Errorf("bus: stream %s: %w", cfg.Name, err)
		}
	}
	return nil
}

// migrateRetention удаляет существующий поток cfg.Name с режимом хранения,
// отличным от cfg.Retention, если его потребители не держат необработанных
// сообщений; отсутствующий поток и поток с тем же режимом не трогает.
func migrateRetention(ctx context.Context, js jetstream.JetStream, cfg jetstream.StreamConfig) error {
	s, err := js.Stream(ctx, cfg.Name)
	if errors.Is(err, jetstream.ErrStreamNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("bus: stream %s: %w", cfg.Name, err)
	}
	if s.CachedInfo().Config.Retention == cfg.Retention {
		return nil
	}
	pending := uint64(0)
	names := s.ConsumerNames(ctx)
	for name := range names.Name() {
		c, err := s.Consumer(ctx, name)
		if err != nil {
			return fmt.Errorf("bus: stream %s consumer %s: %w", cfg.Name, name, err)
		}
		ci := c.CachedInfo()
		pending += ci.NumPending + uint64(ci.NumAckPending)
	}
	if err := names.Err(); err != nil {
		return fmt.Errorf("bus: stream %s consumers: %w", cfg.Name, err)
	}
	if pending > 0 {
		return fmt.Errorf("%w: stream %s has %d unprocessed messages; drain the ingest worker before switching to %s", ErrRetention, cfg.Name, pending, cfg.Retention)
	}
	if err := js.DeleteStream(ctx, cfg.Name); err != nil && !errors.Is(err, jetstream.ErrStreamNotFound) {
		return fmt.Errorf("bus: recreate stream %s: %w", cfg.Name, err)
	}
	return nil
}

// Ensure создаёт отсутствующие потоки StreamConfigs и не меняет настройки
// существующих: так процессы, которые только публикуют и читают (API),
// не откатывают пределы, заданные владельцем потоков (рабочим процессом
// приёма).
func Ensure(ctx context.Context, js jetstream.JetStream, t Topology) error {
	for _, cfg := range t.StreamConfigs() {
		_, err := js.Stream(ctx, cfg.Name)
		if err == nil {
			continue
		}
		if !errors.Is(err, jetstream.ErrStreamNotFound) {
			return fmt.Errorf("bus: stream %s: %w", cfg.Name, err)
		}
		if _, err := js.CreateStream(ctx, cfg); err != nil && !errors.Is(err, jetstream.ErrStreamNameAlreadyInUse) {
			return fmt.Errorf("bus: create stream %s: %w", cfg.Name, err)
		}
	}
	return nil
}

// RawFill возвращает заполнение потока сырья: занятые байты, предел
// MaxBytes потока (0 - без предела) и долю заполнения (0, если предела нет).
func RawFill(ctx context.Context, js jetstream.JetStream, t Topology) (used, limit int64, fill float64, err error) {
	s, err := js.Stream(ctx, t.RawStream)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("bus: stream %s: %w", t.RawStream, err)
	}
	info := s.CachedInfo()
	used, limit = int64(info.State.Bytes), info.Config.MaxBytes
	if limit > 0 {
		fill = float64(used) / float64(limit)
	}
	return used, limit, fill, nil
}

// Consumer создаёт или обновляет долговременного потребителя полосы lane в
// потоке сырья и возвращает его.
func Consumer(ctx context.Context, js jetstream.JetStream, t Topology, lane Lane) (jetstream.Consumer, error) {
	if !lane.Valid() {
		return nil, fmt.Errorf("%w: unknown lane %q", ErrSubject, lane)
	}
	c, err := js.CreateOrUpdateConsumer(ctx, t.RawStream, t.ConsumerConfig(lane))
	if err != nil {
		return nil, fmt.Errorf("bus: consumer %s: %w", t.ConsumerName(lane), err)
	}
	return c, nil
}
