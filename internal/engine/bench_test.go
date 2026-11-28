package engine

import (
	"context"
	"testing"
	"time"

	"transitlab/internal/ports"
)

// BenchmarkLiveIngest измеряет приём одной точки с пересчётом рейса при
// поточечной live-доставке двух рейсов одного ТС; одна итерация - полный
// день (около 140 сообщений).
func BenchmarkLiveIngest(b *testing.B) {
	pts, msgs := eventfulDay(51, true)
	b.ReportAllocs()
	for b.Loop() {
		h := newHarness(b)
		for i, m := range msgs {
			at := pts[i].t.Add(time.Second)
			h.clock.Set(at)
			if _, err := h.eng.Ingest(context.Background(), []ports.RawMessage{m}, at); err != nil {
				b.Fatal(err)
			}
		}
		if _, err := h.eng.Advance(context.Background(), afterAll()); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(len(msgs)), "msgs/op")
}
