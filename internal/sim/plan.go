package sim

import (
	"fmt"
	"math"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// Параметры встроенного синтетического плана: опорная точка условной
// местности (не связана с данными заказчика), интервал между остановками в
// метрах и средняя плановая скорость рейса в км/ч.
const (
	builtinRefLat      = 56.0
	builtinRefLon      = 38.0
	builtinStopSpacing = 550.0
	builtinPlanKmh     = 20.0
)

// builtinVertices - вершины синтетической трассы прямого направления в метрах
// (x - на восток, y - на север) относительно опорной точки.
var builtinVertices = [][2]float64{
	{0, 0}, {1500, 0}, {1500, 1200}, {3000, 1200}, {3000, 2600}, {4200, 3400}, {5600, 3400},
}

// NewBuiltinPlan строит синтетический план профиля SIM-SYN: прямой и
// обратный варианты одной трассы длиной около 8,4 км с остановками через
// 550 м (КП - первая, средняя и последняя) и рейсы cfg.Vehicles ТС по
// cfg.RoundTrips кругорейсов. Плановые времена остановок пропорциональны
// расстоянию при средней скорости 20 км/ч. Тесты используют только этот план.
func NewBuiltinPlan(cfg BuiltinPlan) (domain.Plan, error) {
	if cfg.Vehicles < 1 || cfg.RoundTrips < 1 {
		return domain.Plan{}, fmt.Errorf("%w: builtin plan needs at least one vehicle and one round trip", ErrInvalidScenario)
	}
	proj := geo.NewLocalProjection(domain.LatLon{Lat: builtinRefLat, Lon: builtinRefLon})
	shape := make([]domain.LatLon, len(builtinVertices))
	for i, v := range builtinVertices {
		p := proj.Inverse(v[0], v[1])
		shape[i] = domain.LatLon{Lat: round7(p.Lat), Lon: round7(p.Lon)}
	}
	fwd, err := builtinPattern("SYN-1-F", domain.DirectionForward, shape)
	if err != nil {
		return domain.Plan{}, err
	}
	rev := make([]domain.LatLon, len(shape))
	for i := range shape {
		rev[i] = shape[len(shape)-1-i]
	}
	bwd, err := builtinPattern("SYN-1-R", domain.DirectionReverse, rev)
	if err != nil {
		return domain.Plan{}, err
	}
	plan := domain.Plan{PlanVersion: "builtin-1", SourceProfile: "SIM-SYN", Timezone: "UTC", Patterns: []domain.RoutePattern{fwd, bwd}}
	start := cfg.Start.UTC().Truncate(time.Second)
	for v := 1; v <= cfg.Vehicles; v++ {
		t := start.Add(time.Duration((v-1)*cfg.HeadwayS) * time.Second)
		for k := 1; k <= cfg.RoundTrips; k++ {
			for _, pat := range []domain.RoutePattern{fwd, bwd} {
				suffix := "F"
				if pat.Direction == domain.DirectionReverse {
					suffix = "R"
				}
				trip := plannedTrip(fmt.Sprintf("SYN-V%d-%02d%s", v, k, suffix), fmt.Sprintf("SYN-V%d", v), pat, t)
				plan.Trips = append(plan.Trips, trip)
				t = trip.PlannedEnd.Add(time.Duration(cfg.LayoverS) * time.Second)
			}
		}
	}
	return plan, nil
}

// builtinPattern строит вариант маршрута по форме shape с остановками через
// builtinStopSpacing метров и КП на первой, средней и последней остановке.
func builtinPattern(id string, dir domain.Direction, shape []domain.LatLon) (domain.RoutePattern, error) {
	line, err := geo.NewPolyline(shape)
	if err != nil {
		return domain.RoutePattern{}, err
	}
	length := line.Length()
	n := int(math.Floor(length/builtinStopSpacing)) + 1
	pat := domain.RoutePattern{PatternID: id, RouteNumber: "SYN-1", Direction: dir, SourceProfile: "SIM-SYN", PlanVersion: "builtin-1", Shape: shape}
	for i := 0; i < n; i++ {
		along := math.Min(float64(i)*builtinStopSpacing, length)
		if i == n-1 {
			along = length
		}
		pos := line.PointAt(along)
		a := math.Round(along*10) / 10
		offset := int(math.Round(along / (builtinPlanKmh / 3.6)))
		pat.Stops = append(pat.Stops, domain.StopOccurrence{
			Seq:            i + 1,
			StopID:         fmt.Sprintf("SYN-S%02d", stopNumber(dir, i, n)),
			Name:           fmt.Sprintf("Synthetic stop %02d", stopNumber(dir, i, n)),
			Pos:            domain.LatLon{Lat: round7(pos.Lat), Lon: round7(pos.Lon)},
			PosSource:      domain.PositionProvided,
			DistAlongM:     &a,
			PlannedOffsetS: &offset,
			IsCheckpoint:   i == 0 || i == n-1 || i == n/2,
		})
	}
	return pat, nil
}

// stopNumber возвращает номер физической остановки для вхождения i из n:
// в обратном направлении остановки следуют в обратном порядке.
func stopNumber(dir domain.Direction, i, n int) int {
	if dir == domain.DirectionReverse {
		return n - i
	}
	return i + 1
}

// plannedTrip строит плановый рейс по варианту pat с началом start: плановое
// время каждой остановки - start + PlannedOffsetS, окончание - время
// последней остановки.
func plannedTrip(id, vehicle string, pat domain.RoutePattern, start time.Time) domain.TripInstance {
	tr := domain.TripInstance{TripID: id, PatternID: pat.PatternID, VehicleID: vehicle, ServiceDate: start.Format("2006-01-02"), PlannedStart: start}
	for _, st := range pat.Stops {
		tr.StopTimes = append(tr.StopTimes, start.Add(time.Duration(*st.PlannedOffsetS)*time.Second))
	}
	tr.PlannedEnd = tr.StopTimes[len(tr.StopTimes)-1]
	return tr
}

// round7 округляет градусы до 7 знаков (около 1 см).
func round7(v float64) float64 { return math.Round(v*1e7) / 1e7 }
