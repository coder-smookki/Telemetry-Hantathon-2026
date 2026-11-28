//go:build integration

package postgres

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"transitlab/internal/domain"
)

// latencies собирает длительности операций из нескольких горутин и
// сообщает перцентили в метриках бенчмарка.
type latencies struct {
	mu sync.Mutex
	d  []time.Duration
}

// add добавляет длительность одной операции.
func (l *latencies) add(d time.Duration) {
	l.mu.Lock()
	l.d = append(l.d, d)
	l.mu.Unlock()
}

// report записывает в b перцентили p50, p95 и p99 в миллисекундах.
func (l *latencies) report(b *testing.B) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.d) == 0 {
		return
	}
	sort.Slice(l.d, func(i, j int) bool { return l.d[i] < l.d[j] })
	at := func(p float64) float64 {
		return float64(l.d[int(p*float64(len(l.d)-1))].Microseconds()) / 1000
	}
	b.ReportMetric(at(0.50), "p50-ms")
	b.ReportMetric(at(0.95), "p95-ms")
	b.ReportMetric(at(0.99), "p99-ms")
}

// BenchmarkRecordParallel измеряет приём уникальных сообщений через Record
// (сырьё, журнал и история в одной транзакции) при параллельных вызовах и
// сообщает пропускную способность и перцентили задержки.
func BenchmarkRecordParallel(b *testing.B) {
	st, _ := newTestStore(b)
	ctx := context.Background()
	base := time.Date(2026, 11, 28, 6, 0, 0, 0, time.UTC)
	var seq atomic.Int64
	var lat latencies
	b.ResetTimer()
	start := time.Now()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			n := seq.Add(1)
			o := fixtureObservation(fmt.Sprintf("bench:%d", n), base.Add(time.Duration(n)*time.Second))
			o.DeviceID = fmt.Sprintf("bus-%d", n%1000)
			o.IngestOffset = n
			t0 := time.Now()
			if _, _, err := st.Record(ctx, o, fmt.Sprintf("sha-%d", n), []byte(`{"bench":true}`)); err != nil {
				b.Error(err)
				return
			}
			lat.add(time.Since(t0))
		}
	})
	b.StopTimer()
	b.ReportMetric(float64(b.N)/time.Since(start).Seconds(), "msgs/s")
	lat.report(b)
}

// BenchmarkAppendBatch измеряет сохранение истории пачками по 500
// наблюдений через Append и сообщает число наблюдений в секунду.
func BenchmarkAppendBatch(b *testing.B) {
	st, _ := newTestStore(b)
	ctx := context.Background()
	base := time.Date(2026, 11, 28, 6, 0, 0, 0, time.UTC)
	const size = 500
	batch := make([]domain.Observation, size)
	b.ResetTimer()
	start := time.Now()
	for i := 0; i < b.N; i++ {
		for j := range batch {
			n := i*size + j
			o := fixtureObservation(fmt.Sprintf("batch:%d", n), base.Add(time.Duration(n)*time.Second))
			o.IngestOffset = int64(n + 1)
			batch[j] = o
		}
		if err := st.Append(ctx, batch); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	b.ReportMetric(float64(b.N*size)/time.Since(start).Seconds(), "obs/s")
}

// BenchmarkRecordBatch измеряет приём уникальных сообщений пачками по 500
// через RecordBatch (одна фиксация на пачку) и сообщает пропускную
// способность.
func BenchmarkRecordBatch(b *testing.B) {
	st, _ := newTestStore(b)
	ctx := context.Background()
	base := time.Date(2026, 11, 28, 6, 0, 0, 0, time.UTC)
	const size = 500
	items := make([]LedgerItem, size)
	var lat latencies
	b.ResetTimer()
	start := time.Now()
	for i := 0; i < b.N; i++ {
		for j := range items {
			n := i*size + j
			o := fixtureObservation(fmt.Sprintf("rb:%d", n), base.Add(time.Duration(n)*time.Second))
			o.DeviceID = fmt.Sprintf("bus-%d", n%1000)
			o.IngestOffset = int64(n + 1)
			items[j] = LedgerItem{Observation: o, PayloadSHA256: fmt.Sprintf("sha-%d", n), Raw: []byte(`{"bench":true}`)}
		}
		t0 := time.Now()
		if _, err := st.RecordBatch(ctx, items); err != nil {
			b.Fatal(err)
		}
		lat.add(time.Since(t0))
	}
	b.StopTimer()
	b.ReportMetric(float64(b.N*size)/time.Since(start).Seconds(), "msgs/s")
	lat.report(b)
}
