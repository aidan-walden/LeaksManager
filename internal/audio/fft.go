package audio

import (
	"math"
	"math/bits"
	"math/cmplx"
)

// fft transforms blocks of one size, a power of two.
type fft struct {
	twiddle []complex128
	window  []float64 // Hann
}

func newFFT(size int) *fft {
	f := &fft{twiddle: make([]complex128, size/2), window: make([]float64, size)}
	for i := range f.twiddle {
		f.twiddle[i] = cmplx.Rect(1, -2*math.Pi*float64(i)/float64(size))
	}
	for i := range f.window {
		f.window[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(size))
	}
	return f
}

func (f *fft) transform(x []complex128) {
	n := len(x)
	shift := 64 - bits.TrailingZeros(uint(n))
	for i := range x {
		if j := int(bits.Reverse64(uint64(i)) >> shift); i < j {
			x[i], x[j] = x[j], x[i]
		}
	}
	for size := 2; size <= n; size *= 2 {
		half, step := size/2, n/size
		for start := 0; start < n; start += size {
			for i := range half {
				a, b := x[start+i], x[start+i+half]*f.twiddle[i*step]
				x[start+i], x[start+i+half] = a+b, a-b
			}
		}
	}
}

// inverse leaves out the division by the size.
func (f *fft) inverse(x []complex128) {
	for i := range x {
		x[i] = cmplx.Conj(x[i])
	}
	f.transform(x)
	for i := range x {
		x[i] = cmplx.Conj(x[i])
	}
}
