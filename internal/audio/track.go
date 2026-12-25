package audio

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
)

const (
	// lowRate is enough to compare what is played, and keeps a song small in memory.
	lowRate = 8000
	// maxSeconds limits what a small file can unpack to.
	maxSeconds = 20 * 60

	spectrumSize  = 4096
	spectrumStep  = 100 // Hz
	spectrumBands = 24_000 / spectrumStep
)

// ErrTooLong means that a file is longer than the app compares.
var ErrTooLong = fmt.Errorf("the file is longer than %d minutes", maxSeconds/60)

// Track is a decoded song, reduced to what a comparison needs.
type Track struct {
	Rate    int
	Seconds float64
	low     []float32 // mono, at lowRate
	// spectrum is the average power in steps of spectrumStep.
	spectrum [spectrumBands]float64
}

// Load decodes a whole file.
func Load(ctx context.Context, path string) (track *Track, err error) {
	defer func() { // A decoder must not take the app down with it.
		if r := recover(); r != nil {
			track, err = nil, fmt.Errorf("decode the file: %v", r)
		}
	}()
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	d, err := open(f)
	if err != nil {
		return nil, err
	}
	format := d.Format()
	if format.Channels < 1 || format.Channels > 8 || format.SampleRate < 8000 || format.SampleRate > 384_000 {
		return nil, ErrUnsupported
	}
	track = &Track{Rate: format.SampleRate}
	lowpass := newResampler(format.SampleRate)
	spectrum := newSpectrum(format.SampleRate)
	buf := make([]float32, 8192*format.Channels)
	mono := make([]float32, 0, 8192)
	frames := 0
	for {
		n, err := d.Read(buf)
		if errors.Is(err, io.EOF) {
			break
		}
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			return nil, err
		}
		if frames += n; frames > maxSeconds*format.SampleRate {
			return nil, ErrTooLong
		}
		mono = mono[:0]
		for i := range n {
			sum := float32(0)
			for _, v := range buf[i*format.Channels : (i+1)*format.Channels] {
				sum += v
			}
			if v := float64(sum); math.IsNaN(v) || math.IsInf(v, 0) {
				sum = 0
			}
			mono = append(mono, sum/float32(format.Channels))
		}
		track.low = lowpass.write(track.low, mono)
		spectrum.write(mono)
	}
	if frames < format.SampleRate {
		return nil, errors.New("the file has less than a second of audio")
	}
	track.low = lowpass.write(track.low, make([]float32, lowpass.reach+1))
	track.Seconds = float64(frames) / float64(format.SampleRate)
	track.spectrum = spectrum.average()
	return track, nil
}

// resampler converts to lowRate, a piece at a time.
type resampler struct {
	step   float64 // input samples per output sample
	reach  int     // input samples on each side
	kernel []float32
	in     []float32
	next   float64 // where the next output sample is in in
}

const kernelSteps = 64 // per input sample

func newResampler(rate int) *resampler {
	const zeros = 10
	step := float64(rate) / lowRate
	cutoff := 0.46 * min(1, 1/step) // of the input rate
	r := &resampler{step: step, reach: int(math.Ceil(zeros / (2 * cutoff)))}
	r.kernel = make([]float32, (r.reach+1)*kernelSteps+1)
	for i := range r.kernel {
		x := float64(i) / kernelSteps
		v := 2 * cutoff
		if x > 0 {
			v = math.Sin(2*math.Pi*cutoff*x) / (math.Pi * x)
		}
		if edge := x / float64(r.reach+1); edge < 1 {
			r.kernel[i] = float32(v * (0.5 + 0.5*math.Cos(math.Pi*edge)))
		}
	}
	r.in = make([]float32, r.reach) // silence before the start
	r.next = float64(r.reach)
	return r
}

func (r *resampler) write(out, in []float32) []float32 {
	r.in = append(r.in, in...)
	for int(r.next)+r.reach+1 < len(r.in) {
		first := int(r.next) - r.reach + 1
		sum := float32(0)
		position := (r.next - float64(first)) * kernelSteps
		for i, v := range r.in[first : int(r.next)+r.reach+1] {
			at := position - float64(i*kernelSteps)
			if at < 0 {
				at = -at
			}
			sum += v * r.kernel[int(at+0.5)]
		}
		out = append(out, sum)
		r.next += r.step
	}
	if done := int(r.next) - r.reach; done > 1<<16 {
		r.in = append(r.in[:0], r.in[done:]...)
		r.next -= float64(done)
	}
	return out
}

// spectrumMeter averages the power of windows spread over the whole song.
type spectrumMeter struct {
	rate    int
	buf     []float32
	skip    int
	fft     *fft
	work    []complex128
	power   [spectrumSize / 2]float64
	windows int
}

func newSpectrum(rate int) *spectrumMeter {
	return &spectrumMeter{rate: rate, fft: newFFT(spectrumSize), work: make([]complex128, spectrumSize)}
}

func (s *spectrumMeter) write(in []float32) {
	for len(in) > 0 {
		if s.skip > 0 {
			n := min(s.skip, len(in))
			s.skip, in = s.skip-n, in[n:]
			continue
		}
		n := min(spectrumSize-len(s.buf), len(in))
		s.buf, in = append(s.buf, in[:n]...), in[n:]
		if len(s.buf) < spectrumSize {
			return
		}
		for i, v := range s.buf {
			s.work[i] = complex(float64(v)*s.fft.window[i], 0)
		}
		s.fft.transform(s.work)
		for i := range s.power {
			re, im := real(s.work[i]), imag(s.work[i])
			s.power[i] += re*re + im*im
		}
		s.windows++
		s.buf, s.skip = s.buf[:0], s.rate/5
	}
}

func (s *spectrumMeter) average() (bands [spectrumBands]float64) {
	var counts [spectrumBands]float64
	for i, p := range s.power {
		if band := i * s.rate / spectrumSize / spectrumStep; band < spectrumBands {
			bands[band] += p
			counts[band]++
		}
	}
	for i := range bands {
		bands[i] /= max(counts[i]*float64(s.windows), 1)
	}
	return bands
}
