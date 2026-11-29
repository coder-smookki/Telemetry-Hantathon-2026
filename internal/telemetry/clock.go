package telemetry

import (
	"math"
	"slices"
	"sort"
	"time"

	"transitlab/internal/domain"
)

// Пороги проверки времени измерения (telemetry-01, telemetry-02,
// telemetry-03). rolloverToleranceS - допуск совпадения отставания метки от
// приёма с кратным 1024 неделям GPS: сутки, в них укладываются пояс
// источника и задержка доставки. clockMinSamples и clockMaxMADS - оценка
// смещения часов устойчива при не меньше 20 точках и медианном абсолютном
// отклонении не больше 5 с. clockSkewMaxS - наибольшее смещение, которое
// считается уходом часов (CLOCK_SKEW), а не ошибкой пояса. clockHourToleranceS
// - допуск совпадения смещения с целым числом часов (ошибка пояса).
// defaultFutureToleranceS - допуск будущей метки, если
// Policy.FutureToleranceS не задан.
const (
	rolloverToleranceS      = 86400.0
	clockMinSamples         = 20
	clockMaxMADS            = 5.0
	clockSkewMaxS           = 600.0
	clockHourToleranceS     = 120.0
	defaultFutureToleranceS = 60
)

// implausibleBefore - время измерения раньше этой даты неправдоподобно для
// работающего трекера (сброс часов, нулевая метка приёмника, telemetry-03).
var implausibleBefore = time.Date(2010, 1, 1, 0, 0, 0, 0, time.UTC)

// FlagImplausibleTime проверяет время измерения точки o: если время приёма
// известно и позже времени измерения на k x 1024 недели GPS (k >= 1) с
// точностью до суток, точка получает GPS_WEEK_ROLLOVER (приёмник ошибся в
// номере недели, поправку k x GPSWeekRolloverS применяет только инженер,
// см. ApplyClockEstimate); иначе время раньше 2010-01-01 получает
// TIME_IMPLAUSIBLE. Оба признака делают время неподтверждённым
// (domain.Observation.TimeTrusted), поэтому точка не назначается рейсу по
// ошибочному времени и не служит доказательством. Точка без времени
// измерения не меняется.
func FlagImplausibleTime(o *domain.Observation) {
	if o.EventTime.IsZero() {
		return
	}
	if !o.ReceivedAt.IsZero() && rolloverCycles(o.ReceivedAt.Sub(o.EventTime).Seconds()) > 0 {
		o.AddFlag(domain.FlagGPSWeekRollover)
		return
	}
	if o.EventTime.Before(implausibleBefore) {
		o.AddFlag(domain.FlagTimeImplausible)
	}
}

// rolloverCycles возвращает число k >= 1 циклов 1024 недель GPS, если
// отставание lagS секунд отличается от k x GPSWeekRolloverS не больше чем на
// сутки, иначе 0.
func rolloverCycles(lagS float64) int {
	k := math.Round(lagS / domain.GPSWeekRolloverS)
	if k < 1 || math.Abs(lagS-k*domain.GPSWeekRolloverS) > rolloverToleranceS {
		return 0
	}
	return int(k)
}

// ClockEstimateStable сообщает, устойчива ли оценка est (не меньше 20
// точек и медианное абсолютное отклонение не больше 5 с): только по
// устойчивой оценке делается заключение о часах устройства.
func ClockEstimateStable(est domain.ClockOffsetEstimate) bool {
	return est.Samples >= clockMinSamples && est.MADS <= clockMaxMADS
}

// EstimateClockOffset оценивает смещение часов устройства deviceID
// арендатора tenantID по живым точкам live (загрузки истории сюда не
// передаются: их время приёма - момент загрузки). Учитываются точки этого
// устройства (и источника sourceID, если он не пуст) с временем измерения и
// временем приёма; OffsetS - медиана (EventTime - ReceivedAt) в секундах
// (плюс - часы устройства спешат), MADS - медианное абсолютное отклонение,
// From и To - первое и последнее время приёма. Заключение State: оценка
// неустойчива (меньше 20 точек или MADS больше 5 с) - ClockOK без выводов;
// смещение около k x 1024 недель GPS - ClockGPSWeekRollover с
// SuggestedShiftS = k x GPSWeekRolloverS; смещение в пределах
// FutureToleranceS - ClockOK; около целого числа часов - ClockTZSuspect с
// поправкой на эти часы; до 600 с - ClockSkewed; больше - ClockTZSuspect с
// поправкой на всё смещение. Поправку применяет ApplyClockEstimate только
// после подтверждения инженером. now - момент оценки.
func EstimateClockOffset(tenantID, sourceID, deviceID string, live []domain.Observation, pol domain.Policy, now time.Time) domain.ClockOffsetEstimate {
	est := domain.ClockOffsetEstimate{TenantID: tenantID, SourceID: sourceID, DeviceID: deviceID, State: domain.ClockOK, EstimatedAt: now}
	var offs []float64
	for _, o := range live {
		if o.DeviceID != deviceID || (sourceID != "" && o.SourceID != sourceID) || o.EventTime.IsZero() || o.ReceivedAt.IsZero() {
			continue
		}
		if o.HasFlag(domain.FlagTimeInvalid) || o.HasFlag(domain.FlagTimeUnconfirmedTZ) {
			continue
		}
		offs = append(offs, o.EventTime.Sub(o.ReceivedAt).Seconds())
		if est.From.IsZero() || o.ReceivedAt.Before(est.From) {
			est.From = o.ReceivedAt
		}
		if o.ReceivedAt.After(est.To) {
			est.To = o.ReceivedAt
		}
	}
	est.Samples = len(offs)
	if len(offs) == 0 {
		return est
	}
	est.OffsetS = median(offs)
	dev := make([]float64, len(offs))
	for i, x := range offs {
		dev[i] = math.Abs(x - est.OffsetS)
	}
	est.MADS = median(dev)
	if est.Samples < clockMinSamples || est.MADS > clockMaxMADS {
		return est
	}
	est.State, est.SuggestedShiftS = classifyOffset(est.OffsetS, pol)
	return est
}

// classifyOffset возвращает заключение и предлагаемую поправку времени для
// устойчивого смещения часов offS секунд (см. EstimateClockOffset).
func classifyOffset(offS float64, pol domain.Policy) (domain.ClockState, float64) {
	tol := float64(pol.FutureToleranceS)
	if tol <= 0 {
		tol = defaultFutureToleranceS
	}
	if k := rolloverCycles(-offS); k > 0 {
		return domain.ClockGPSWeekRollover, float64(k) * domain.GPSWeekRolloverS
	}
	if math.Abs(offS) <= tol {
		return domain.ClockOK, 0
	}
	if h := math.Round(offS / 3600); h != 0 && math.Abs(offS-h*3600) <= clockHourToleranceS {
		return domain.ClockTZSuspect, -h * 3600
	}
	if math.Abs(offS) <= clockSkewMaxS {
		return domain.ClockSkewed, 0
	}
	return domain.ClockTZSuspect, -math.Round(offS)
}

// ApplyClockEstimate применяет заключение оценки часов est к точкам obs
// устройства est.DeviceID (и источника est.SourceID, если он задан) и
// возвращает число изменённых точек; obs меняются на месте. ClockSkewed:
// точка получает CLOCK_SKEW и остаётся доказательством, время измерения
// остаётся присланным; признак TIME_FUTURE снимается, если метка с
// поправкой на смещение (EventTime - OffsetS) позже времени приёма не больше
// чем на FutureToleranceS: точка лежала «в будущем» только из-за спешащих
// часов (telemetry-01). ClockTZSuspect и ClockGPSWeekRollover без
// подтверждения: точки получают TZ_SUSPECT или GPS_WEEK_ROLLOVER (время не
// подтверждено). С подтверждением инженера (ConfirmedBy не пуст): время
// измерения сдвигается на SuggestedShiftS, признаки TZ_SUSPECT и
// GPS_WEEK_ROLLOVER снимаются, исходная метка остаётся в DeviceTimeRaw, а
// TIME_FUTURE пересматривается по сдвинутому времени. ClockOK ничего не
// меняет.
func ApplyClockEstimate(obs []domain.Observation, est domain.ClockOffsetEstimate, pol domain.Policy) int {
	tol := pol.FutureToleranceS
	if tol <= 0 {
		tol = defaultFutureToleranceS
	}
	changed := 0
	for i := range obs {
		o := &obs[i]
		if o.DeviceID != est.DeviceID || (est.SourceID != "" && o.SourceID != est.SourceID) || o.EventTime.IsZero() {
			continue
		}
		before := append([]domain.QualityFlag(nil), o.Flags...)
		was := o.EventTime
		switch est.State {
		case domain.ClockSkewed:
			o.AddFlag(domain.FlagClockSkew)
			if o.HasFlag(domain.FlagTimeFuture) && !o.ReceivedAt.IsZero() {
				corrected := o.EventTime.Add(-time.Duration(est.OffsetS * float64(time.Second)))
				if corrected.Sub(o.ReceivedAt) <= time.Duration(tol)*time.Second {
					o.Flags = withoutFlag(o.Flags, domain.FlagTimeFuture)
				}
			}
		case domain.ClockTZSuspect, domain.ClockGPSWeekRollover:
			flag := domain.FlagTZSuspect
			if est.State == domain.ClockGPSWeekRollover {
				flag = domain.FlagGPSWeekRollover
			}
			if est.ConfirmedBy == "" {
				o.AddFlag(flag)
				break
			}
			o.EventTime = o.EventTime.Add(time.Duration(est.SuggestedShiftS * float64(time.Second))).UTC()
			o.Flags = withoutFlag(withoutFlag(o.Flags, domain.FlagTZSuspect), domain.FlagGPSWeekRollover)
			o.Flags = withoutFlag(o.Flags, domain.FlagTimeFuture)
			flagFuture(o, o.ReceivedAt, tol)
		}
		if !slices.Equal(o.Flags, before) || !o.EventTime.Equal(was) {
			changed++
		}
	}
	return changed
}

// median возвращает медиану значений xs (среднее двух средних при чётном
// числе); xs не меняется.
func median(xs []float64) float64 {
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}
