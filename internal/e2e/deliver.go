package e2e

import (
	"context"
	"fmt"
	"hash/fnv"
	"sync"
	"time"

	"transitlab/internal/api"
	"transitlab/internal/ports"
)

// Stats - итог доставки: число запросов и точек, итоги приёма ядра
// (принято, повторы, конфликты, отклонено), число рейсов с новой ревизией
// по ответам приёма, время доставки в секундах и точки в секунду.
type Stats struct {
	Requests   int     `json:"requests"`
	Points     int     `json:"points"`
	Accepted   int     `json:"accepted"`
	Duplicates int     `json:"duplicates"`
	Conflicts  int     `json:"conflicts"`
	Rejected   int     `json:"rejected"`
	Revised    int     `json:"revised_events"`
	ElapsedS   float64 `json:"elapsed_s"`
	PointsPerS float64 `json:"points_per_s"`
}

// add учитывает ответ приёма res на пачку из points точек.
func (s *Stats) add(res ports.IngestResult, points int) {
	s.Requests++
	s.Points += points
	s.Accepted += res.Accepted
	s.Duplicates += res.Duplicates
	s.Conflicts += res.Conflicts
	s.Rejected += res.Rejected
	s.Revised += len(res.Revised)
}

// merge добавляет итоги o.
func (s *Stats) merge(o Stats) {
	s.Requests += o.Requests
	s.Points += o.Points
	s.Accepted += o.Accepted
	s.Duplicates += o.Duplicates
	s.Conflicts += o.Conflicts
	s.Rejected += o.Rejected
	s.Revised += o.Revised
}

// finish заполняет время доставки и скорость по моменту начала start.
func (s *Stats) finish(start time.Time) {
	s.ElapsedS = time.Since(start).Seconds()
	if s.ElapsedS > 0 {
		s.PointsPerS = float64(s.Points) / s.ElapsedS
	}
}

// Deliver последовательно передаёт пачки batches источника sourceID в
// порядке среза. Перед каждой пачкой вызывается before (если не nil),
// например чтобы выставить часы испытательного сервера на время приёма
// пачки. Ошибка первого неуспешного запроса прерывает доставку; итог
// содержит уже переданные пачки.
func Deliver(ctx context.Context, c *Client, sourceID string, batches []Batch, before func(Batch)) (Stats, error) {
	var st Stats
	start := time.Now()
	for i, b := range batches {
		if before != nil {
			before(b)
		}
		res, err := c.Ingest(ctx, sourceID, api.MediaJSON, b.Body())
		if err != nil {
			st.finish(start)
			return st, fmt.Errorf("e2e: batch %d of %d: %w", i+1, len(batches), err)
		}
		st.add(res, len(b.Points))
	}
	st.finish(start)
	return st, nil
}

// DeliverParallel передаёт пачки batches workers горутинами: каждое ТС
// закреплено за одной горутиной, поэтому порядок пачек одного ТС
// сохраняется, а разные ТС передаются конкурентно, как независимые
// терминалы. Ошибка любой горутины возвращается после остановки остальных.
func DeliverParallel(ctx context.Context, c *Client, sourceID string, batches []Batch, workers int) (Stats, error) {
	if workers < 1 {
		workers = 1
	}
	queues := make([][]Batch, workers)
	for _, b := range batches {
		h := fnv.New32a()
		h.Write([]byte(b.VehicleID))
		w := int(h.Sum32() % uint32(workers))
		queues[w] = append(queues[w], b)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	start := time.Now()
	var mu sync.Mutex
	var total Stats
	var firstErr error
	var wg sync.WaitGroup
	for _, q := range queues {
		if len(q) == 0 {
			continue
		}
		wg.Add(1)
		go func(q []Batch) {
			defer wg.Done()
			st, err := Deliver(ctx, c, sourceID, q, nil)
			mu.Lock()
			defer mu.Unlock()
			total.merge(st)
			if err != nil && firstErr == nil {
				firstErr = err
				cancel()
			}
		}(q)
	}
	wg.Wait()
	total.finish(start)
	return total, firstErr
}

// DeliverCSV передаёт части CSV parts источника sourceID последовательно с
// типом содержимого text/csv.
func DeliverCSV(ctx context.Context, c *Client, sourceID string, parts [][]byte) (Stats, error) {
	var st Stats
	start := time.Now()
	for i, p := range parts {
		res, err := c.Ingest(ctx, sourceID, api.MediaCSV, p)
		if err != nil {
			st.finish(start)
			return st, fmt.Errorf("e2e: CSV part %d of %d: %w", i+1, len(parts), err)
		}
		st.add(res, res.Accepted+res.Duplicates+res.Conflicts+res.Rejected)
	}
	st.finish(start)
	return st, nil
}
