package domain

import "time"

// Tri - трёхзначная оценка критерия зачёта.
type Tri string

// Значения трёхзначной оценки.
const (
	TriPass    Tri = "PASS"
	TriFail    Tri = "FAIL"
	TriUnknown Tri = "UNKNOWN"
)

// Lifecycle - состояние выполнения рейса.
type Lifecycle string

// Состояния выполнения рейса.
const (
	LifecycleScheduled  Lifecycle = "SCHEDULED"
	LifecycleInProgress Lifecycle = "IN_PROGRESS"
	LifecycleFinished   Lifecycle = "FINISHED"
)

// VerdictStatus - статус решения: PROVISIONAL во время движения, FINAL после
// завершения рейса. FINAL не означает неизменяемость: поздние наблюдения
// создают новую ревизию.
type VerdictStatus string

// Статусы решения.
const (
	StatusProvisional VerdictStatus = "PROVISIONAL"
	StatusFinal       VerdictStatus = "FINAL"
)

// EventType - тип события контроля.
type EventType string

// Типы событий контроля. LINK_OUTAGE определяется по времени приёма,
// OBSERVATION_GAP - по времени измерения. События качества GPS
// (POSITION_SPIKE, GROSS_POSITION_ERROR, COORD_INVALID, SPEED_INVALID,
// SPEED_SUSPECT, GNSS_INTERFERENCE, LOW_ACCURACY) объясняют, какие
// наблюдения не использованы как доказательство, и сами по себе не
// являются причинами незачёта. ODOMETER_DETOUR - объезд между остановками
// по одометру, ROUTE_NOT_COMPLETED - рейс не дошёл до конечной (при
// включённом требовании полноты маршрута).
const (
	EventOffRoute         EventType = "OFF_ROUTE"
	EventMissedStop       EventType = "MISSED_STOP"
	EventStopEarly        EventType = "STOP_EARLY"
	EventStopLate         EventType = "STOP_LATE"
	EventCheckpointMissed EventType = "CHECKPOINT_MISSED"
	EventCheckpointEarly  EventType = "CHECKPOINT_EARLY"
	EventCheckpointLate   EventType = "CHECKPOINT_LATE"
	EventObservationGap   EventType = "OBSERVATION_GAP"
	EventLinkOutage       EventType = "LINK_OUTAGE"
	EventPositionSpike    EventType = "POSITION_SPIKE"
	EventSpeedInvalid     EventType = "SPEED_INVALID"
	EventSpeedSuspect     EventType = "SPEED_SUSPECT"
	EventGrossPosition    EventType = "GROSS_POSITION_ERROR"
	EventCoordInvalid     EventType = "COORD_INVALID"
	EventLongDwell        EventType = "LONG_DWELL"
	EventGNSSInterference EventType = "GNSS_INTERFERENCE"
	EventLowAccuracy      EventType = "LOW_ACCURACY"
	EventOdometerDetour   EventType = "ODOMETER_DETOUR"
	EventRouteIncomplete  EventType = "ROUTE_NOT_COMPLETED"
)

// Коды причин решения. MANUAL_CREDIT и MANUAL_FAIL - ручное решение
// диспетчера; GNSS_INTERFERENCE и GNSS_GROUP_SPOOF - участок в зоне помех
// или групповой подмены ГЛОНАСС/GPS без других доказательств (критерий C
// UNKNOWN); ODOMETER_DETOUR - объезд по одометру; ROUTE_NOT_COMPLETED -
// завершённый рейс не дошёл до конечной.
const (
	ReasonOffRoute              = "OFF_ROUTE"
	ReasonCheckpointMissed      = "CHECKPOINT_MISSED"
	ReasonCheckpointOutOfWindow = "CHECKPOINT_OUT_OF_WINDOW"
	ReasonStopShareBelowMin     = "STOP_SHARE_BELOW_MIN"
	ReasonStopOutOfWindow       = "STOP_OUT_OF_WINDOW"
	ReasonInsufficientEvidence  = "INSUFFICIENT_EVIDENCE"
	ReasonObservationGap        = "OBSERVATION_GAP"
	ReasonPolicyInvalid         = "POLICY_INVALID"
	ReasonNoCheckpoints         = "NO_CHECKPOINTS_CONFIGURED"
	ReasonNoSchedule            = "NO_SCHEDULE"
	ReasonManualCredit          = "MANUAL_CREDIT"
	ReasonManualFail            = "MANUAL_FAIL"
	ReasonGNSSInterference      = "GNSS_INTERFERENCE"
	ReasonGNSSGroupSpoof        = "GNSS_GROUP_SPOOF"
	ReasonOdometerDetour        = "ODOMETER_DETOUR"
	ReasonRouteNotCompleted     = "ROUTE_NOT_COMPLETED"
)

// TimeBound - интервал неопределённости момента: истинный момент лежит между
// Earliest и Latest, то есть между соседними наблюдениями.
type TimeBound struct {
	Earliest time.Time `json:"earliest"`
	Latest   time.Time `json:"latest"`
}

// Event - событие контроля с доказательствами.
//
// ObservedDurationS - длительность между первым и последним наблюдением
// события; MaxDurationS - верхняя граница с учётом соседних наблюдений вне
// события. MaxDistanceM - максимальное наблюдённое расстояние до трассы.
// RouteFromM и RouteToM - участок трассы по линейной привязке. Evidence
// содержит EventID наблюдений, подтверждающих событие.
type Event struct {
	ID                string    `json:"id"`
	Type              EventType `json:"type"`
	TripID            string    `json:"trip_id"`
	Start             TimeBound `json:"start"`
	End               TimeBound `json:"end"`
	ObservedDurationS float64   `json:"observed_duration_s"`
	MaxDurationS      float64   `json:"max_duration_s"`
	MaxDistanceM      float64   `json:"max_distance_m,omitempty"`
	RouteFromM        *float64  `json:"route_from_m,omitempty"`
	RouteToM          *float64  `json:"route_to_m,omitempty"`
	StopSeq           *int      `json:"stop_seq,omitempty"`
	Confirmed         bool      `json:"confirmed"`
	Evidence          []string  `json:"evidence,omitempty"`
	Note              string    `json:"note,omitempty"`
}

// VisitStatus - результат проверки вхождения остановки или КП.
type VisitStatus string

// Результаты проверки вхождения. VisitPending - остановка ещё не наступила по
// прогрессу и времени рейса и не считается пропущенной. VisitUnknown - нет
// покрытия наблюдениями, по которому можно доказать посещение или пропуск.
const (
	VisitOnTime     VisitStatus = "ON_TIME"
	VisitEarly      VisitStatus = "EARLY"
	VisitLate       VisitStatus = "LATE"
	VisitNoSchedule VisitStatus = "VISITED_NO_SCHEDULE"
	VisitMissed     VisitStatus = "MISSED"
	VisitPending    VisitStatus = "PENDING"
	VisitUnknown    VisitStatus = "UNKNOWN"
)

// VisitMethod - чем доказано посещение остановки.
type VisitMethod string

// Способы доказательства посещения: VisitByRadius - наблюдение положения в
// радиусе остановки, VisitByBeacon - связь с Bluetooth-маяком остановки.
const (
	VisitByRadius VisitMethod = "radius"
	VisitByBeacon VisitMethod = "beacon"
)

// StopVisit - результат сопоставления вхождения остановки с наблюдениями.
// DeltaS = фактическое - плановое время в секундах. Method - чем доказано
// посещение (пусто - посещение не доказано).
type StopVisit struct {
	Seq          int         `json:"seq"`
	StopID       string      `json:"stop_id"`
	Name         string      `json:"name"`
	IsCheckpoint bool        `json:"is_checkpoint"`
	Status       VisitStatus `json:"status"`
	PlannedTime  *time.Time  `json:"planned_time,omitempty"`
	ActualTime   *time.Time  `json:"actual_time,omitempty"`
	DeltaS       *int        `json:"delta_s,omitempty"`
	MinDistanceM *float64    `json:"min_distance_m,omitempty"`
	Evidence     []string    `json:"evidence,omitempty"`
	Method       VisitMethod `json:"method,omitempty"`
}

// Coverage - полнота наблюдений рейса. ObservedS - суммарная длительность
// интервалов без разрывов, UnknownS - суммарная длительность разрывов
// наблюдений (OBSERVATION_GAP) внутри рейса.
type Coverage struct {
	TotalPoints    int       `json:"total_points"`
	UsablePoints   int       `json:"usable_points"`
	ObservedS      float64   `json:"observed_s"`
	UnknownS       float64   `json:"unknown_s"`
	GapCount       int       `json:"gap_count"`
	FirstEventTime time.Time `json:"first_event_time"`
	LastEventTime  time.Time `json:"last_event_time"`
	LastReceivedAt time.Time `json:"last_received_at"`
}

// RouteControlResult - результат независимого контроля трассы и посещений
// остановок для одного рейса по наблюдениям, доступным на момент AsOf.
// Trace - оценка критерия C. Stops содержит все вхождения остановок варианта,
// включая КП (IsCheckpoint). ProgressM - наибольший подтверждённый прогресс
// по трассе в метрах.
type RouteControlResult struct {
	TripID           string      `json:"trip_id"`
	PatternID        string      `json:"pattern_id"`
	PlanVersion      string      `json:"plan_version"`
	AsOf             time.Time   `json:"as_of"`
	Finished         bool        `json:"finished"`
	Trace            Tri         `json:"trace"`
	TraceReasons     []string    `json:"trace_reasons,omitempty"`
	Deviations       []Event     `json:"deviations"`
	Gaps             []Event     `json:"gaps"`
	QualityEvents    []Event     `json:"quality_events"`
	Dwells           []Event     `json:"dwells"`
	Stops            []StopVisit `json:"stops"`
	ProgressM        float64     `json:"progress_m"`
	Coverage         Coverage    `json:"coverage"`
	AlgorithmVersion string      `json:"algorithm_version"`
}

// Criterion - состояние одного критерия зачёта.
type Criterion struct {
	Enabled bool     `json:"enabled"`
	State   Tri      `json:"state"`
	Reasons []string `json:"reasons,omitempty"`
}

// StopCounts - счётчики критерия B: всего вхождений, посещено, посещено в
// окне допуска и требуемое число посещений ceil(N×pct/100).
type StopCounts struct {
	Total    int `json:"total"`
	Visited  int `json:"visited"`
	OnTime   int `json:"on_time"`
	Required int `json:"required"`
}

// Verdict - неизменяемая ревизия решения по рейсу.
//
// Result во время движения может быть UNKNOWN (PROVISIONAL); после
// завершения рейса принимает только PASS или FAIL, при недоказанном итоге -
// FAIL с причиной INSUFFICIENT_EVIDENCE. Supersedes указывает предыдущую
// ревизию, ChangeReason - причину пересмотра. TenantID и VehicleID задают
// арендатора и ТС рейса (доступ к вердикту проверяется по арендатору).
// Gaps, Dwells и QualityEvents - доказательная часть карточки рейса:
// разрывы наблюдений, длительные стоянки и события качества GPS; сами по
// себе они не являются причинами незачёта. Manual - действующее ручное
// решение диспетчера (nil - нет): тогда Result равен решению диспетчера, а
// AutoResult хранит автоматический итог; без ручного решения AutoResult
// пуст.
type Verdict struct {
	TripID           string          `json:"trip_id"`
	TenantID         string          `json:"tenant_id"`
	VehicleID        string          `json:"vehicle_id,omitempty"`
	PatternID        string          `json:"pattern_id"`
	PlanVersion      string          `json:"plan_version"`
	PolicyID         string          `json:"policy_id"`
	PolicyVersion    int             `json:"policy_version"`
	AlgorithmVersion string          `json:"algorithm_version"`
	Revision         int             `json:"revision"`
	Supersedes       *int            `json:"supersedes,omitempty"`
	ChangeReason     string          `json:"change_reason,omitempty"`
	Lifecycle        Lifecycle       `json:"lifecycle"`
	Status           VerdictStatus   `json:"status"`
	Result           Tri             `json:"result"`
	ReasonCodes      []string        `json:"reason_codes"`
	A                Criterion       `json:"criterion_a"`
	B                Criterion       `json:"criterion_b"`
	C                Criterion       `json:"criterion_c"`
	Combined         Tri             `json:"combined"`
	StopCounts       StopCounts      `json:"stop_counts"`
	Stops            []StopVisit     `json:"stops"`
	Violations       []Event         `json:"violations"`
	Gaps             []Event         `json:"gaps"`
	Dwells           []Event         `json:"dwells"`
	QualityEvents    []Event         `json:"quality_events"`
	Coverage         Coverage        `json:"coverage"`
	EvidenceComplete bool            `json:"evidence_complete"`
	InputRevision    int64           `json:"input_revision"`
	InputWatermark   time.Time       `json:"input_watermark"`
	EvaluatedAt      time.Time       `json:"evaluated_at"`
	Manual           *ManualDecision `json:"manual,omitempty"`
	AutoResult       Tri             `json:"auto_result,omitempty"`
}
