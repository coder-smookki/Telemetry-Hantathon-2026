package domain

import (
	"errors"
	"fmt"
	"time"
)

// DecisionKind - вид ручного решения диспетчера.
type DecisionKind string

// Виды ручного решения. DecisionCredit - «ручной зачёт» (итог PASS),
// DecisionFail - «ручной незачёт» (итог FAIL), DecisionCancel - снятие
// рейса (итог FAIL с причиной TRIP_CANCELLED, рейс показывается в сводке
// отдельно; вопрос заказчику о снятых рейсах открыт, поэтому
// автоматического правила снятия нет, только действие диспетчера с
// причиной и автором).
const (
	DecisionCredit DecisionKind = "TRIP_CREDIT"
	DecisionFail   DecisionKind = "TRIP_FAIL"
	DecisionCancel DecisionKind = "TRIP_CANCELLED"
)

// EffectiveKind возвращает вид решения: Kind, если он задан, иначе
// DecisionCredit для итога PASS и DecisionFail для остальных итогов
// (ревизии до волны 5 вида не хранят).
func (m ManualDecision) EffectiveKind() DecisionKind {
	switch {
	case m.Kind != "":
		return m.Kind
	case m.Result == TriPass:
		return DecisionCredit
	default:
		return DecisionFail
	}
}

// EventScope - множество событий контроля по идентификатору (Event.ID) с
// типом события. В JSON - объект {"<id события>": "<тип>"}; ключи
// кодируются по возрастанию, поэтому кодирование детерминировано. Тип
// выбран картой, а не списком, чтобы поля вердикта оставались без
// указателей и списков: проверка глубокого копирования вердикта
// (memstore) требует заполнить каждое такое поле в образце. Копия
// вердикта обязана копировать карту, а не разделять её.
type EventScope map[string]EventType

// NeedsDecision - состояние «нужно повторное решение» при действующем
// ручном решении (решение заказчика 3): ручной итог остаётся, а
// автоматический пересчёт в окне автоматического пересчёта нашёл
// нарушения вне охвата решения (Events) или другой автоматический итог,
// чем Manual.BaseAutoResult. Since - EvaluatedAt первой ревизии, в которой
// состояние возникло. Снимается только новым решением диспетчера или
// отменой решения. Нулевое значение - повторное решение не нужно.
type NeedsDecision struct {
	Since  time.Time  `json:"since"`
	Events EventScope `json:"events,omitempty"`
}

// PendingData - данные рейса, сохранённые после окна автоматического
// пересчёта и ещё не применённые (решение заказчика 2): Count наблюдений
// и посещений по маякам (или изменение назначения ТС), Since - время
// приёма первого из них, NewestEventTime - наибольшее время измерения
// среди них, Reason - LATE_DATA_PENDING (пересчёт запускает диспетчер или
// инженер), LATE_DATA_AFTER_HORIZON (только инженер с причиной; этот код
// сильнее и заменяет предыдущий) или ASSIGNMENT_AFTER_TRIP (подмена ТС
// записана после окончания рейса). Пересчёт по действию человека
// применяет данные и обнуляет состояние. Нулевое значение - ожидающих
// данных нет.
type PendingData struct {
	Count           int       `json:"count"`
	Since           time.Time `json:"since"`
	NewestEventTime time.Time `json:"newest_event_time"`
	Reason          string    `json:"reason"`
}

// Горизонт исправлений в сутках (Policy.CorrectionHorizonDays): решение
// заказчика 28.11.2026 - 7 суток, настройка региона от 1 до 31.
const (
	DefaultCorrectionHorizonDays = 7
	MinCorrectionHorizonDays     = 1
	MaxCorrectionHorizonDays     = 31
)

// RecomputeStage - кто может запустить пересчёт рейса в данный момент.
type RecomputeStage string

// Этапы пересчёта (решение заказчика 2). RecomputeAuto - до конца даты
// суточного наряда (и не раньше окончательного вердикта по плану) ядро
// пересчитывает рейс само при новых данных. RecomputeManual - после этого
// и до конца горизонта исправлений новые данные сохраняются как ожидающие
// (PendingData), а пересчёт одного рейса запускает диспетчер или инженер.
// RecomputeEngineer - после горизонта пересчёт запускает только инженер с
// обязательной причиной. Пересчёт интервала (многих рейсов) - всегда
// только инженер.
const (
	RecomputeAuto     RecomputeStage = "AUTO"
	RecomputeManual   RecomputeStage = "MANUAL"
	RecomputeEngineer RecomputeStage = "ENGINEER"
)

// RecomputeWindow - границы этапов пересчёта рейса в UTC: AutoUntil -
// конец автоматического пересчёта, HorizonUntil - конец горизонта
// исправлений. Нулевое значение - окна не рассчитаны.
type RecomputeWindow struct {
	AutoUntil    time.Time `json:"auto_until"`
	HorizonUntil time.Time `json:"horizon_until"`
}

// ErrServiceDay - неверные аргументы расчёта суток обслуживания или окон
// пересчёта (дата не в формате YYYY-MM-DD, отрицательное смещение, начало
// суток вне [0, 86400), горизонт вне [1, 31]).
var ErrServiceDay = errors.New("domain: invalid service day arguments")

// NewRecomputeWindow рассчитывает окна пересчёта рейса даты обслуживания
// serviceDate в поясе плана loc (nil - UTC). dayStartS - начало суток
// обслуживания в секундах после местной полуночи (Plan.ServiceDayStartS,
// 0 - полночь), plannedEnd - плановое окончание рейса, finalizeGraceS -
// Policy.FinalizeGraceS, horizonDays - Policy.CorrectionHorizonDays.
//
// AutoUntil - начало следующих суток обслуживания (конец даты суточного
// наряда), но не раньше plannedEnd + finalizeGraceS, чтобы ночной рейс
// после полуночи завершался автоматически. HorizonUntil - начало суток
// обслуживания serviceDate + 1 + horizonDays (то есть horizonDays полных
// суток после конца даты наряда), но не раньше AutoUntil.
func NewRecomputeWindow(serviceDate string, loc *time.Location, dayStartS int, plannedEnd time.Time, finalizeGraceS, horizonDays int) (RecomputeWindow, error) {
	if horizonDays < MinCorrectionHorizonDays || horizonDays > MaxCorrectionHorizonDays {
		return RecomputeWindow{}, fmt.Errorf("%w: correction horizon %d days", ErrServiceDay, horizonDays)
	}
	if dayStartS < 0 || dayStartS >= 86400 {
		return RecomputeWindow{}, fmt.Errorf("%w: service day start %d s", ErrServiceDay, dayStartS)
	}
	d, err := time.Parse(time.DateOnly, serviceDate)
	if err != nil {
		return RecomputeWindow{}, fmt.Errorf("%w: service date %q", ErrServiceDay, serviceDate)
	}
	dayEnd, err := ServiceDayInstant(d.AddDate(0, 0, 1).Format(time.DateOnly), loc, dayStartS)
	if err != nil {
		return RecomputeWindow{}, err
	}
	horizon, err := ServiceDayInstant(d.AddDate(0, 0, 1+horizonDays).Format(time.DateOnly), loc, dayStartS)
	if err != nil {
		return RecomputeWindow{}, err
	}
	auto := dayEnd
	if fin := plannedEnd.Add(time.Duration(finalizeGraceS) * time.Second); fin.After(auto) {
		auto = fin
	}
	if horizon.Before(auto) {
		horizon = auto
	}
	return RecomputeWindow{AutoUntil: auto.UTC(), HorizonUntil: horizon.UTC()}, nil
}

// Stage возвращает этап пересчёта для момента at (время приёма данных или
// запроса человека): RecomputeAuto до AutoUntil, RecomputeManual до
// HorizonUntil, иначе RecomputeEngineer. Границы принадлежат следующему
// этапу.
func (w RecomputeWindow) Stage(at time.Time) RecomputeStage {
	switch {
	case at.Before(w.AutoUntil):
		return RecomputeAuto
	case at.Before(w.HorizonUntil):
		return RecomputeManual
	default:
		return RecomputeEngineer
	}
}

// ServiceDayInstant возвращает момент (UTC) через offsetS секунд от начала
// суток обслуживания date (YYYY-MM-DD) в поясе loc (nil - UTC). Как в GTFS,
// отсчёт идёт от «полудня минус 12 часов» местного времени, что совпадает
// с полуночью везде, кроме суток перевода часов. offsetS может быть 24 ч и
// больше: рейс после полуночи остаётся рейсом своих суток обслуживания.
// Ошибка ErrServiceDay - неверная дата или отрицательное смещение.
func ServiceDayInstant(date string, loc *time.Location, offsetS int) (time.Time, error) {
	if loc == nil {
		loc = time.UTC
	}
	if offsetS < 0 {
		return time.Time{}, fmt.Errorf("%w: negative offset %d s", ErrServiceDay, offsetS)
	}
	d, err := time.ParseInLocation(time.DateOnly, date, loc)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: service date %q", ErrServiceDay, date)
	}
	noon := time.Date(d.Year(), d.Month(), d.Day(), 12, 0, 0, 0, loc)
	return noon.Add(time.Duration(offsetS)*time.Second - 12*time.Hour).UTC(), nil
}

// ServiceDateOf возвращает дату обслуживания (YYYY-MM-DD), к суткам которой
// относится момент t в поясе loc (nil - UTC) при начале суток dayStartS
// секунд после местной полуночи: сутки D длятся с ServiceDayInstant(D,
// dayStartS) до ServiceDayInstant(D+1, dayStartS). Например, при
// dayStartS = 10800 момент 01:30 местного времени относится к предыдущей
// дате. dayStartS вне [0, 86400) считается нулём.
func ServiceDateOf(t time.Time, loc *time.Location, dayStartS int) string {
	if loc == nil {
		loc = time.UTC
	}
	if dayStartS < 0 || dayStartS >= 86400 {
		dayStartS = 0
	}
	local := t.In(loc)
	d := time.Date(local.Year(), local.Month(), local.Day(), 12, 0, 0, 0, loc)
	start, err := ServiceDayInstant(d.Format(time.DateOnly), loc, dayStartS)
	if err == nil && t.Before(start) {
		d = d.AddDate(0, 0, -1)
	}
	return d.Format(time.DateOnly)
}

// ReasonClass - класс кода причины для сводки и карточки: чем доказан или
// почему не доказан итог.
type ReasonClass string

// Классы причин. ReasonClassProven - «Незачёт» доказан наблюдениями
// (сход, пропуск участка, объезд по одометру, недоезд, пропуск КП или
// остановок, время вне допуска). ReasonClassData - итог не доказан и может
// измениться после досылки или разбора (недостаточно данных, разрывы,
// помехи, нет движения вдоль трассы, неподтверждённый сход, ожидающее
// назначение ТС, подозрение на подмену или общий код устройства,
// ожидающие поздние данные). ReasonClassConfig - ошибка плана или
// настройки, а не перевозчика (нет КП, нет расписания, неверная политика,
// нет плана на дату, рейс без назначенного ТС). ReasonClassManual - ручное
// решение диспетчера, ReasonClassCancelled - снятый рейс. Пустой класс -
// код не классифицирован.
const (
	ReasonClassProven    ReasonClass = "PROVEN"
	ReasonClassData      ReasonClass = "DATA"
	ReasonClassConfig    ReasonClass = "CONFIG"
	ReasonClassManual    ReasonClass = "MANUAL"
	ReasonClassCancelled ReasonClass = "CANCELLED"
)

// reasonClasses - класс каждого известного кода причины.
var reasonClasses = map[string]ReasonClass{
	ReasonOffRoute:              ReasonClassProven,
	ReasonSectionSkipped:        ReasonClassProven,
	ReasonOdometerDetour:        ReasonClassProven,
	ReasonRouteNotCompleted:     ReasonClassProven,
	ReasonCheckpointMissed:      ReasonClassProven,
	ReasonCheckpointOutOfWindow: ReasonClassProven,
	ReasonStopShareBelowMin:     ReasonClassProven,
	ReasonStopOutOfWindow:       ReasonClassProven,
	ReasonInsufficientEvidence:  ReasonClassData,
	ReasonObservationGap:        ReasonClassData,
	ReasonGNSSInterference:      ReasonClassData,
	ReasonGNSSGroupSpoof:        ReasonClassData,
	ReasonNoRouteMovement:       ReasonClassData,
	ReasonUnconfirmedDeviation:  ReasonClassData,
	ReasonAltEvidenceOnly:       ReasonClassData,
	ReasonAssignmentPending:     ReasonClassData,
	ReasonSubstitutionSuspected: ReasonClassData,
	ReasonDeviceIDCollision:     ReasonClassData,
	ReasonAssignmentAfterTrip:   ReasonClassData,
	ReasonLateDataPending:       ReasonClassData,
	ReasonLateDataAfterHorizon:  ReasonClassData,
	ReasonNoCheckpoints:         ReasonClassConfig,
	ReasonNoSchedule:            ReasonClassConfig,
	ReasonPolicyInvalid:         ReasonClassConfig,
	ReasonPlanMissing:           ReasonClassConfig,
	ReasonAssignmentUnresolved:  ReasonClassConfig,
	ReasonManualCredit:          ReasonClassManual,
	ReasonManualFail:            ReasonClassManual,
	ReasonTripCancelled:         ReasonClassCancelled,
}

// ReasonClassOf возвращает класс кода причины code; для неизвестного кода -
// пустой класс. Незачёт, у которого нет ни одной причины классов Proven и
// Config, считается недоказанным (класс Data): неизвестная причина никогда
// не выдаётся за доказанный сход.
func ReasonClassOf(code string) ReasonClass {
	return reasonClasses[code]
}
