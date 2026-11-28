package mlquality

import (
	"math"
	"math/big"
	"math/rand/v2"
	"strconv"
	"testing"
)

func hexFloat(t *testing.T, s string) float64 {
	t.Helper()
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		t.Fatalf("parse %s: %v", s, err)
	}
	return v
}

func TestConstantsMatchPython(t *testing.T) {
	cases := []struct {
		name string
		got  float64
		want string
	}{
		{"np.degrees(1.0)", radToDeg, "0x1.ca5dc1a63c1f8p+5"},
		{"150/3.6", maxPlausibleMps, "0x1.4d55555555555p+5"},
		{"160/3.6", invalidSpeedMps, "0x1.638e38e38e38ep+5"},
		{"500/3.6", invalidSpeedImputeMps, "0x1.15c71c71c71c7p+7"},
	}
	for _, c := range cases {
		if want := hexFloat(t, c.want); c.got != want {
			t.Errorf("%s = %v, want %v", c.name, c.got, want)
		}
	}
}

func TestPairwiseSumMatchesNumpy(t *testing.T) {
	want := map[int][2]string{
		1:    {"0x1.0000000000000p+0", "0x1.0000000000000p+0"},
		5:    {"0x1.244444488fc74p+1", "0x1.d3a06d40e60bap-2"},
		7:    {"0x1.4be2be325402ap+1", "0x1.7b4c4714f24c2p-2"},
		8:    {"0x1.5be2be234bb84p+1", "0x1.5be2be234bb84p-2"},
		9:    {"0x1.6a1ba1c2b2a7bp+1", "0x1.41dfac3b4978ap-2"},
		16:   {"0x1.b0bbba3619514p+1", "0x1.b0bbba3619514p-3"},
		17:   {"0x1.b84341dffcf09p+1", "0x1.9e5d6b2d2a4bdp-3"},
		100:  {"0x1.4bfdfe0fe13efp+2", "0x1.a8f330b82a8e0p-5"},
		128:  {"0x1.5bb8ae50899acp+2", "0x1.5bb8ae50899acp-5"},
		129:  {"0x1.5c37b0d601ea3p+2", "0x1.5984a786f4023p-5"},
		300:  {"0x1.9217299d59b5fp+2", "0x1.571e0160b9c7ap-6"},
		1000: {"0x1.df11f2466f6d7p+2", "0x1.ea915a64cc36cp-8"},
	}
	for n, w := range want {
		a := make([]float64, n)
		for i := range a {
			sign := 1.0
			if i%2 == 1 {
				sign = -1
			}
			a[i] = 1.0/float64(i+1) + float64(1e-9*float64(i))*sign
		}
		if got := pairwiseSum(a); got != hexFloat(t, w[0]) {
			t.Errorf("n=%d: sum %x, want %s", n, got, w[0])
		}
		if got := mean(a); got != hexFloat(t, w[1]) {
			t.Errorf("n=%d: mean %x, want %s", n, got, w[1])
		}
	}
}

func TestMedianMatchesNumpy(t *testing.T) {
	b := []float64{3.5, 1.25, 9.0, 2.0, 7.75, 1e-3}
	if got := medianInPlace(append([]float64(nil), b...)); got != 2.75 {
		t.Errorf("even median %v, want 2.75", got)
	}
	if got := medianInPlace(append([]float64(nil), b[:5]...)); got != 3.5 {
		t.Errorf("odd median %v, want 3.5", got)
	}
	if got := medianInPlace(nil); !math.IsNaN(got) {
		t.Errorf("empty median %v, want NaN", got)
	}
}

func TestPyModAndAngles(t *testing.T) {
	in := []float64{-190, 370, -0.0, 360, -360, 179.5}
	want := []float64{350, 190, 180, 180, 180, 359.5}
	for i, v := range in {
		if got := pyMod(v+180, 360); got != want[i] {
			t.Errorf("pyMod(%v+180, 360) = %v, want %v", v, got, want[i])
		}
	}
	if got := pyMod(-720, 360); got != 0 || math.Signbit(got) {
		t.Errorf("zero remainder must be +0, got %v", got)
	}
	if !math.IsNaN(pyMod(math.NaN(), 360)) || !math.IsNaN(wrapDeg(math.NaN())) {
		t.Error("NaN must propagate")
	}
	if got := wrapDeg(350); got != 10 {
		t.Errorf("wrapDeg(350) = %v, want 10", got)
	}
	if got := mathToCompass(0); got != 90 {
		t.Errorf("east is compass 90, got %v", got)
	}
	if got := mathToCompass(90); got != 0 {
		t.Errorf("north is compass 0, got %v", got)
	}
}

func exactHypot(x, y float64) float64 {
	bx := new(big.Float).SetPrec(2200).SetFloat64(x)
	by := new(big.Float).SetPrec(2200).SetFloat64(y)
	s := new(big.Float).SetPrec(2200).Mul(bx, bx)
	s.Add(s, new(big.Float).SetPrec(2200).Mul(by, by))
	r := new(big.Float).SetPrec(300).Sqrt(s)
	f, _ := r.Float64()
	return f
}

func TestHypotIsCorrectlyRounded(t *testing.T) {
	known := [][3]string{
		{"3", "4", "0x1.4000000000000p+2"},
		{"1e-3", "7.5", "0x1.e000004795319p+2"},
		{"123456.789", "0.001", "0x1.e240c9fbe76c9p+16"},
	}
	for _, k := range known {
		x, y := hexFloat(t, k[0]), hexFloat(t, k[1])
		if got := hypot(x, y); got != hexFloat(t, k[2]) {
			t.Errorf("hypot(%s, %s) = %x, want %s", k[0], k[1], got, k[2])
		}
	}
	rng := rand.New(rand.NewPCG(1, 2))
	for i := 0; i < 20000; i++ {
		x := (rng.Float64() - 0.5) * math.Pow(10, float64(rng.IntN(9)-3))
		y := (rng.Float64() - 0.5) * math.Pow(10, float64(rng.IntN(9)-3))
		if got, want := hypot(x, y), exactHypot(x, y); got != want {
			t.Fatalf("hypot(%v, %v) = %v, exact %v", x, y, got, want)
		}
	}
	if !math.IsInf(hypot(math.Inf(-1), math.NaN()), 1) || !math.IsNaN(hypot(1, math.NaN())) || hypot(0, -2) != 2 {
		t.Error("special cases")
	}
	if got := hypot(3e300, 4e300); math.Abs(got-5e300) > 5e284 {
		t.Errorf("large values: %v", got)
	}
	if got := hypot(3e-300, 4e-300); math.Abs(got-5e-300) > 5e-316 {
		t.Errorf("small values: %v", got)
	}
}
