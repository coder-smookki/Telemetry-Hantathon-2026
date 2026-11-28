// Команда transitlab-qa сравнивает обнаруженные события OFF_ROUTE с истиной
// симулятора и печатает точность, полноту, F1, ложные срабатывания на 100
// рейсов и ошибки границ с разбивкой по интервалу передачи и длительности.
// Обнаружения читаются из JSON вердикта, результата контроля трассы или
// отчёта transitlab-eval (-detected); без него при заданном плане (-plan)
// команда сама выполняет базовый контроль трассы ядра по observed.jsonl и
// может сохранить его результат (-detected-out). Отчёт сохраняется в JSON (-out).
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"

	"transitlab/internal/domain"
	"transitlab/internal/qa"
)

func main() {
	truthPath := flag.String("truth", "", "truth_events.json симулятора")
	observedPath := flag.String("observed", "", "observed.jsonl симулятора")
	detectedPath := flag.String("detected", "", "JSON с событиями OFF_ROUTE (вердикт, контроль трассы, отчёт transitlab-eval)")
	planPath := flag.String("plan", "", "JSON плана domain.Plan для базового контроля трассы, если -detected не задан")
	detectedOut := flag.String("detected-out", "", "путь для сохранения результата контроля трассы или воспроизведения в ядре")
	useEngine := flag.Bool("engine", false, "воспроизвести поток в ядре (engine) в порядке приёма и сравнить с отсортированным эталоном")
	threshold := flag.Float64("threshold", 100, "порог схода базового контроля, м")
	hold := flag.Int("hold", 15, "минимальная длительность схода базового контроля, с")
	minIoU := flag.Float64("min-iou", qa.DefaultMinIoU, "минимальное IoU для сопоставления")
	trips := flag.Int("trips", 0, "число рейсов для нормировки ложных срабатываний; 0 - по истине")
	minDuration := flag.Float64("min-duration", 0, "минимальная длительность истинного схода, с: более короткий пропуск не считается FN")
	out := flag.String("out", "", "путь к JSON-отчёту")
	flag.Parse()
	cfg := qa.Config{MinIoU: *minIoU, Trips: *trips, MinDurationS: *minDuration}
	if err := run(*truthPath, *observedPath, *detectedPath, *planPath, *detectedOut, *threshold, *hold, *useEngine, cfg, *out); err != nil {
		log.Fatal(err)
	}
}

// run читает входные файлы, получает обнаружения из файла или базового
// контроля трассы, выполняет оценку, печатает сводку и сохраняет отчёт.
func run(truthPath, observedPath, detectedPath, planPath, detectedOut string, threshold float64, hold int, useEngine bool, cfg qa.Config, out string) error {
	if truthPath == "" || observedPath == "" {
		return fmt.Errorf("flags -truth and -observed are required")
	}
	if detectedPath == "" && planPath == "" {
		return fmt.Errorf("either -detected or -plan is required")
	}
	tf, err := os.Open(truthPath)
	if err != nil {
		return err
	}
	truth, err := qa.ReadTruth(tf)
	tf.Close()
	if err != nil {
		return err
	}
	of, err := os.Open(observedPath)
	if err != nil {
		return err
	}
	rows, err := qa.ReadObserved(of)
	of.Close()
	if err != nil {
		return err
	}
	var raw []byte
	if detectedPath != "" {
		if raw, err = os.ReadFile(detectedPath); err != nil {
			return err
		}
	} else {
		pb, err := os.ReadFile(planPath)
		if err != nil {
			return err
		}
		var plan domain.Plan
		if err := json.Unmarshal(pb, &plan); err != nil {
			return fmt.Errorf("%s: %w", planPath, err)
		}
		pol := domain.DefaultPolicy("sim-qa", threshold)
		pol.TraceHoldS = hold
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
		if detectedOut != "" {
			if err := os.WriteFile(detectedOut, raw, 0o644); err != nil {
				return err
			}
		}
	}
	dets, err := qa.ParseDetections(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	rep := qa.Evaluate(truth, dets, qa.ObservedTimes(rows), cfg)
	printReport(rep)
	if out != "" {
		b, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			return err
		}
		return os.WriteFile(out, append(b, '\n'), 0o644)
	}
	return nil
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

// printReport печатает сводку оценки и разбивки.
func printReport(r qa.Report) {
	m := r.Overall
	fmt.Printf("trips %d, detections %d, truth deviations %d (observable %d, unobservable %d, short unmatched %d)\n", r.Trips, r.Detections, m.Truth, m.Observable, m.Unobservable, m.Short)
	fmt.Printf("TP %d FP %d FN %d | precision %s recall %s F1 %s | FP/100 trips %s | split %d merged %d | FP reasons %v\n",
		m.TP, m.FP, m.FN, num(m.Precision, 3), num(m.Recall, 3), num(m.F1, 3), num(r.FPPer100Trips, 2), r.SplitDetections, r.MergedTruths, r.FPByReason)
	fmt.Printf("MAE start %s s, end %s s, max distance %s m\n", num(m.StartMAES, 1), num(m.EndMAES, 1), num(m.MaxDistMAEM, 1))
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
