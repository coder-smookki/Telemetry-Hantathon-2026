// Команда transitlab-qa сравнивает обнаруженные события OFF_ROUTE и
// результаты проверки остановок с истиной симулятора. Для сходов печатает
// точность, полноту, F1, ложные срабатывания на 100 рейсов, ошибки границ и
// доверительные интервалы при порогах IoU 0,3 и 0,5 (стр. 52 и 67
// спецификации) с разбивкой по интервалу передачи и длительности; для
// остановок - совпадение статусов с истинным посещением по радиусу и
// ошибку времени посещения. Обнаружения читаются из JSON вердикта,
// результата контроля трассы или отчёта transitlab-eval (-detected); без
// него при заданном плане (-plan) команда сама выполняет базовый контроль
// трассы и остановок ядра по observed.jsonl или воспроизводит поток в ядре
// (-engine) и может сохранить результат (-detected-out). Отчёт сохраняется
// в JSON (-out).
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"transitlab/internal/domain"
	"transitlab/internal/qa"
)

// report - JSON-отчёт команды: оценка сходов и оценка остановок (nil, если
// истина остановок не задана).
type report struct {
	Deviations qa.Report      `json:"deviations"`
	Stops      *qa.StopReport `json:"stops"`
}

// inputs - пути входных и выходных файлов команды, режим подтверждения
// схода базового контроля и ядра (confirm; пусто - режим политики по
// умолчанию) и JSON с полями политики поверх политики по умолчанию
// (policyJSON; пусто - без изменений), например правило схода волны 5 для
// сравнения с правилом исследования точности.
type inputs struct {
	truth, truthStops, observed, detected, plan, detectedOut, out, policyJSON string
	confirm                                                                   domain.TraceConfirmMode
}

func main() {
	var in inputs
	flag.StringVar(&in.truth, "truth", "", "truth_events.json симулятора")
	flag.StringVar(&in.truthStops, "truth-stops", "", "truth_stops.json симулятора; пусто - файл рядом с -truth, если есть; none - без оценки остановок")
	flag.StringVar(&in.observed, "observed", "", "observed.jsonl симулятора")
	flag.StringVar(&in.detected, "detected", "", "JSON с событиями OFF_ROUTE и остановками (вердикт, контроль трассы, отчёт transitlab-eval)")
	flag.StringVar(&in.plan, "plan", "", "JSON плана domain.Plan для базового контроля, если -detected не задан")
	flag.StringVar(&in.detectedOut, "detected-out", "", "путь для сохранения результата базового контроля или воспроизведения в ядре")
	flag.StringVar(&in.out, "out", "", "путь к JSON-отчёту")
	useEngine := flag.Bool("engine", false, "воспроизвести поток в ядре (engine) в порядке приёма и сравнить с отсортированным эталоном")
	threshold := flag.Float64("threshold", 100, "порог схода базового контроля, м")
	hold := flag.Int("hold", 15, "минимальная длительность схода базового контроля, с")
	minIoU := flag.Float64("min-iou", qa.DefaultMinIoU, "основной порог IoU сопоставления сходов")
	reportIoU := flag.String("report-iou", "0.3,0.5", "пороги IoU сводки через запятую")
	trips := flag.Int("trips", 0, "число рейсов для нормировки ложных срабатываний; 0 - по истине")
	minDuration := flag.Float64("min-duration", 0, "минимальная длительность истинного схода, с: более короткий пропуск не считается FN")
	confirm := flag.String("confirm-mode", "", "режим подтверждения схода: INTERPOLATED_SPAN (по умолчанию, правило исследования точности), OBSERVED_SPAN (по наблюдённой длительности) или ESTIMATED_DURATION (по оценке длительности)")
	flag.StringVar(&in.policyJSON, "policy-json", "", "JSON с полями domain.Policy поверх политики по умолчанию с -threshold, -hold и -confirm-mode (например, правило схода волны 5)")
	flag.Parse()
	switch m := domain.TraceConfirmMode(*confirm); m {
	case "", domain.ConfirmObservedSpan, domain.ConfirmEstimatedDuration, domain.ConfirmInterpolatedSpan:
		in.confirm = m
	default:
		log.Fatalf("flag -confirm-mode: %q is not INTERPOLATED_SPAN, OBSERVED_SPAN or ESTIMATED_DURATION", *confirm)
	}
	taus, err := parseIoU(*reportIoU)
	if err != nil {
		log.Fatal(err)
	}
	cfg := qa.Config{MinIoU: *minIoU, ReportIoU: taus, Trips: *trips, MinDurationS: *minDuration}
	if err := run(in, *threshold, *hold, *useEngine, cfg); err != nil {
		log.Fatal(err)
	}
}

// qaPolicy возвращает политику базового контроля и ядра: политика по
// умолчанию с порогом threshold и удержанием hold, режим подтверждения
// in.confirm и поля из JSON in.policyJSON (неизвестное поле - ошибка).
func qaPolicy(in inputs, threshold float64, hold int) (domain.Policy, error) {
	pol := domain.DefaultPolicy("sim-qa", threshold)
	pol.TraceHoldS = hold
	if in.confirm != "" {
		pol.TraceConfirmMode = in.confirm
	}
	if in.policyJSON == "" {
		return pol, nil
	}
	raw, err := os.ReadFile(in.policyJSON)
	if err != nil {
		return pol, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&pol); err != nil {
		return pol, fmt.Errorf("%s: %w", in.policyJSON, err)
	}
	return pol, nil
}

// parseIoU разбирает список порогов IoU через запятую; каждый порог в (0, 1].
func parseIoU(s string) ([]float64, error) {
	var out []float64
	for _, part := range strings.Split(s, ",") {
		if part = strings.TrimSpace(part); part == "" {
			continue
		}
		v, err := strconv.ParseFloat(part, 64)
		if err != nil || v <= 0 || v > 1 {
			return nil, fmt.Errorf("flag -report-iou: %q is not a threshold in (0, 1]", part)
		}
		out = append(out, v)
	}
	return out, nil
}

// truthStopsPath возвращает путь истины остановок: явный путь, файл
// truth_stops.json рядом с truth, если он существует, или пусто (none или
// файла нет).
func truthStopsPath(explicit, truth string) string {
	switch explicit {
	case "none":
		return ""
	case "":
		p := filepath.Join(filepath.Dir(truth), "truth_stops.json")
		if _, err := os.Stat(p); err == nil {
			return p
		}
		return ""
	}
	return explicit
}

// run читает входные файлы, получает обнаружения из файла, базового
// контроля или воспроизведения в ядре, выполняет оценку сходов и
// остановок, печатает сводку и сохраняет отчёт.
func run(in inputs, threshold float64, hold int, useEngine bool, cfg qa.Config) error {
	if in.truth == "" || in.observed == "" {
		return errors.New("flags -truth and -observed are required")
	}
	if in.detected == "" && in.plan == "" {
		return errors.New("either -detected or -plan is required")
	}
	tf, err := os.Open(in.truth)
	if err != nil {
		return err
	}
	truth, err := qa.ReadTruth(tf)
	tf.Close()
	if err != nil {
		return err
	}
	of, err := os.Open(in.observed)
	if err != nil {
		return err
	}
	rows, err := qa.ReadObserved(of)
	of.Close()
	if err != nil {
		return err
	}
	stopCfg := qa.DefaultStopConfig()
	var raw []byte
	if in.detected != "" {
		if raw, err = os.ReadFile(in.detected); err != nil {
			return err
		}
	} else {
		pb, err := os.ReadFile(in.plan)
		if err != nil {
			return err
		}
		var plan domain.Plan
		if err := json.Unmarshal(pb, &plan); err != nil {
			return fmt.Errorf("%s: %w", in.plan, err)
		}
		pol, err := qaPolicy(in, threshold, hold)
		if err != nil {
			return err
		}
		stopCfg = qa.StopConfig{EarlyToleranceS: pol.EarlyToleranceS, LateToleranceS: pol.LateToleranceS}
		var doc any
		if useEngine {
			got, err := replay(plan, rows, pol, replayReceived)
			if err != nil {
				return err
			}
			ref, err := replay(plan, rows, pol, replaySorted)
			if err != nil {
				return err
			}
			printReplay(got, ref)
			doc = got
		} else if doc, err = detect(plan, rows, pol); err != nil {
			return err
		}
		if raw, err = json.MarshalIndent(doc, "", "  "); err != nil {
			return err
		}
		if in.detectedOut != "" {
			if err := os.WriteFile(in.detectedOut, raw, 0o644); err != nil {
				return err
			}
		}
	}
	dets, err := qa.ParseDetections(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	rep := report{Deviations: qa.Evaluate(truth, dets, qa.ObservedTimes(rows), cfg)}
	printReport(rep.Deviations)
	if p := truthStopsPath(in.truthStops, in.truth); p != "" {
		sr, err := evaluateStops(p, raw, stopCfg)
		if err != nil {
			return err
		}
		rep.Stops = &sr
		printStops(sr)
	}
	if in.out == "" {
		return nil
	}
	b, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(in.out, append(b, '\n'), 0o644)
}

// evaluateStops читает истину остановок из path и результаты проверки из
// документа raw и сравнивает их с допусками cfg.
func evaluateStops(path string, raw []byte, cfg qa.StopConfig) (qa.StopReport, error) {
	f, err := os.Open(path)
	if err != nil {
		return qa.StopReport{}, err
	}
	defer f.Close()
	truth, err := qa.ReadTruthStops(f)
	if err != nil {
		return qa.StopReport{}, err
	}
	visits, err := qa.ParseStopVisits(bytes.NewReader(raw))
	if err != nil {
		return qa.StopReport{}, err
	}
	return qa.EvaluateStops(truth, visits, cfg), nil
}

// printReplay печатает сводку воспроизведения в ядре: пачки, приём,
// ревизии, смены итога и расхождения с отсортированным эталоном.
func printReplay(got, ref engineDoc) {
	revs := 0
	for _, n := range got.Revisions {
		revs += n
	}
	diffs := compareReplays(got, ref)
	fmt.Printf("engine replay: batches %d, accepted %d, duplicates %d, conflicts %d, rejected %d, trips %d, revisions %d, result changes %d (between FINAL revisions %d)\n",
		got.Batches, got.Accepted, got.Duplicate, got.Conflicts, got.Rejected, len(got.Verdicts), revs, got.Changes, got.FinalChanges)
	fmt.Printf("sorted reference: accepted %d, trips %d; final verdict mismatches %d\n", ref.Accepted, len(ref.Verdicts), len(diffs))
	for _, d := range diffs {
		fmt.Println("  mismatch", d)
	}
}

// num форматирует необязательное значение метрики; nil печатается как n/a.
func num(p *float64, prec int) string {
	if p == nil {
		return "n/a"
	}
	return fmt.Sprintf("%.*f", prec, *p)
}

// ci форматирует доверительный интервал; nil печатается как n/a.
func ci(p *[2]float64) string {
	if p == nil {
		return "n/a"
	}
	return fmt.Sprintf("[%.3f, %.3f]", p[0], p[1])
}

// printReport печатает сводку оценки сходов при каждом пороге IoU и
// разбивки основного порога.
func printReport(r qa.Report) {
	m := r.Overall
	fmt.Printf("trips %d, detections %d, truth deviations %d (observable %d, unobservable %d, short unmatched %d)\n", r.Trips, r.Detections, m.Truth, m.Observable, m.Unobservable, m.Short)
	for _, th := range r.Thresholds {
		t := th.Overall
		fmt.Printf("IoU >= %.2f: TP %d FP %d FN %d | precision %s recall %s F1 %s | FP/100 trips %s, trips with FP %d | split %d merged %d | FP reasons %v\n",
			th.MinIoU, t.TP, t.FP, t.FN, num(t.Precision, 3), num(t.Recall, 3), num(t.F1, 3), num(th.FPPer100Trips, 2), th.TripsWithFP,
			th.SplitDetections, th.MergedTruths, th.FPByReason)
		fmt.Printf("  MAE start %s s, end %s s, duration %s s, max distance %s m\n", num(t.StartMAES, 1), num(t.EndMAES, 1), num(t.DurationMAES, 1), num(t.MaxDistMAEM, 1))
	}
	if r.CI95 != nil {
		fmt.Printf("bootstrap by trips at IoU >= %.2f (%d reps, seed %d): precision %s recall %s F1 %s\n", r.MinIoU, r.CI95.Reps, r.CI95.Seed,
			ci(r.CI95.Precision), ci(r.CI95.Recall), ci(r.CI95.F1))
	}
	for _, group := range []struct {
		name string
		s    []qa.Stratum
	}{{"interval", r.ByInterval}, {"duration", r.ByDuration}} {
		for _, s := range group.s {
			fmt.Printf("  %-8s %-8s truth %3d obs %3d unobs %3d short %3d TP %3d FP %3d FN %3d precision %s recall %s F1 %s\n",
				group.name, s.Bin, s.Truth, s.Observable, s.Unobservable, s.Short, s.TP, s.FP, s.FN, num(s.Precision, 3), num(s.Recall, 3), num(s.F1, 3))
		}
	}
}

// printStops печатает сводку оценки остановок: все вхождения, КП,
// начальные остановки и прибытия.
func printStops(r qa.StopReport) {
	for _, g := range []struct {
		name string
		m    qa.StopMetrics
	}{{"stops", r.All}, {"checkpoints", r.Checkpoints}, {"origins", r.Origins}, {"arrivals", r.Arrivals}} {
		m := g.m
		fmt.Printf("%-11s %4d (with result %d, undecided %d): status accuracy %s (decided %s), visit precision %s recall %s, timing n %d mean %s s MAE %s s p95 %s s max %s s\n",
			g.name, m.Stops, m.WithRecord, m.Undecided, num(m.StatusAccuracy, 3), num(m.DecidedAccuracy, 3), num(m.VisitPrecision, 3), num(m.VisitRecall, 3),
			m.TimingN, num(m.TimingMeanS, 1), num(m.TimingMAES, 1), num(m.TimingP95AbsS, 1), num(m.TimingMaxAbsS, 1))
	}
	fmt.Printf("stop status mismatches %d, confusion %v\n", len(r.Mismatches), r.Confusion)
}
