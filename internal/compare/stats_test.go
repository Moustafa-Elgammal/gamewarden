package compare

import (
	"math"
	"math/rand/v2"
	"testing"
)

func of(values ...float64) *sums {
	var s sums
	for _, v := range values {
		s.add(int64(math.Round(v * 10)))
	}
	return &s
}

// The sleep data of Student (1908), as R ships it. R's t.test(extra ~ group, data = sleep) prints
// df = 17.776 and a 95 percent range of -3.3654832 to 0.2054832 around 0.75 - 2.33.
func TestWelchOfAPublishedExample(t *testing.T) {
	a := of(0.7, -1.6, -0.2, -1.2, -0.1, 3.4, 3.7, 0.8, 0.0, 2.0)
	b := of(1.9, 0.8, 1.1, 0.1, -0.1, 4.4, 5.5, 1.6, 4.6, 3.4)
	half, df, ok := welch(a, b)
	if !ok || math.Abs(df-17.776) > 0.001 {
		t.Errorf("df = %v, %v", df, ok)
	}
	low, high := (0.75-2.33)-half/10, (0.75-2.33)+half/10
	if math.Abs(low+3.3654832) > 1e-5 || math.Abs(high-0.2054832) > 1e-5 {
		t.Errorf("range %.7f to %.7f", low, high)
	}
}

// By hand: 1, 2, 3, 4 has the mean 2.5 and the variance 5/3. One group without spread counts as it is.
func TestVarianceByHand(t *testing.T) {
	var a, same sums
	for _, v := range []int64{1, 2, 3, 4} {
		a.add(v)
		same.add(7)
	}
	if v := a.variance(); math.Abs(v-5.0/3) > 1e-15 {
		t.Errorf("variance %v", v)
	}
	if _, df, ok := welch(&a, &same); !ok || math.Abs(df-3) > 1e-12 {
		t.Errorf("df %v, want that of the group with a spread, 3", df)
	}
	if _, _, ok := welch(&same, &same); ok {
		t.Error("no spread at all has no range")
	}
}

// Numbers close to each other and far from zero lose everything in floating point.
func TestVarianceIsExact(t *testing.T) {
	var s sums
	for _, v := range []int64{1e18 + 1, 1e18 + 2, 1e18 + 3} {
		s.add(v)
	}
	if v := s.variance(); v != 1 {
		t.Errorf("variance %v, want 1", v)
	}
}

func TestTQuantile(t *testing.T) {
	// Printed tables of the 0.975 quantile.
	for df, want := range map[float64]float64{29: 2.04523, 30: 2.04227, 40: 2.02108, 60: 2.00030, 120: 1.97993, 1000: 1.96234, 1e9: 1.95996} {
		if got := tQuantile(df); math.Abs(got-want) > 6e-6 {
			t.Errorf("df %v: %.6f, want %v", df, got, want)
		}
	}
	// And against the integral of the density, also for df that are not whole.
	for _, df := range []float64{29, 33.7, 58.2, 250.5, 4000} {
		lg := func(x float64) float64 { v, _ := math.Lgamma(x); return v }
		c := math.Exp(lg((df+1)/2)-lg(df/2)) / math.Sqrt(df*math.Pi)
		density := func(x float64) float64 { return c * math.Pow(1+x*x/df, -(df+1)/2) }
		const n = 2000 // Simpson
		h, sum := tQuantile(df)/n, 0.0
		for i := range n + 1 {
			w := 2.0 + 2*float64(i%2)
			if i == 0 || i == n {
				w = 1
			}
			sum += w * density(float64(i)*h)
		}
		if p := 0.5 + sum*h/3; math.Abs(p-0.975) > 1e-8 {
			t.Errorf("df %v: probability %.10f", df, p)
		}
	}
}

// 95 of 100 ranges must hold the true difference, for groups of other sizes and spreads.
func TestRangeHoldsTheTruth(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // the same numbers on every run
	const runs, truth = 4000, 500.0
	held := 0
	for range runs {
		var a, b sums
		for range 35 {
			a.add(int64(r.NormFloat64()*3000 + truth))
		}
		for range 120 {
			b.add(int64(r.NormFloat64() * 700))
		}
		half, _, _ := welch(&a, &b)
		ma, _ := a.mean().Float64()
		mb, _ := b.mean().Float64()
		if math.Abs(ma-mb-truth) <= half {
			held++
		}
	}
	if p := float64(held) / runs; p < 0.94 || p > 0.96 {
		t.Errorf("%.3f of the ranges hold the true difference", p)
	}
}
