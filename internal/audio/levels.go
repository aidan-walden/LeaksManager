package audio

import (
	"math"
	"math/bits"
	"slices"
)

const (
	// Three frames have to cover every moment, or a drum counts more or less by chance.
	frameTime   = 0.025 // seconds between frames
	frameLength = 0.09  // seconds that a frame looks at, about
	spectrumGap = 8     // frames between two spectra

	spectrumStep  = 100 // Hz
	spectrumBands = 24_000 / spectrumStep
	quietest      = -105 // dB, about where the noise of a 16-bit file is
)

// levelBands are what the levels are measured in. The first and the last ones are what the
// comparison of the waveforms doesn't hear.
var levelBands = [...]struct{ from, to int }{{40, 200}, {200, 600}, {600, 1200}, {1200, 2200}, {2200, 4000}, {4000, 10_000}}

// frame has the power in each of levelBands.
type frame [len(levelBands)]float32

// levelMeter follows how loud a song is in several bands, and takes a spectrum now and then.
type levelMeter struct {
	rate    int
	size    int
	fft     *fft
	work    []complex128
	mid     []float32 // the samples from start on
	start   int
	frames  []frame
	spectra []float32 // spectrumBands for every spectrumGap-th frame, in dB
}

func newLevelMeter(rate int) *levelMeter {
	size := 1 << bits.Len(uint(float64(rate)*frameLength))
	if float64(size) > float64(rate)*frameLength*math.Sqrt2 {
		size /= 2
	}
	return &levelMeter{rate: rate, size: size, fft: newFFT(size), work: make([]complex128, size)}
}

// at returns where a frame begins, in samples.
func (m *levelMeter) at(frame int) int {
	return int(math.Round(float64(frame) * frameTime * float64(m.rate)))
}

func (m *levelMeter) write(mid []float32) {
	m.mid = append(m.mid, mid...)
	for {
		from := m.at(len(m.frames)) - m.start
		if from+m.size > len(m.mid) {
			break
		}
		m.measure(m.mid[from : from+m.size])
	}
	if done := min(m.at(len(m.frames))-m.start, len(m.mid)); done > 1<<16 {
		m.mid = append(m.mid[:0], m.mid[done:]...)
		m.start += done
	}
}

func (m *levelMeter) measure(mid []float32) {
	for i := range mid {
		m.work[i] = complex(float64(mid[i])*m.fft.window[i], 0)
	}
	m.fft.transform(m.work)
	scale := 1 / (0.375 * float64(m.size) * float64(m.size)) // The power of a loud sine is about 1/2.
	power := func(i int) float64 {
		return 2 * (real(m.work[i])*real(m.work[i]) + imag(m.work[i])*imag(m.work[i])) * scale
	}
	bin := func(hz int) int { return min(max(hz*m.size/m.rate, 1), m.size/2) }
	var f frame
	for b, band := range levelBands {
		sum := 0.0
		for i := bin(band.from); i < bin(band.to); i++ {
			sum += power(i)
		}
		f[b] = float32(sum)
	}
	if len(m.frames)%spectrumGap == 0 {
		for band := range spectrumBands {
			from, to := bin(band*spectrumStep), bin((band+1)*spectrumStep)
			sum := 0.0
			for i := from; i < to; i++ {
				sum += power(i)
			}
			m.spectra = append(m.spectra, float32(max(decibels(sum/float64(max(to-from, 1))*spectrumStep*float64(m.size)/float64(m.rate)), quietest)))
		}
	}
	m.frames = append(m.frames, f)
}

func decibels(power float64) float64 { return 10 * math.Log10(power+1e-20) }

func percentile(values []float64, share float64) float64 {
	if len(values) == 0 {
		return 0
	}
	slices.Sort(values)
	return values[min(int(share*float64(len(values))), len(values)-1)]
}

const (
	// minStep is the smallest step that an encoder leaves, in dB. Music gets quieter
	// gradually: by less than 8 dB in the lossless files that this was tried with.
	minStep = 10
	// stepRoom is how far from the step to look on both sides, in bands.
	stepRoom = 8
)

// step finds where the sound stops all at once, in Hz. Lossy encoders leave out everything
// above some point, and converting the file to a better format doesn't bring it back. Even if
// clipping puts some noise there, most moments show the step. It is 0 if there is none.
func (t *Track) step() int {
	best, size := 0, 0.0
	for band := 110; band+stepRoom < min(spectrumBands, t.Rate/2/spectrumStep); band++ {
		d := t.edge(band * spectrumStep)
		if d >= minStep && d > size {
			best, size = band, d
		} else if best > 0 && band > best+stepRoom {
			break // The lowest step counts.
		}
	}
	return best * spectrumStep
}

// edge returns how much quieter the song gets above a frequency, in dB, or 0 for none.
func (t *Track) edge(hz int) float64 {
	band := hz / spectrumStep
	if band <= stepRoom || band+stepRoom >= min(spectrumBands, t.Rate/2/spectrumStep) {
		return 0
	}
	return t.drop(band-stepRoom, band-1, band+1, band+stepRoom)
}

// drop returns how much quieter the upper bands are than the lower ones, in dB, at the usual
// moment that has any sound in the lower ones.
func (t *Track) drop(low, lowEnd, high, highEnd int) float64 {
	const audible = -80
	var drops []float64
	for at := 0; at+spectrumBands <= len(t.spectra); at += spectrumBands {
		if below := average(t.spectra[at+low : at+lowEnd]); below > audible {
			drops = append(drops, below-average(t.spectra[at+high:at+highEnd]))
		}
	}
	if len(drops) < 8 {
		return 0
	}
	return percentile(drops, 0.5)
}

func average(values []float32) float64 {
	sum := 0.0
	for _, v := range values {
		sum += float64(v)
	}
	return sum / float64(max(len(values), 1))
}

// Cutoff is the highest frequency with sound in it, in Hz.
func (t *Track) Cutoff() int {
	if step := t.step(); step > 0 {
		return step
	}
	// The loudest quarter of the moments, because a cymbal doesn't play all the time.
	var values []float64
	level := func(band int) float64 {
		values = values[:0]
		for at := band; at < len(t.spectra); at += spectrumBands {
			values = append(values, float64(t.spectra[at]))
		}
		return percentile(values, 0.75)
	}
	middle := level(20)
	for band := min(spectrumBands, t.Rate/2/spectrumStep) - 1; band > 0; band-- {
		if level(band) > max(middle-70, quietest+6) {
			return (band + 1) * spectrumStep
		}
	}
	return 0
}
