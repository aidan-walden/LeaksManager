package audio

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"math/cmplx"
	"os"

	"recursiveai.org/go/oneaudio"
)

const (
	// lowRate is enough to compare what is played, and keeps a song small in memory.
	lowRate = 8000
	// maxSeconds limits what a small file can unpack to.
	maxSeconds = 20 * 60

	trebleRate   = 8000
	trebleCenter = 8000                // Hz
	trebleLength = 6 * 60 * trebleRate // is enough to judge a song by
)

// ErrTooLong means that a file is longer than the app compares.
var ErrTooLong = fmt.Errorf("the file is longer than %d minutes", maxSeconds/60)

// Track is a decoded song, reduced to what a comparison needs.
type Track struct {
	Rate    int
	Seconds float64
	// low is what both channels share, at lowRate, and side what they don't. side is empty for
	// a file with one channel.
	low, side  []float32
	treble     []complex64 // from 4 to 12 kHz, moved down to zero, at trebleRate
	frames     []frame     // of what the channels share, every frameTime
	sideFrames []frame
	spectra    []float32 // of levelMeter
}

// Hash identifies the audio of a file: it stays the same whatever happens to the tags, and is
// another one for every other encode. It also works for clips that are too short to compare.
func Hash(ctx context.Context, path string) (string, error) {
	return hashFile(ctx, path, 0)
}

// hashFile is Hash for a file with at most so many frames, or 0 for the usual limit.
func hashFile(ctx context.Context, path string, limit int) (result string, err error) {
	defer func() {
		if r := recover(); r != nil {
			result, err = "", fmt.Errorf("decode the file: %v", r)
		}
	}()
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	d, err := open(f)
	if err != nil {
		return "", err
	}
	format := d.Format()
	if format.Channels < 1 || format.Channels > 8 || format.SampleRate < 1 {
		return "", ErrUnsupported
	}
	limit = cmp.Or(limit, maxSeconds*format.SampleRate)
	sum := newSampleHash(format)
	buf := make([]float32, 8192*format.Channels)
	for frames := 0; ; {
		n, err := d.Read(buf)
		if errors.Is(err, io.EOF) {
			if frames == 0 {
				return "", errors.New("the file has no audio")
			}
			return sum.String(), nil
		}
		if err = cmp.Or(err, ctx.Err()); err != nil {
			return "", err
		}
		if frames += n; frames > limit {
			return "", ErrTooLong
		}
		sum.add(buf[:n*format.Channels])
	}
}

// sampleHash is the sum that Hash returns.
type sampleHash struct {
	sum hash.Hash
	raw []byte
}

func newSampleHash(format oneaudio.Format) *sampleHash {
	h := &sampleHash{sum: sha256.New()}
	fmt.Fprintln(h.sum, format.Channels, format.SampleRate)
	return h
}

func (h *sampleHash) add(samples []float32) {
	h.raw = h.raw[:0]
	for _, v := range samples {
		h.raw = binary.LittleEndian.AppendUint32(h.raw, math.Float32bits(v))
	}
	h.sum.Write(h.raw)
}

func (h *sampleHash) String() string { return hex.EncodeToString(h.sum.Sum(nil)) }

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
	lowpass, sidepass := newResampler(format.SampleRate, lowRate), newResampler(format.SampleRate, lowRate)
	treble := newTuner(format.SampleRate)
	levels := newLevelMeter(format.SampleRate)
	buf := make([]float32, 8192*format.Channels)
	mid, side := make([]float32, 8192), make([]float32, 8192)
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
		for i := range n {
			mid[i], side[i] = split(buf[i*format.Channels : (i+1)*format.Channels])
		}
		track.low = lowpass.write(track.low, mid[:n])
		if format.Channels > 1 {
			track.side = sidepass.write(track.side, side[:n])
		}
		if len(track.treble) < trebleLength {
			track.treble = treble.write(track.treble, mid[:n])
		}
		levels.write(mid[:n], side[:n])
	}
	if frames < format.SampleRate {
		return nil, errors.New("the file has less than a second of audio")
	}
	end := make([]float32, lowpass.reach+1)
	track.low = lowpass.write(track.low, end)
	if format.Channels > 1 {
		track.side = sidepass.write(track.side, end)
	}
	track.Seconds = float64(frames) / float64(format.SampleRate)
	track.frames, track.sideFrames, track.spectra = levels.frames, levels.sides, levels.spectra
	return track, nil
}

// split returns the average of a sample's channels, and half the difference of the first two.
func split(sample []float32) (mid, side float32) {
	for _, v := range sample {
		mid += v
	}
	mid /= float32(len(sample))
	if len(sample) > 1 {
		side = (sample[0] - sample[1]) / 2
	}
	if v := float64(mid + side); math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, 0
	}
	return mid, side
}

// resampler converts to a lower rate, a piece at a time.
type resampler struct {
	step   float64 // input samples per output sample
	reach  int     // input samples on each side
	kernel []float32
	in     []float32
	next   float64 // where the next output sample is in in
}

const kernelSteps = 64 // per input sample

func newResampler(rate, to int) *resampler {
	const zeros = 10
	step := float64(rate) / float64(to)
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

// tuner picks out the treble, as a radio does with a station.
type tuner struct {
	re, im      *resampler
	turn, step  complex128
	cos, sin    []float32
	outRe, outI []float32
}

func newTuner(rate int) *tuner {
	return &tuner{re: newResampler(rate, trebleRate), im: newResampler(rate, trebleRate), turn: 1,
		step: cmplx.Rect(1, -2*math.Pi*trebleCenter/float64(rate))}
}

func (t *tuner) write(out []complex64, in []float32) []complex64 {
	t.cos, t.sin = t.cos[:0], t.sin[:0]
	for _, v := range in {
		t.cos, t.sin = append(t.cos, v*float32(real(t.turn))), append(t.sin, v*float32(imag(t.turn)))
		t.turn *= t.step
	}
	t.turn /= complex(cmplx.Abs(t.turn), 0)
	t.outRe, t.outI = t.re.write(t.outRe[:0], t.cos), t.im.write(t.outI[:0], t.sin)
	for i := range t.outRe {
		out = append(out, complex(t.outRe[i], t.outI[i]))
	}
	return out
}
