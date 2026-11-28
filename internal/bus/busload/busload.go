// Package busload строит синтетический парк для проверок долговременного
// конвейера (L09, U09, L13): план с прямой линией 12 км и 9 остановками
// (первая и последняя - контрольные пункты), по одному рейсу на ТС, и
// треки ТС в формате point-json со стабильными event_id и source_seq. Шаг
// по времени - фиксированный или равномерный целый в [min, max] секунд;
// у части ТС можно задать объезд на 250 м (подтверждённый сход). Данные
// заказчика не используются.
package busload

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strconv"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/geo"
)

// Параметры линии: длина, шаг остановок и смещение объезда.
const (
	LineLengthM   = 12000.0
	StopSpacingM  = 1500.0
	DetourOffsetM = 250.0
	DetourFromM   = 5000.0
	DetourToM     = 5800.0
	PatternID     = "L13-F"
)

// Origin - начало синтетической линии (WGS84).
var Origin = domain.LatLon{Lat: 61.0, Lon: 69.0}

// Fleet - синтетический парк: Vehicles ТС, у каждого рейс TripStart -
// TripStart+TripDuration по линии; DetourEvery > 0 - каждое такое по счёту
// ТС (с первого) делает объезд.
type Fleet struct {
	Vehicles     int
	TripStart    time.Time
	TripDuration time.Duration
	DetourEvery  int
	PlanVersion  string
}

// Step - модель шага по времени: Min == Max - фиксированный шаг, иначе
// равномерный целый шаг в [Min, Max] секунд.
type Step struct {
	MinS, MaxS int
}

// Point - точка трека: ТС, время измерения, порядковый номер и payload
// point-json.
type Point struct {
	VehicleID string
	EventTime time.Time
	Seq       int64
	Payload   []byte
}

// VehicleID возвращает идентификатор ТС номер i (с нуля): V0001, V0002 и
// так далее.
func VehicleID(i int) string {
	return fmt.Sprintf("V%04d", i+1)
}

// TripID возвращает идентификатор рейса ТС номер i.
func TripID(i int) string {
	return "L13/" + VehicleID(i)
}

// Plan возвращает план парка f: один вариант маршрута и по рейсу на ТС с
// плановыми временами остановок при равномерном движении.
func (f Fleet) Plan() domain.Plan {
	proj := geo.NewLocalProjection(Origin)
	speed := LineLengthM / f.TripDuration.Seconds()
	var stops []domain.StopOccurrence
	n := int(LineLengthM/StopSpacingM) + 1
	for k := 0; k < n; k++ {
		along := float64(k) * StopSpacingM
		off := int(along / speed)
		stops = append(stops, domain.StopOccurrence{
			Seq: k + 1, StopID: fmt.Sprintf("S%02d", k+1), Name: fmt.Sprintf("stop %d", k+1),
			Pos: proj.Inverse(along, 0), PosSource: domain.PositionProvided, PlannedOffsetS: &off, IsCheckpoint: k == 0 || k == n-1,
		})
	}
	version := f.PlanVersion
	if version == "" {
		version = "busload-1"
	}
	pattern := domain.RoutePattern{
		PatternID: PatternID, RouteNumber: "L13", Direction: domain.DirectionForward, SourceProfile: "SYN", PlanVersion: version,
		Shape: []domain.LatLon{proj.Inverse(0, 0), proj.Inverse(LineLengthM/2, 0), proj.Inverse(LineLengthM, 0)}, Stops: stops,
	}
	plan := domain.Plan{PlanVersion: version, SourceProfile: "SYN", Timezone: "UTC", Patterns: []domain.RoutePattern{pattern}}
	for i := 0; i < f.Vehicles; i++ {
		plan.Trips = append(plan.Trips, domain.TripInstance{
			TripID: TripID(i), PatternID: PatternID, VehicleID: VehicleID(i), ServiceDate: f.TripStart.UTC().Format("2006-01-02"),
			PlannedStart: f.TripStart.UTC(), PlannedEnd: f.TripStart.Add(f.TripDuration).UTC(),
		})
	}
	return plan
}

// Detour сообщает, делает ли ТС номер i объезд.
func (f Fleet) Detour(i int) bool {
	return f.DetourEvery > 0 && i%f.DetourEvery == 0
}

// Track возвращает точки ТС номер i с временем измерения в [from, to):
// первая точка - в from плюс сдвиг фазы ТС, следующие - через шаги модели
// step из генератора с зерном seed и номером ТС. Положение - равномерное
// движение по линии от TripStart; до начала рейса ТС стоит в начале линии,
// после окончания - в конце. Номер точки seq считается от TripStart, поэтому
// одинаковые параметры дают одинаковые event_id.
func (f Fleet) Track(i int, from, to time.Time, step Step, seed uint64) []Point {
	proj := geo.NewLocalProjection(Origin)
	rng := rand.New(rand.NewPCG(seed, uint64(i)+1))
	speed := LineLengthM / f.TripDuration.Seconds()
	vehicle := VehicleID(i)
	t := f.TripStart.Add(time.Duration(rng.IntN(max(step.MinS, 1))) * time.Second)
	var seq int64
	var out []Point
	for ; t.Before(to); t = t.Add(time.Duration(step.next(rng)) * time.Second) {
		seq++
		if t.Before(from) {
			continue
		}
		along := min(max(t.Sub(f.TripStart).Seconds()*speed, 0), LineLengthM)
		offset := 0.0
		if f.Detour(i) && along >= DetourFromM && along <= DetourToM {
			offset = DetourOffsetM
		}
		pos := proj.Inverse(along, offset)
		out = append(out, Point{VehicleID: vehicle, EventTime: t.UTC(), Seq: seq, Payload: payload(vehicle, t, seq, pos, speed)})
	}
	return out
}

// next возвращает следующий шаг модели в секундах.
func (s Step) next(rng *rand.Rand) int {
	if s.MaxS <= s.MinS {
		return max(s.MinS, 1)
	}
	return s.MinS + rng.IntN(s.MaxS-s.MinS+1)
}

// payload кодирует точку point-json со стабильным event_id
// <ТС>-<номер> и source_seq.
func payload(vehicle string, t time.Time, seq int64, pos domain.LatLon, speedMps float64) []byte {
	raw, _ := json.Marshal(map[string]any{
		"vehicle_id": vehicle,
		"timestamp":  t.UTC().Format(time.RFC3339),
		"latitude":   strconv.FormatFloat(pos.Lat, 'f', 7, 64),
		"longitude":  strconv.FormatFloat(pos.Lon, 'f', 7, 64),
		"speed_kmh":  strconv.FormatFloat(speedMps*3.6, 'f', 1, 64),
		"course":     90,
		"event_id":   vehicle + "-" + strconv.FormatInt(seq, 10),
		"source_seq": seq,
	})
	return raw
}
