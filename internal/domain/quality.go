package domain

import "time"

// ClockState - заключение оценки часов устройства.
type ClockState string

// Заключения оценки часов (telemetry-01, telemetry-02, telemetry-03).
// ClockOK - смещение в пределах FutureToleranceS. ClockSkewed - стабильное
// смещение от 60 до 600 с: точки остаются доказательством с признаком
// FlagClockSkew. ClockTZSuspect - смещение больше 600 с или около целого
// числа часов: точки получают FlagTZSuspect и ждут подтверждения
// инженером. ClockGPSWeekRollover - смещение около кратного 1024 неделям
// GPS (619 315 200 с): точки получают FlagGPSWeekRollover и ждут
// подтверждения поправки инженером.
const (
	ClockOK              ClockState = "OK"
	ClockSkewed          ClockState = "CLOCK_SKEW"
	ClockTZSuspect       ClockState = "TZ_SUSPECT"
	ClockGPSWeekRollover ClockState = "GPS_WEEK_ROLLOVER"
)

// GPSWeekRolloverS - длительность 1024 недель GPS в секундах.
const GPSWeekRolloverS = 1024 * 7 * 24 * 3600

// ClockOffsetEstimate - оценка смещения часов устройства DeviceID
// арендатора TenantID (источник SourceID, пусто - все источники) по живым
// точкам интервала [From, To]: OffsetS - медиана (EventTime - ReceivedAt)
// в секундах (плюс - часы устройства спешат), MADS - медианное абсолютное
// отклонение, Samples - число точек оценки (оценка считается устойчивой
// при Samples >= 20 и MADS <= 5 с), State - заключение, SuggestedShiftS -
// предлагаемая поправка времени для ClockTZSuspect и ClockGPSWeekRollover
// (применяется только после подтверждения инженером, ConfirmedBy и
// ConfirmedAt - кто и когда подтвердил; пусто - не подтверждена),
// EstimatedAt - момент оценки. Точки загрузки истории в оценку не входят.
type ClockOffsetEstimate struct {
	TenantID        string     `json:"tenant_id"`
	SourceID        string     `json:"source_id,omitempty"`
	DeviceID        string     `json:"device_id"`
	OffsetS         float64    `json:"offset_s"`
	MADS            float64    `json:"mad_s"`
	Samples         int        `json:"samples"`
	From            time.Time  `json:"from"`
	To              time.Time  `json:"to"`
	State           ClockState `json:"state"`
	SuggestedShiftS float64    `json:"suggested_shift_s,omitempty"`
	ConfirmedBy     string     `json:"confirmed_by,omitempty"`
	ConfirmedAt     time.Time  `json:"confirmed_at,omitzero"`
	EstimatedAt     time.Time  `json:"estimated_at"`
}
