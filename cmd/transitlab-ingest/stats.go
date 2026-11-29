package main

import (
	"encoding/json"
	"math"
	"math/rand/v2"
	"os"
	"sort"
	"sync"
	"time"

	"transitlab/internal/bus"
)

// sampleCap - наибольшее число значений, хранимых в выборке задержек одной
// полосы: память и время отчёта не растут с числом обработанных сообщений.
const sampleCap = 10000

// sample - ограниченная выборка значений: равновероятная выборка не больше
// sampleCap значений (reservoir sampling, алгоритм R с детерминированным
// генератором), точные число значений и максимум. Перцентили по выборке
// приближённые, число и максимум - точные.
type sample struct {
	vals  []float64
	count int64
	max   float64
	rng   *rand.Rand
}

// add добавляет значение x.
func (s *sample) add(x float64) {
	s.count++
	if s.count == 1 || x > s.max {
		s.max = x
	}
	if len(s.vals) < sampleCap {
		s.vals = append(s.vals, x)
		return
	}
	if s.rng == nil {
		s.rng = rand.New(rand.NewPCG(1, 2))
	}
	if j := s.rng.Int64N(s.count); j < sampleCap {
		s.vals[j] = x
	}
}

// frozen - копия выборки для расчёта перцентилей вне блокировки.
type frozen struct {
	vals  []float64
	count int64
	max   float64
}

// freeze возвращает копию выборки.
func (s *sample) freeze() frozen {
	return frozen{vals: append([]float64(nil), s.vals...), count: s.count, max: s.max}
}

// laneStats - счётчики и ограниченные выборки задержек одной полосы.
type laneStats struct {
	Messages   int64     `json:"messages"`
	Accepted   int64     `json:"accepted"`
	Duplicates int64     `json:"duplicates"`
	Conflicts  int64     `json:"conflicts"`
	Rejected   int64     `json:"rejected"`
	Dead       int64     `json:"dead_letters"`
	Naks       int64     `json:"naks"`
	Unclaimed  int64     `json:"unclaimed"`
	Batches    int64     `json:"batches"`
	FirstAt    time.Time `json:"first_processed_at"`
	LastAt     time.Time `json:"last_processed_at"`
	lagMs      sample
	recordMs   sample
	ingestMs   sample
}

// laneCounters - счётчики полосы без выборок (часть отчёта).
type laneCounters struct {
	Messages   int64     `json:"messages"`
	Accepted   int64     `json:"accepted"`
	Duplicates int64     `json:"duplicates"`
	Conflicts  int64     `json:"conflicts"`
	Rejected   int64     `json:"rejected"`
	Dead       int64     `json:"dead_letters"`
	Naks       int64     `json:"naks"`
	Unclaimed  int64     `json:"unclaimed"`
	Batches    int64     `json:"batches"`
	FirstAt    time.Time `json:"first_processed_at"`
	LastAt     time.Time `json:"last_processed_at"`
}

// stats - метрики рабочего процесса: по полосам, восстановление, подбор
// зависшей работы, ретрансляция и перевод в FINISHED. Безопасен для
// конкурентного использования.
type stats struct {
	mu        sync.Mutex
	started   time.Time
	lanes     map[bus.Lane]*laneStats
	Recovery  workStats `json:"recovery"`
	Drain     workStats `json:"drain"`
	Relayed   int64     `json:"relayed"`
	RelayErrs int64     `json:"relay_errors"`
	RelayDead int64     `json:"relay_dead_letters"`
	Advanced  int64     `json:"advance_revised"`
	Errors    int64     `json:"errors"`
}

// workStats - итог пересчёта долговременной работы: строк, рейсов, рейсов
// с новой ревизией и длительность.
type workStats struct {
	Ranges     int64   `json:"ranges"`
	Trips      int64   `json:"trips"`
	Revised    int64   `json:"revised"`
	DurationMs float64 `json:"duration_ms"`
}

// newStats создаёт пустые метрики с моментом начала started.
func newStats(started time.Time) *stats {
	s := &stats{started: started, lanes: map[bus.Lane]*laneStats{}}
	for _, l := range bus.Lanes {
		s.lanes[l] = &laneStats{}
	}
	return s
}

// batch учитывает обработанную пачку полосы lane: время записи и пересчёта,
// итог ядра и задержки lags (от приёма сервером до конца обработки).
func (s *stats) batch(lane bus.Lane, at time.Time, record, ingest time.Duration, accepted, dups, conflicts, rejected, unclaimed int, lags []time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.lanes[lane]
	l.Batches++
	l.Messages += int64(len(lags))
	l.Accepted += int64(accepted)
	l.Duplicates += int64(dups)
	l.Conflicts += int64(conflicts)
	l.Rejected += int64(rejected)
	l.Unclaimed += int64(unclaimed)
	if l.FirstAt.IsZero() {
		l.FirstAt = at
	}
	l.LastAt = at
	l.recordMs.add(ms(record))
	l.ingestMs.add(ms(ingest))
	for _, d := range lags {
		l.lagMs.add(ms(d))
	}
}

// dead учитывает мёртвые письма и отрицательные подтверждения полосы.
func (s *stats) dead(lane bus.Lane, dead, naks int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lanes[lane].Dead += int64(dead)
	s.lanes[lane].Naks += int64(naks)
}

// work добавляет к w итог пересчёта работы.
func (s *stats) work(w *workStats, ranges, trips, revised int, d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w.Ranges += int64(ranges)
	w.Trips += int64(trips)
	w.Revised += int64(revised)
	w.DurationMs += ms(d)
}

// add увеличивает счётчик p на n под блокировкой.
func (s *stats) add(p *int64, n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	*p += int64(n)
}

// laneSummary - итог полосы в отчёте: счётчики, пропускная способность и
// перцентили задержек в миллисекундах.
type laneSummary struct {
	laneCounters
	MessagesPerS float64            `json:"messages_per_s"`
	LagMs        map[string]float64 `json:"lag_ms"`
	RecordMs     map[string]float64 `json:"record_batch_ms"`
	IngestMs     map[string]float64 `json:"ingest_ms"`
}

// summary - отчёт рейса работы: время, полосы, общие счётчики,
// невыполненная долговременная работа пересчёта (число строк и возраст
// самой старой в секундах; растущий возраст означает, что пересчёт не
// успевает или зависает) и очередь outbox (ждущие публикации сообщения,
// возраст самого старого и мёртвые письма, stream-20).
type summary struct {
	StartedAt      time.Time                `json:"started_at"`
	WrittenAt      time.Time                `json:"written_at"`
	Lanes          map[bus.Lane]laneSummary `json:"lanes"`
	Recovery       workStats                `json:"recovery"`
	Drain          workStats                `json:"drain"`
	Relayed        int64                    `json:"relayed"`
	RelayErrs      int64                    `json:"relay_errors"`
	RelayDead      int64                    `json:"relay_dead_letters"`
	OutboxPending  int64                    `json:"outbox_pending"`
	OutboxOldestS  float64                  `json:"outbox_oldest_s"`
	OutboxDead     int64                    `json:"outbox_dead_letters"`
	Advanced       int64                    `json:"advance_revised"`
	Errors         int64                    `json:"errors"`
	EngineDrop     int64                    `json:"engine_dropped_notifications"`
	Backlog        int64                    `json:"work_backlog"`
	BacklogOldestS float64                  `json:"work_backlog_oldest_s"`
}

// laneCopy - копия полосы для отчёта, снятая под блокировкой.
type laneCopy struct {
	c                   laneCounters
	lag, record, ingest frozen
}

// snapshot возвращает отчёт на момент now. Под блокировкой копируются
// только счётчики и ограниченные выборки; сортировка для перцентилей
// выполняется после снятия блокировки, поэтому горутины полос не ждут её.
func (s *stats) snapshot(now time.Time, engineDrop int64) summary {
	s.mu.Lock()
	out := summary{StartedAt: s.started, WrittenAt: now, Lanes: map[bus.Lane]laneSummary{}, Recovery: s.Recovery, Drain: s.Drain,
		Relayed: s.Relayed, RelayErrs: s.RelayErrs, RelayDead: s.RelayDead, Advanced: s.Advanced, Errors: s.Errors, EngineDrop: engineDrop}
	copies := map[bus.Lane]laneCopy{}
	for lane, l := range s.lanes {
		copies[lane] = laneCopy{
			c: laneCounters{Messages: l.Messages, Accepted: l.Accepted, Duplicates: l.Duplicates, Conflicts: l.Conflicts, Rejected: l.Rejected,
				Dead: l.Dead, Naks: l.Naks, Unclaimed: l.Unclaimed, Batches: l.Batches, FirstAt: l.FirstAt, LastAt: l.LastAt},
			lag: l.lagMs.freeze(), record: l.recordMs.freeze(), ingest: l.ingestMs.freeze(),
		}
	}
	s.mu.Unlock()
	for lane, c := range copies {
		ls := laneSummary{laneCounters: c.c, LagMs: c.lag.percentiles(), RecordMs: c.record.percentiles(), IngestMs: c.ingest.percentiles()}
		if span := c.c.LastAt.Sub(c.c.FirstAt).Seconds(); span > 0 {
			ls.MessagesPerS = round(float64(c.c.Messages) / span)
		}
		out.Lanes[lane] = ls
	}
	return out
}

// percentiles возвращает перцентили копии выборки: p50, p95 и p99 по
// выборке, точные максимум и число значений.
func (f frozen) percentiles() map[string]float64 {
	out := percentiles(f.vals)
	if f.count > 0 {
		out["max"], out["count"] = round(f.max), float64(f.count)
	}
	return out
}

// writeSummary записывает отчёт в path атомарно (через временный файл).
func writeSummary(path string, sum summary) error {
	raw, err := json.MarshalIndent(sum, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// percentiles возвращает p50, p95, p99 и максимум выборки xs (по
// ближайшему рангу); для пустой выборки - пустой набор. Сортирует xs на
// месте.
func percentiles(xs []float64) map[string]float64 {
	out := map[string]float64{}
	if len(xs) == 0 {
		return out
	}
	s := xs
	sort.Float64s(s)
	rank := func(p float64) float64 {
		i := int(math.Ceil(p/100*float64(len(s)))) - 1
		return round(s[max(0, min(i, len(s)-1))])
	}
	out["p50"], out["p95"], out["p99"], out["max"] = rank(50), rank(95), rank(99), round(s[len(s)-1])
	out["count"] = float64(len(s))
	return out
}

// ms переводит длительность в миллисекунды.
func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

// round округляет до тысячных.
func round(x float64) float64 { return math.Round(x*1000) / 1000 }
