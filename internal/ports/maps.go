package ports

import (
	"context"
	"time"

	"transitlab/internal/domain"
)

// TrackPoint - точка трека рейса для карты доказательств (волна 5, запрос
// веб-клиента волн 3 и 4). Pos - координата (null, если невалидна), Usable
// - точка использована как доказательство положения этим рейсом
// (UsableForGeometry и исключения рейса: кинематика, грубая ошибка, зона
// помех, точность альтернативного источника), Excluded - код причины, по
// которой точка не доказательство (тип события качества или признак,
// например POSITION_SPIKE, GROSS_POSITION_ERROR, GNSS_INTERFERENCE,
// LOW_ACCURACY, FROZEN_POSITION; пусто у пригодной точки), Flags -
// признаки качества точки. DistanceM и ProgressM - расстояние до линии
// варианта и положение вдоль неё по контролю трассы (nil - не
// рассчитаны). Остальные поля - поля наблюдения domain.Observation.
type TrackPoint struct {
	EventID    string               `json:"event_id"`
	SourceID   string               `json:"source_id"`
	EventTime  time.Time            `json:"event_time"`
	ReceivedAt time.Time            `json:"received_at"`
	Pos        *domain.LatLon       `json:"pos"`
	SpeedMps   *float64             `json:"speed_mps,omitempty"`
	BearingDeg *float64             `json:"bearing_deg,omitempty"`
	AccuracyM  *float64             `json:"accuracy_m,omitempty"`
	OdometerM  *float64             `json:"odometer_m,omitempty"`
	SourceKind string               `json:"source_kind,omitempty"`
	Usable     bool                 `json:"usable"`
	Excluded   string               `json:"excluded,omitempty"`
	Flags      []domain.QualityFlag `json:"flags,omitempty"`
	DistanceM  *float64             `json:"distance_m,omitempty"`
	ProgressM  *float64             `json:"progress_m,omitempty"`
}

// TripTrack - трек рейса: точки устройства рейса в окне оценки
// [WindowStart, WindowEnd] в каноническом порядке (время измерения,
// номер источника, идентификатор события), Revision - ревизия, с которой
// согласованы признаки Usable и Excluded (0 - ревизий нет).
type TripTrack struct {
	TripID      string       `json:"trip_id"`
	TenantID    string       `json:"tenant_id"`
	DeviceID    string       `json:"device_id,omitempty"`
	WindowStart time.Time    `json:"window_start"`
	WindowEnd   time.Time    `json:"window_end"`
	Revision    int          `json:"revision"`
	Items       []TrackPoint `json:"items"`
}

// MapReader - данные карты доказательств (волна 5): реализует ядро, API
// отдаёт их в GET /api/v1/patterns/{patternId} и GET
// /api/v1/trips/{tripId}/track для ролей чтения. Объекты другого
// арендатора не раскрываются (второе значение false).
type MapReader interface {
	// Pattern возвращает вариант маршрута плана арендатора tenantID с
	// геометрией и вхождениями остановок; false - варианта нет.
	Pattern(ctx context.Context, tenantID, patternID string) (domain.RoutePattern, bool, error)
	// Track возвращает трек рейса арендатора; false - рейса нет.
	Track(ctx context.Context, tenantID, tripID string) (TripTrack, bool, error)
}
