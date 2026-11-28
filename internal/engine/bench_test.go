package engine

import (
	"context"
	"testing"
	"time"

	"transitlab/internal/ports"
)

// BenchmarkLiveIngest измеряет приём одной точки с пересчётом рейса при
// поточечной live-доставке двух рейсов одного ТС; одна итерация - полный
// день (около 140 сообщений). Варианты: кинематический фильтр только по
// окну рейса (window-only) и по истории устройства с запасом по умолчанию
// (default-margin), включая пересчёт соседнего рейса.
func BenchmarkLiveIngest(b *testing.B) {
	pts, msgs := eventfulDay(51, true)
	for _, c := range []struct {
		name   string
		margin float64
	}{{"window-only", -1}, {"default-margin", 0}} {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				h := newHarnessWith(b, func(cfg *Config) { cfg.KinematicMarginS = c.margin })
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
		})
	}
}
