package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/qa"
	"transitlab/internal/sim"
)

// SimRun - сквозной прогон симулятора: имя, сценарий, план (нулевой -
// встроенный план сценария), источник телематики, предельный размер
// пачки в точках (0 - без ограничения) и ожидание завершения рейсов
// рабочим процессом в режиме брокера.
type SimRun struct {
	Name     string
	Scenario sim.Scenario
	Plan     domain.Plan
	SourceID string
	MaxBatch int
	Settle   Settle
}

// SimResult - итог сквозного прогона: счётчики симулятора, итог доставки,
// рейсы с новой ревизией при переводе в FINISHED (в режиме брокера рейсы
// завершает рабочий процесс: BusMode и время ожидания SettledS), сводка
// рейсов, ожидаемые
// по истине итоги и рейсы с расхождением, рейсы, где решение API отличается
// от эталона «вся история сразу», рейсы с разрывом нумерации ревизий и
// метрики QA по сходам. Outcomes и Verdicts - полные данные API для
// сохранения вне отчёта.
type SimResult struct {
	Name             string                    `json:"name"`
	PlanVersion      string                    `json:"plan_version"`
	Seed             uint64                    `json:"seed"`
	Counts           sim.Counts                `json:"sim_counts"`
	Delivery         Stats                     `json:"delivery"`
	AdvanceRevised   int                       `json:"advance_revised"`
	BusMode          bool                      `json:"bus_mode,omitempty"`
	SettledS         float64                   `json:"settled_s,omitempty"`
	Trips            []TripLine                `json:"trips"`
	Expected         map[string]domain.Tri     `json:"expected"`
	ExpectedMismatch []string                  `json:"expected_mismatch"`
	ReferenceDiff    []string                  `json:"reference_diff"`
	NonContiguous    []string                  `json:"non_contiguous_revisions"`
	QA               qa.Metrics                `json:"qa_overall"`
	QAFPPer100Trips  *float64                  `json:"qa_fp_per_100_trips"`
	QAFalsePositives []qa.FalsePositive        `json:"qa_false_positives"`
	Outcomes         []TripOutcome             `json:"-"`
	Verdicts         map[string]domain.Verdict `json:"-"`
	Output           *sim.Output               `json:"-"`
}

// RunSim выполняет прогон run: симулятор в процессе, доставка пачек в
// порядке приёма через клиент c (перед каждой пачкой вызывается before),
// перевод рейсов в FINISHED (в режиме брокера - ожидание, пока их завершит
// рабочий процесс, AdvanceOrSettle), чтение итогов через API, эталон «вся история
// сразу» с политикой pol и оценка QA сходов против истины. Момент перевода
// в FINISHED задаёт advanceAt по моменту finishAfter, когда все рейсы уже
// завершены по плану и все точки приняты (nil или нулевой результат -
// время сервера). Ошибка возвращается при сбое симулятора, доставки или
// чтения API.
func RunSim(ctx context.Context, c *Client, run SimRun, pol domain.Policy, before func(Batch), advanceAt func(finishAfter time.Time) time.Time) (SimResult, error) {
	p := run.Plan
	source := sim.PlanSourceFile
	if len(p.Patterns) == 0 {
		var err error
		if p, err = sim.NewBuiltinPlan(run.Scenario.Builtin); err != nil {
			return SimResult{}, err
		}
		source = sim.PlanSourceBuiltin
	}
	out, err := sim.Run(run.Scenario, p, source)
	if err != nil {
		return SimResult{}, err
	}
	res := SimResult{Name: run.Name, PlanVersion: p.PlanVersion, Seed: run.Scenario.Seed, Counts: out.Manifest.Counts, Output: out}
	batches, err := FromDeliveries(out.Deliveries, DefaultBatchWindow, run.MaxBatch)
	if err != nil {
		return res, err
	}
	if res.Delivery, err = Deliver(ctx, c, run.SourceID, batches, before); err != nil {
		return res, err
	}
	finishAfter := FinishAfter(p, pol)
	if last := lastReceived(out.Deliveries); last.After(finishAfter) {
		finishAfter = last
	}
	var asOf time.Time
	if advanceAt != nil {
		asOf = advanceAt(finishAfter)
	}
	adv, err := c.AdvanceOrSettle(ctx, asOf, run.Settle)
	if err != nil {
		return res, err
	}
	res.AdvanceRevised, res.BusMode, res.SettledS = len(adv.Result.Revised), adv.BusMode, adv.SettledS
	if res.Outcomes, err = Collect(ctx, c); err != nil {
		return res, err
	}
	res.Verdicts = Verdicts(res.Outcomes)
	res.Trips = Lines(res.Outcomes)
	res.NonContiguous = RevisionsContiguous(res.Outcomes)
	ref, err := Reference(ctx, p, pol, run.SourceID, SortedByEventTime(out.Deliveries), finishAfter)
	if err != nil {
		return res, err
	}
	res.ReferenceDiff = SameDecisions(res.Verdicts, ref)
	res.Expected = ExpectedResults(p, out.Events)
	for _, id := range sortedKeys(res.Expected) {
		v, ok := res.Verdicts[id]
		if !ok || v.Result != res.Expected[id] {
			res.ExpectedMismatch = append(res.ExpectedMismatch, id)
		}
	}
	rep, err := EvaluateQA(out, res.Verdicts, qa.Config{MinIoU: qa.DefaultMinIoU, MinDurationS: float64(pol.TraceHoldS)})
	if err != nil {
		return res, err
	}
	res.QA, res.QAFPPer100Trips, res.QAFalsePositives = rep.Overall, rep.FPPer100Trips, rep.FalsePositives
	return res, nil
}

// ExpectedResults возвращает ожидаемый итог каждого рейса плана p по
// истинным событиям events: FAIL, если у рейса есть истинный сход или
// поломка, иначе PASS.
func ExpectedResults(p domain.Plan, events []sim.TruthEvent) map[string]domain.Tri {
	out := map[string]domain.Tri{}
	for _, t := range p.Trips {
		out[t.TripID] = domain.TriPass
	}
	for _, ev := range events {
		if _, ok := out[ev.TripID]; ok && (ev.Deviation || ev.Type == sim.TruthBreakdown) {
			out[ev.TripID] = domain.TriFail
		}
	}
	return out
}

// EvaluateQA сопоставляет подтверждённые события OFF_ROUTE вердиктов
// verdicts с истинными сходами прогона out (qa.Evaluate) с настройками cfg.
// Ошибка возвращается при сбое разбора событий.
func EvaluateQA(out *sim.Output, verdicts map[string]domain.Verdict, cfg qa.Config) (qa.Report, error) {
	list := make([]domain.Verdict, 0, len(verdicts))
	for _, id := range sortedKeys(verdicts) {
		list = append(list, verdicts[id])
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return qa.Report{}, err
	}
	dets, err := qa.ParseDetections(bytes.NewReader(raw))
	if err != nil && !errors.Is(err, qa.ErrNoEvents) {
		return qa.Report{}, fmt.Errorf("e2e: detections: %w", err)
	}
	rows := make([]sim.ObservedRow, len(out.Deliveries))
	for i, d := range out.Deliveries {
		rows[i] = d.Row
	}
	if cfg.Trips == 0 {
		cfg.Trips = len(out.Plan.Trips)
	}
	return qa.Evaluate(out.Events, dets, qa.ObservedTimes(rows), cfg), nil
}

// lastReceived возвращает наибольшее время приёма доставок ds.
func lastReceived(ds []sim.Delivery) time.Time {
	var last time.Time
	for _, d := range ds {
		if d.ReceivedAt.After(last) {
			last = d.ReceivedAt
		}
	}
	return last
}

// sortedKeys возвращает ключи m по возрастанию.
func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
