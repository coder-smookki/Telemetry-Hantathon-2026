// Package sim реализует воспроизводимый симулятор телематики автобусов -
// испытательный стенд для контроля выполнения рейсов. Симулятор строит
// истинную траекторию с шагом 1 с по геометрии варианта маршрута
// (domain.RoutePattern) с ограничениями ускорения и торможения, стоянками на
// остановках и замедлениями, внедряет события (сходы, срезки, выбросы и дрейф
// GPS, невалидные скорость и координаты, длительные стоянки и поломки),
// формирует наблюдаемый поток точек с нерегулярным интервалом и шумом GPS и
// моделирует связь: разрывы с офлайн-буфером, досылку истории и дубли.
// Истина (траектория и события) всегда записывается в отдельные файлы и не
// смешивается с наблюдаемыми данными. Контроль рейсов от симулятора не зависит.
package sim

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

// Generator - имя и версия генератора, записываемые в манифест прогона.
const Generator = "transitlab-sim/1"

// ErrInvalidScenario возвращается, если параметры сценария недопустимы.
var ErrInvalidScenario = errors.New("sim: invalid scenario")

// Режимы эмиссии точек.
const (
	EmissionUniform = "uniform"
	EmissionFixed   = "fixed"
)

// Типы внедряемых событий сценария.
const (
	InjectLateral       = "lateral_deviation"
	InjectShortcut      = "shortcut"
	InjectSpike         = "gps_spike"
	InjectDrift         = "gps_drift"
	InjectInvalidSpeed  = "invalid_speed"
	InjectInvalidCoords = "invalid_coords"
	InjectLongDwell     = "long_dwell"
	InjectBreakdown     = "breakdown"
	InjectStartDelay    = "start_delay"
	InjectOutage        = "link_outage"
)

// Режимы невалидных координат: нулевая точка (0, 0) или значения вне
// допустимого диапазона (широта 91, долгота 181).
const (
	CoordsZero       = "zero"
	CoordsOutOfRange = "out_of_range"
)

// maxBufferAgeS - верхняя граница срока хранения офлайн-буфера, 24 ч в секундах.
const maxBufferAgeS = 24 * 3600

// Scenario - конфигурация прогона симулятора. Одинаковые сценарий, план и
// Seed дают побайтно одинаковые выходные файлы.
//
// RunID входит в идентификаторы событий "sim:<run>/<vehicle>/<seq>".
// TruthThresholdM - порог расстояния до трассы в метрах, по которому
// определяются границы истинного схода (строго больше порога).
// TruthStopRadiusM - радиус остановки в метрах (граница включительно), по
// которому определяется истинное посещение остановки по правилу заказчика.
// Trips - подмножество идентификаторов рейсов плана; пусто - все рейсы.
// Builtin используется, только если план не передан явно.
type Scenario struct {
	RunID            string      `json:"run_id"`
	Seed             uint64      `json:"seed"`
	TruthThresholdM  float64     `json:"truth_threshold_m"`
	TruthStopRadiusM float64     `json:"truth_stop_radius_m"`
	Trips            []string    `json:"trips,omitempty"`
	Builtin          BuiltinPlan `json:"builtin_plan"`
	Physics          Physics     `json:"physics"`
	StartDelay       DelayRange  `json:"start_delay"`
	Emission         Emission    `json:"emission"`
	Transport        Transport   `json:"transport"`
	Buffer           Buffer      `json:"buffer"`
	Injections       []Injection `json:"injections,omitempty"`
}

// BuiltinPlan задаёт встроенный синтетический план: число ТС, число
// кругорейсов (прямой и обратный рейс) на ТС, время первого отправления
// (UTC), сдвиг отправления между ТС и плановый отстой между рейсами в
// секундах.
type BuiltinPlan struct {
	Vehicles   int       `json:"vehicles"`
	RoundTrips int       `json:"round_trips"`
	Start      time.Time `json:"start"`
	HeadwayS   int       `json:"headway_s"`
	LayoverS   int       `json:"layover_s"`
}

// Physics задаёт кинематику ТС: предельные ускорение и торможение (м/с²),
// диапазон крейсерской скорости и городское ограничение (км/ч), диапазон
// стоянки на промежуточной остановке (с), случайные замедления (число на
// рейс, скорость в км/ч и длина участка в метрах), минимальный отстой между
// рейсами и время до первого и после последнего рейса ТС (с).
type Physics struct {
	MaxAccelMps2     float64 `json:"max_accel_mps2"`
	MaxDecelMps2     float64 `json:"max_decel_mps2"`
	CruiseMinKmh     float64 `json:"cruise_min_kmh"`
	CruiseMaxKmh     float64 `json:"cruise_max_kmh"`
	LimitKmh         float64 `json:"limit_kmh"`
	DwellMinS        int     `json:"dwell_min_s"`
	DwellMaxS        int     `json:"dwell_max_s"`
	SlowdownsPerTrip int     `json:"slowdowns_per_trip"`
	SlowdownKmh      float64 `json:"slowdown_kmh"`
	SlowdownLenM     float64 `json:"slowdown_len_m"`
	MinLayoverS      int     `json:"min_layover_s"`
	PreRollS         int     `json:"pre_roll_s"`
	PostRollS        int     `json:"post_roll_s"`
}

// DelayRange - диапазон случайной задержки отправления в секундах
// относительно планового начала рейса; отрицательное значение - ранний выезд.
type DelayRange struct {
	MinS int `json:"min_s"`
	MaxS int `json:"max_s"`
}

// Emission задаёт момент передачи точек: режим uniform - независимые
// интервалы из дискретного равномерного распределения [MinS, MaxS] с
// отдельным зерном для каждого ТС; режим fixed - постоянный интервал FixedS
// (1, 5, 10, 15 или 30 с). NoiseSigmaM - СКО шума GPS по каждой оси в
// метрах, SpeedNoiseKmh - СКО шума скорости в км/ч.
type Emission struct {
	Mode          string  `json:"mode"`
	MinS          int     `json:"min_s"`
	MaxS          int     `json:"max_s"`
	FixedS        int     `json:"fixed_s"`
	NoiseSigmaM   float64 `json:"noise_sigma_m"`
	SpeedNoiseKmh float64 `json:"speed_noise_kmh"`
}

// Transport задаёт модель доставки: задержку доставки в миллисекундах,
// вероятность повторной доставки точки с тем же event_id и максимальную
// задержку повтора (с), размер пачки и паузу между пачками досылки истории
// (с), вероятность повторной отправки пачки истории, а также случайные
// разрывы связи: число на ТС и диапазон длительности (с).
type Transport struct {
	LatencyMinMs       int     `json:"latency_min_ms"`
	LatencyMaxMs       int     `json:"latency_max_ms"`
	DuplicateProb      float64 `json:"duplicate_prob"`
	DuplicateDelayMaxS int     `json:"duplicate_delay_max_s"`
	HistoryBatchSize   int     `json:"history_batch_size"`
	HistoryBatchGapS   int     `json:"history_batch_gap_s"`
	ResendBatchProb    float64 `json:"resend_batch_prob"`
	RandomOutages      int     `json:"random_outages_per_vehicle"`
	RandomOutageMinS   int     `json:"random_outage_min_s"`
	RandomOutageMaxS   int     `json:"random_outage_max_s"`
}

// Buffer задаёт офлайн-буфер терминала: срок хранения записи MaxAgeS
// (0-86400 с), предельное число записей и байт (0 - без ограничения). При
// переполнении удаляются самые старые записи, каждая потеря учитывается.
type Buffer struct {
	MaxAgeS    int `json:"max_age_s"`
	MaxRecords int `json:"max_records"`
	MaxBytes   int `json:"max_bytes"`
}

// Injection - внедряемое событие. TripID ограничивает событие одним рейсом;
// пусто - событие применяется к каждому рейсу. AtS - момент начала в
// секундах от фактического отправления рейса.
//
// Поля по типам: lateral_deviation - DistanceM (боковое смещение, м),
// DurationS (время вне трассы с возвратом, с), Side (+1 влево, -1 вправо, 0 -
// случайно); shortcut - LengthM (длина срезаемого участка трассы, м);
// gps_spike - DistanceM (величина выброса, м), Points (число подряд
// искажённых точек, по умолчанию 1); gps_drift - DistanceM (смещение в конце
// дрейфа, м), DurationS; invalid_speed - SpeedKmh (по умолчанию 500),
// DurationS или Points; invalid_coords - CoordMode, DurationS или Points;
// long_dwell - DurationS (длительность стоянки, с); breakdown - DurationS
// (время до отключения терминала после поломки, по умолчанию 1800 с);
// start_delay - DelayS (задержка отправления, с, может быть отрицательной);
// link_outage - DurationS (длительность разрыва связи, с).
type Injection struct {
	Type      string  `json:"type"`
	TripID    string  `json:"trip_id,omitempty"`
	AtS       int     `json:"at_s"`
	DurationS int     `json:"duration_s,omitempty"`
	DistanceM float64 `json:"distance_m,omitempty"`
	LengthM   float64 `json:"length_m,omitempty"`
	Points    int     `json:"points,omitempty"`
	Side      int     `json:"side,omitempty"`
	SpeedKmh  float64 `json:"speed_kmh,omitempty"`
	CoordMode string  `json:"coord_mode,omitempty"`
	DelayS    int     `json:"delay_s,omitempty"`
}

// DefaultScenario возвращает сценарий со стартовыми настройками: эмиссия
// 5-30 с, шум GPS 4 м, буфер 2 ч, порог схода 100 м и радиус остановки
// 200 м, кинематика городского автобуса и встроенный план из двух ТС по
// два кругорейса.
func DefaultScenario() Scenario {
	return Scenario{
		RunID:            "run1",
		Seed:             1,
		TruthThresholdM:  100,
		TruthStopRadiusM: 200,
		Builtin: BuiltinPlan{
			Vehicles:   2,
			RoundTrips: 2,
			Start:      time.Date(2026, 11, 28, 4, 0, 0, 0, time.UTC),
			HeadwayS:   900,
			LayoverS:   600,
		},
		Physics: Physics{
			MaxAccelMps2:     1.2,
			MaxDecelMps2:     1.8,
			CruiseMinKmh:     30,
			CruiseMaxKmh:     55,
			LimitKmh:         60,
			DwellMinS:        15,
			DwellMaxS:        40,
			SlowdownsPerTrip: 2,
			SlowdownKmh:      15,
			SlowdownLenM:     250,
			MinLayoverS:      60,
			PreRollS:         120,
			PostRollS:        120,
		},
		StartDelay: DelayRange{MinS: -30, MaxS: 120},
		Emission:   Emission{Mode: EmissionUniform, MinS: 5, MaxS: 30, NoiseSigmaM: 4, SpeedNoiseKmh: 1},
		Transport: Transport{
			LatencyMinMs:       200,
			LatencyMaxMs:       1500,
			DuplicateProb:      0.01,
			DuplicateDelayMaxS: 120,
			HistoryBatchSize:   50,
			HistoryBatchGapS:   2,
			ResendBatchProb:    0.05,
			RandomOutageMinS:   120,
			RandomOutageMaxS:   1800,
		},
		Buffer: Buffer{MaxAgeS: 7200, MaxRecords: 20000, MaxBytes: 4 << 20},
	}
}

// LoadScenario читает сценарий JSON поверх DefaultScenario: отсутствующие
// поля сохраняют значения по умолчанию, неизвестные поля - ошибка. Результат
// проверяется Validate.
func LoadScenario(r io.Reader) (Scenario, error) {
	sc := DefaultScenario()
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&sc); err != nil {
		return Scenario{}, fmt.Errorf("sim: decode scenario: %w", err)
	}
	if err := sc.Validate(); err != nil {
		return Scenario{}, err
	}
	return sc, nil
}

// Validate проверяет допустимость параметров сценария и возвращает ошибку,
// обёрнутую в ErrInvalidScenario, с описанием первого нарушения.
func (s Scenario) Validate() error {
	bad := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", ErrInvalidScenario, fmt.Sprintf(format, args...))
	}
	p := s.Physics
	switch {
	case s.RunID == "":
		return bad("run_id is empty")
	case s.TruthThresholdM <= 0:
		return bad("truth_threshold_m must be positive")
	case s.TruthStopRadiusM <= 0:
		return bad("truth_stop_radius_m must be positive")
	case p.MaxAccelMps2 <= 0 || p.MaxDecelMps2 <= 0:
		return bad("acceleration limits must be positive")
	case p.CruiseMinKmh <= 0 || p.CruiseMinKmh > p.CruiseMaxKmh || p.CruiseMaxKmh > p.LimitKmh:
		return bad("cruise range must satisfy 0 < min <= max <= limit")
	case p.DwellMinS < 0 || p.DwellMinS > p.DwellMaxS:
		return bad("dwell range must satisfy 0 <= min <= max")
	case p.SlowdownsPerTrip < 0 || (p.SlowdownsPerTrip > 0 && (p.SlowdownKmh <= 0 || p.SlowdownLenM <= 0)):
		return bad("slowdowns need positive speed and length")
	case p.MinLayoverS < 0 || p.PreRollS < 0 || p.PostRollS < 0:
		return bad("layover and roll times must be non-negative")
	case s.StartDelay.MinS > s.StartDelay.MaxS:
		return bad("start_delay min exceeds max")
	}
	e := s.Emission
	switch e.Mode {
	case EmissionUniform:
		if e.MinS < 1 || e.MinS > e.MaxS {
			return bad("uniform emission needs 1 <= min_s <= max_s")
		}
	case EmissionFixed:
		switch e.FixedS {
		case 1, 5, 10, 15, 30:
		default:
			return bad("fixed emission interval must be 1, 5, 10, 15 or 30 s, got %d", e.FixedS)
		}
	default:
		return bad("unknown emission mode %q", e.Mode)
	}
	if e.NoiseSigmaM < 0 || e.SpeedNoiseKmh < 0 {
		return bad("noise must be non-negative")
	}
	t := s.Transport
	switch {
	case t.LatencyMinMs < 0 || t.LatencyMinMs > t.LatencyMaxMs:
		return bad("latency range must satisfy 0 <= min <= max")
	case t.DuplicateProb < 0 || t.DuplicateProb > 1 || t.ResendBatchProb < 0 || t.ResendBatchProb > 1:
		return bad("probabilities must lie in [0, 1]")
	case t.DuplicateDelayMaxS < 1:
		return bad("duplicate_delay_max_s must be at least 1")
	case t.HistoryBatchSize < 1 || t.HistoryBatchGapS < 0:
		return bad("history batch size must be positive and gap non-negative")
	case t.RandomOutages < 0 || (t.RandomOutages > 0 && (t.RandomOutageMinS < 1 || t.RandomOutageMinS > t.RandomOutageMaxS)):
		return bad("random outages need 1 <= min <= max duration")
	}
	b := s.Buffer
	if b.MaxAgeS < 0 || b.MaxAgeS > maxBufferAgeS || b.MaxRecords < 0 || b.MaxBytes < 0 {
		return bad("buffer needs 0 <= max_age_s <= 86400 and non-negative limits")
	}
	for i, in := range s.Injections {
		if err := in.validate(); err != nil {
			return bad("injection %d (%s): %v", i, in.Type, err)
		}
	}
	return nil
}

// validate проверяет параметры внедряемого события по его типу и возвращает
// описание первого нарушения.
func (in Injection) validate() error {
	if in.AtS < 0 || in.DurationS < 0 || in.DistanceM < 0 || in.LengthM < 0 || in.Points < 0 {
		return errors.New("negative parameter")
	}
	switch in.Type {
	case InjectLateral:
		if in.DistanceM <= 0 || in.DurationS <= 0 {
			return errors.New("needs distance_m and duration_s")
		}
	case InjectShortcut:
		if in.LengthM <= 0 {
			return errors.New("needs length_m")
		}
	case InjectSpike:
		if in.DistanceM <= 0 {
			return errors.New("needs distance_m")
		}
	case InjectDrift:
		if in.DistanceM <= 0 || in.DurationS <= 0 {
			return errors.New("needs distance_m and duration_s")
		}
	case InjectInvalidSpeed, InjectInvalidCoords:
		if in.DurationS == 0 && in.Points == 0 {
			return errors.New("needs duration_s or points")
		}
		if in.Type == InjectInvalidCoords && in.CoordMode != "" && in.CoordMode != CoordsZero && in.CoordMode != CoordsOutOfRange {
			return fmt.Errorf("unknown coord_mode %q", in.CoordMode)
		}
	case InjectLongDwell, InjectOutage:
		if in.DurationS <= 0 {
			return errors.New("needs duration_s")
		}
	case InjectBreakdown, InjectStartDelay:
	default:
		return errors.New("unknown type")
	}
	return nil
}

// Hash возвращает SHA-256 (hex) канонического JSON сценария; используется в
// манифесте для проверки воспроизводимости.
func (s Scenario) Hash() string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	_ = enc.Encode(s)
	sum := sha256.Sum256(buf.Bytes())
	return hex.EncodeToString(sum[:])
}
