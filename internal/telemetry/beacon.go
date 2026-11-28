package telemetry

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"transitlab/internal/domain"
)

// ParsedBeacon - результат разбора сообщения beacon-json: посещение
// остановки по маяку и идентификатор события для очереди разбора
// (fingerprint "bv:..." по арендатору, источнику, устройству, маяку и
// моменту в UTC). Повтор посещения определяет хранилище маяков по ключу
// (арендатор, источник, устройство, маяк, момент): у посещения нет других
// полей, поэтому конфликта содержимого при том же ключе не бывает.
type ParsedBeacon struct {
	Visit   domain.StopBeaconVisit
	EventID string
}

type beaconWire struct {
	DeviceID  string `json:"device_id"`
	BeaconID  string `json:"beacon_id"`
	EventTime string `json:"event_time"`
}

// ParseBeaconJSON разбирает объект {device_id, beacon_id, event_time
// (ISO 8601 со смещением)} - связь бортового устройства с Bluetooth-маяком
// остановки. Устройство и маяк - идентификаторы по правилам validIdent.
// Время обязательно: посещение без подтверждённого момента ничего не
// доказывает. Метка позже opt.ReceivedAt более чем на
// opt.Policy.FutureToleranceS секунд не принимается (карантин до проверки
// часов). Остановка (StopID) определяется позже по плану. Ошибка
// ErrPointFormat - сообщение не принимается.
func ParseBeaconJSON(payload []byte, opt PointOptions) (ParsedBeacon, error) {
	var w beaconWire
	if err := json.Unmarshal(payload, &w); err != nil {
		return ParsedBeacon{}, fmt.Errorf("%w: %v", ErrPointFormat, err)
	}
	device, beacon := strings.TrimSpace(w.DeviceID), strings.TrimSpace(w.BeaconID)
	if !validIdent(device) {
		return ParsedBeacon{}, fmt.Errorf("%w: device_id must be 1-%d bytes of UTF-8 without control characters", ErrPointFormat, MaxIdentBytes)
	}
	if !validIdent(beacon) {
		return ParsedBeacon{}, fmt.Errorf("%w: beacon_id must be 1-%d bytes of UTF-8 without control characters", ErrPointFormat, MaxIdentBytes)
	}
	at, err := time.Parse(time.RFC3339, strings.TrimSpace(w.EventTime))
	if err != nil {
		return ParsedBeacon{}, fmt.Errorf("%w: event_time must be ISO 8601 with an offset", ErrPointFormat)
	}
	at = at.UTC()
	if !opt.ReceivedAt.IsZero() && at.Sub(opt.ReceivedAt) > time.Duration(opt.Policy.FutureToleranceS)*time.Second {
		return ParsedBeacon{}, fmt.Errorf("%w: event_time is later than the receive time", ErrPointFormat)
	}
	canonical := strings.Join([]string{device, beacon, at.Format(time.RFC3339Nano)}, "\x1f")
	fp := sha256.Sum256([]byte(strings.Join([]string{opt.TenantID, opt.SourceID, "beacon", canonical}, "\x1f")))
	return ParsedBeacon{
		Visit: domain.StopBeaconVisit{
			TenantID:   opt.TenantID,
			SourceID:   opt.SourceID,
			DeviceID:   device,
			BeaconID:   beacon,
			EventTime:  at,
			ReceivedAt: opt.ReceivedAt.UTC(),
		},
		EventID: "bv:" + hex.EncodeToString(fp[:16]),
	}, nil
}
