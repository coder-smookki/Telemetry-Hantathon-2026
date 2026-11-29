package bus

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"transitlab/internal/ports"
)

// maxDeadReason - наибольшая длина причины мёртвого письма в заголовке.
const maxDeadReason = 512

// Пределы тела мёртвого письма: deadKeepBytes - наибольшая длина
// сохраняемого начала тела, если письмо целиком не помещается в предел
// сообщения сервера; deadReserveBytes - запас на служебную часть протокола
// сверх заголовков.
const (
	deadKeepBytes    = 64 << 10
	deadReserveBytes = 1 << 10
)

// ErrDeadLetterDropped оборачивает ошибку DeadLetter, после которой
// сообщение всё же завершено (Term): мёртвое письмо не может быть записано
// никогда (постоянная ошибка брокера), и повторная доставка зациклилась бы.
// Сырые байты остаются в журнале raw_telemetry, если сообщение до него
// дошло; вызывающий только журналирует такую ошибку и не делает NAK.
var ErrDeadLetterDropped = errors.New("bus: dead letter dropped")

// DeadLetter копирует сообщение потока сырья m в поток мёртвых писем
// (DeadSubject той же полосы, арендатора и источника; для сообщения с
// недопустимой темой - dlq.v1.late.invalid.invalid) с заголовками Transit-*
// исходного сообщения (служебные заголовки брокера вроде
// Nats-Expected-Stream не копируются: они относились к исходной публикации)
// и причиной reason, ждёт подтверждения брокера и затем завершает m без
// повторной доставки (Term). Если письмо целиком не помещается в предел
// сообщения сервера, тело обрезается до начала длиной не больше
// deadKeepBytes с заголовками исходного размера и SHA-256. Nats-Msg-Id
// мёртвого письма - "dlq:" и позиция в потоке сырья, поэтому повтор после
// сбоя не создаёт второго письма. При временной ошибке публикации m не
// завершается и будет доставлено снова; при постоянной (превышен предел
// сообщения, отказ проверки потока) m завершается и возвращается ошибка,
// оборачивающая ErrDeadLetterDropped.
func DeadLetter(ctx context.Context, js jetstream.JetStream, m jetstream.Msg, reason string) error {
	meta, err := m.Metadata()
	if err != nil {
		return fmt.Errorf("bus: dead letter metadata: %w", err)
	}
	subject := DeadPrefix + ".late.invalid.invalid"
	if lane, tenant, source, perr := ParseTelemetrySubject(m.Subject()); perr == nil {
		subject, _ = DeadSubject(lane, tenant, source)
	}
	dl := nats.NewMsg(subject)
	for k, vs := range m.Headers() {
		if !strings.HasPrefix(k, "Transit-") || strings.HasPrefix(k, "Transit-Dead-") {
			continue
		}
		for _, v := range vs {
			dl.Header.Add(k, v)
		}
	}
	if len(reason) > maxDeadReason {
		reason = reason[:maxDeadReason]
	}
	dl.Header.Set(HeaderDeadReason, reason)
	dl.Header.Set(HeaderDeadSubject, m.Subject())
	dl.Header.Set(HeaderDeadSeq, strconv.FormatUint(meta.Sequence.Stream, 10))
	dl.Header.Set(HeaderDeadCount, strconv.FormatUint(meta.NumDelivered, 10))
	dl.Data = deadBody(dl.Header, m.Data(), maxPayload(js))
	if _, err := js.PublishMsg(ctx, dl, jetstream.WithMsgID("dlq:"+strconv.FormatUint(meta.Sequence.Stream, 10))); err != nil {
		if !permanentPublish(err) {
			return fmt.Errorf("bus: publish dead letter: %w", err)
		}
		if terr := m.Term(); terr != nil {
			return fmt.Errorf("bus: terminate undeliverable dead letter: %w", terr)
		}
		return fmt.Errorf("%w: stream seq %d: %v", ErrDeadLetterDropped, meta.Sequence.Stream, err)
	}
	if err := m.Term(); err != nil {
		return fmt.Errorf("bus: terminate dead letter: %w", err)
	}
	return nil
}

// deadBody возвращает тело мёртвого письма для данных data при заголовках h
// и пределе сообщения сервера limit (0 - неизвестен): данные целиком, если
// письмо помещается в предел, иначе начало данных длиной не больше
// deadKeepBytes; в обрезанном случае в h записываются исходный размер и
// SHA-256 данных.
func deadBody(h nats.Header, data []byte, limit int64) []byte {
	if limit <= 0 || int64(len(data)+headerBytes(h)+deadReserveBytes) <= limit {
		return data
	}
	sum := sha256.Sum256(data)
	h.Set(HeaderDeadOriginalSize, strconv.Itoa(len(data)))
	h.Set(HeaderDeadSHA256, hex.EncodeToString(sum[:]))
	keep := min(int64(deadKeepBytes), limit-int64(headerBytes(h)+deadReserveBytes), int64(len(data)))
	return data[:max(0, keep)]
}

// headerBytes оценивает сверху размер заголовков h в протоколе NATS:
// строка версии, пары "ключ: значение" с переводами строк и пустая строка.
func headerBytes(h nats.Header) int {
	n := len("NATS/1.0\r\n\r\n")
	for k, vs := range h {
		for _, v := range vs {
			n += len(k) + len(v) + 4
		}
	}
	return n
}

// maxPayload возвращает предел сообщения сервера соединения js (0 -
// неизвестен).
func maxPayload(js jetstream.JetStream) int64 {
	if nc := js.Conn(); nc != nil {
		return nc.MaxPayload()
	}
	return 0
}

// errCodeStreamNotMatch - код ошибки JetStream "expected stream does not
// match" (заголовок Nats-Expected-Stream указывает другой поток).
const errCodeStreamNotMatch jetstream.ErrorCode = 10060

// permanentPublish сообщает, что публикация отклонена по причине, которая не
// исчезнет при повторе: превышен предел сообщения сервера или потока либо
// не прошла проверка ожидаемого потока или последней позиции.
func permanentPublish(err error) bool {
	if errors.Is(err, nats.ErrMaxPayload) {
		return true
	}
	var apiErr *jetstream.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.ErrorCode {
		case errCodeStreamNotMatch, jetstream.JSErrCodeStreamWrongLastSequence, jetstream.JSErrCodeStreamMessageExceedsMaximum:
			return true
		}
	}
	return false
}

// EventID возвращает ключ устранения повторов уведомления: вид, арендатор,
// рейс и версия ("trip.revised:<арендатор>:<рейс>:<ревизия>"). Он же служит
// Nats-Msg-Id при ретрансляции, поэтому одинаковые рейс и ревизия разных
// арендаторов не отбрасываются брокером как повтор.
func EventID(n ports.Notification) string {
	return n.Kind + ":" + n.TenantID + ":" + n.TripID + ":" + strconv.FormatInt(n.Version, 10)
}

// ErrRejected оборачивает ошибку публикации уведомления, вызванную самим
// сообщением: payload не разбирается или в нём нет рейса (ErrMessage),
// тема недопустима (ErrSubject) или брокер отклонил сообщение навсегда
// (больше предела сообщения, отказ проверки потока). Повтор такого
// сообщения не поможет, поэтому ретранслятор outbox переводит его в
// мёртвые письма, а остальные сообщения публикует дальше.
var ErrRejected = errors.New("bus: message rejected permanently")

// PublishNotifications публикует уведомления outbox payloads (JSON
// ports.Notification) в поток событий: тема EventSubject по арендатору и
// виду, Nats-Msg-Id = EventID. Возвращает первую ошибку
// PublishNotificationsEach (nil - брокер подтвердил все уведомления); тогда
// ретранслятор не отмечает строки outbox и повторит их (повтор
// отбрасывается брокером в окне DuplicateWindow и получателями по
// EventID).
func PublishNotifications(ctx context.Context, js jetstream.JetStream, payloads [][]byte) error {
	for _, err := range PublishNotificationsEach(ctx, js, payloads) {
		if err != nil {
			return err
		}
	}
	return nil
}

// PublishNotificationsEach публикует уведомления payloads асинхронно и
// возвращает результат каждого по порядку: nil - брокер подтвердил;
// ошибка, оборачивающая ErrRejected, - сообщение отклонено навсегда
// (payload не разбирается или без рейса, недопустимая тема, предел
// сообщения); иначе временная ошибка (нет подтверждения до отмены ctx,
// брокер недоступен), после которой сообщение публикуется снова. Ожидание
// подтверждений ограничено ctx: вызывающий задаёт срок.
func PublishNotificationsEach(ctx context.Context, js jetstream.JetStream, payloads [][]byte) []error {
	errs := make([]error, len(payloads))
	futures := make([]jetstream.PubAckFuture, len(payloads))
	for i, raw := range payloads {
		var n ports.Notification
		if err := json.Unmarshal(raw, &n); err != nil {
			errs[i] = fmt.Errorf("%w: %w: notification %d: %v", ErrRejected, ErrMessage, i, err)
			continue
		}
		if n.TripID == "" {
			errs[i] = fmt.Errorf("%w: %w: notification %d has no trip", ErrRejected, ErrMessage, i)
			continue
		}
		subject, err := EventSubject(n.TenantID, n.Kind)
		if err != nil {
			errs[i] = fmt.Errorf("%w: notification %d: %w", ErrRejected, i, err)
			continue
		}
		m := nats.NewMsg(subject)
		m.Data = raw
		f, err := js.PublishMsgAsync(m, jetstream.WithMsgID(EventID(n)))
		if err != nil {
			errs[i] = publishError(err)
			continue
		}
		futures[i] = f
	}
	for i, f := range futures {
		if f == nil {
			continue
		}
		select {
		case <-f.Ok():
			continue
		case err := <-f.Err():
			errs[i] = publishError(err)
			continue
		default:
		}
		select {
		case <-f.Ok():
		case err := <-f.Err():
			errs[i] = publishError(err)
		case <-ctx.Done():
			errs[i] = fmt.Errorf("bus: notification ack: %w", ctx.Err())
		}
	}
	return errs
}

// publishError оборачивает ошибку публикации уведомления: отказ брокера,
// который не исчезнет при повторе, - в ErrRejected.
func publishError(err error) error {
	if permanentPublish(err) {
		return fmt.Errorf("%w: publish notification: %w", ErrRejected, err)
	}
	return fmt.Errorf("bus: publish notification: %w", err)
}

// Feed - подписка экземпляра API на уведомления trip.revised из потока
// событий: упорядоченный потребитель, повторы и устаревшие ревизии рейса
// отбрасываются, уведомления отдаются в канал C с номером Seq (1, 2, ... в
// пределах подписки). Номер получает каждое принятое уведомление, в том
// числе отброшенное из-за заполненного канала, поэтому пропуск номера у
// получателя означает потерю и требует снимка состояния. Безопасна для
// конкурентного чтения счётчиков.
type Feed struct {
	C          <-chan ports.Notification
	dropped    atomic.Int64
	duplicates atomic.Int64
	seq        atomic.Uint64
	mu         sync.Mutex
	latest     map[string]int64
}

// FeedOptions - настройки подписки: TenantID - только события арендатора
// (пусто - все арендаторы); Since - события, сохранённые не раньше этого
// момента (нулевое - только новые); Buffer - ёмкость канала (0 - 1024).
type FeedOptions struct {
	TenantID string
	Since    time.Time
	Buffer   int
}

// SubscribeRevisions подписывает на уведомления trip.revised потока событий
// и возвращает Feed. Канал C закрывается после отмены ctx. Уведомление с
// ревизией не больше уже отданной для того же рейса не отдаётся (счётчик
// Duplicates); при заполненном канале уведомление отбрасывается (счётчик
// Dropped) с занятым номером Seq, получатель видит пропуск номера и
// восстанавливает состояние по снимку, как при уведомлениях ядра.
func SubscribeRevisions(ctx context.Context, js jetstream.JetStream, t Topology, opt FeedOptions) (*Feed, error) {
	filter, err := EventFilter(opt.TenantID, KindTripRevised)
	if err != nil {
		return nil, err
	}
	cfg := jetstream.OrderedConsumerConfig{FilterSubjects: []string{filter}, DeliverPolicy: jetstream.DeliverNewPolicy}
	if !opt.Since.IsZero() {
		since := opt.Since
		cfg.DeliverPolicy, cfg.OptStartTime = jetstream.DeliverByStartTimePolicy, &since
	}
	cons, err := js.OrderedConsumer(ctx, t.EventStream, cfg)
	if err != nil {
		return nil, fmt.Errorf("bus: revision feed: %w", err)
	}
	buf := opt.Buffer
	if buf <= 0 {
		buf = 1024
	}
	ch := make(chan ports.Notification, buf)
	f := &Feed{C: ch, latest: map[string]int64{}}
	cc, err := cons.Consume(func(m jetstream.Msg) {
		var n ports.Notification
		if err := json.Unmarshal(m.Data(), &n); err != nil || n.TripID == "" {
			f.dropped.Add(1)
			return
		}
		f.offer(ch, n)
	})
	if err != nil {
		return nil, fmt.Errorf("bus: revision feed: %w", err)
	}
	go func() {
		<-ctx.Done()
		cc.Drain()
		<-cc.Closed()
		close(ch)
	}()
	return f, nil
}

// offer передаёт уведомление n в канал ch: повтор и устаревшая ревизия
// отбрасываются без номера, принятое уведомление получает следующий номер
// Seq и отбрасывается с этим номером, если канал заполнен.
func (f *Feed) offer(ch chan<- ports.Notification, n ports.Notification) {
	if !f.admit(n) {
		f.duplicates.Add(1)
		return
	}
	n.Seq = f.seq.Add(1)
	select {
	case ch <- n:
	default:
		f.dropped.Add(1)
	}
}

// Dropped возвращает число уведомлений, не переданных из-за заполненного
// канала или ошибки разбора.
func (f *Feed) Dropped() int64 { return f.dropped.Load() }

// Duplicates возвращает число отброшенных повторов и устаревших ревизий.
func (f *Feed) Duplicates() int64 { return f.duplicates.Load() }

// admit запоминает ревизию рейса уведомления n и сообщает, новее ли она уже
// отданной.
func (f *Feed) admit(n ports.Notification) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := n.TenantID + "\x00" + n.TripID
	if v, ok := f.latest[key]; ok && n.Version <= v {
		return false
	}
	f.latest[key] = n.Version
	return true
}
