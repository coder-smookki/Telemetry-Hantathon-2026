// Команда transitlab-sim выполняет воспроизводимый прогон симулятора
// телематики и записывает в каталог -out наблюдаемый поток observed.jsonl,
// истинную траекторию truth_trajectory.csv, истинные события
// truth_events.json и манифест manifest.json; для встроенного плана также
// plan.json. Сценарий задаётся JSON-файлом -scenario поверх настроек по
// умолчанию, план - файлом domain.Plan (-plan) или встроенным синтетическим
// планом. Симулятор - испытательный стенд и не участвует в зачёте рейсов.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"

	"transitlab/internal/domain"
	"transitlab/internal/sim"
)

func main() {
	scenarioPath := flag.String("scenario", "", "JSON сценария; пусто - настройки по умолчанию")
	planPath := flag.String("plan", "", "JSON плана domain.Plan; пусто - встроенный синтетический план")
	outDir := flag.String("out", "", "каталог выходных файлов")
	seed := flag.Uint64("seed", 0, "зерно прогона; переопределяет seed сценария, если задано")
	runID := flag.String("run-id", "", "идентификатор прогона; переопределяет run_id сценария")
	fixed := flag.Int("fixed", 0, "постоянный интервал эмиссии, с (1, 5, 10, 15, 30); 0 - из сценария")
	printDefault := flag.Bool("print-default", false, "напечатать сценарий по умолчанию и выйти")
	flag.Parse()
	if *printDefault {
		b, err := json.MarshalIndent(sim.DefaultScenario(), "", "  ")
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(string(b))
		return
	}
	set := map[string]bool{}
	flag.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if err := run(*scenarioPath, *planPath, *outDir, *seed, set["seed"], *runID, *fixed); err != nil {
		log.Fatal(err)
	}
}

// run загружает сценарий и план, применяет переопределения из флагов,
// выполняет прогон и записывает файлы в outDir.
func run(scenarioPath, planPath, outDir string, seed uint64, seedSet bool, runID string, fixed int) error {
	if outDir == "" {
		return fmt.Errorf("flag -out is required")
	}
	sc := sim.DefaultScenario()
	if scenarioPath != "" {
		f, err := os.Open(scenarioPath)
		if err != nil {
			return err
		}
		sc, err = sim.LoadScenario(f)
		f.Close()
		if err != nil {
			return err
		}
	}
	if seedSet {
		sc.Seed = seed
	}
	if runID != "" {
		sc.RunID = runID
	}
	if fixed > 0 {
		sc.Emission.Mode, sc.Emission.FixedS = sim.EmissionFixed, fixed
	}
	var plan domain.Plan
	source := sim.PlanSourceBuiltin
	if planPath != "" {
		raw, err := os.ReadFile(planPath)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &plan); err != nil {
			return fmt.Errorf("%s: %w", planPath, err)
		}
		source = sim.PlanSourceFile
	} else {
		var err error
		if plan, err = sim.NewBuiltinPlan(sc.Builtin); err != nil {
			return err
		}
	}
	out, err := sim.Run(sc, plan, source)
	if err != nil {
		return err
	}
	if err := out.WriteDir(outDir, source == sim.PlanSourceBuiltin); err != nil {
		return err
	}
	c := out.Manifest.Counts
	fmt.Printf("run %s seed %d: vehicles %d, trips %d (completed %d, cancelled %d), truth samples %d, emitted %d, observed rows %d, duplicates %d, resent %d, buffered %d, lost %d, truth events %d (deviations %d)\n",
		sc.RunID, sc.Seed, c.Vehicles, c.Trips, c.TripsCompleted, c.TripsCancelled, c.TruthSamples, c.Emitted, c.ObservedRows,
		c.Duplicates, c.Resent, c.Buffered, c.Lost, c.TruthEvents, c.TruthDeviations)
	fmt.Printf("scenario sha256 %s, output %s\n", out.Manifest.ScenarioSHA256, outDir)
	return nil
}
