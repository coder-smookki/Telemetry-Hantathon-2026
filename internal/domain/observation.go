// Package domain описывает общие типы предметной области Transit Lab:
// наблюдения телематики, плановые маршруты и рейсы, политику зачёта,
// события контроля и вердикты. Пакет не содержит бизнес-логики и служит
// общим контрактом между модулями приёма, контроля трассы и зачёта рейсов.
package domain

import "time"

// LatLon задаёт координату WGS84 в десятичных градусах.
type LatLon struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

// QualityFlag обозначает результат проверки отдельного поля наблюдения.
// Признак не удаляет исходное значение: сырьё сохраняется, а поле с признаком
// не используется как доказательство.
type QualityFlag string

// Признаки качества наблюдения.
const (
	FlagCoordInvalid         QualityFlag = "COORD_INVALID"
	FlagTimeInvalid          QualityFlag = "TIME_INVALID"
	FlagTimeUnconfirmedTZ    QualityFlag = "TIME_TZ_UNCONFIRMED"
	FlagTimeFuture           QualityFlag = "TIME_FUTURE"
	FlagSpeedInvalid         QualityFlag = "SPEED_INVALID"
	FlagSpeedSuspect         QualityFlag = "SPEED_SUSPECT"
	FlagSpeedMissing         QualityFlag = "SPEED_MISSING"
	FlagCourseInvalid        QualityFlag = "COURSE_INVALID"
	FlagAltitudeUnavailable  QualityFlag = "ALTITUDE_NOT_AVAILABLE"
	FlagAltitudeNotEvaluated QualityFlag = "ALTITUDE_NOT_EVALUATED"
	FlagPositionSpike        QualityFlag = "POSITION_SPIKE"
	FlagPositionSuspect      QualityFlag = "POSITION_SUSPECT"
	FlagAccuracyInvalid      QualityFlag = "ACCURACY_INVALID"
	FlagOdometerInvalid      QualityFlag = "ODOMETER_INVALID"
)

// Виды источника координаты наблюдения (Observation.SourceKind). Пустое
// значение означает спутниковую навигацию ГЛОНАСС/GPS. Счисление пути
// (dead_reckoning) - координата по вращению колёс и инерциальным датчикам
// от последней надёжной точки (например, Яндекс «Компас»); wifi - по базе
// точек доступа Wi-Fi. Координаты альтернативных источников используются
// как доказательство только с заявленной точностью AccuracyM.
const (
	SourceKindGNSS          = "gnss"
	SourceKindDeadReckoning = "dead_reckoning"
	SourceKindWiFi          = "wifi"
)

// EventIDKind показывает происхождение идентификатора наблюдения.
type EventIDKind string

// Виды идентификаторов наблюдения.
const (
	EventIDSource      EventIDKind = "SOURCE"
	EventIDFingerprint EventIDKind = "FINGERPRINT"
)

// Observation - наблюдение телематики в канонической схеме после нормализации.
//
// EventTime хранит время измерения в UTC. Если часовой пояс источника не
// подтверждён, EventTime остаётся нулевым, наблюдение получает признак
// FlagTimeUnconfirmedTZ и не участвует в расчётах по времени. ReceivedAt -
// время первого приёма сервером; повторная доставка его не меняет.
// Скорость хранится в м/с, курс - в градусах от севера по часовой стрелке.
// Pos равен nil, если координаты невалидны; исходная строка доступна по RawRef.
// SourceKind - вид источника координаты (пусто - ГЛОНАСС/GPS, см.
// SourceKindGNSS). AccuracyM - заявленная источником горизонтальная
// погрешность координаты в метрах (nil - не передана; для спутниковых точек
// справочная, для альтернативных источников - граница ошибки). OdometerM -
// накопленный пробег ТС по одометру в метрах (nil - не передан).
type Observation struct {
	TenantID       string        `json:"tenant_id"`
	SourceID       string        `json:"source_id"`
	DeviceID       string        `json:"device_id"`
	EventID        string        `json:"event_id"`
	EventIDKind    EventIDKind   `json:"event_id_kind"`
	SourceSeq      *int64        `json:"source_seq,omitempty"`
	DeviceTimeRaw  string        `json:"device_time_raw"`
	EventTime      time.Time     `json:"event_time"`
	ReceivedAt     time.Time     `json:"received_at"`
	IngestOffset   int64         `json:"ingest_offset"`
	Pos            *LatLon       `json:"pos,omitempty"`
	SpeedMps       *float64      `json:"speed_mps,omitempty"`
	BearingDeg     *float64      `json:"bearing_deg,omitempty"`
	AltitudeM      *float64      `json:"altitude_m,omitempty"`
	AccuracyM      *float64      `json:"accuracy_m,omitempty"`
	SourceKind     string        `json:"source_kind,omitempty"`
	OdometerM      *float64      `json:"odometer_m,omitempty"`
	Flags          []QualityFlag `json:"flags,omitempty"`
	QualityVersion string        `json:"quality_version"`
	RawRef         string        `json:"raw_ref,omitempty"`
}

// HasFlag сообщает, установлен ли у наблюдения признак качества f.
func (o Observation) HasFlag(f QualityFlag) bool {
	for _, x := range o.Flags {
		if x == f {
			return true
		}
	}
	return false
}

// AddFlag добавляет признак качества f, если он ещё не установлен.
func (o *Observation) AddFlag(f QualityFlag) {
	if !o.HasFlag(f) {
		o.Flags = append(o.Flags, f)
	}
}

// UsableForGeometry сообщает, можно ли использовать координаты наблюдения как
// доказательство положения по признакам качества: координаты валидны, время
// измерения подтверждено и не лежит в будущем, точка не признана
// кинематическим выбросом. Зоны помех ГЛОНАСС/GPS и точность
// альтернативных источников проверяет контроль трассы
// (routecontrol), потому что они зависят от зон арендатора и политики.
func (o Observation) UsableForGeometry() bool {
	if o.Pos == nil || o.EventTime.IsZero() {
		return false
	}
	for _, f := range o.Flags {
		switch f {
		case FlagCoordInvalid, FlagTimeInvalid, FlagTimeUnconfirmedTZ, FlagTimeFuture, FlagPositionSpike:
			return false
		}
	}
	return true
}

// TimeTrusted сообщает, что время измерения подтверждено и пригодно для
// расчётов по времени: оно задано, пояс источника подтверждён, метка не
// повреждена и не лежит в будущем.
func (o Observation) TimeTrusted() bool {
	if o.EventTime.IsZero() {
		return false
	}
	return !o.HasFlag(FlagTimeInvalid) && !o.HasFlag(FlagTimeUnconfirmedTZ) && !o.HasFlag(FlagTimeFuture)
}

// PositionKind возвращает вид источника координаты: SourceKind или
// SourceKindGNSS, если вид не задан.
func (o Observation) PositionKind() string {
	if o.SourceKind == "" {
		return SourceKindGNSS
	}
	return o.SourceKind
}

// AlternativePosition сообщает, что координата получена не от спутниковой
// навигации, а счислением пути или по Wi-Fi.
func (o Observation) AlternativePosition() bool {
	return o.PositionKind() != SourceKindGNSS
}
