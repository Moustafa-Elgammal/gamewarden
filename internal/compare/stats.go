package compare

import (
	"math"
	"math/big"
)

// sums adds up whole numbers without rounding.
type sums struct {
	n          int64
	sum, sumSq big.Int
}

func (s *sums) add(v int64) {
	var x big.Int
	x.SetInt64(v)
	s.n++
	s.sum.Add(&s.sum, &x)
	s.sumSq.Add(&s.sumSq, x.Mul(&x, &x))
}

func (s *sums) mean() *big.Rat { return new(big.Rat).SetFrac(&s.sum, big.NewInt(s.n)) }

// variance is the sample variance: (n * sum of squares - square of the sum) / (n * (n - 1)). Both sides of
// the subtraction are exact, so it loses nothing when they are close. It needs two values.
func (s *sums) variance() float64 {
	n := big.NewInt(s.n)
	top := new(big.Int).Mul(n, &s.sumSq)
	top.Sub(top, new(big.Int).Mul(&s.sum, &s.sum))
	v, _ := new(big.Rat).SetFrac(top, n.Mul(n, big.NewInt(s.n-1))).Float64()
	return v
}

// welch returns half the width of the 95 percent range around the difference of the two means, for groups of
// different size and spread (Welch's t with the degrees of freedom of Welch and Satterthwaite). ok is false
// when neither group has any spread: then there is nothing to calculate a range from.
func welch(a, b *sums) (half, df float64, ok bool) {
	va, vb := a.variance()/float64(a.n), b.variance()/float64(b.n)
	if va+vb == 0 {
		return 0, 0, false
	}
	df = (va + vb) * (va + vb) / (va*va/float64(a.n-1) + vb*vb/float64(b.n-1))
	return tQuantile(df) * math.Sqrt(va+vb), df, true
}

// z is the 97.5 percent point of the normal distribution.
const z = 1.959963984540054

// tQuantile is the 97.5 percent point of Student's t distribution: Abramowitz and Stegun, 26.7.5. Every group
// has at least MinGroup players, so df is at least 29, and there it is right to 7 digits.
func tQuantile(df float64) float64 {
	z2 := z * z
	return z + z*((z2+1)/4/df+
		((5*z2+16)*z2+3)/96/(df*df)+
		(((3*z2+19)*z2+17)*z2-15)/384/(df*df*df)+
		((((79*z2+776)*z2+1482)*z2-1920)*z2-945)/92160/(df*df*df*df))
}
