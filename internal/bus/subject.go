// Package bus - транспорт долговременного конвейера Transit Lab поверх NATS
// JetStream: потоки сырой телематики (по арендатору и источнику, с
// безопасным кодированием идентификаторов в токены темы), публикация пачек
// из API с идентификатором сообщения для устранения повторов брокером,
// разбор доставок рабочим процессом, мёртвые письма для неразбираемых
// сообщений и ретрансляция уведомлений outbox (trip.revised) для
// нескольких экземпляров API с устранением повторов по (рейс, ревизия).
//
// Брокер обеспечивает доставку at-least-once; идемпотентность бизнес-эффекта
// обеспечивает журнал дедупликации базы, поэтому подтверждение (ACK)
// отправляется только после фиксации транзакции.
package bus

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// MaxIDLength - наибольшая длина идентификатора арендатора или источника в
// байтах до кодирования в токен темы.
const MaxIDLength = 128

// Lane - полоса приёма: live для текущих точек и late для досылки истории.
// Полосы читаются отдельными потребителями, поэтому досылка не задерживает
// текущие точки.
type Lane string

// Полосы приёма.
const (
	LaneLive Lane = "live"
	LaneLate Lane = "late"
)

// Lanes - все полосы приёма в порядке приоритета.
var Lanes = []Lane{LaneLive, LaneLate}

// Префиксы тем: сырая телематика, мёртвые письма и события.
const (
	TelemetryPrefix = "tel.v1"
	DeadPrefix      = "dlq.v1"
	EventPrefix     = "evt.v1"
)

// KindTripRevised - вид события о новой ревизии вердикта рейса.
const KindTripRevised = "trip.revised"

// ErrSubject возвращается при недопустимом идентификаторе, полосе или теме.
var ErrSubject = errors.New("bus: invalid subject")

// Valid сообщает, является ли l известной полосой приёма.
func (l Lane) Valid() bool {
	return l == LaneLive || l == LaneLate
}

// EncodeToken кодирует идентификатор id в токен темы NATS: латинские буквы,
// цифры и дефис остаются, любой другой байт (в том числе точка, звёздочка,
// знак больше, пробел и байты UTF-8) записывается как "_" и две
// шестнадцатеричные цифры. Результат состоит только из [A-Za-z0-9_-],
// поэтому идентификатор не может добавить токен или шаблон в тему.
// ErrSubject - пустой идентификатор, длиннее MaxIDLength, не UTF-8 или с
// управляющими символами.
func EncodeToken(id string) (string, error) {
	if id == "" || len(id) > MaxIDLength {
		return "", fmt.Errorf("%w: id length %d must be 1-%d bytes", ErrSubject, len(id), MaxIDLength)
	}
	if !utf8.ValidString(id) {
		return "", fmt.Errorf("%w: id is not valid UTF-8", ErrSubject)
	}
	var b strings.Builder
	b.Grow(len(id))
	for i := 0; i < len(id); i++ {
		c := id[i]
		switch {
		case plainByte(c):
			b.WriteByte(c)
		case c < 0x20 || c == 0x7f:
			return "", fmt.Errorf("%w: id contains a control character", ErrSubject)
		default:
			fmt.Fprintf(&b, "_%02X", c)
		}
	}
	return b.String(), nil
}

// DecodeToken восстанавливает идентификатор из токена EncodeToken. Принимается
// только каноническая запись: токен, который EncodeToken не мог выдать
// (например, "_41" вместо "A" или строчные цифры), даёт ErrSubject.
func DecodeToken(tok string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		switch {
		case plainByte(c):
			b.WriteByte(c)
		case c == '_' && i+2 < len(tok):
			v, ok := hexByte(tok[i+1], tok[i+2])
			if !ok {
				return "", fmt.Errorf("%w: bad escape in token %q", ErrSubject, tok)
			}
			b.WriteByte(v)
			i += 2
		default:
			return "", fmt.Errorf("%w: unexpected character in token %q", ErrSubject, tok)
		}
	}
	id := b.String()
	if again, err := EncodeToken(id); err != nil || again != tok {
		return "", fmt.Errorf("%w: token %q is not canonical", ErrSubject, tok)
	}
	return id, nil
}

// TelemetrySubject возвращает тему сырой телематики tel.v1.<полоса>.<арендатор>.<источник>.
// ErrSubject - неизвестная полоса или недопустимый идентификатор.
func TelemetrySubject(lane Lane, tenantID, sourceID string) (string, error) {
	return laneSubject(TelemetryPrefix, lane, tenantID, sourceID)
}

// DeadSubject возвращает тему мёртвых писем dlq.v1.<полоса>.<арендатор>.<источник>
// для сообщения исходной темы того же арендатора и источника.
func DeadSubject(lane Lane, tenantID, sourceID string) (string, error) {
	return laneSubject(DeadPrefix, lane, tenantID, sourceID)
}

// ParseTelemetrySubject разбирает тему TelemetrySubject и возвращает полосу,
// арендатора и источник. ErrSubject - другая структура темы, неизвестная
// полоса или неканонический токен.
func ParseTelemetrySubject(subject string) (Lane, string, string, error) {
	parts := strings.Split(subject, ".")
	if len(parts) != 5 || parts[0]+"."+parts[1] != TelemetryPrefix {
		return "", "", "", fmt.Errorf("%w: %q is not a telemetry subject", ErrSubject, subject)
	}
	lane := Lane(parts[2])
	if !lane.Valid() {
		return "", "", "", fmt.Errorf("%w: unknown lane %q", ErrSubject, parts[2])
	}
	tenant, err := DecodeToken(parts[3])
	if err != nil {
		return "", "", "", err
	}
	source, err := DecodeToken(parts[4])
	if err != nil {
		return "", "", "", err
	}
	return lane, tenant, source, nil
}

// LaneFilter возвращает фильтр потребителя полосы lane: tel.v1.<полоса>.>.
func LaneFilter(lane Lane) string {
	return TelemetryPrefix + "." + string(lane) + ".>"
}

// EventSubject возвращает тему события вида kind (например, KindTripRevised)
// арендатора tenantID: evt.v1.<арендатор>.<вид>. Пустой арендатор
// записывается токеном "_" (его не может выдать EncodeToken).
func EventSubject(tenantID, kind string) (string, error) {
	if kind != KindTripRevised {
		return "", fmt.Errorf("%w: unknown event kind %q", ErrSubject, kind)
	}
	tok := "_"
	if tenantID != "" {
		var err error
		if tok, err = EncodeToken(tenantID); err != nil {
			return "", err
		}
	}
	return EventPrefix + "." + tok + "." + kind, nil
}

// EventFilter возвращает фильтр событий вида kind: одного арендатора
// tenantID или всех арендаторов при пустом tenantID.
func EventFilter(tenantID, kind string) (string, error) {
	if tenantID == "" {
		if kind != KindTripRevised {
			return "", fmt.Errorf("%w: unknown event kind %q", ErrSubject, kind)
		}
		return EventPrefix + ".*." + kind, nil
	}
	return EventSubject(tenantID, kind)
}

// laneSubject собирает тему prefix.<полоса>.<арендатор>.<источник>.
func laneSubject(prefix string, lane Lane, tenantID, sourceID string) (string, error) {
	if !lane.Valid() {
		return "", fmt.Errorf("%w: unknown lane %q", ErrSubject, lane)
	}
	tenant, err := EncodeToken(tenantID)
	if err != nil {
		return "", fmt.Errorf("tenant: %w", err)
	}
	source, err := EncodeToken(sourceID)
	if err != nil {
		return "", fmt.Errorf("source: %w", err)
	}
	return prefix + "." + string(lane) + "." + tenant + "." + source, nil
}

// plainByte сообщает, переносится ли байт c в токен без кодирования.
func plainByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-'
}

// hexByte разбирает две прописные шестнадцатеричные цифры hi и lo.
func hexByte(hi, lo byte) (byte, bool) {
	h, ok1 := hexDigit(hi)
	l, ok2 := hexDigit(lo)
	return h<<4 | l, ok1 && ok2
}

// hexDigit разбирает одну прописную шестнадцатеричную цифру.
func hexDigit(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}
