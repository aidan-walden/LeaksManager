package audio

import (
	"math"
	"math/bits"
)

// This is an encoder for ALAC, Apple's lossless format. It follows Apple's reference encoder
// (https://github.com/macosforge/alac), without its options that only make files a bit smaller.

const (
	alacFrames = 4096 // per packet
	alacPb     = 40   // how fast the coder follows the loudness
	alacMb     = 10   // where that starts
	alacKb     = 14   // the most bits that a number has besides its prefix
	alacOrder  = 8    // how many samples the predictor looks back
	alacShift  = 9    // of the predictor's weights
	alacPrefix = 9    // the length of the prefix for a number that is written in full
)

// alacEncoder makes packets. The predictor learns from one to the next.
type alacEncoder struct {
	channels int
	depth    int // bits per sample: 16 or 24
	// The predictor's weights, for each way to mix the channels.
	weights [2][2][alacOrder]int16
	planes  [2][]int32
	rest    [2][]int32
}

func newALACEncoder(channels, depth int) *alacEncoder {
	e := &alacEncoder{channels: channels, depth: depth}
	for mix := range e.weights {
		for channel := range e.weights[mix] {
			copy(e.weights[mix][channel][:], []int16{38 << alacShift >> 4, -29 << alacShift >> 4, -2 << alacShift >> 4})
		}
	}
	for channel := range e.planes {
		e.planes[channel], e.rest[channel] = make([]int32, alacFrames), make([]int32, alacFrames)
	}
	return e
}

// packet encodes up to alacFrames frames of interleaved samples.
func (e *alacEncoder) packet(samples []int32) []byte {
	best := e.plain(samples)
	for mix := range e.channels {
		if packed := e.packed(samples, mix); len(packed) < len(best) {
			best = packed
		}
	}
	return best
}

func (e *alacEncoder) start(samples []int32, shifted, plain uint32) *bitWriter {
	w := &bitWriter{buf: make([]byte, 0, len(samples)*e.depth/8+64)}
	w.write(uint32(e.channels-1), 3) // one channel, or a pair
	w.write(0, 4+12)
	frames := len(samples) / e.channels
	partial := uint32(0)
	if frames != alacFrames {
		partial = 1
	}
	w.write(partial, 1)
	w.write(shifted, 2)
	w.write(plain, 1)
	if partial == 1 {
		w.write(uint32(frames), 32)
	}
	return w
}

func (e *alacEncoder) plain(samples []int32) []byte {
	w := e.start(samples, 0, 1)
	for _, v := range samples {
		w.write(uint32(v), e.depth)
	}
	return w.finish()
}

// packed encodes the channels as they are, or for mix = 1 as their middle and their difference.
func (e *alacEncoder) packed(samples []int32, mix int) []byte {
	shift := e.depth - 16 // These bits are noise, and are written as they are.
	w := e.start(samples, uint32(shift/8), 0)
	frames := len(samples) / e.channels
	width := 16
	if e.channels == 1 {
		for i, v := range samples {
			e.planes[0][i] = v >> shift
		}
	} else {
		width++ // for the difference
		for i := range frames {
			left, right := samples[2*i]>>shift, samples[2*i+1]>>shift
			if mix == 1 {
				left, right = (left+right)>>1, left-right
			}
			e.planes[0][i], e.planes[1][i] = left, right
		}
	}
	w.write(uint32(2*mix), 8) // the middle is (2*left + 2*right) >> 2
	w.write(uint32(2*mix), 8)
	for channel := range e.channels {
		w.write(0, 4)
		w.write(alacShift, 4)
		w.write(4, 3) // alacPb as it is
		w.write(alacOrder, 5)
		weights := &e.weights[mix][channel]
		for _, weight := range weights {
			w.write(uint32(uint16(weight)), 16)
		}
		predict(e.planes[channel][:frames], e.rest[channel][:frames], weights, width)
	}
	if shift > 0 {
		for _, v := range samples {
			w.write(uint32(v), shift)
		}
	}
	for channel := range e.channels {
		w.writeRest(e.rest[channel][:frames], width)
	}
	return w.finish()
}

// predict writes to rest what is left of the samples after a guess from the ones before, and
// adapts the weights as the decoder will. The numbers wrap around like in the decoder.
func predict(samples, rest []int32, weights *[alacOrder]int16, width int) {
	unused := 32 - width
	wrap := func(v int32) int32 { return v << unused >> unused }
	for i := range min(len(samples), alacOrder+1) {
		rest[i] = samples[i]
		if i > 0 {
			rest[i] = wrap(samples[i] - samples[i-1])
		}
	}
	for i := alacOrder + 1; i < len(samples); i++ {
		history := samples[i-alacOrder-1 : i : i]
		base := history[0]
		sum := int32(1) << (alacShift - 1)
		for k, weight := range weights {
			sum += int32(weight) * (history[alacOrder-k] - base)
		}
		left := wrap(samples[i] - base - sum>>alacShift)
		rest[i] = left
		if left == 0 {
			continue
		}
		direction := int32(1)
		if left < 0 {
			direction = -1
		}
		for k := alacOrder - 1; k >= 0 && left*direction > 0; k-- {
			d := base - history[alacOrder-k]
			sign := int32(0)
			if d > 0 {
				sign = 1
			} else if d < 0 {
				sign = -1
			}
			weights[k] -= int16(direction * sign)
			left -= int32(alacOrder-k) * (direction * sign * d >> alacShift)
		}
	}
}

// bitWriter writes numbers with the highest bit first.
type bitWriter struct {
	buf  []byte
	bits uint64
	n    int
}

func (w *bitWriter) write(v uint32, n int) {
	w.bits = w.bits<<n | uint64(v)&(1<<n-1)
	for w.n += n; w.n >= 8; w.n -= 8 {
		w.buf = append(w.buf, byte(w.bits>>(w.n-8)))
	}
}

func (w *bitWriter) finish() []byte {
	w.write(7, 3) // the end of the packet
	if w.n > 0 {
		w.write(0, 8-w.n)
	}
	return w.buf
}

// writeRest is the adaptive Golomb coder. The usual size of the last numbers says how many bits
// the next one gets, and a run of zeros is only counted.
func (w *bitWriter) writeRest(rest []int32, width int) {
	mean, afterRun := uint32(alacMb), uint32(0)
	for i := 0; i < len(rest); {
		v := rest[i]
		i++
		number := uint32(v) << 1
		if v < 0 {
			number = uint32(-v)<<1 - 1
		}
		number -= afterRun // It can't be 0 after a run of zeros, unless that was as long as it can be.
		w.writeNumber(number, min(bits.Len32(mean>>9+3)-1, alacKb), width)
		mean += alacPb*(number+afterRun) - alacPb*mean>>9
		if number > math.MaxUint16 {
			mean = math.MaxUint16
		}
		afterRun = 0
		if mean<<2 >= 512 || i == len(rest) {
			continue
		}
		zeros := 0
		for i < len(rest) && rest[i] == 0 && zeros < math.MaxUint16 {
			i++
			zeros++
		}
		if zeros < math.MaxUint16 {
			afterRun = 1
		}
		w.writeNumber(uint32(zeros), bits.LeadingZeros32(mean)-24+int(mean+16)>>6, 16)
		mean = 0
	}
}

// writeNumber writes v in parts of 2^k - 1: a one for each whole part, and then what is left.
func (w *bitWriter) writeNumber(v uint32, k, width int) {
	part := uint32(1)<<k - 1
	whole, left := v/part, v%part
	switch {
	case whole >= alacPrefix:
		w.write(1<<alacPrefix-1, alacPrefix)
		w.write(v, width)
	case left == 0:
		w.write(1<<whole-1, int(whole))
		w.write(0, k)
	default:
		w.write(1<<whole-1, int(whole))
		w.write(left+1, k+1)
	}
}
