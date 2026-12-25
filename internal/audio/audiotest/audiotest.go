// Package audiotest makes music for tests. The same seed always gives the same song.
package audiotest

import (
	"encoding/binary"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
)

const Rate = 44_100

// Tables, because the race detector makes math.Sin slow.
var (
	sines   [1 << 14]float64
	weights [16]float64
)

func init() {
	for i := range sines {
		sines[i] = math.Sin(2 * math.Pi * float64(i) / float64(len(sines)))
	}
	for i := range weights {
		weights[i] = 1 / math.Sqrt(float64(i+1))
	}
}

func sine(turns float64) float64 { return sines[int(turns*float64(len(sines)))&(len(sines)-1)] }

// Beat returns the instruments of a song, in mono.
func Beat(seed uint64, seconds float64) []float32 {
	rng := rand.New(rand.NewPCG(seed, 1))
	out := make([]float32, int(seconds*Rate))
	root := 90 + 60*rng.Float64()
	for beat := 0.0; beat < seconds; beat += 0.35 {
		at := int((beat + 0.02*rng.Float64()) * Rate) // Nobody plays exactly the same twice.
		add(out, at, 0.12, 0.25, 30, func(float64) float64 { return 2*rng.Float64() - 1 })
		for range 2 {
			pitch := root * math.Pow(2, float64([]int{0, 3, 5, 7, 10, 12, 15}[rng.IntN(7)])/12) * float64(1+rng.IntN(3))
			phases := [12]float64{}
			for i := range phases {
				phases[i] = rng.Float64()
			}
			add(out, at, 0.9, 0.1, 3, func(t float64) (sum float64) {
				for i, phase := range phases {
					sum += sine(pitch*float64(i+1)*t+phase) * weights[i]
				}
				return sum
			})
		}
	}
	return out
}

// Bass returns the low notes of a song, below 100 Hz.
func Bass(seed uint64, seconds float64) []float32 {
	rng := rand.New(rand.NewPCG(seed, 3))
	out := make([]float32, int(seconds*Rate))
	for at := 0.0; at < seconds; at += 0.7 {
		pitch := 45 + 40*rng.Float64()
		add(out, int(at*Rate), 0.65, 0.4, 2, func(t float64) float64 { return sine(pitch*t) * min(1, 50*t, 20*(0.65-t)) })
	}
	return out
}

// Voice returns something like singing, to put over a beat. Another seed is another take.
func Voice(seed uint64, seconds float64) []float32 {
	rng := rand.New(rand.NewPCG(seed, 2))
	out := make([]float32, int(seconds*Rate))
	for at := 0.0; at < seconds; {
		length := 0.2 + 0.5*rng.Float64()
		pitch, glide := 160+200*rng.Float64(), 60*(rng.Float64()-0.5)
		add(out, int(at*Rate), length, 0.25, 0.5, func(t float64) (sum float64) {
			for i := 1; i <= 14; i++ {
				sum += sine(float64(i)*(pitch*t+glide*t*t)) * weights[i-1]
			}
			return sum / 2
		})
		at += length + 0.1*rng.Float64()
	}
	return out
}

func add(out []float32, at int, length, volume, decay float64, sound func(t float64) float64) {
	for i := range int(length * Rate) {
		if at+i >= len(out) {
			return
		}
		t := float64(i) / Rate
		out[at+i] += float32(volume * math.Exp(-decay*t) * sound(t))
	}
}

// Mix adds b on top of a, from a time in seconds.
func Mix(a, b []float32, from float64) []float32 {
	out := append([]float32(nil), a...)
	for i, v := range b {
		if at := int(from*Rate) + i; at < len(out) {
			out[at] += v
		}
	}
	return out
}

// Scale makes a song louder or quieter.
func Scale(a []float32, factor float32) []float32 {
	out := make([]float32, len(a))
	for i, v := range a {
		out[i] = v * factor
	}
	return out
}

// Cut returns the part between two times.
func Cut(a []float32, from, to float64) []float32 {
	return append([]float32(nil), a[int(from*Rate):min(int(to*Rate), len(a))]...)
}

// Silence is that many seconds of nothing.
func Silence(seconds float64) []float32 { return make([]float32, int(seconds*Rate)) }

// Speed plays a song faster, and higher with it.
func Speed(a []float32, factor float64) []float32 {
	out := make([]float32, int(float64(len(a)-1)/factor))
	for i := range out {
		at := float64(i) * factor
		whole := int(at)
		part := float32(at - float64(whole))
		out[i] = a[whole]*(1-part) + a[min(whole+1, len(a)-1)]*part
	}
	return out
}

// Dull leaves out what is above a frequency, as an encoder does.
func Dull(a []float32, hz float64) []float32 {
	const reach = 128
	var kernel [2*reach + 1]float64
	for i := range kernel {
		x := float64(i - reach)
		kernel[i] = 2 * hz / Rate
		if x != 0 {
			kernel[i] = math.Sin(2*math.Pi*hz/Rate*x) / (math.Pi * x)
		}
		// A Blackman window.
		w := math.Pi * float64(i) / reach
		kernel[i] *= 0.42 - 0.5*math.Cos(w) + 0.08*math.Cos(2*w)
	}
	out := make([]float32, len(a))
	for i := range out {
		sum := 0.0
		for j := max(0, i-reach); j <= min(len(a)-1, i+reach); j++ {
			sum += float64(a[j]) * kernel[j-i+reach]
		}
		out[i] = float32(sum)
	}
	return out
}

// Hats returns a hi-hat for a beat.
func Hats(seed uint64, seconds float64) []float32 {
	rng := rand.New(rand.NewPCG(seed, 4))
	noise := make([]float32, int(seconds*Rate))
	for i := range noise {
		noise[i] = 2*rng.Float32() - 1
	}
	low := Dull(noise, 6000)
	out := make([]float32, len(noise))
	for at := 0.0; at < seconds; at += 0.175 {
		start := int(at * Rate)
		add(out, start, 0.06, 0.3, 40, func(t float64) float64 {
			i := min(start+int(t*Rate), len(noise)-1)
			return float64(noise[i] - low[i])
		})
	}
	return out
}

// Echo adds a room to a song.
func Echo(a []float32) []float32 {
	rng := rand.New(rand.NewPCG(1, 5))
	out := append([]float32(nil), a...)
	for range 40 {
		delay := 0.02 + 0.4*rng.Float64()
		out = Mix(out, Scale(a, float32((rng.Float64()-0.5)*math.Exp(-4*delay))), delay)
	}
	return out
}

// Clip cuts off what is too loud for a file, at the volume that WAV writes.
func Clip(a []float32, volume float32) []float32 {
	out := Scale(a, volume)
	for i, v := range out {
		out[i] = max(-1/loudest, min(v, 1/loudest))
	}
	return out
}

// loudest is how much WAV turns songs down, so that most of them aren't clipped.
const loudest = 0.6

// WAV writes a song to a new file in dir and returns its path.
func WAV(t testing.TB, dir, name string, song []float32) string {
	t.Helper()
	return write(t, dir, name, song)
}

// StereoWAV is WAV for a song with two channels.
func StereoWAV(t testing.TB, dir, name string, left, right []float32) string {
	t.Helper()
	return write(t, dir, name, left, right)
}

func write(t testing.TB, dir, name string, channels ...[]float32) string {
	t.Helper()
	n, length := uint32(len(channels)), len(channels[0])
	size := 2 * len(channels) * length
	data := make([]byte, 44+size)
	copy(data, "RIFF")
	binary.LittleEndian.PutUint32(data[4:], uint32(len(data)-8))
	copy(data[8:], "WAVEfmt ")
	for i, v := range []uint32{16, 1 | n<<16, Rate, Rate * 2 * n, 2*n | 16<<16} {
		binary.LittleEndian.PutUint32(data[16+4*i:], v)
	}
	copy(data[36:], "data")
	binary.LittleEndian.PutUint32(data[40:], uint32(size))
	for c, song := range channels {
		for i, v := range song {
			binary.LittleEndian.PutUint16(data[44+2*(i*len(channels)+c):], uint16(int16(max(-1, min(v*loudest, 1))*32767)))
		}
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}
