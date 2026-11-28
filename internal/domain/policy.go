package domain

// CombineMode - способ объединения включённых критериев A (КП) и B (остановки).
type CombineMode string

// Режимы объединения критериев.
const (
	CombineOR  CombineMode = "OR"
	CombineAND CombineMode = "AND"
)

// StopTimeRule определяет, как время прибытия учитывается в критерии B.
type StopTimeRule string

// Правила учёта времени в критерии B.
const (
	// StopTimeAllVisitedInWindow - консервативное правило: посещено не меньше
	// ceil(N×pct/100) вхождений и каждое засчитанное посещение лежит в окне допуска.
	StopTimeAllVisitedInWindow StopTimeRule = "ALL_VISITED_IN_WINDOW"
	// StopTimeCountInWindow - в долю засчитываются только посещения в окне допуска.
	StopTimeCountInWindow StopTimeRule = "COUNT_IN_WINDOW"
)

// TraceConfirmMode определяет, по какой длительности подтверждается сход.
type TraceConfirmMode string

// Режимы подтверждения схода. Оба режима требуют не меньше двух независимых
// наблюдений за порогом.
const (
	// ConfirmObservedSpan - наблюдённая длительность между первой и последней
	// точкой схода не меньше TraceHoldS (режим по умолчанию: время без
	// наблюдений не считается доказательством).
	ConfirmObservedSpan TraceConfirmMode = "OBSERVED_SPAN"
	// ConfirmEstimatedDuration - оценка длительности (середина интервала между
	// наблюдённой и максимальной длительностью) не меньше TraceHoldS; повышает
	// полноту при редкой телеметрии.
	ConfirmEstimatedDuration TraceConfirmMode = "ESTIMATED_DURATION"
)

// Policy - версионированная политика зачёта рейса. Опубликованная версия
// неизменяема: любое изменение создаёт новую версию.
//
// Подтверждённые заказчиком значения: CheckpointEnabled, StopEnabled,
// StopMinPct = 50, Combine = OR, StopRadiusM = 200, EarlyToleranceS = 600,
// LateToleranceS = 900, опоздание сверх допуска - незачёт, посещение
// остановки определяется только радиусом. TraceThresholdM (100 м - пример
// заказчика, 150 м - профиль архива) и TraceHoldS задаются в настройках.
// Остальные поля - инженерные стартовые настройки: TraceMaxGapS и
// CoverageMinPct задают, когда отсутствие наблюдений делает критерий C
// неизвестным; LongDwellS - порог критической стоянки вне конечных
// остановок (событие, а не самостоятельная причина незачёта); StaleAfterS и
// LinkAlertS - таймеры свежести и потери связи по времени приёма.
// VehicleMaxKmh - наибольшая правдоподобная скорость автобуса: ограничивает
// рост прогресса вдоль трассы, отделяет выброс с быстрым возвратом от схода и
// задаёт порог признака SPEED_SUSPECT. TraceBacktrackM - допустимый откат
// прогресса назад (шум, манёвр), TraceSkipToleranceM - длина участка трассы,
// пропуск которого не считается сходом (детали геометрии, разворотные
// петли). TraceConfirmMode - режим подтверждения схода (пусто - по
// наблюдённой длительности). Нулевые значения этих настроек заменяются
// значениями по умолчанию.
//
// Единицы: расстояния в метрах, интервалы в секундах, скорости в км/ч,
// доли в процентах.
type Policy struct {
	PolicyID             string           `json:"policy_id"`
	Version              int              `json:"version"`
	CheckpointEnabled    bool             `json:"checkpoint_enabled"`
	StopEnabled          bool             `json:"stop_enabled"`
	StopMinPct           float64          `json:"stop_min_pct"`
	Combine              CombineMode      `json:"combine"`
	StopRadiusM          float64          `json:"stop_radius_m"`
	EarlyToleranceS      int              `json:"early_tolerance_s"`
	LateToleranceS       int              `json:"late_tolerance_s"`
	StopTimeRule         StopTimeRule     `json:"stop_time_rule"`
	TraceThresholdM      float64          `json:"trace_threshold_m"`
	TraceHoldS           int              `json:"trace_hold_s"`
	TraceExitHysteresisM float64          `json:"trace_exit_hysteresis_m"`
	ObservationGapS      int              `json:"observation_gap_s"`
	TraceMaxGapS         int              `json:"trace_max_gap_s"`
	CoverageMinPct       float64          `json:"coverage_min_pct"`
	LongDwellS           int              `json:"long_dwell_s"`
	StaleAfterS          int              `json:"stale_after_s"`
	LinkAlertS           int              `json:"link_alert_s"`
	SpeedHardMaxKmh      float64          `json:"speed_hard_max_kmh"`
	ImpliedSpeedMaxKmh   float64          `json:"implied_speed_max_kmh"`
	FutureToleranceS     int              `json:"future_tolerance_s"`
	FinalizeGraceS       int              `json:"finalize_grace_s"`
	VehicleMaxKmh        float64          `json:"vehicle_max_kmh"`
	TraceBacktrackM      float64          `json:"trace_backtrack_m"`
	TraceSkipToleranceM  float64          `json:"trace_skip_tolerance_m"`
	TraceConfirmMode     TraceConfirmMode `json:"trace_confirm_mode"`
}

// DefaultPolicy возвращает политику с подтверждёнными заказчиком параметрами и
// стартовыми инженерными настройками. traceThresholdM - порог схода в метрах.
func DefaultPolicy(policyID string, traceThresholdM float64) Policy {
	return Policy{
		PolicyID:             policyID,
		Version:              1,
		CheckpointEnabled:    true,
		StopEnabled:          true,
		StopMinPct:           50.0,
		Combine:              CombineOR,
		StopRadiusM:          200,
		EarlyToleranceS:      600,
		LateToleranceS:       900,
		StopTimeRule:         StopTimeAllVisitedInWindow,
		TraceThresholdM:      traceThresholdM,
		TraceHoldS:           15,
		TraceExitHysteresisM: 10,
		ObservationGapS:      60,
		TraceMaxGapS:         300,
		CoverageMinPct:       80,
		LongDwellS:           300,
		StaleAfterS:          45,
		LinkAlertS:           90,
		SpeedHardMaxKmh:      160,
		ImpliedSpeedMaxKmh:   150,
		FutureToleranceS:     60,
		FinalizeGraceS:       900,
		VehicleMaxKmh:        100,
		TraceBacktrackM:      150,
		TraceSkipToleranceM:  500,
		TraceConfirmMode:     ConfirmObservedSpan,
	}
}
