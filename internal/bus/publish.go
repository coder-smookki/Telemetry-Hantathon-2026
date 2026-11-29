package bus

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"transitlab/internal/ports"
)

// Заголовки сообщений сырой телематики: арендатор, источник, формат и
// время приёма сервером (RFC 3339 с наносекундами, UTC). HeaderChannel -
// канал приёма ports.RawMessage.Channel (волна 5, telemetry-05): ставится
// только для непустого канала, поэтому сообщения живого потока не
// меняются; без заголовка доставка - живой поток.
const (
	HeaderTenant     = "Transit-Tenant"
	HeaderSource     = "Transit-Source"
	HeaderFormat     = "Transit-Format"
	HeaderReceivedAt = "Transit-Received-At"
	HeaderChannel    = "Transit-Channel"
)

// Заголовки мёртвых писем: причина, исходная тема, позиция в потоке сырья,
// число доставок, а для письма с обрезанным телом - исходный размер тела в
// байтах и SHA-256 исходного тела в hex.
const (
	HeaderDeadReason       = "Transit-Dead-Reason"
	HeaderDeadSubject      = "Transit-Dead-Subject"
	HeaderDeadSeq          = "Transit-Dead-Stream-Seq"
	HeaderDeadCount        = "Transit-Dead-Deliveries"
	HeaderDeadOriginalSize = "Transit-Dead-Original-Size"
	HeaderDeadSHA256       = "Transit-Dead-Sha256"
)

// publishChunk - наибольшее число асинхронных публикаций, ожидающих
// подтверждения брокера одновременно в одном вызове Publish.
const publishChunk = 1024

// DefaultLateAfter - задержка времени измерения относительно времени
// приёма, после которой точка формата point-json идёт в полосу досылки.
const DefaultLateAfter = 60 * time.Second

// ErrMessage возвращается при недопустимом сообщении или доставке.
var ErrMessage = errors.New("bus: invalid message")

// Classifier выбирает полосу приёма сообщения m, принятого в receivedAt.
type Classifier func(m ports.RawMessage, receivedAt time.Time) Lane

// PublishResult - итог публикации пачки: Published - сохранено брокером
// впервые, Duplicates - отброшено брокером как повтор в окне
// DuplicateWindow (Nats-Msg-Id уже был).
type PublishResult struct {
	Published  int `json:"published"`
	Duplicates int `json:"duplicates"`
}

// publishReserveBytes - запас на служебную часть протокола сверх оценки
// заголовков при проверке размера сообщения перед публикацией.
const publishReserveBytes = 256

// Publisher публикует пачки сырой телематики в поток сырья. limit
// возвращает предел сообщения сервера в байтах (0 - неизвестен). Безопасен
// для конкурентного использования.
type Publisher struct {
	js       jetstream.JetStream
	classify Classifier
	limit    func() int64
}

// NewPublisher возвращает публикатор поверх js; classify выбирает полосу
// (nil - ClassifyByEventTime(DefaultLateAfter)).
func NewPublisher(js jetstream.JetStream, classify Classifier) *Publisher {
	if classify == nil {
		classify = ClassifyByEventTime(DefaultLateAfter)
	}
	return &Publisher{js: js, classify: classify, limit: func() int64 { return maxPayload(js) }}
}

// ClassifyByEventTime возвращает классификатор: точка point-json с полем
// timestamp (RFC 3339) старше receivedAt более чем на lateAfter идёт в
// LaneLate, остальные точки point-json - в LaneLive. Сообщения других
// форматов (строки CSV загружаются пачками истории, пояс времени известен
// только ядру) идут в LaneLate. Полоса влияет только на задержку обработки,
// не на результат: обе полосы проходят один журнал и одно ядро.
func ClassifyByEventTime(lateAfter time.Duration) Classifier {
	return func(m ports.RawMessage, receivedAt time.Time) Lane {
		if m.Format != "point-json" {
			return LaneLate
		}
		var p struct {
			Timestamp string `json:"timestamp"`
		}
		if err := json.Unmarshal(m.Payload, &p); err != nil {
			return LaneLive
		}
		ts, err := time.Parse(time.RFC3339Nano, p.Timestamp)
		if err != nil {
			return LaneLive
		}
		if receivedAt.Sub(ts) > lateAfter {
			return LaneLate
		}
		return LaneLive
	}
}

// Publish публикует сообщения msgs, принятые сервером в receivedAt, в поток
// сырья и ждёт подтверждения брокера для каждого: тема TelemetrySubject по
// полосе классификатора, заголовки Header*, Nats-Msg-Id = MessageID.
// Ошибка означает, что хотя бы одно сообщение могло не сохраниться: пачку
// нужно отклонить источнику (503) и повторить целиком; повтор безопасен,
// брокер и журнал базы устраняют дубли. ErrMessage - сообщение без
// арендатора, источника или формата. Ошибка, оборачивающая
// ports.ErrRecordTooLarge, - сообщение с заголовками больше предела
// сообщения сервера: она возвращается до публикации любого сообщения
// пачки, повтор не поможет (API отвечает 413, а не 503).
func (p *Publisher) Publish(ctx context.Context, msgs []ports.RawMessage, receivedAt time.Time) (PublishResult, error) {
	var res PublishResult
	if receivedAt.IsZero() {
		return res, fmt.Errorf("%w: zero received_at", ErrMessage)
	}
	out := make([]*nats.Msg, len(msgs))
	ids := make([]string, len(msgs))
	var limit int64
	if p.limit != nil {
		limit = p.limit()
	}
	for i, m := range msgs {
		nm, err := p.message(m, receivedAt)
		if err != nil {
			return res, fmt.Errorf("message %d: %w", i, err)
		}
		out[i], ids[i] = nm, MessageID(m)
		if size := messageBytes(nm, ids[i]); limit > 0 && size > limit {
			return res, fmt.Errorf("%w: message %d: %d bytes with headers exceed the broker limit of %d bytes", ports.ErrRecordTooLarge, i, size, limit)
		}
	}
	for start := 0; start < len(out); start += publishChunk {
		end := min(start+publishChunk, len(out))
		futures := make([]jetstream.PubAckFuture, 0, end-start)
		for i := start; i < end; i++ {
			f, err := p.js.PublishMsgAsync(out[i], jetstream.WithMsgID(ids[i]))
			if err != nil {
				return res, fmt.Errorf("bus: publish: %w", err)
			}
			futures = append(futures, f)
		}
		for _, f := range futures {
			select {
			case ack := <-f.Ok():
				if ack.Duplicate {
					res.Duplicates++
				} else {
					res.Published++
				}
			case err := <-f.Err():
				return res, fmt.Errorf("bus: publish ack: %w", err)
			case <-ctx.Done():
				return res, ctx.Err()
			}
		}
	}
	return res, nil
}

// Ingest публикует пачку как Publish и возвращает итог в форме
// ports.IngestResult для API, работающего через брокер: Accepted - число
// впервые сохранённых брокером сообщений, Duplicates - число повторов,
// отброшенных брокером; разбор, журнал и вердикты выполняет рабочий процесс
// приёма, поэтому LiveAdvanced и Revised пусты.
func (p *Publisher) Ingest(ctx context.Context, msgs []ports.RawMessage, receivedAt time.Time) (ports.IngestResult, error) {
	res, err := p.Publish(ctx, msgs, receivedAt)
	out := ports.IngestResult{Accepted: res.Published, Duplicates: res.Duplicates, LiveAdvanced: []string{}, Revised: []string{}}
	return out, err
}

// messageBytes оценивает сверху размер сообщения nm в протоколе NATS вместе
// с заголовком Nats-Msg-Id = id и запасом publishReserveBytes: так
// проверяется предел сообщения сервера до публикации.
func messageBytes(nm *nats.Msg, id string) int64 {
	return int64(len(nm.Data) + headerBytes(nm.Header) + len(jetstream.MsgIDHeader) + len(id) + 4 + publishReserveBytes)
}

// MessageID возвращает идентификатор сообщения для Nats-Msg-Id: SHA-256 в
// hex от арендатора, источника, формата и байтов payload, разделённых нулевым
// байтом. Повторная отправка тех же байтов в окне DuplicateWindow
// отбрасывается брокером; долговременную идемпотентность обеспечивает
// журнал базы.
func MessageID(m ports.RawMessage) string {
	h := sha256.New()
	for _, part := range [][]byte{[]byte(m.TenantID), []byte(m.SourceID), []byte(m.Format)} {
		h.Write(part)
		h.Write([]byte{0})
	}
	h.Write(m.Payload)
	return hex.EncodeToString(h.Sum(nil))
}

// message строит сообщение NATS для m: тема по полосе классификатора и
// заголовки арендатора, источника, формата и времени приёма.
func (p *Publisher) message(m ports.RawMessage, receivedAt time.Time) (*nats.Msg, error) {
	if m.TenantID == "" || m.SourceID == "" {
		return nil, fmt.Errorf("%w: tenant and source are required", ErrMessage)
	}
	if !validFormat(m.Format) {
		return nil, fmt.Errorf("%w: format %q", ErrMessage, m.Format)
	}
	if !validChannel(m.Channel) {
		return nil, fmt.Errorf("%w: channel %q", ErrMessage, m.Channel)
	}
	lane := p.classify(m, receivedAt)
	subject, err := TelemetrySubject(lane, m.TenantID, m.SourceID)
	if err != nil {
		return nil, err
	}
	nm := nats.NewMsg(subject)
	nm.Data = m.Payload
	nm.Header.Set(HeaderTenant, m.TenantID)
	nm.Header.Set(HeaderSource, m.SourceID)
	nm.Header.Set(HeaderFormat, m.Format)
	nm.Header.Set(HeaderReceivedAt, receivedAt.UTC().Format(time.RFC3339Nano))
	if m.Channel != "" {
		nm.Header.Set(HeaderChannel, m.Channel)
	}
	return nm, nil
}

// Delivery - разобранная доставка сырой телематики: сообщение для ядра,
// время приёма сервером и полоса.
type Delivery struct {
	Message    ports.RawMessage
	ReceivedAt time.Time
	Lane       Lane
}

// DecodeDelivery разбирает сообщение потока сырья: тему TelemetrySubject,
// заголовки и payload. Арендатор и источник заголовков должны совпадать с
// токенами темы, формат - быть допустимым, время приёма - разбираться как
// RFC 3339. ErrMessage или ErrSubject - сообщение нельзя обработать
// (мёртвое письмо).
func DecodeDelivery(subject string, h nats.Header, data []byte) (Delivery, error) {
	lane, tenant, source, err := ParseTelemetrySubject(subject)
	if err != nil {
		return Delivery{}, err
	}
	if h.Get(HeaderTenant) != tenant || h.Get(HeaderSource) != source {
		return Delivery{}, fmt.Errorf("%w: headers do not match subject %q", ErrMessage, subject)
	}
	format := h.Get(HeaderFormat)
	if !validFormat(format) {
		return Delivery{}, fmt.Errorf("%w: format %q", ErrMessage, format)
	}
	received, err := time.Parse(time.RFC3339Nano, h.Get(HeaderReceivedAt))
	if err != nil {
		return Delivery{}, fmt.Errorf("%w: received_at: %v", ErrMessage, err)
	}
	channel := h.Get(HeaderChannel)
	if !validChannel(channel) {
		return Delivery{}, fmt.Errorf("%w: channel %q", ErrMessage, channel)
	}
	return Delivery{
		Message:    ports.RawMessage{TenantID: tenant, SourceID: source, Format: format, Payload: data, Channel: channel},
		ReceivedAt: received.UTC(),
		Lane:       lane,
	}, nil
}

// validChannel сообщает, допустим ли канал приёма: пусто (живой поток),
// ports.ChannelLive или ports.ChannelHistory.
func validChannel(c string) bool {
	return c == "" || c == ports.ChannelLive || c == ports.ChannelHistory
}

// validFormat сообщает, допустимо ли имя формата: 1-32 символа из строчных
// латинских букв, цифр и дефиса.
func validFormat(f string) bool {
	if f == "" || len(f) > 32 {
		return false
	}
	for i := 0; i < len(f); i++ {
		c := f[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}
