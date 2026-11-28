package main

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"transitlab/internal/domain"
	"transitlab/internal/engine"
	"transitlab/internal/ports"
	"transitlab/internal/sim"
)

// Режимы воспроизведения потока в ядре: в порядке приёма с досылками и
// дублями или отсортированный эталон (все уникальные точки одной пачкой по
// времени измерения).
const (
	replayReceived = "received_order"
	replaySorted   = "sorted_reference"
)

// engineDoc - итог воспроизведения потока в ядре: режим, число пачек
// приёма, счётчики приёма, последние ревизии вердиктов, число ревизий и
// история итогов по рейсам, число смен итога между соседними ревизиями
// (всего и между ревизиями FINAL).
type engineDoc struct {
	Mode         string              `json:"mode"`
	Batches      int                 `json:"batches"`
	Accepted     int                 `json:"accepted"`
	Duplicate    int                 `json:"duplicates"`
	Conflicts    int                 `json:"conflicts"`
	Rejected     int                 `json:"rejected"`
	Verdicts     []domain.Verdict    `json:"verdicts"`
	Revisions    map[string]int      `json:"revisions"`
	History      map[string][]string `json:"result_history"`
	Changes      int                 `json:"result_changes"`
	FinalChanges int                 `json:"final_result_changes"`
}

// replay воспроизводит строки observed.jsonl в ядре engine. В режиме
// replayReceived строки подаются в порядке файла пачками с одинаковой
// секундой received_at, часы ядра равны времени пачки, после каждой пачки
// вызывается Advance; в режиме replaySorted уникальные точки подаются одной
// пачкой в порядке времени измерения. В конце часы переводятся за плановое
// окончание всех рейсов с допуском FinalizeGraceS, и рейсы завершаются.
// Возвращает последние ревизии и историю итогов; ошибка - при ошибке ядра.
func replay(plan domain.Plan, rows []sim.ObservedRow, pol domain.Policy, mode string) (engineDoc, error) {
	doc := engineDoc{Mode: mode, Revisions: map[string]int{}, History: map[string][]string{}}
	var now time.Time
	e, err := engine.New(engine.Config{Plan: plan, Policy: pol, Clock: func() time.Time { return now }})
	if err != nil {
		return doc, err
	}
	ctx := context.Background()
	msg := func(r sim.ObservedRow) (ports.RawMessage, error) {
		b, err := json.Marshal(r.DevicePoint)
		return ports.RawMessage{SourceID: "sim", Format: "point-json", Payload: b}, err
	}
	ingest := func(batch []ports.RawMessage, at time.Time) error {
		now = at
		res, err := e.Ingest(ctx, batch, at)
		if err != nil {
			return err
		}
		doc.Batches++
		doc.Accepted += res.Accepted
		doc.Duplicate += res.Duplicates
		doc.Conflicts += res.Conflicts
		doc.Rejected += res.Rejected
		_, err = e.Advance(ctx, at)
		return err
	}
	var last time.Time
	switch mode {
	case replaySorted:
		seen := map[string]bool{}
		var uniq []sim.ObservedRow
		for _, r := range rows {
			if !seen[r.EventID] {
				seen[r.EventID] = true
				uniq = append(uniq, r)
			}
			if t, err := time.Parse(time.RFC3339Nano, r.ReceivedAt); err == nil && t.After(last) {
				last = t
			}
		}
		sort.SliceStable(uniq, func(i, j int) bool {
			if uniq[i].Timestamp != uniq[j].Timestamp {
				return uniq[i].Timestamp < uniq[j].Timestamp
			}
			if uniq[i].VehicleID != uniq[j].VehicleID {
				return uniq[i].VehicleID < uniq[j].VehicleID
			}
			return uniq[i].SourceSeq < uniq[j].SourceSeq
		})
		batch := make([]ports.RawMessage, 0, len(uniq))
		for _, r := range uniq {
			m, err := msg(r)
			if err != nil {
				return doc, err
			}
			batch = append(batch, m)
		}
		if err := ingest(batch, last); err != nil {
			return doc, err
		}
	case replayReceived:
		var batch []ports.RawMessage
		var batchAt time.Time
		for _, r := range rows {
			t, err := time.Parse(time.RFC3339Nano, r.ReceivedAt)
			if err != nil {
				return doc, fmt.Errorf("event %s received_at: %w", r.EventID, err)
			}
			if len(batch) > 0 && !t.Truncate(time.Second).Equal(batchAt.Truncate(time.Second)) {
				if err := ingest(batch, batchAt); err != nil {
					return doc, err
				}
				batch = nil
			}
			m, err := msg(r)
			if err != nil {
				return doc, err
			}
			batch, batchAt, last = append(batch, m), t, t
		}
		if len(batch) > 0 {
			if err := ingest(batch, batchAt); err != nil {
				return doc, err
			}
		}
	default:
		return doc, fmt.Errorf("unknown replay mode %q", mode)
	}
	end := last
	for _, t := range plan.Trips {
		if x := t.PlannedEnd.Add(time.Duration(pol.FinalizeGraceS) * time.Second); x.After(end) {
			end = x
		}
	}
	now = end.Add(time.Second)
	if _, err := e.Advance(ctx, now); err != nil {
		return doc, err
	}
	trips, err := e.Trips(ctx)
	if err != nil {
		return doc, err
	}
	for _, s := range trips {
		revs, err := e.Revisions(ctx, s.TripID)
		if err != nil {
			return doc, err
		}
		if len(revs) == 0 {
			continue
		}
		doc.Verdicts = append(doc.Verdicts, revs[len(revs)-1])
		doc.Revisions[s.TripID] = len(revs)
		for i, v := range revs {
			doc.History[s.TripID] = append(doc.History[s.TripID], fmt.Sprintf("%d:%s:%s", v.Revision, v.Status, v.Result))
			if i == 0 || v.Result == revs[i-1].Result {
				continue
			}
			doc.Changes++
			if v.Status == domain.StatusFinal && revs[i-1].Status == domain.StatusFinal {
				doc.FinalChanges++
			}
		}
	}
	return doc, nil
}

// offRouteCount возвращает число событий OFF_ROUTE в нарушениях вердикта.
func offRouteCount(v domain.Verdict) int {
	n := 0
	for _, ev := range v.Violations {
		if ev.Type == domain.EventOffRoute {
			n++
		}
	}
	return n
}

// compareReplays сравнивает последние вердикты воспроизведения в порядке
// приёма с отсортированным эталоном по итогу, кодам причин и числу сходов и
// возвращает описания расхождений по рейсам.
func compareReplays(got, ref engineDoc) []string {
	refBy := map[string]domain.Verdict{}
	for _, v := range ref.Verdicts {
		refBy[v.TripID] = v
	}
	var diffs []string
	for _, v := range got.Verdicts {
		r, ok := refBy[v.TripID]
		if !ok {
			diffs = append(diffs, fmt.Sprintf("%s: no reference verdict", v.TripID))
			continue
		}
		a, b := fmt.Sprint(v.ReasonCodes), fmt.Sprint(r.ReasonCodes)
		if v.Result != r.Result || a != b || offRouteCount(v) != offRouteCount(r) {
			diffs = append(diffs, fmt.Sprintf("%s: replay %s %s off_route=%d, reference %s %s off_route=%d",
				v.TripID, v.Result, a, offRouteCount(v), r.Result, b, offRouteCount(r)))
		}
	}
	return diffs
}
