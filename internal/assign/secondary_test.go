package assign

import (
	"fmt"
	"testing"
	"time"

	"pgregory.net/rapid"
)

// TestMergeSecondaryTelemetry18 - строка telemetry-18: у основного
// устройства dev1 разрыв 6 минут, запасное dev2 передаёт точки без
// разрывов: в историю рейса попадают все точки dev1 и точки dev2 только
// внутри разрыва; вне разрывов запасные точки не используются.
func TestMergeSecondaryTelemetry18(t *testing.T) {
	prim := &trackBuilder{device: "dev1"}
	prim.drive(clock(10, 0, 0), clock(10, 10, 0), 10*time.Second, 0, 2000, 0)
	prim.drive(clock(10, 16, 0), clock(10, 30, 0), 10*time.Second, 3200, 6000, 0)
	sec := &trackBuilder{device: "dev2"}
	sec.drive(clock(10, 0, 5), clock(10, 29, 55), 10*time.Second, 0, 6000, 5)
	m := MergeSecondary(prim.obs, sec.obs, clock(9, 50, 0), clock(10, 45, 0), 60)
	gapFrom, gapTo := clock(10, 10, 0), clock(10, 16, 0)
	inGap := 0
	for _, o := range sec.obs {
		if o.EventTime.After(gapFrom) && o.EventTime.Before(gapTo) {
			inGap++
		}
	}
	if len(m.Secondary) != inGap || len(m.Obs) != len(prim.obs)+inGap || len(m.Disagreements) != 0 {
		t.Fatalf("secondary %d (want %d), obs %d, disagreements %v", len(m.Secondary), inGap, len(m.Obs), m.Disagreements)
	}
	for i := 1; i < len(m.Obs); i++ {
		if m.Obs[i].EventTime.Before(m.Obs[i-1].EventTime) {
			t.Fatalf("merged history not ordered at %d", i)
		}
	}
	none := MergeSecondary(prim.obs, nil, clock(9, 50, 0), clock(10, 45, 0), 60)
	if len(none.Obs) != len(prim.obs) || len(none.Secondary) != 0 {
		t.Fatalf("without secondary: %d %v", len(none.Obs), none.Secondary)
	}
	only := MergeSecondary(nil, sec.obs, clock(9, 50, 0), clock(10, 45, 0), 60)
	if len(only.Secondary) != len(sec.obs) {
		t.Fatalf("primary silent: %d of %d secondary points", len(only.Secondary), len(sec.obs))
	}
}

// TestMergeSecondaryDisagreementTelemetry18 - строка telemetry-18:
// одновременные точки устройств расходятся больше 50 м дольше 60 с рядом
// с разрывом основного (DEVICE_DISAGREEMENT): запасные точки в этом
// разрыве не используются; короткое расхождение не мешает.
func TestMergeSecondaryDisagreementTelemetry18(t *testing.T) {
	prim := &trackBuilder{device: "dev1"}
	prim.drive(clock(10, 0, 0), clock(10, 10, 0), 10*time.Second, 0, 2000, 0)
	prim.drive(clock(10, 16, 0), clock(10, 30, 0), 10*time.Second, 3200, 6000, 0)
	far := &trackBuilder{device: "dev2"}
	far.drive(clock(10, 7, 5), clock(10, 18, 55), 10*time.Second, 1400, 3800, 400)
	m := MergeSecondary(prim.obs, far.obs, clock(9, 50, 0), clock(10, 45, 0), 60)
	if len(m.Disagreements) == 0 || len(m.Secondary) != 0 {
		t.Fatalf("disagreeing secondary: disagreements %v, used %d", m.Disagreements, len(m.Secondary))
	}
	short := &trackBuilder{device: "dev2"}
	short.drive(clock(10, 9, 15), clock(10, 9, 55), 10*time.Second, 1850, 1980, 80)
	short.drive(clock(10, 10, 5), clock(10, 15, 55), 10*time.Second, 2000, 3180, 0)
	m = MergeSecondary(prim.obs, short.obs, clock(9, 50, 0), clock(10, 45, 0), 60)
	if len(m.Disagreements) != 0 || len(m.Secondary) == 0 {
		t.Fatalf("short disagreement: %v, used %d", m.Disagreements, len(m.Secondary))
	}
}

// TestMergeSecondaryProperty проверяет на случайных треках, что точки
// основного устройства всегда сохраняются, а каждая использованная точка
// запасного лежит в разрыве основного длиннее 60 с.
func TestMergeSecondaryProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		gapStart := rapid.IntRange(1, 25).Draw(t, "gap_start_min")
		gapLen := rapid.IntRange(0, 8).Draw(t, "gap_len_min")
		prim := &trackBuilder{device: "dev1"}
		prim.drive(clock(10, 0, 0), clock(10, gapStart, 0), 10*time.Second, 0, float64(gapStart)*200, 0)
		prim.drive(clock(10, gapStart+gapLen, 10), clock(10, 40, 0), 10*time.Second, float64(gapStart+gapLen)*200, 8000, 0)
		sec := &trackBuilder{device: "dev2"}
		step := rapid.IntRange(5, 30).Draw(t, "sec_step_s")
		sec.drive(clock(10, 0, 3), clock(10, 39, 57), time.Duration(step)*time.Second, 0, 8000, 3)
		m := MergeSecondary(prim.obs, sec.obs, clock(10, 0, 0), clock(10, 40, 0), 60)
		ids := map[string]bool{}
		for _, o := range m.Obs {
			ids[o.EventID] = true
		}
		for _, o := range prim.obs {
			if !ids[o.EventID] {
				t.Fatalf("primary point %s lost", o.EventID)
			}
		}
		for _, id := range m.Secondary {
			var at time.Time
			for _, o := range sec.obs {
				if o.EventID == id {
					at = o.EventTime
				}
			}
			prev, next := time.Time{}, time.Time{}
			for _, o := range prim.obs {
				if !o.EventTime.After(at) {
					prev = o.EventTime
				} else if next.IsZero() {
					next = o.EventTime
				}
			}
			if prev.IsZero() || next.IsZero() || next.Sub(prev) <= time.Minute {
				t.Fatalf("secondary point %s at %s outside a primary gap (%s-%s)", id, at.Format("15:04:05"), prev.Format("15:04:05"), next.Format("15:04:05"))
			}
		}
		if gapLen == 0 && len(m.Secondary) != 0 {
			t.Fatalf("no primary gap: %d secondary points used: %v", len(m.Secondary), fmt.Sprint(m.Secondary))
		}
	})
}
