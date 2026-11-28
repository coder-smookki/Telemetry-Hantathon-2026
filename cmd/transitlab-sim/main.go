// Команда transitlab-sim выполняет воспроизводимый прогон симулятора
// телематики и записывает в каталог -out наблюдаемый поток observed.jsonl,
// истинную траекторию truth_trajectory.csv, истинные события
// truth_events.json, истинные вхождения остановок truth_stops.json и
// манифест manifest.json; для встроенного плана также plan.json. Сценарий
// задаётся JSON-файлом -scenario поверх настроек по умолчанию, план -
// файлом domain.Plan (-plan) или встроенным синтетическим планом (-start
// задаёт его начало, now - ближайшую минуту с запасом на предварительный
// прогон). С -stream поток доставок отправляется в HTTP API (POST
// /api/v1/telemetry) в реальном (-speed 1) или ускоренном времени с
// офлайн-буфером и досылкой при сбоях API; ключ доступа читается из файла
// -api-key-file или переменной окружения TRANSITLAB_API_KEY и не
// передаётся аргументом. Симулятор - испытательный стенд и не участвует в
// зачёте рейсов.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/sim"
)

// envAPIKey - переменная окружения с ключом доступа к API.
const envAPIKey = "TRANSITLAB_API_KEY"

// startLeadS - запас в секундах до начала встроенного плана при -start now
// сверх предварительного прогона, чтобы первая точка не оказалась в прошлом.
const startLeadS = 60

// options - параметры запуска: файлы сценария и плана, каталог вывода,
// переопределения зерна, идентификатора прогона, интервала эмиссии и
// начала встроенного плана, настройки отправки в API.
type options struct {
	scenarioPath string
	planPath     string
	outDir       string
	seed         uint64
	seedSet      bool
	runID        string
	fixed        int
	start        string
	stream       streamOptions
}

// streamOptions - параметры отправки в API: адрес, файл ключа, источник,
// темп, привязка к системным часам, размер пачки, ожидание готовности,
// срок досылки и файл отчёта отправки.
type streamOptions struct {
	url          string
	keyFile      string
	sourceID     string
	speed        float64
	wallClock    bool
	maxBatch     int
	waitReady    time.Duration
	drainTimeout time.Duration
	reportPath   string
}

func main() {
	var o options
	flag.StringVar(&o.scenarioPath, "scenario", "", "JSON сценария; пусто - настройки по умолчанию")
	flag.StringVar(&o.planPath, "plan", "", "JSON плана domain.Plan; пусто - встроенный синтетический план")
	flag.StringVar(&o.outDir, "out", "", "каталог выходных файлов; можно не задавать при -stream")
	flag.Uint64Var(&o.seed, "seed", 0, "зерно прогона; переопределяет seed сценария, если задано")
	flag.StringVar(&o.runID, "run-id", "", "идентификатор прогона; переопределяет run_id сценария")
	flag.IntVar(&o.fixed, "fixed", 0, "постоянный интервал эмиссии, с (1, 5, 10, 15, 30); 0 - из сценария")
	flag.StringVar(&o.start, "start", "", "начало встроенного плана: RFC 3339 или now; пусто - из сценария")
	flag.StringVar(&o.stream.url, "stream", "", "базовый адрес API для отправки потока, например http://127.0.0.1:8080")
	flag.StringVar(&o.stream.keyFile, "api-key-file", "", "файл с ключом доступа роли ingest; пусто - переменная окружения "+envAPIKey)
	flag.StringVar(&o.stream.sourceID, "source-id", "", "source_id пачек; пусто - источник ключа")
	flag.Float64Var(&o.stream.speed, "speed", 1, "темп отправки: 1 - реальное время, 10 - в 10 раз быстрее, 0 - без ожидания")
	flag.BoolVar(&o.stream.wallClock, "wall-clock", false, "отправлять каждую доставку, когда системное время достигнет её received_at (только -speed 1)")
	flag.IntVar(&o.stream.maxBatch, "max-batch", sim.DefaultStreamBatch, "наибольшее число точек в одном запросе")
	flag.DurationVar(&o.stream.waitReady, "wait-ready", 0, "ждать готовности API (/readyz) перед отправкой не дольше этого срока; 0 - не ждать")
	flag.DurationVar(&o.stream.drainTimeout, "drain-timeout", sim.DefaultDrainTimeout, "срок досылки накопленных точек после последней доставки")
	flag.StringVar(&o.stream.reportPath, "stream-report", "", "JSON-файл итога отправки")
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
	flag.Visit(func(f *flag.Flag) { o.seedSet = o.seedSet || f.Name == "seed" })
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, o, time.Now); err != nil {
		log.Fatal(err)
	}
}

// startTime разбирает значение -start: RFC 3339 или now - ближайшая целая
// минута после now() плюс предварительный прогон preRollS и запас
// startLeadS секунд.
func startTime(value string, now func() time.Time, preRollS int) (time.Time, error) {
	if value == "now" {
		t := now().UTC().Add(time.Duration(preRollS+startLeadS) * time.Second)
		return t.Truncate(time.Minute).Add(time.Minute), nil
	}
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("flag -start: %w", err)
	}
	return t.UTC(), nil
}

// apiKey возвращает ключ доступа из файла path (пробелы по краям
// отбрасываются) или из переменной окружения envAPIKey.
func apiKey(path string) (string, error) {
	if path == "" {
		if k := strings.TrimSpace(os.Getenv(envAPIKey)); k != "" {
			return k, nil
		}
		return "", fmt.Errorf("API key is required: -api-key-file or %s", envAPIKey)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	k := strings.TrimSpace(string(b))
	if k == "" {
		return "", fmt.Errorf("API key file %s is empty", path)
	}
	return k, nil
}

// run загружает сценарий и план, применяет переопределения из флагов,
// выполняет прогон, записывает файлы в outDir и при заданном адресе
// отправляет поток в API.
func run(ctx context.Context, o options, now func() time.Time) error {
	if o.outDir == "" && o.stream.url == "" {
		return errors.New("flag -out or -stream is required")
	}
	sc := sim.DefaultScenario()
	if o.scenarioPath != "" {
		f, err := os.Open(o.scenarioPath)
		if err != nil {
			return err
		}
		sc, err = sim.LoadScenario(f)
		f.Close()
		if err != nil {
			return err
		}
	}
	if o.seedSet {
		sc.Seed = o.seed
	}
	if o.runID != "" {
		sc.RunID = o.runID
	}
	if o.fixed > 0 {
		sc.Emission.Mode, sc.Emission.FixedS = sim.EmissionFixed, o.fixed
	}
	if o.start != "" {
		if o.planPath != "" {
			return errors.New("flag -start applies only to the builtin plan")
		}
		t, err := startTime(o.start, now, sc.Physics.PreRollS)
		if err != nil {
			return err
		}
		sc.Builtin.Start = t
	}
	var plan domain.Plan
	source := sim.PlanSourceBuiltin
	if o.planPath != "" {
		raw, err := os.ReadFile(o.planPath)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &plan); err != nil {
			return fmt.Errorf("%s: %w", o.planPath, err)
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
	c := out.Manifest.Counts
	if o.outDir != "" {
		if err := out.WriteDir(o.outDir, source == sim.PlanSourceBuiltin); err != nil {
			return err
		}
		fmt.Printf("scenario sha256 %s, output %s\n", out.Manifest.ScenarioSHA256, o.outDir)
	}
	fmt.Printf("run %s seed %d: vehicles %d, trips %d (completed %d, cancelled %d), truth samples %d, emitted %d, observed rows %d, duplicates %d, resent %d, buffered %d, lost %d, truth events %d (deviations %d), stop occurrences %d (visited %d)\n",
		sc.RunID, sc.Seed, c.Vehicles, c.Trips, c.TripsCompleted, c.TripsCancelled, c.TruthSamples, c.Emitted, c.ObservedRows,
		c.Duplicates, c.Resent, c.Buffered, c.Lost, c.TruthEvents, c.TruthDeviations, c.TruthStops, c.TruthStopVisits)
	if o.stream.url == "" {
		return nil
	}
	return stream(ctx, o.stream, sc, out)
}

// stream отправляет доставки прогона out в API по настройкам so с
// офлайн-буфером сценария sc, печатает итог и сохраняет его в JSON.
func stream(ctx context.Context, so streamOptions, sc sim.Scenario, out *sim.Output) error {
	key, err := apiKey(so.keyFile)
	if err != nil {
		return err
	}
	if so.waitReady > 0 {
		if err := sim.WaitReady(ctx, so.url, nil, nil, so.waitReady); err != nil {
			return err
		}
	}
	progress := func(st sim.StreamStats) {
		fmt.Fprintf(os.Stderr, "stream: sent %d of %d, accepted %d, buffered %d, lost %d, outages %d, lag p95 %.2f s\n",
			st.Sent, st.Deliveries, st.Accepted, st.Buffered, st.Lost(), st.Outages, st.LagP95S)
	}
	st, err := sim.Stream(ctx, out.Deliveries, sim.StreamConfig{BaseURL: so.url, APIKey: key, SourceID: so.sourceID, Speed: so.speed,
		WallClock: so.wallClock, MaxBatch: so.maxBatch, Buffer: sc.Buffer, DrainTimeout: so.drainTimeout, Seed: sc.Seed, Progress: progress})
	fmt.Printf("stream %s: deliveries %d, requests %d (failed %d), sent %d (backfilled %d), accepted %d, duplicates %d, conflicts %d, rejected %d, outages %d, buffered %d, lost %d, unsent %d, lag p50/p95/max %.3f/%.3f/%.3f s, elapsed %.1f s, %.0f points/s\n",
		so.url, st.Deliveries, st.Requests, st.FailedRequests, st.Sent, st.Backfilled, st.Accepted, st.Duplicates, st.Conflicts, st.Rejected,
		st.Outages, st.Buffered, st.Lost(), st.Unsent, st.LagP50S, st.LagP95S, st.LagMaxS, st.ElapsedS, st.PointsPerS)
	if so.reportPath != "" {
		b, merr := json.MarshalIndent(st, "", "  ")
		if merr != nil {
			return merr
		}
		if werr := os.WriteFile(so.reportPath, append(b, '\n'), 0o644); werr != nil {
			return werr
		}
	}
	return err
}
