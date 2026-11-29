// Команда transitlab-e2e выполняет сквозные проверки работающего сервиса
// transitlab-api по HTTP. Подкоманды:
//
//	builtin-plan - записать встроенный синтетический план симулятора;
//	sim          - прогнать сценарий симулятора, доставить поток в API в
//	               порядке приёма, перевести рейсы в FINISHED, прочитать
//	               вердикты и ревизии, сравнить с эталоном и истиной;
//	csv          - доставить CSV профиля CTRL-RZV частями и сравнить
//	               вердикты с отчётом transitlab-eval;
//	load         - доставить поток симулятора несколькими горутинами и
//	               измерить скорость приёма;
//	snapshot     - сохранить сводку рейсов и ревизий сервиса (например, до
//	               и после перезапуска с постоянным хранилищем).
//
// Итог печатается сводкой и сохраняется в JSON (-out). Команда -
// испытательный стенд и не участвует в зачёте рейсов.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/e2e"
	"transitlab/internal/sim"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: transitlab-e2e builtin-plan|sim|csv|load|snapshot [flags]")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	switch os.Args[1] {
	case "builtin-plan":
		err = builtinPlan(os.Args[2:])
	case "sim":
		err = simCommand(ctx, os.Args[2:])
	case "csv":
		err = csvCommand(ctx, os.Args[2:])
	case "load":
		err = loadCommand(ctx, os.Args[2:])
	case "snapshot":
		err = snapshotCommand(ctx, os.Args[2:])
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "transitlab-e2e:", err)
		os.Exit(1)
	}
}

// builtinPlan записывает встроенный план симулятора на -vehicles ТС по
// -round-trips кругорейсов в файл -out (с -keep уже записанный план не
// меняется); -headway-s задаёт сдвиг начала работы соседних ТС в секундах,
// -start - начало работы первого ТС. Без
// -start план ставится относительно текущего момента (e2e.RecentPlan):
// последний рейс окончен за допуск завершения и ещё 10 минут до запуска, а
// сутки обслуживания начинаются за час до первого рейса, поэтому данные
// сквозной проверки приходят в окне автоматического пересчёта (решение
// заказчика 2) и не старше горизонта исправлений.
func builtinPlan(args []string) error {
	def := sim.DefaultScenario().Builtin
	fs := flag.NewFlagSet("builtin-plan", flag.ExitOnError)
	vehicles := fs.Int("vehicles", 2, "число ТС")
	rounds := fs.Int("round-trips", 1, "число кругорейсов на ТС")
	headway := fs.Int("headway-s", def.HeadwayS, "сдвиг начала работы соседних ТС, с")
	start := fs.String("start", "", "начало работы первого ТС, RFC 3339; пусто - план только что завершился (сутки обслуживания начинаются за час до первого рейса)")
	out := fs.String("out", "", "путь к JSON плана")
	keep := fs.Bool("keep", false, "не перезаписывать уже записанный план -out: повторный запуск стенда (пересоздание контейнеров) продолжает с тем же планом")
	_ = fs.Parse(args)
	if *out == "" {
		return fmt.Errorf("flag -out is required")
	}
	if *keep {
		if prev, err := loadPlan(*out, 0, 0); err == nil && len(prev.Trips) > 0 {
			fmt.Printf("builtin plan %s: kept %s (trips %d, service date %s)\n", prev.PlanVersion, *out, len(prev.Trips), prev.ServiceDate)
			return nil
		}
	}
	def.Vehicles, def.RoundTrips, def.HeadwayS = *vehicles, *rounds, *headway
	var p domain.Plan
	var err error
	if *start == "" {
		p, err = e2e.RecentPlan(def, time.Now(), domain.DefaultPolicy("e2e", 100).FinalizeGraceS)
	} else {
		var t0 time.Time
		if t0, err = time.Parse(time.RFC3339, *start); err != nil {
			return fmt.Errorf("flag -start: %w", err)
		}
		def.Start = t0
		p, err = sim.NewBuiltinPlan(def)
	}
	if err != nil {
		return err
	}
	fmt.Printf("builtin plan %s: trips %d, service date %s -> %s\n", p.PlanVersion, len(p.Trips), p.ServiceDate, *out)
	return writeJSON(*out, p)
}

// simCommand выполняет сценарий -scenario симулятора по плану -plan
// (пусто - встроенный план 2 ТС по 1 кругорейсу) против сервиса -url.
// Момент перевода рейсов в FINISHED - время сервера, поэтому план должен
// относиться к прошлому; в режиме брокера (409 на перевод) команда ждёт,
// пока рейсы завершит рабочий процесс приёма (-settle-quiet,
// -settle-timeout).
func simCommand(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("sim", flag.ExitOnError)
	base := connFlags(fs)
	planPath := fs.String("plan", "", "JSON плана domain.Plan; пусто - встроенный план 2 ТС по 1 кругорейсу")
	name := fs.String("scenario", e2e.ScenarioNormal, "сценарий: "+strings.Join(e2e.ScenarioNames, ", "))
	seed := fs.Uint64("seed", 7, "зерно симулятора")
	threshold := fs.Float64("threshold", 100, "порог схода политики сервиса, м")
	hold := fs.Int("hold", 15, "минимальная длительность схода политики сервиса, с")
	out := fs.String("out", "", "путь к JSON итога")
	settle := settleFlags(fs)
	failOnDiff := fs.Bool("fail-on-diff", false, "завершиться с ошибкой, если решение API отличается от эталона «вся история сразу» или нумерация ревизий рейса прерывается")
	detail := fs.String("detail", "", "путь к JSON с полными вердиктами (только для локального хранения)")
	simOut := fs.String("sim-out", "", "каталог для файлов прогона симулятора (observed.jsonl, truth_events.json и др.)")
	_ = fs.Parse(args)
	p, err := loadPlan(*planPath, 2, 1)
	if err != nil {
		return err
	}
	run, err := e2e.BuildScenario(*name, p, *seed, base.source)
	if err != nil {
		return err
	}
	run.Settle = *settle
	pol := domain.DefaultPolicy("e2e", *threshold)
	pol.TraceHoldS = *hold
	res, err := e2e.RunSim(ctx, base.client(), run, pol, nil, nil)
	if err != nil {
		return err
	}
	printSim(res)
	if *detail != "" {
		list := make([]domain.Verdict, 0, len(res.Verdicts))
		for _, t := range p.Trips {
			if v, ok := res.Verdicts[t.TripID]; ok {
				list = append(list, v)
			}
		}
		if err := writeJSON(*detail, list); err != nil {
			return err
		}
	}
	if *simOut != "" {
		if err := res.Output.WriteDir(*simOut, false); err != nil {
			return err
		}
	}
	if err := writeJSON(*out, res); err != nil {
		return err
	}
	if *failOnDiff && (len(res.ReferenceDiff) > 0 || len(res.NonContiguous) > 0) {
		return fmt.Errorf("API decisions differ from the reference for %v, non-contiguous revisions %v", res.ReferenceDiff, res.NonContiguous)
	}
	return nil
}

// csvResult - итог подкоманды csv: файл, итог доставки, рейсы с новой
// ревизией при переводе в FINISHED, итог пересчёта интервала человеком
// (если задан -recompute-reason), сводка рейсов и сравнения с отчётами
// transitlab-eval.
type csvResult struct {
	CSV            string           `json:"csv"`
	RowsPerRequest int              `json:"rows_per_request"`
	Delivery       e2e.Stats        `json:"delivery"`
	AdvanceRevised int              `json:"advance_revised"`
	Recompute      *recomputeBrief  `json:"recompute,omitempty"`
	BusMode        bool             `json:"bus_mode,omitempty"`
	Trips          []e2e.TripLine   `json:"trips"`
	Comparisons    []evalComparison `json:"comparisons"`
	NonContiguous  []string         `json:"non_contiguous_revisions"`
}

// recomputeBrief - итог пересчёта интервала человеком в подкоманде csv:
// границы и число рассмотренных и пересчитанных рейсов.
type recomputeBrief struct {
	From    time.Time `json:"from"`
	To      time.Time `json:"to"`
	Trips   int       `json:"trips"`
	Revised int       `json:"revised"`
}

// evalComparison - сравнение вердиктов API с одним отчётом transitlab-eval:
// имя отчёта, сравнения рейсов и число совпавших рейсов.
type evalComparison struct {
	Eval  string               `json:"eval"`
	Trips []e2e.TripComparison `json:"trips"`
	Equal int                  `json:"equal_trips"`
	Total int                  `json:"total_trips"`
}

// csvCommand доставляет CSV -csv частями по -rows строк в сервис -url,
// переводит рейсы в FINISHED по времени сервера, при -recompute-reason
// пересчитывает интервал всех рейсов плана ключом инженера (данные прошлых
// суток после окна автоматического пересчёта ждут пересчёта человеком,
// решение заказчика 2), читает вердикты и сравнивает их с отчётами
// transitlab-eval -eval (пути через запятую).
func csvCommand(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("csv", flag.ExitOnError)
	base := connFlags(fs)
	csvPath := fs.String("csv", "", "CSV профиля CTRL-RZV")
	evalPaths := fs.String("eval", "", "отчёты transitlab-eval для сравнения, через запятую")
	rows := fs.Int("rows", 50, "строк данных в одном запросе")
	reason := fs.String("recompute-reason", "", "после доставки пересчитать интервал всех рейсов с этой причиной ключом инженера (-ingest-key с ролью engineer); пусто - без пересчёта")
	out := fs.String("out", "", "путь к JSON итога")
	settle := settleFlags(fs)
	_ = fs.Parse(args)
	raw, err := os.ReadFile(*csvPath)
	if err != nil {
		return err
	}
	parts, err := e2e.SplitCSV(raw, *rows)
	if err != nil {
		return err
	}
	c := base.client()
	res := csvResult{CSV: filepath.Base(*csvPath), RowsPerRequest: *rows}
	if res.Delivery, err = e2e.DeliverCSV(ctx, c, base.source, parts); err != nil {
		return err
	}
	adv, err := c.AdvanceOrSettle(ctx, time.Time{}, *settle)
	if err != nil {
		return err
	}
	res.AdvanceRevised, res.BusMode = len(adv.Result.Revised), adv.BusMode
	if *reason != "" {
		if res.Recompute, err = recomputeAll(ctx, c, *reason); err != nil {
			return err
		}
	}
	outcomes, err := e2e.Collect(ctx, c)
	if err != nil {
		return err
	}
	res.Trips = e2e.Lines(outcomes)
	res.NonContiguous = e2e.RevisionsContiguous(outcomes)
	for _, path := range strings.Split(*evalPaths, ",") {
		if path == "" {
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		rep, err := e2e.ReadEvalReport(f)
		f.Close()
		if err != nil {
			return err
		}
		ec := evalComparison{Eval: filepath.Base(path), Trips: e2e.CompareEval(rep, e2e.Verdicts(outcomes))}
		ec.Total = len(ec.Trips)
		for _, cmp := range ec.Trips {
			if cmp.Equal {
				ec.Equal++
			}
		}
		res.Comparisons = append(res.Comparisons, ec)
	}
	fmt.Printf("%s: requests %d, accepted %d, duplicates %d, rejected %d, %.1f points/s\n",
		res.CSV, res.Delivery.Requests, res.Delivery.Accepted, res.Delivery.Duplicates, res.Delivery.Rejected, res.Delivery.PointsPerS)
	for _, ec := range res.Comparisons {
		fmt.Printf("  vs %s: equal %d of %d\n", ec.Eval, ec.Equal, ec.Total)
		for _, cmp := range ec.Trips {
			fmt.Printf("    %-28s equal=%-5v api: %s | eval: %s %v\n", cmp.TripID, cmp.Equal, cmp.API, cmp.Eval, cmp.Diff)
		}
	}
	return writeJSON(*out, res)
}

// recomputeAll пересчитывает ключом инженера интервал от планового начала
// первого рейса минус час до планового окончания последнего плюс час с
// причиной reason.
func recomputeAll(ctx context.Context, c *e2e.Client, reason string) (*recomputeBrief, error) {
	trips, err := c.Trips(ctx)
	if err != nil {
		return nil, err
	}
	if len(trips) == 0 {
		return nil, fmt.Errorf("recompute: the service has no trips")
	}
	from, to := trips[0].PlannedStart, trips[0].PlannedEnd
	for _, t := range trips[1:] {
		if t.PlannedStart.Before(from) {
			from = t.PlannedStart
		}
		if t.PlannedEnd.After(to) {
			to = t.PlannedEnd
		}
	}
	from, to = from.Add(-time.Hour).UTC(), to.Add(time.Hour).UTC()
	r, err := c.RecomputeRange(ctx, from, to, reason)
	if err != nil {
		return nil, err
	}
	return &recomputeBrief{From: from, To: to, Trips: len(r.Trips), Revised: len(r.Revised)}, nil
}

// loadResult - итог подкоманды load: план, число ТС и рейсов, горутины,
// счётчики симулятора, итог доставки, распределение итогов рейсов после
// перевода в FINISHED, время чтения итогов и описание машины клиента.
type loadResult struct {
	PlanVersion string         `json:"plan_version"`
	Vehicles    int            `json:"vehicles"`
	Trips       int            `json:"trips"`
	Workers     int            `json:"workers"`
	Seed        uint64         `json:"seed"`
	Emission    string         `json:"emission"`
	SimCounts   sim.Counts     `json:"sim_counts"`
	SimS        float64        `json:"sim_s"`
	Delivery    e2e.Stats      `json:"delivery"`
	Results     map[string]int `json:"results"`
	CollectS    float64        `json:"collect_s"`
	Client      string         `json:"client"`
}

// loadCommand прогоняет симулятор по плану -plan (все рейсы, эмиссия
// Uniform[5,30] с), доставляет поток -workers горутинами (ТС закреплено за
// горутиной) в сервис -url, затем переводит рейсы в FINISHED и считает
// итоги. Сервис должен быть запущен с тем же планом.
func loadCommand(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("load", flag.ExitOnError)
	base := connFlags(fs)
	planPath := fs.String("plan", "", "JSON плана domain.Plan, с которым запущен сервис")
	workers := fs.Int("workers", 32, "число параллельных отправителей")
	seed := fs.Uint64("seed", 11, "зерно симулятора")
	out := fs.String("out", "", "путь к JSON итога")
	settle := settleFlags(fs)
	_ = fs.Parse(args)
	p, err := loadPlan(*planPath, 0, 0)
	if err != nil {
		return err
	}
	sc := sim.DefaultScenario()
	sc.RunID, sc.Seed = "load", *seed
	start := time.Now()
	output, err := sim.Run(sc, p, sim.PlanSourceFile)
	if err != nil {
		return err
	}
	res := loadResult{PlanVersion: p.PlanVersion, Trips: len(p.Trips), Workers: *workers, Seed: *seed,
		Emission:  fmt.Sprintf("%s %d-%d s", sc.Emission.Mode, sc.Emission.MinS, sc.Emission.MaxS),
		SimCounts: output.Manifest.Counts, SimS: time.Since(start).Seconds(), Results: map[string]int{},
		Client: fmt.Sprintf("%s/%s, %d CPU", runtime.GOOS, runtime.GOARCH, runtime.NumCPU())}
	res.Vehicles = output.Manifest.Counts.Vehicles
	batches, err := e2e.FromDeliveries(output.Deliveries, e2e.DefaultBatchWindow, 0)
	if err != nil {
		return err
	}
	output = nil
	c := base.client()
	if res.Delivery, err = e2e.DeliverParallel(ctx, c, base.source, batches, *workers); err != nil {
		return err
	}
	if _, err := c.AdvanceOrSettle(ctx, time.Time{}, *settle); err != nil {
		return err
	}
	start = time.Now()
	trips, err := c.Trips(ctx)
	if err != nil {
		return err
	}
	for _, t := range trips {
		res.Results[string(t.Lifecycle)+"/"+string(t.Result)]++
	}
	res.CollectS = time.Since(start).Seconds()
	d := res.Delivery
	fmt.Printf("load: vehicles %d, trips %d, workers %d: requests %d, points %d, accepted %d, duplicates %d, rejected %d in %.1f s = %.0f points/s; results %v\n",
		res.Vehicles, res.Trips, res.Workers, d.Requests, d.Points, d.Accepted, d.Duplicates, d.Rejected, d.ElapsedS, d.PointsPerS, res.Results)
	return writeJSON(*out, res)
}

// snapshotCommand читает через API сводку всех рейсов с историей ревизий и
// сохраняет её в -out.
func snapshotCommand(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("snapshot", flag.ExitOnError)
	base := connFlags(fs)
	out := fs.String("out", "", "путь к JSON сводки")
	_ = fs.Parse(args)
	outcomes, err := e2e.Collect(ctx, base.client())
	if err != nil {
		return err
	}
	lines := e2e.Lines(outcomes)
	results := map[string]int{}
	for _, l := range lines {
		results[l.Lifecycle+"/"+string(l.Result)]++
	}
	fmt.Printf("snapshot: trips %d, results %v\n", len(lines), results)
	return writeJSON(*out, lines)
}

// settleFlags регистрирует флаги ожидания завершения рейсов рабочим
// процессом в режиме брокера (сервис отвечает 409 на перевод рейсов в
// FINISHED): -settle-quiet и -settle-timeout.
func settleFlags(fs *flag.FlagSet) *e2e.Settle {
	s := &e2e.Settle{}
	fs.DurationVar(&s.Quiet, "settle-quiet", e2e.DefaultSettleQuiet, "режим брокера: сколько состояние всех рейсов не должно меняться после их завершения рабочим процессом")
	fs.DurationVar(&s.Timeout, "settle-timeout", e2e.DefaultSettleTimeout, "режим брокера: предельное время ожидания завершения рейсов рабочим процессом")
	return s
}

// connFlags регистрирует флаги подключения -url, -key (или переменная
// TRANSITLAB_E2E_KEY), -ingest-key (или TRANSITLAB_E2E_INGEST_KEY) и
// -source в наборе fs. Ключи не берутся из окружения как значения по
// умолчанию флагов: справка печатает значения по умолчанию, и ключ попал бы
// в stderr; окружение читает client.
func connFlags(fs *flag.FlagSet) *connValues {
	v := &connValues{}
	fs.StringVar(&v.url, "url", "http://127.0.0.1:8080", "базовый адрес transitlab-api")
	fs.StringVar(&v.key, "key", "", "ключ доступа с ролью dispatcher (завершение рейсов, чтение); пусто - переменная TRANSITLAB_E2E_KEY")
	fs.StringVar(&v.ingestKey, "ingest-key", "", "ключ приёма телематики с ролью ingest (закреплён за -source) или engineer; пусто - переменная TRANSITLAB_E2E_INGEST_KEY, без неё -key")
	fs.StringVar(&v.source, "source", "sim", "source_id телематики")
	return v
}

// connValues - разобранные параметры подключения.
type connValues struct {
	url, key, ingestKey, source string
}

// client возвращает клиент API по параметрам подключения; незаданные ключи
// берутся из TRANSITLAB_E2E_KEY и TRANSITLAB_E2E_INGEST_KEY.
func (v *connValues) client() *e2e.Client {
	key, ingest := v.key, v.ingestKey
	if key == "" {
		key = os.Getenv("TRANSITLAB_E2E_KEY")
	}
	if ingest == "" {
		ingest = os.Getenv("TRANSITLAB_E2E_INGEST_KEY")
	}
	c := e2e.NewClient(v.url, key)
	c.IngestKey = ingest
	return c
}

// loadPlan читает план из path; пустой path при vehicles > 0 даёт
// встроенный план vehicles ТС по rounds кругорейсов. Ошибка возвращается
// при пустом path без встроенного плана и при ошибке чтения.
func loadPlan(path string, vehicles, rounds int) (domain.Plan, error) {
	if path == "" {
		if vehicles <= 0 {
			return domain.Plan{}, fmt.Errorf("flag -plan is required")
		}
		return e2e.BuiltinPlan(vehicles, rounds)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return domain.Plan{}, err
	}
	var p domain.Plan
	if err := json.Unmarshal(raw, &p); err != nil {
		return domain.Plan{}, fmt.Errorf("%s: %w", path, err)
	}
	return p, nil
}

// printSim печатает сводку сквозного прогона.
func printSim(r e2e.SimResult) {
	d := r.Delivery
	fmt.Printf("%s (%s, seed %d): requests %d, points %d, accepted %d, duplicates %d, conflicts %d, rejected %d, %.0f points/s\n",
		r.Name, r.PlanVersion, r.Seed, d.Requests, d.Points, d.Accepted, d.Duplicates, d.Conflicts, d.Rejected, d.PointsPerS)
	for _, l := range r.Trips {
		fmt.Printf("  %-28s %s/%s %s A=%s B=%s C=%s dev=%d revisions=%d [%s] expected %s\n",
			l.TripID, l.Lifecycle, l.Status, l.Result, l.A, l.B, l.C, l.Deviations, l.Revisions, l.Reasons, r.Expected[l.TripID])
	}
	fmt.Printf("  expected mismatch %v, reference diff %v, non-contiguous %v; qa tp %d fp %d fn %d\n",
		r.ExpectedMismatch, r.ReferenceDiff, r.NonContiguous, r.QA.TP, r.QA.FP, r.QA.FN)
}

// writeJSON записывает v с отступами в path; пустой path - ничего не
// записывается.
func writeJSON(path string, v any) error {
	if path == "" {
		return nil
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}
