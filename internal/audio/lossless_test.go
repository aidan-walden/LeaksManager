package audio

import (
	"bytes"
	"encoding/binary"
	"errors"
	"flag"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	sdkmp4 "github.com/SyngUp/amcore-hiro-go/mp4"

	"leaks-manager/internal/audio/audiotest"
)

var realWAV = flag.String("wav", "", "a WAV file to convert to ALAC, for trying it with a real song")

// pcm makes a WAV file with whole samples of 8 to 32 bits, or with 32-bit floats for bits = 0.
func pcm(t testing.TB, channels, rate, bits int, samples []float64) string {
	t.Helper()
	kind, width := 1, bits
	if bits == 0 {
		kind, width = 3, 32
	}
	b := []byte("RIFF\x00\x00\x00\x00WAVEfmt \x10\x00\x00\x00")
	b = binary.LittleEndian.AppendUint16(b, uint16(kind))
	b = binary.LittleEndian.AppendUint16(b, uint16(channels))
	b = binary.LittleEndian.AppendUint32(b, uint32(rate))
	b = binary.LittleEndian.AppendUint32(b, uint32(rate*channels*width/8))
	b = binary.LittleEndian.AppendUint16(b, uint16(channels*width/8))
	b = binary.LittleEndian.AppendUint16(b, uint16(width))
	b = binary.LittleEndian.AppendUint32(append(b, "data"...), uint32(len(samples)*width/8))
	for _, v := range samples {
		if bits == 0 {
			b = binary.LittleEndian.AppendUint32(b, math.Float32bits(float32(v)))
			continue
		}
		limit := math.Ldexp(1, bits-1)
		whole := uint32(int32(max(-limit, min(math.Round(v*limit), limit-1))))
		if bits == 8 {
			whole += 128
		}
		b = append(b, binary.LittleEndian.AppendUint32(nil, whole)[:bits/8]...)
	}
	path := filepath.Join(t.TempDir(), "a.wav")
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func toALAC(t testing.TB, wav string) string {
	t.Helper()
	dst, err := os.Create(filepath.Join(t.TempDir(), "a.m4a"))
	if err != nil {
		t.Fatal(err)
	}
	defer dst.Close()
	if err := WriteALAC(t.Context(), dst, wav); err != nil {
		t.Fatal(err)
	}
	return dst.Name()
}

func hashOf(t testing.TB, path string) string {
	t.Helper()
	hash, err := Hash(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	return hash
}

// sounds are the hard cases for the predictor and the coder.
func sounds(n int) map[string][]float64 {
	random := rand.New(rand.NewPCG(1, 2))
	all := map[string][]float64{}
	make1 := func(name string, f func(i int) float64) {
		s := make([]float64, n)
		for i := range s {
			s[i] = f(i)
		}
		all[name] = s
	}
	make1("silence", func(int) float64 { return 0 })
	make1("noise", func(int) float64 { return random.Float64()*2 - 1 })
	make1("quiet noise", func(int) float64 { return (random.Float64()*2 - 1) / 5000 })
	make1("extremes", func(int) float64 { return float64(random.IntN(2)*2 - 1) })
	make1("square", func(i int) float64 { return float64(i/101%2*2 - 1) })
	make1("tone", func(i int) float64 { return 0.8 * math.Sin(float64(i)/17) })
	make1("clicks", func(i int) float64 {
		if random.IntN(3000) == 0 {
			return random.Float64()*2 - 1
		}
		return 0
	})
	make1("tone, silence, noise", func(i int) float64 {
		switch i / 5000 % 3 {
		case 0:
			return 0.5 * math.Sin(float64(i)/40)
		case 1:
			return 0
		}
		return random.Float64()*2 - 1
	})
	return all
}

func TestWriteALACKeepsEverySample(t *testing.T) {
	ffmpeg, _ := exec.LookPath("ffmpeg")
	for _, format := range []struct{ channels, rate, bits int }{{2, 44100, 16}, {1, 44100, 16}, {2, 48000, 24}, {1, 96000, 24}, {2, 192000, 24}, {1, 22050, 8}} {
		for _, n := range []int{1, 7, 4096, 4097, 150_001} { // frames
			for name, sound := range sounds(n * format.channels) {
				wav := pcm(t, format.channels, format.rate, format.bits, sound)
				m4a := toALAC(t, wav)
				if hashOf(t, wav) != hashOf(t, m4a) {
					t.Errorf("%v, %d frames of %s: the samples differ", format, n, name)
				}
				if ffmpeg == "" || n < 4097 {
					continue
				}
				// Another decoder, which wasn't written together with this encoder.
				decode := func(path string) []byte {
					out, err := exec.Command(ffmpeg, "-v", "error", "-xerror", "-i", path, "-f", "s32le", "-").Output()
					if err != nil {
						t.Errorf("%v, %d frames of %s: ffmpeg: %v", format, n, name, err)
					}
					return out
				}
				if !bytes.Equal(decode(wav), decode(m4a)) {
					t.Errorf("%v, %d frames of %s: ffmpeg hears other samples", format, n, name)
				}
			}
		}
	}
}

// The SDK says no to an upload if it can't tell what is in the file.
func TestALACForTheUpload(t *testing.T) {
	for _, rate := range []int{44100, 96000} {
		data, err := os.ReadFile(toALAC(t, pcm(t, 2, rate, 24, make([]float64, 20_000))))
		if err != nil {
			t.Fatal(err)
		}
		info, err := sdkmp4.ProbeAudioInfo(bytes.NewReader(data), int64(len(data)))
		if err != nil || info.Codec != "alac" || info.SampleRate != rate {
			t.Errorf("%d Hz: %+v, %v", rate, info, err)
		}
	}
}

func TestWriteALACMakesSongsSmaller(t *testing.T) {
	song := audiotest.Beat(1, 20)
	wav := audiotest.StereoWAV(t, t.TempDir(), "a.wav", song, audiotest.Scale(song, 0.9))
	before, after := fileSize(t, wav), fileSize(t, toALAC(t, wav))
	if after > before*9/10 {
		t.Errorf("%d bytes became %d", before, after)
	}
}

func fileSize(t testing.TB, path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Size()
}

func TestWriteALACOfSamplesThatDoNotFit(t *testing.T) {
	loud := []float64{0, 0.5, 1.7, -3, math.NaN(), math.Inf(1), 0.25}
	got, want := hashOf(t, toALAC(t, pcm(t, 1, 44100, 0, loud))), hashOf(t, pcm(t, 1, 44100, 24, []float64{0, 0.5, 1, -1, 0, 1, 0.25}))
	if got != want {
		t.Error("floating point isn't rounded to 24 bits")
	}
	if got := hashOf(t, toALAC(t, pcm(t, 1, 44100, 32, []float64{0.5, -0.25}))); got != hashOf(t, pcm(t, 1, 44100, 24, []float64{0.5, -0.25})) {
		t.Error("32 bits aren't rounded to 24")
	}
}

func TestWriteALACRefuses(t *testing.T) {
	refuse := func(path string) error {
		dst, err := os.Create(filepath.Join(t.TempDir(), "a.m4a"))
		if err != nil {
			t.Fatal(err)
		}
		defer dst.Close()
		return WriteALAC(t.Context(), dst, path)
	}
	for name, path := range map[string]string{"surround": pcm(t, 6, 44100, 16, make([]float64, 600)), "an MP3": "testdata/mp3-160.mp3", "an M4A": "testdata/aac.m4a"} {
		if err := refuse(path); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := refuse(pcm(t, 2, 44100, 16, nil)); err == nil {
		t.Error("a file without audio")
	}
}

func TestRealWAV(t *testing.T) {
	if *realWAV == "" {
		t.Skip("only with -wav")
	}
	m4a := toALAC(t, *realWAV)
	t.Log("before", strconv.FormatInt(fileSize(t, *realWAV), 10), "after", fileSize(t, m4a))
	if hashOf(t, m4a) != hashOf(t, *realWAV) {
		t.Error("the samples differ")
	}
}
