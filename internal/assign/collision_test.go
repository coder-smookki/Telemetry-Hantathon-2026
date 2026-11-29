package assign

import (
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"pgregory.net/rapid"

	"transitlab/internal/domain"
)

// interleaved возвращает точки двух треков под одним кодом устройства: рейс
// по трассе и тот же рейс со сдвигом на offsetY метров, точки чередуются с
// шагом 7 с; firstShifted - первым идёт сдвинутый трек.
func interleaved(offsetY float64, firstShifted bool, minutes int) []domain.Observation {
	b := &trackBuilder{device: "dev1"}
	start := clock(10, 0, 0)
	n := minutes * 60 / 7
	for i := 0; i < n; i++ {
		at := start.Add(time.Duration(i*7) * time.Second)
		x := float64(i*7) * 5
		shifted := i%2 == 0
		if !firstShifted {
			shifted = !shifted
		}
		y := 0.0
		if shifted {
			y = offsetY
		}
		b.at(at, x, y)
	}
	return b.obs
}

// TestCollisionTelemetry19 - строка telemetry-19: точки рейса и того же
// рейса со сдвигом на 2 км чередуются с шагом 7 с под одним кодом:
// DEVICE_ID_COLLISION на всём отрезке, и результат одинаков при обоих
// порядках (какой трек пришёл первым).
func TestCollisionTelemetry19(t *testing.T) {
	a := DetectCollision(interleaved(2000, false, 20), 150)
	b := DetectCollision(interleaved(2000, true, 20), 150)
	if len(a) != 1 || len(b) != 1 {
		t.Fatalf("collisions %+v / %+v", a, b)
	}
	if fmt.Sprintf("%+v", a[0]) != fmt.Sprintf("%+v", b[0]) {
		t.Fatalf("order dependence:\n%+v\n%+v", a[0], b[0])
	}
	c := a[0]
	if c.DeviceID != "dev1" || c.Major+c.Minor != c.Points || c.Minor < c.Points*2/5 || c.MedianSeparationM < 1900 || c.Switches < c.Points-2 {
		t.Fatalf("collision %+v", c)
	}
	if !c.From.Equal(clock(10, 0, 0)) || c.To.Before(clock(10, 19, 0)) {
		t.Fatalf("collision span %s-%s", c.From.Format("15:04:05"), c.To.Format("15:04:05"))
	}
}

// TestCollisionNegatives проверяет, что общий код не находится у обычного
// трека, у трека с короткими выбросами, у отлёта на 8 минут с возвратом
// (треки идут один за другим, а не чередуются) и у двух треков ближе 500 м.
func TestCollisionNegatives(t *testing.T) {
	plain := &trackBuilder{device: "dev1"}
	plain.drive(clock(10, 0, 0), clock(10, 30, 0), 10*time.Second, 0, 6000, 0)
	spikes := &trackBuilder{device: "dev1"}
	for i := 0; i < 180; i++ {
		y := 0.0
		if i%40 == 20 {
			y = 3000
		}
		spikes.at(clock(10, 0, 0).Add(time.Duration(i*10)*time.Second), float64(i)*33, y)
	}
	teleport := &trackBuilder{device: "dev1"}
	teleport.drive(clock(10, 0, 0), clock(10, 5, 0), 10*time.Second, 0, 1000, 0)
	teleport.stay(clock(10, 5, 15), clock(10, 13, 0), 10*time.Second, 1000, 3000)
	teleport.drive(clock(10, 13, 15), clock(10, 20, 0), 10*time.Second, 1100, 2500, 0)
	cases := map[string][]domain.Observation{
		"plain": plain.obs, "spikes": spikes.obs, "teleport run": teleport.obs, "tracks 300 m apart": interleaved(300, false, 15),
	}
	for name, obs := range cases {
		if got := DetectCollision(obs, 150); len(got) != 0 {
			t.Errorf("%s: %+v", name, got)
		}
	}
	if got := DetectCollision(nil, 0); len(got) != 0 {
		t.Errorf("empty: %+v", got)
	}
}

// TestCollisionOrderProperty проверяет на случайных сдвигах, шагах и
// перестановках входа, что найденные отрезки не зависят от порядка точек
// во входном срезе и от того, какой трек пришёл первым.
func TestCollisionOrderProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		offset := rapid.Float64Range(600, 5000).Draw(t, "offset_m")
		minutes := rapid.IntRange(8, 25).Draw(t, "minutes")
		obs := interleaved(offset, false, minutes)
		swapped := interleaved(offset, true, minutes)
		seed := rapid.Uint64().Draw(t, "seed")
		r := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
		shuffled := append([]domain.Observation(nil), obs...)
		r.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		a, b, c := DetectCollision(obs, 150), DetectCollision(swapped, 150), DetectCollision(shuffled, 150)
		if len(a) != 1 {
			t.Fatalf("collisions %+v", a)
		}
		if fmt.Sprint(a) != fmt.Sprint(b) || fmt.Sprint(a) != fmt.Sprint(c) {
			t.Fatalf("order dependence:\n%v\n%v\n%v", a, b, c)
		}
	})
}
