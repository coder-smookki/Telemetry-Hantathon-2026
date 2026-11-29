package assign

import (
	"fmt"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// proj - локальная проекция синтетических трасс: метры на восток и на
// север от условной опорной точки.
var proj = geo.NewLocalProjection(domain.LatLon{Lat: 56.0, Lon: 38.0})

// pt возвращает точку в метрах от опорной точки.
func pt(x, y float64) domain.LatLon { return proj.Inverse(x, y) }

// day - начало синтетических суток в UTC.
var day = time.Date(2026, 11, 24, 0, 0, 0, 0, time.UTC)

// clock возвращает момент h:m:s синтетических суток.
func clock(h, m, s int) time.Time {
	return day.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute + time.Duration(s)*time.Second)
}

// line6 - линия 6 км на восток (прямой вариант) или на запад (обратный) с
// вершинами через 500 м.
func line6(reverse bool) []domain.LatLon {
	var out []domain.LatLon
	for i := 0; i <= 12; i++ {
		x := float64(i) * 500
		if reverse {
			x = 6000 - x
		}
		out = append(out, pt(x, 0))
	}
	return out
}

// shuttlePlan - синтетический план «челнока» A-B: прямой вариант R1-F от
// A (0 м) к B (6 000 м) и обратный R1-R от B к A, по 5 остановок через
// 1 500 м (первая и последняя - КП), и рейсы trips.
func shuttlePlan(trips ...domain.TripInstance) domain.Plan {
	mk := func(id string, dir domain.Direction, reverse bool) domain.RoutePattern {
		var stops []domain.StopOccurrence
		for k := 0; k <= 4; k++ {
			x := float64(k) * 1500
			if reverse {
				x = 6000 - x
			}
			along := float64(k) * 1500
			stops = append(stops, domain.StopOccurrence{Seq: k + 1, StopID: fmt.Sprintf("%s-%d", id, k+1), Name: fmt.Sprintf("Остановка %d", k+1),
				Pos: pt(x, 0), PosSource: domain.PositionProvided, DistAlongM: &along, IsCheckpoint: k == 0 || k == 4})
		}
		return domain.RoutePattern{PatternID: id, RouteNumber: "R1", Direction: dir, PlanVersion: "v1", Shape: line6(reverse), Stops: stops}
	}
	return domain.Plan{PlanVersion: "v1", Timezone: "UTC", Patterns: []domain.RoutePattern{mk("R1-F", domain.DirectionForward, false), mk("R1-R", domain.DirectionReverse, true)}, Trips: trips}
}

// shuttleTrip - рейс варианта pattern с плановыми временами остановок
// через равные доли от начала start до окончания end.
func shuttleTrip(id, pattern, vehicle string, start, end time.Time) domain.TripInstance {
	t := domain.TripInstance{TripID: id, PatternID: pattern, VehicleID: vehicle, ServiceDate: "2026-11-24", PlannedStart: start, PlannedEnd: end}
	step := end.Sub(start) / 4
	for k := 0; k <= 4; k++ {
		t.StopTimes = append(t.StopTimes, start.Add(time.Duration(k)*step))
	}
	return t
}

// trackBuilder накапливает синтетические наблюдения одного устройства.
type trackBuilder struct {
	device string
	obs    []domain.Observation
}

// at добавляет наблюдение в точке (x, y) метров в момент t.
func (b *trackBuilder) at(t time.Time, x, y float64) {
	p := pt(x, y)
	b.obs = append(b.obs, domain.Observation{TenantID: "t1", SourceID: "sim", DeviceID: b.device, EventID: fmt.Sprintf("%s-%d", b.device, len(b.obs)+1),
		EventTime: t, ReceivedAt: t, Pos: &p})
}

// stay добавляет точки в (x, y) с шагом step от from до to включительно.
func (b *trackBuilder) stay(from, to time.Time, step time.Duration, x, y float64) {
	for t := from; !t.After(to); t = t.Add(step) {
		b.at(t, x, y)
	}
}

// drive добавляет точки равномерного движения по оси x от x0 до x1 (y
// постоянно) с шагом step от from до to включительно.
func (b *trackBuilder) drive(from, to time.Time, step time.Duration, x0, x1, y float64) {
	span := to.Sub(from)
	for t := from; !t.After(to); t = t.Add(step) {
		f := float64(t.Sub(from)) / float64(span)
		b.at(t, x0+f*(x1-x0), y)
	}
}
