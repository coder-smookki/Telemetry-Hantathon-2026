package e2e

import (
	"fmt"
	"sort"

	"transitlab/internal/domain"
	"transitlab/internal/sim"
)

// Имена сквозных сценариев.
const (
	ScenarioNormal         = "normal"
	ScenarioTwoDeviations  = "two-deviations"
	ScenarioGPSSpike       = "gps-spike"
	ScenarioOutageBackfill = "outage-backfill"
	ScenarioDuplicates     = "duplicates"
)

// ScenarioNames - сквозные сценарии в порядке выполнения.
var ScenarioNames = []string{ScenarioNormal, ScenarioTwoDeviations, ScenarioGPSSpike, ScenarioOutageBackfill, ScenarioDuplicates}

// BuildScenario возвращает прогон сценария name по плану p с зерном seed и
// источником sourceID. События внедряются в первый (A) и второй (B) рейсы
// плана по плановому началу:
//   - normal - без событий, повторов и досылок;
//   - two-deviations - два раздельных боковых схода рейса A (200 м 120 с и
//     180 м 90 с с другой стороны);
//   - gps-spike - одиночный выброс 800 м и выброс 500 м из двух точек
//     рейса A, без схода;
//   - outage-backfill - потеря связи 900 с на рейсе A с буфером терминала
//     (после восстановления сначала текущая точка, затем история пачками)
//     и сход 200 м 120 с внутри разрыва, видимый только в досланной истории;
//   - duplicates - повторы 20 % точек, повтор 50 % пачек истории и потеря
//     связи 600 с на рейсе B.
//
// Ошибка возвращается для неизвестного имени и плана меньше чем из двух
// рейсов.
func BuildScenario(name string, p domain.Plan, seed uint64, sourceID string) (SimRun, error) {
	if len(p.Trips) < 2 {
		return SimRun{}, fmt.Errorf("e2e: plan %s has fewer than two trips", p.PlanVersion)
	}
	trips := append([]domain.TripInstance(nil), p.Trips...)
	sort.SliceStable(trips, func(i, j int) bool { return trips[i].PlannedStart.Before(trips[j].PlannedStart) })
	a, b := trips[0].TripID, trips[1].TripID
	sc := sim.DefaultScenario()
	sc.RunID, sc.Seed = name, seed
	sc.Transport.DuplicateProb, sc.Transport.ResendBatchProb = 0, 0
	switch name {
	case ScenarioNormal:
	case ScenarioTwoDeviations:
		sc.Injections = []sim.Injection{
			{Type: "lateral_deviation", TripID: a, AtS: 400, DurationS: 120, DistanceM: 200, Side: 1},
			{Type: "lateral_deviation", TripID: a, AtS: 900, DurationS: 90, DistanceM: 180, Side: -1},
		}
	case ScenarioGPSSpike:
		sc.Injections = []sim.Injection{
			{Type: "gps_spike", TripID: a, AtS: 300, DistanceM: 800, Points: 1},
			{Type: "gps_spike", TripID: a, AtS: 800, DistanceM: 500, Points: 2},
		}
	case ScenarioOutageBackfill:
		sc.Injections = []sim.Injection{
			{Type: "link_outage", TripID: a, AtS: 300, DurationS: 900},
			{Type: "lateral_deviation", TripID: a, AtS: 600, DurationS: 120, DistanceM: 200, Side: 1},
		}
	case ScenarioDuplicates:
		sc.Transport.DuplicateProb, sc.Transport.ResendBatchProb = 0.2, 0.5
		sc.Injections = []sim.Injection{{Type: "link_outage", TripID: b, AtS: 200, DurationS: 600}}
	default:
		return SimRun{}, fmt.Errorf("e2e: unknown scenario %q", name)
	}
	return SimRun{Name: name, Scenario: sc, Plan: p, SourceID: sourceID}, nil
}

// BuiltinPlan возвращает встроенный синтетический план симулятора на
// vehicles ТС по roundTrips кругорейсов с остальными настройками по
// умолчанию.
func BuiltinPlan(vehicles, roundTrips int) (domain.Plan, error) {
	cfg := sim.DefaultScenario().Builtin
	cfg.Vehicles, cfg.RoundTrips = vehicles, roundTrips
	return sim.NewBuiltinPlan(cfg)
}
