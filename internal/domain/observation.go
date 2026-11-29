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

// Признаки качества волны 5 (сценарии отказов telemetry-01..21). Пока их
// никто не ставит; смысл признака закреплён контрактом и методами
// UsableForGeometry и TimeTrusted.
//
// Координата не доказательство положения (UsableForGeometry = false):
// FlagFrozenPosition - точка серии с побитно одинаковыми координатами
// дольше 60 с при признаках движения, кроме первой точки серии
// (telemetry-09); FlagBufferReplay - точка повторно отправленного буфера с
// новыми метками времени, совпадающая с более ранней историей устройства
// (telemetry-15); FlagAxisSwapped - у источника переставлены широта и
// долгота (telemetry-16); FlagCoordFormatSuspect - координаты похожи на
// запись ddmm.mmmm вместо градусов (telemetry-16); FlagGNSSSpoofSuspected -
// точка участка телепорта между двумя неправдоподобными переходами
// (telemetry-10); FlagWarmup - фиксы первых 60 с после молчания устройства
// дольше 10 мин (route-08, telemetry-14); FlagTimeConflict - точка того же
// устройства и того же времени дальше 30 м от согласованной с соседями
// (telemetry-08).
//
// Время не подтверждено (TimeTrusted = false, а значит и UsableForGeometry
// = false): FlagGPSWeekRollover - время смещено на кратное 1024 неделям GPS
// (telemetry-03); FlagTZSuspect - пояс пачки по сверке с историей и
// расписанием не совпадает с настроенным (telemetry-02);
// FlagTimeImplausible - время раньше 2010-01-01 или старше горизонта
// исправлений при живом приёме (telemetry-03). Поправку применяет только
// инженер.
//
// Наблюдение остаётся доказательством: FlagClockSkew - часы устройства
// стабильно смещены на 60-600 с (оценка в ClockOffsetEstimate, EventTime -
// время устройства как прислано, telemetry-01); FlagSpeedUnitsSuspect -
// скорость похожа на другие единицы измерения, сама скорость не
// доказательство (telemetry-21); FlagIDReused - источник повторил event_id
// с другим временем, точка принята под производным идентификатором, а
// исходный хранится в SourceEventID (telemetry-07).
const (
	FlagFrozenPosition     QualityFlag = "FROZEN_POSITION"
	FlagBufferReplay       QualityFlag = "BUFFER_REPLAY"
	FlagAxisSwapped        QualityFlag = "AXIS_SWAPPED"
	FlagCoordFormatSuspect QualityFlag = "COORD_FORMAT_SUSPECT"
	FlagGNSSSpoofSuspected QualityFlag = "GNSS_SPOOF_SUSPECTED"
	FlagWarmup             QualityFlag = "WARMUP"
	FlagTimeConflict       QualityFlag = "TIME_CONFLICT"
	FlagGPSWeekRollover    QualityFlag = "GPS_WEEK_ROLLOVER"
	FlagTZSuspect          QualityFlag = "TZ_SUSPECT"
	FlagTimeImplausible    QualityFlag = "TIME_IMPLAUSIBLE"
	FlagClockSkew          QualityFlag = "CLOCK_SKEW"
	FlagSpeedUnitsSuspect  QualityFlag = "SPEED_UNITS_SUSPECT"
	FlagIDReused           QualityFlag = "ID_REUSED"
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
// SourceEventID - исходный event_id источника, если точка принята под
// производным идентификатором из-за повтора номера (признак FlagIDReused;
// пусто - EventID и есть идентификатор источника).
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
	SourceEventID  string        `json:"source_event_id,omitempty"`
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
// измерения подтверждено (TimeTrusted), точка не признана кинематическим
// выбросом и не несёт признаков волны 5, исключающих координату
// (заморозка, повтор буфера, переставленные оси или формат ddmm, телепорт,
// прогрев после молчания, конфликт одновременных точек). Зоны помех
// ГЛОНАСС/GPS и точность альтернативных источников проверяет контроль
// трассы (routecontrol), потому что они зависят от зон арендатора и
// политики.
func (o Observation) UsableForGeometry() bool {
	if o.Pos == nil || !o.TimeTrusted() {
		return false
	}
	for _, f := range o.Flags {
		switch f {
		case FlagCoordInvalid, FlagPositionSpike, FlagFrozenPosition, FlagBufferReplay, FlagAxisSwapped,
			FlagCoordFormatSuspect, FlagGNSSSpoofSuspected, FlagWarmup, FlagTimeConflict:
			return false
		}
	}
	return true
}

// TimeTrusted сообщает, что время измерения подтверждено и пригодно для
// расчётов по времени: оно задано, пояс источника подтверждён, метка не
// повреждена, не лежит в будущем и не помечена признаками неправдоподобного
// времени волны 5 (смена недели GPS, подозрение на пояс, неправдоподобная
// дата).
func (o Observation) TimeTrusted() bool {
	if o.EventTime.IsZero() {
		return false
	}
	for _, f := range o.Flags {
		switch f {
		case FlagTimeInvalid, FlagTimeUnconfirmedTZ, FlagTimeFuture, FlagGPSWeekRollover, FlagTZSuspect, FlagTimeImplausible:
			return false
		}
	}
	return true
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
