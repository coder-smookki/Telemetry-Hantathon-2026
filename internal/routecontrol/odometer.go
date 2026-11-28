package routecontrol

import (
	"fmt"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// Пороги объезда по одометру по умолчанию (если поля политики равны нулю).
// Оба нужно превысить. Отношение 1,3 в шесть раз больше типичной ошибки
// калибровки одометра (износ шин, давление: до 5 %) и разницы между осью
// трассы и полосой движения; абсолютные 500 м больше суммы худших сдвигов
// момента посещения по радиусу у двух остановок (вход в радиус 200 м и
// первая точка внутри него при шаге до 30 с: до 400 м), поэтому без
// реального объезда событие не возникает даже при редкой телеметрии.
const (
	defaultOdometerRatio   = 1.3
	defaultOdometerExcessM = 500.0
)

// odometerReading - показание одометра наблюдения в порядке времени.
type odometerReading struct {
	at      time.Time
	odoM    float64
	eventID string
}

// odometerReadings возвращает показания одометра устройства с наибольшим
// числом показаний в окне [from, to] (при равенстве - меньшего по алфавиту)
// в порядке времени измерения. Показания разных устройств не смешиваются:
// у каждого свой отсчёт пробега. Координаты наблюдения не нужны: пробег
// приходит и при заглушённой спутниковой навигации.
func odometerReadings(obs []domain.Observation, from, to time.Time) []odometerReading {
	byDevice := map[string][]odometerReading{}
	for _, o := range obs {
		if o.OdometerM == nil || !o.TimeTrusted() || o.EventTime.Before(from) || o.EventTime.After(to) {
			continue
		}
		byDevice[o.DeviceID] = append(byDevice[o.DeviceID], odometerReading{at: o.EventTime, odoM: *o.OdometerM, eventID: o.EventID})
	}
	best := ""
	for d, r := range byDevice {
		if n, m := len(r), len(byDevice[best]); n > m || (n == m && d < best) {
			best = d
		}
	}
	return byDevice[best]
}

// travelledAtLeast возвращает нижнюю границу пробега между моментами t1 и t2
// по показаниям rs: разность первого показания не раньше t1 и последнего не
// позже t2 (пробег внутри [t1, t2] не меньше пробега внутри этого
// подинтервала), и доказательства - события этих показаний. false - таких
// показаний нет или пробег между ними где-то убывает (сброс, замена
// счётчика).
func travelledAtLeast(rs []odometerReading, t1, t2 time.Time) (float64, []string, bool) {
	b, a := -1, -1
	for i, r := range rs {
		if b < 0 && !r.at.Before(t1) {
			b = i
		}
		if !r.at.After(t2) {
			a = i
		}
	}
	if b < 0 || a < b {
		return 0, nil, false
	}
	for i := b + 1; i <= a; i++ {
		if rs[i].odoM < rs[i-1].odoM {
			return 0, nil, false
		}
	}
	return rs[a].odoM - rs[b].odoM, []string{rs[b].eventID, rs[a].eventID}, true
}

// odometerInput - данные проверки объезда по одометру одного рейса:
// вхождения и посещения остановок, наблюдения окна, положение
// доказательных точек вдоль трассы по контролю с учётом прогресса
// (alongByEvent) и линия для остановок без DistAlongM.
type odometerInput struct {
	tripID       string
	line         *geo.Polyline
	stops        []domain.StopOccurrence
	visits       []domain.StopVisit
	obs          []domain.Observation
	alongByEvent map[string]float64
	policy       domain.Policy
	from, to     time.Time
}

// odometerDetours сравнивает пробег по одометру между соседними
// посещёнными остановками с длиной трассы между ними и возвращает события
// ODOMETER_DETOUR, где пробег больше длины трассы и в OdometerDetourRatio
// раз, и на OdometerDetourMinExcessM метров. Пробег - нижняя граница по
// показаниям внутри интервала между посещениями, длина трассы - разность
// положений посещений вдоль линии (точки посещения по радиусу с учётом
// прогресса, иначе DistAlongM остановки). Пары без показаний, с убывающим
// пробегом или с неположительной длиной трассы пропускаются: объезд не
// утверждается без доказательства.
func odometerDetours(in odometerInput) []domain.Event {
	pol := in.policy
	ratio, excess := pol.OdometerDetourRatio, pol.OdometerDetourMinExcessM
	if ratio <= 0 {
		ratio = defaultOdometerRatio
	}
	if excess <= 0 {
		excess = defaultOdometerExcessM
	}
	rs := odometerReadings(in.obs, in.from, in.to)
	if len(rs) < 2 {
		return nil
	}
	ids := eventIDs{}
	var out []domain.Event
	prev := -1
	for k, v := range in.visits {
		if v.ActualTime == nil || k >= len(in.stops) {
			continue
		}
		if prev < 0 {
			prev = k
			continue
		}
		p := in.visits[prev]
		from, okFrom := in.alongOf(prev)
		to, okTo := in.alongOf(k)
		k1 := prev
		prev = k
		if !okFrom || !okTo || to <= from || !v.ActualTime.After(*p.ActualTime) {
			continue
		}
		route := to - from
		odo, evidence, ok := travelledAtLeast(rs, *p.ActualTime, *v.ActualTime)
		if !ok || odo <= route*ratio || odo-route <= excess {
			continue
		}
		seq := v.Seq
		dur := v.ActualTime.Sub(*p.ActualTime).Seconds()
		out = append(out, domain.Event{
			ID:                ids.next(in.tripID, "odo", *p.ActualTime),
			Type:              domain.EventOdometerDetour,
			TripID:            in.tripID,
			Start:             domain.TimeBound{Earliest: *p.ActualTime, Latest: *p.ActualTime},
			End:               domain.TimeBound{Earliest: *v.ActualTime, Latest: *v.ActualTime},
			ObservedDurationS: dur,
			MaxDurationS:      dur,
			RouteFromM:        &from,
			RouteToM:          &to,
			StopSeq:           &seq,
			Confirmed:         true,
			Evidence:          evidence,
			Note: fmt.Sprintf("объезд по одометру между остановками %s и %s: по трассе %.0f м, пройдено не меньше %.0f м (больше на %.0f м, в %.2f раза)",
				in.stops[k1].Name, in.stops[k].Name, route, odo, odo-route, odo/route),
		})
	}
	return out
}

// alongOf возвращает положение посещения вхождения k вдоль трассы: точка,
// доказавшая посещение по радиусу, по привязке с учётом прогресса, иначе
// DistAlongM остановки, иначе привязка остановки к линии.
func (in odometerInput) alongOf(k int) (float64, bool) {
	v := in.visits[k]
	if v.Method == domain.VisitByRadius && len(v.Evidence) > 0 {
		if a, ok := in.alongByEvent[v.Evidence[0]]; ok {
			return a, true
		}
	}
	if d := in.stops[k].DistAlongM; d != nil {
		return *d, true
	}
	if in.line != nil {
		return in.line.Locate(in.stops[k].Pos).AlongM, true
	}
	return 0, false
}
