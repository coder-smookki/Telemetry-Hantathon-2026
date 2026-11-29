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

// Типы событий контроля волны 5. EventSectionSkipped - нарушение: участок
// трассы пропущен во время разрыва наблюдений, потому что скорость,
// нужная для прироста прогресса через разрыв, выше VehicleMaxKmh
// (route-03); участок задают RouteFromM и RouteToM, подтверждённое событие
// делает критерий C невыполненным и считается сходом в сводке.
// EventPreDeparture - точки вне трассы до первого движения вдоль неё
// (подача из парка, решение заказчика 5): событие для карточки, на
// критерий C не влияет. Остальные - события качества, объясняющие, какие
// наблюдения не использованы как доказательство (FROZEN_POSITION,
// BUFFER_REPLAY, TELEPORT_RUN, AXIS_SWAPPED, WARMUP) или использованы с
// оговоркой (CLOCK_SKEW, SPEED_UNITS_SUSPECT); причинами незачёта они не
// являются.
const (
	EventSectionSkipped    EventType = "SECTION_SKIPPED"
	EventPreDeparture      EventType = "PRE_DEPARTURE"
	EventFrozenPosition    EventType = "FROZEN_POSITION"
	EventBufferReplay      EventType = "BUFFER_REPLAY"
	EventTeleportRun       EventType = "TELEPORT_RUN"
	EventAxisSwapped       EventType = "AXIS_SWAPPED"
	EventWarmup            EventType = "WARMUP"
	EventClockSkew         EventType = "CLOCK_SKEW"
	EventSpeedUnitsSuspect EventType = "SPEED_UNITS_SUSPECT"
)

// EventSubtype уточняет тип события контроля (Event.Subtype); пусто -
// уточнения нет.
type EventSubtype string

// Уточнения событий. SubtypeOutOfSequence и SubtypeWrongDirection - сход
// OFF_ROUTE, при котором точка близка к линии, но вне допустимого окна
// прогресса или против направления (route-14, TC-15).
// SubtypeStationaryGap - разрыв OBSERVATION_GAP, концы которого ближе 50 м
// друг к другу на трассе (вероятная стоянка без передачи, telemetry-22).
// SubtypeSectionUnobserved - разрыв, через который прогресс вырос быстрее
// TraceGapServiceKmh, но не быстрее VehicleMaxKmh: участок не наблюдался,
// критерий C неизвестен до досылки (route-03).
const (
	SubtypeOutOfSequence     EventSubtype = "OUT_OF_SEQUENCE"
	SubtypeWrongDirection    EventSubtype = "WRONG_DIRECTION"
	SubtypeStationaryGap     EventSubtype = "STATIONARY_GAP"
	SubtypeSectionUnobserved EventSubtype = "SECTION_UNOBSERVED"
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

// Коды причин волны 5.
//
// Контроль трассы: NO_ROUTE_MOVEMENT - движения вдоль трассы не
// наблюдалось (трек весь рейс рядом с линией, решение заказчика 5),
// критерий C UNKNOWN и пункт разбора диспетчеру; SECTION_SKIPPED - участок
// пропущен во время разрыва (событие EventSectionSkipped, критерий C FAIL);
// UNCONFIRMED_DEVIATION - односторонний кандидат схода у разрыва дальше
// порога на 50 м и больше, критерий C UNKNOWN (route-12); ALT_EVIDENCE_ONLY
// - доказательства трассы только альтернативные (счисление пути, Wi-Fi) без
// спутниковых точек, а их вид не разрешён Policy.AltAutoPassKinds:
// критерий C UNKNOWN, рейс идёт на ручное решение (решение заказчика 7).
//
// Назначение ТС (решение заказчика 4): ASSIGNMENT_PENDING - у рейса нет
// единственного ТС по наряду, есть предложение по совпадению трека
// (пункт разбора, рейс не назначается автоматически); ASSIGNMENT_UNRESOLVED
// - рейс завершён без назначенного ТС (вместо INSUFFICIENT_EVIDENCE);
// SUBSTITUTION_SUSPECTED - рейс, похоже, выполнило другое ТС;
// DEVICE_ID_COLLISION - под одним кодом устройства два согласованных трека,
// критерий C UNKNOWN; ASSIGNMENT_AFTER_TRIP - подмена ТС записана после
// окончания рейса: пересчёт только по действию человека.
//
// План: PLAN_MISSING - на дату обслуживания нет опубликованного плана,
// точки ждут разбора, окончательный вердикт не создаётся. Ручные решения:
// TRIP_CANCELLED - рейс снят диспетчером (DecisionCancel): не зачтён и
// показывается в сводке отдельно; автоматического правила снятия нет.
//
// Поздние данные (решение заказчика 2): LATE_DATA_PENDING - данные пришли
// после окна автоматического пересчёта (дата суточного наряда закончилась),
// сохранены и ждут пересчёта, который запускает диспетчер или инженер;
// LATE_DATA_AFTER_HORIZON - данные пришли после горизонта исправлений,
// пересчёт запускает только инженер с причиной. Эти два кода и
// ASSIGNMENT_AFTER_TRIP - причины состояния PendingData и оповещений, а не
// причины итога: в ReasonCodes вердикта они не попадают.
const (
	ReasonNoRouteMovement       = "NO_ROUTE_MOVEMENT"
	ReasonSectionSkipped        = "SECTION_SKIPPED"
	ReasonUnconfirmedDeviation  = "UNCONFIRMED_DEVIATION"
	ReasonAltEvidenceOnly       = "ALT_EVIDENCE_ONLY"
	ReasonAssignmentPending     = "ASSIGNMENT_PENDING"
	ReasonAssignmentUnresolved  = "ASSIGNMENT_UNRESOLVED"
	ReasonSubstitutionSuspected = "SUBSTITUTION_SUSPECTED"
	ReasonDeviceIDCollision     = "DEVICE_ID_COLLISION"
	ReasonAssignmentAfterTrip   = "ASSIGNMENT_AFTER_TRIP"
	ReasonPlanMissing           = "PLAN_MISSING"
	ReasonTripCancelled         = "TRIP_CANCELLED"
	ReasonLateDataPending       = "LATE_DATA_PENDING"
	ReasonLateDataAfterHorizon  = "LATE_DATA_AFTER_HORIZON"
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
// содержит EventID наблюдений, подтверждающих событие. Subtype - уточнение
// типа (пусто - нет).
type Event struct {
	ID                string       `json:"id"`
	Type              EventType    `json:"type"`
	TripID            string       `json:"trip_id"`
	Start             TimeBound    `json:"start"`
	End               TimeBound    `json:"end"`
	ObservedDurationS float64      `json:"observed_duration_s"`
	MaxDurationS      float64      `json:"max_duration_s"`
	MaxDistanceM      float64      `json:"max_distance_m,omitempty"`
	RouteFromM        *float64     `json:"route_from_m,omitempty"`
	RouteToM          *float64     `json:"route_to_m,omitempty"`
	StopSeq           *int         `json:"stop_seq,omitempty"`
	Confirmed         bool         `json:"confirmed"`
	Evidence          []string     `json:"evidence,omitempty"`
	Note              string       `json:"note,omitempty"`
	Subtype           EventSubtype `json:"subtype,omitempty"`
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

// VisitPassedUnobserved - ТС проехало положение остановки вдоль трассы
// между двумя точками без точки в радиусе (stops-06): соседние пригодные
// точки на трассе охватывают DistAlongM с шагом не больше ObservationGapS
// и без точек вне трассы между ними. Для критериев статус открыт, как
// UNKNOWN, если политика не засчитывает такой проезд
// (StopPassedUnobservedCounts); интервал проезда - StopVisit.PassBounds.
// Значение волны 5: в перечислении статусов OpenAPI его добавляет область
// API вместе с подписью в веб-клиенте.
const VisitPassedUnobserved VisitStatus = "PASSED_UNOBSERVED"

// StopMissProof - чем доказан пропуск остановки (статус MISSED).
type StopMissProof string

// Доказательства пропуска. MissProofWindowCovered - всё окно допуска
// (усечённое окном рейса) покрыто наблюдениями без разрывов дольше
// ObservationGapS и ни одна точка не могла быть в радиусе (текущее правило
// routecontrol для остановок с плановым временем). MissProofTraceKnown -
// у остановки нет планового времени, а критерий C рейса не UNKNOWN
// (правило до волны 5 без проверки окна; встречается только в прежних
// ревизиях: trace-4 доказывает такие остановки на [начало окна, конец
// рейса], как остальные). MissProofBypassed - пространственное
// доказательство: трек обошёл положение остановки вне трассы (точки на
// трассе по обе стороны DistAlongM и сход между ними).
// MissProofNotReached - ТС не могло оказаться в радиусе остановки:
// прогресс не дошёл до неё, или в разрыве наблюдений радиус недостижим при
// VehicleMaxKmh.
const (
	MissProofWindowCovered StopMissProof = "WINDOW_COVERED"
	MissProofTraceKnown    StopMissProof = "TRACE_KNOWN"
	MissProofBypassed      StopMissProof = "BYPASSED"
	MissProofNotReached    StopMissProof = "NOT_REACHED"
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
// посещение (пусто - посещение не доказано). Время посещения одно: для
// начальной остановки это отправление, для остальных - прибытие (решение
// заказчика 6). MissProof - чем доказан пропуск, только при статусе MISSED
// (пусто у ревизий до волны 5). PassBounds - интервал между соседними
// точками, в котором ТС проехало положение остановки без точки в радиусе
// (статус PASSED_UNOBSERVED; нулевой - не задан).
type StopVisit struct {
	Seq          int           `json:"seq"`
	StopID       string        `json:"stop_id"`
	Name         string        `json:"name"`
	IsCheckpoint bool          `json:"is_checkpoint"`
	Status       VisitStatus   `json:"status"`
	PlannedTime  *time.Time    `json:"planned_time,omitempty"`
	ActualTime   *time.Time    `json:"actual_time,omitempty"`
	DeltaS       *int          `json:"delta_s,omitempty"`
	MinDistanceM *float64      `json:"min_distance_m,omitempty"`
	Evidence     []string      `json:"evidence,omitempty"`
	Method       VisitMethod   `json:"method,omitempty"`
	MissProof    StopMissProof `json:"miss_proof,omitempty"`
	PassBounds   TimeBound     `json:"pass_bounds,omitzero"`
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
//
// Поля волны 5 (пустые у ревизий, записанных раньше; все с omitempty или
// omitzero, поэтому старые ревизии кодируются в JSON и хешируются как
// прежде):
//   - ServiceDate - дата обслуживания (суточного наряда) рейса, YYYY-MM-DD
//     в поясе плана;
//   - PolicySHA256 - хеш содержания действующей политики
//     (Policy.ContentSHA256), вместе с PolicyID, PolicyVersion и
//     AlgorithmVersion называет правила, по которым посчитана ревизия;
//   - InputDigest - отпечаток множества наблюдений, прочитанных оценкой
//     (ObservationDigest), InputMaxOffset - наибольший IngestOffset среди
//     них: RevisionStore.Commit отклоняет ревизию с InputMaxOffset меньше,
//     чем у последней (ErrStaleInput); BeaconMaxOffset - наибольший
//     StopBeaconVisit.IngestOffset посещений маяков, учтённых ревизией:
//     автоматический пересчёт после окна автоматического пересчёта читает
//     только посещения с номером не больше него, поэтому ручное решение,
//     его отмена и переоценка, которые копируют поле, не делают ожидающие
//     посещения учтёнными (решение заказчика 2);
//   - PrevSHA256 и ContentSHA256 - хеш-цепочка ревизий: хранилище при
//     Commit ставит PrevSHA256 = ContentSHA256 предыдущей ревизии (пусто
//     для первой), затем ContentSHA256 = RevisionDigest(v); CommittedAt -
//     момент записи в хранилище, Actor - кто вызвал ревизию (имя ключа для
//     ручного решения и пересчёта по запросу, "engine" для автоматики);
//   - FinishTrigger и FinishedAt - чем и когда рейс завершён (пусто, пока
//     рейс не завершён);
//   - AssignmentID - запись назначения ТС (VehicleAssignment), по которой
//     выбраны наблюдения рейса (пусто - ТС из плана или шаблона устройств);
//   - Pending - данные, сохранённые после окна автоматического пересчёта и
//     не учтённые этой ревизией, на момент записи (обычно нулевое; живое
//     состояние - в сводке рейса);
//   - NeedsDecision - состояние «нужно повторное решение» при действующем
//     ручном решении (решение заказчика 3).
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

	ServiceDate     string        `json:"service_date,omitempty"`
	PolicySHA256    string        `json:"policy_sha256,omitempty"`
	InputDigest     string        `json:"input_digest,omitempty"`
	InputMaxOffset  int64         `json:"input_max_offset,omitempty"`
	BeaconMaxOffset int64         `json:"beacon_max_offset,omitempty"`
	PrevSHA256      string        `json:"prev_sha256,omitempty"`
	ContentSHA256   string        `json:"content_sha256,omitempty"`
	CommittedAt     time.Time     `json:"committed_at,omitzero"`
	Actor           string        `json:"actor,omitempty"`
	FinishTrigger   FinishTrigger `json:"finish_trigger,omitempty"`
	FinishedAt      time.Time     `json:"finished_at,omitzero"`
	AssignmentID    string        `json:"assignment_id,omitempty"`
	Pending         PendingData   `json:"pending,omitzero"`
	NeedsDecision   NeedsDecision `json:"needs_decision,omitzero"`
}

// FinishTrigger - чем завершён рейс (stream-07).
type FinishTrigger string

// Поводы завершения рейса. FinishArrival - доказанное прибытие на конечную
// и 120 с без продолжения движения по трассе (или назначение ТС следующему
// рейсу); FinishPlannedEnd - запасной вариант: плановое окончание плюс
// FinalizeGraceS без доказанного прибытия (текущее правило Advance);
// FinishSourceEvent - событие окончания рейса от источника; FinishManual -
// действие человека (снятие рейса, завершение вручную).
const (
	FinishArrival     FinishTrigger = "ARRIVAL"
	FinishPlannedEnd  FinishTrigger = "PLANNED_END_FALLBACK"
	FinishSourceEvent FinishTrigger = "SOURCE_EVENT"
	FinishManual      FinishTrigger = "MANUAL"
)

// ActorEngine - значение Verdict.Actor для ревизии, созданной автоматикой
// ядра (новые и поздние данные в окне автоматического пересчёта,
// завершение рейса).
const ActorEngine = "engine"
