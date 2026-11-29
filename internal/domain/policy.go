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

// OdometerDetourMode определяет, как объезд по одометру влияет на критерий C.
type OdometerDetourMode string

// Режимы учёта объезда по одометру: FAIL (по умолчанию) - событие
// ODOMETER_DETOUR делает критерий C невыполненным; EVENT - событие
// сообщается кандидатом и не влияет на критерий; OFF - проверка выключена.
const (
	OdometerDetourFail  OdometerDetourMode = "FAIL"
	OdometerDetourEvent OdometerDetourMode = "EVENT"
	OdometerDetourOff   OdometerDetourMode = "OFF"
)

// TraceConfirmMode определяет, по какой длительности подтверждается сход.
type TraceConfirmMode string

// Режимы подтверждения схода. Каждый режим требует не меньше
// TraceMinPoints независимых наблюдений за порогом (по умолчанию двух).
const (
	// ConfirmObservedSpan - наблюдённая длительность между первой и последней
	// точкой схода не меньше TraceHoldS (пустой режим: время без наблюдений
	// не считается доказательством).
	ConfirmObservedSpan TraceConfirmMode = "OBSERVED_SPAN"
	// ConfirmEstimatedDuration - оценка длительности (середина интервала между
	// наблюдённой и максимальной длительностью) не меньше TraceHoldS; повышает
	// полноту при редкой телеметрии.
	ConfirmEstimatedDuration TraceConfirmMode = "ESTIMATED_DURATION"
	// ConfirmInterpolatedSpan - время за порогом по линейной интерполяции
	// расстояния до трассы между последней точкой до схода и первой точкой
	// схода и между последней точкой за порогом и следующей точкой (момент
	// пересечения порога) не меньше TraceHoldS; режим по умолчанию после
	// исследования точности (правило «i15p2|pre|kr20|mz2|br300»).
	ConfirmInterpolatedSpan TraceConfirmMode = "INTERPOLATED_SPAN"
)

// Значения по умолчанию правила схода из исследования точности (см. Policy).
const (
	DefaultTraceMinPoints      = 2
	StudyTraceMinPoints        = 2
	StudyTraceArtifactMaxMps   = 20.0
	StudyTraceArtifactNoiseK   = 2.0
	StudyTraceEpisodeMeanZ     = 2.0
	TraceNoiseDefaultM         = 5.0
	TraceNoiseMinM             = 2.0
	TraceNoiseMinOnRoutePoints = 10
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
// Альтернативные доказательства (инженерные стартовые настройки, нули
// заменяются значениями по умолчанию): AltMaxAccuracyM - наихудшая
// заявленная точность точки счисления пути или Wi-Fi, при которой точка ещё
// доказательство положения (150 м); OdometerDetourRatio и
// OdometerDetourMinExcessM - отношение пробега по одометру к длине трассы
// между посещёнными остановками (1,3) и абсолютное превышение (500 м),
// которые оба нужно превысить для события ODOMETER_DETOUR;
// OdometerDetourMode - влияние события на критерий C (пусто - FAIL).
// RouteCompletionRequired - завершённый рейс, не дошедший до конечной без
// разрыва наблюдений в конце, не выполняет критерий C (по умолчанию
// выключено). SpoofMinDevices, SpoofRadiusM, SpoofWindowS и
// SpoofMinOffRouteM - обнаружение групповой подмены ГЛОНАСС/GPS: не меньше
// SpoofMinDevices ТС (3) в пределах SpoofRadiusM метров друг от друга (100 м)
// за SpoofWindowS секунд (60 с), каждое дальше SpoofMinOffRouteM от своей
// трассы (1000 м).
//
// Настройки волны 5 (решения заказчика 28.11.2026; у политик, собранных
// не через DefaultPolicy, нулевые числовые значения заменяются значениями
// по умолчанию, указанными в скобках):
//   - CorrectionHorizonDays - горизонт исправлений в сутках после конца даты
//     суточного наряда, настройка региона от 1 до 31 (7), см.
//     NewRecomputeWindow;
//   - RouteMovementMinS и RouteMovementMinM - «движение вдоль трассы»
//     (решение заказчика 5): непрерывная серия пригодных точек в коридоре
//     (расстояние не больше TraceThresholdM) с наблюдённой длительностью не
//     меньше RouteMovementMinS (60 с) и приростом прогресса не меньше
//     RouteMovementMinM (300 м). Сход возможен только после первого такого
//     движения; точки вне трассы до него - PRE_DEPARTURE, а завершённый
//     рейс без такого движения получает C UNKNOWN с причиной
//     NO_ROUTE_MOVEMENT;
//   - TraceGapServiceKmh - скорость прироста прогресса через разрыв, выше
//     которой участок считается ненаблюдённым (SECTION_UNOBSERVED, C
//     UNKNOWN), а выше VehicleMaxKmh - пропущенным (SECTION_SKIPPED, C
//     FAIL) (40 км/ч, route-03);
//   - NoShowAfterS - через сколько секунд после планового начала рейс без
//     пригодных точек назначенного ТС считается не начатым (оповещение
//     TRIP_NOT_STARTED, корзина сводки no_show) (300 с, product-07);
//   - StopPassedUnobservedCounts - засчитывать ли проезд остановки между
//     точками (PASSED_UNOBSERVED) как посещение (выключено, stops-06);
//   - AltAutoPassKinds - виды альтернативных доказательств, по которым
//     рейс может получить автоматический «Зачёт» без спутниковых
//     доказательств: "beacon", "dead_reckoning", "wifi" (пусто - ни по
//     каким; решение заказчика 7, настройка по источнику, по умолчанию
//     выключена); без настройки такой рейс идёт на ручной зачёт;
//   - AssignSuggestMinScore и AssignSuggestMinMargin - предложение ТС для
//     рейса без наряда по совпадению трека: оценка не ниже 0,8 и отрыв от
//     следующего кандидата не меньше 0,2 (stops-03);
//   - AssignAutoAccept - принимать такое предложение без диспетчера
//     (выключено: решение заказчика 4 - без наряда только предложение).
//
// Правило схода из исследования точности (ai/research/accuracy-report.md;
// нулевые значения выключают условие, DefaultPolicy включает правило):
//   - TraceMinPoints - наименьшее число точек за порогом для подтверждения
//     схода (0 - 2). Лучшее в среднем правило исследования
//     «i15p1|pre|kr20|mz2|br300» подтверждает сход от одной точки, но на
//     стенде симулятора оно засчитывает одиночные выбросы при шаге 30 с
//     (точность 0,902) и 5-30 с (0,988), поэтому по умолчанию - 2 точки
//     (правило «i15p2|pre|kr20|mz2|br300», точность 1,000 во всех режимах);
//   - TraceArtifactMaxMps и TraceArtifactNoiseK - физическая
//     правдоподобность: эпизод, у которого вход, выход или шаг внутри
//     меняет расстояние до всей линии быстрее TraceArtifactMaxMps +
//     TraceArtifactNoiseK × √2 × σ / Δt м/с (σ - шум ГЛОНАСС/GPS рейса по
//     точкам на трассе), - выброс положения, а не сход (20 м/с и 2);
//   - TraceEpisodeMeanZ - проверка среднего: сход подтверждается, только
//     если среднее расстояние всех точек эпизода (с полосой гистерезиса)
//     минус TraceEpisodeMeanZ × σ / √n больше порога (2).
//
// Условие «br300» исследования (сход продолжается через разрыв до 300 с,
// если точка после разрыва тоже вне трассы) - правило схода с разрывом
// внутри route-12 с пределом TraceMaxGapS (300 с), действующее всегда; своей
// настройки у него нет.
//
// Единицы: расстояния в метрах, интервалы в секундах, скорости в км/ч
// (TraceArtifactMaxMps - в м/с), доли в процентах.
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

	AltMaxAccuracyM          float64            `json:"alt_max_accuracy_m"`
	OdometerDetourRatio      float64            `json:"odometer_detour_ratio"`
	OdometerDetourMinExcessM float64            `json:"odometer_detour_min_excess_m"`
	OdometerDetourMode       OdometerDetourMode `json:"odometer_detour_mode"`
	RouteCompletionRequired  bool               `json:"route_completion_required"`
	SpoofMinDevices          int                `json:"spoof_min_devices"`
	SpoofRadiusM             float64            `json:"spoof_radius_m"`
	SpoofWindowS             int                `json:"spoof_window_s"`
	SpoofMinOffRouteM        float64            `json:"spoof_min_off_route_m"`

	CorrectionHorizonDays      int      `json:"correction_horizon_days"`
	RouteMovementMinS          int      `json:"route_movement_min_s"`
	RouteMovementMinM          float64  `json:"route_movement_min_m"`
	TraceGapServiceKmh         float64  `json:"trace_gap_service_kmh"`
	NoShowAfterS               int      `json:"no_show_after_s"`
	StopPassedUnobservedCounts bool     `json:"stop_passed_unobserved_counts"`
	AltAutoPassKinds           []string `json:"alt_auto_pass_kinds,omitempty"`
	AssignSuggestMinScore      float64  `json:"assign_suggest_min_score"`
	AssignSuggestMinMargin     float64  `json:"assign_suggest_min_margin"`
	AssignAutoAccept           bool     `json:"assign_auto_accept"`

	TraceMinPoints      int     `json:"trace_min_points,omitempty"`
	TraceArtifactMaxMps float64 `json:"trace_artifact_max_mps,omitempty"`
	TraceArtifactNoiseK float64 `json:"trace_artifact_noise_k,omitempty"`
	TraceEpisodeMeanZ   float64 `json:"trace_episode_mean_z,omitempty"`
}

// WithStudyDeviationRule возвращает политику p с правилом схода из
// исследования точности «i15p2|pre|kr20|mz2|br300»: подтверждение по
// интерполированному времени за порогом (INTERPOLATED_SPAN) от двух точек,
// отбраковка эпизодов с невозможной для автобуса скоростью изменения
// расстояния до всей линии (20 м/с плюс 2 шума), проверка среднего
// расстояния эпизода (z = 2). Условия «pre» (сход только после движения
// вдоль трассы, RouteMovementMinS) и «br300» (сход с разрывом внутри до
// TraceMaxGapS, route-12) действуют всегда.
func (p Policy) WithStudyDeviationRule() Policy {
	p.TraceConfirmMode = ConfirmInterpolatedSpan
	p.TraceMinPoints = StudyTraceMinPoints
	p.TraceArtifactMaxMps = StudyTraceArtifactMaxMps
	p.TraceArtifactNoiseK = StudyTraceArtifactNoiseK
	p.TraceEpisodeMeanZ = StudyTraceEpisodeMeanZ
	return p
}

// WithoutStudyDeviationRule возвращает политику p с правилом схода волны 5:
// подтверждение по наблюдённой длительности от двух точек, без отбраковки по
// скорости и проверки среднего.
func (p Policy) WithoutStudyDeviationRule() Policy {
	p.TraceConfirmMode = ConfirmObservedSpan
	p.TraceMinPoints = 0
	p.TraceArtifactMaxMps = 0
	p.TraceArtifactNoiseK = 0
	p.TraceEpisodeMeanZ = 0
	return p
}

// Значения по умолчанию настроек волны 5 (см. Policy).
const (
	DefaultRouteMovementMinS      = 60
	DefaultRouteMovementMinM      = 300.0
	DefaultTraceGapServiceKmh     = 40.0
	DefaultNoShowAfterS           = 300
	DefaultAssignSuggestMinScore  = 0.8
	DefaultAssignSuggestMinMargin = 0.2
)

// DefaultPolicy возвращает политику с подтверждёнными заказчиком параметрами и
// стартовыми инженерными настройками, включая правило схода из исследования
// точности (WithStudyDeviationRule). traceThresholdM - порог схода в метрах.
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
		TraceConfirmMode:     ConfirmInterpolatedSpan,

		AltMaxAccuracyM:          150,
		OdometerDetourRatio:      1.3,
		OdometerDetourMinExcessM: 500,
		OdometerDetourMode:       OdometerDetourFail,
		RouteCompletionRequired:  false,
		SpoofMinDevices:          3,
		SpoofRadiusM:             100,
		SpoofWindowS:             60,
		SpoofMinOffRouteM:        1000,

		CorrectionHorizonDays:      DefaultCorrectionHorizonDays,
		RouteMovementMinS:          DefaultRouteMovementMinS,
		RouteMovementMinM:          DefaultRouteMovementMinM,
		TraceGapServiceKmh:         DefaultTraceGapServiceKmh,
		NoShowAfterS:               DefaultNoShowAfterS,
		StopPassedUnobservedCounts: false,
		AssignSuggestMinScore:      DefaultAssignSuggestMinScore,
		AssignSuggestMinMargin:     DefaultAssignSuggestMinMargin,
		AssignAutoAccept:           false,

		TraceMinPoints:      StudyTraceMinPoints,
		TraceArtifactMaxMps: StudyTraceArtifactMaxMps,
		TraceArtifactNoiseK: StudyTraceArtifactNoiseK,
		TraceEpisodeMeanZ:   StudyTraceEpisodeMeanZ,
	}
}
