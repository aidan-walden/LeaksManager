package audio

import (
	"math"
	"testing"

	. "leaks-manager/internal/audio/audiotest"
)

func TestIsConversion(t *testing.T) {
	t.Parallel()
	const n = 40
	beat, bass, voice := Beat(21, n), Bass(21, n), Voice(21, n-2)
	mix := func(ofBass, ofVoice float32) []float32 {
		return Mix(Mix(beat, Scale(bass, ofBass), 0), Scale(voice, ofVoice), 1)
	}
	song := mix(1, 1)
	// instead puts something else in a part of the song.
	instead := func(song []float32, at float64, other []float32) []float32 {
		out := append([]float32(nil), song...)
		copy(out[int(at*Rate):], other)
		return out
	}
	fade := append([]float32(nil), song...)
	for i := range fade {
		fade[i] *= float32(math.Exp(-3 * max(0, float64(i)/Rate-10) / 10))
	}
	repeat := func(piece []float32, times int) (out []float32) {
		for range times {
			out = append(out, piece...)
		}
		return out
	}
	outro := append(append([]float32(nil), song...), Scale(Cut(song, 0, 5), 0.01)...)
	loop := repeat(Mix(Beat(4, 2.1), Bass(4, 2.1), 0), 40)
	short := Cut(song, 3, 9)
	for _, test := range []struct {
		name                string
		original, converted []float32
		fromStart, anywhere bool
	}{
		{"the same", song, song, true, true},
		{"an encoder's delay", song, append(Silence(0.05), song...), true, true},
		{"quieter", song, Scale(song, 0.5), true, true},
		{"louder vocals", song, mix(1, 1.6), false, false},
		{"louder bass", song, mix(1.8, 1), false, false},
		{"silent in the middle", song, instead(song, 20, Silence(5)), false, false},
		{"silent for a moment", song, instead(song, 20, Silence(0.5)), false, false},
		{"silent near the end", song, instead(song, n-4, Silence(2)), false, false},
		{"silent at the end", song, instead(song, n-4, Silence(4)), false, false},
		{"another ending", song, instead(song, n-15, Beat(77, 15)), false, false},
		{"stops a second early", song, Cut(song, 0, n-1), false, false},
		{"the last second is silent", song, instead(song, n-1, Silence(1)), false, false},
		{"starts a second late", song, instead(song, 0, Silence(1)), false, false},
		{"a second longer", song, append(append([]float32(nil), song...), Beat(5, 1)...), false, false},
		{"without the end of a fade", fade, Cut(fade, 0, n-1.1), true, true},
		{"with only half of a fade", fade, Cut(fade, 0, 20), false, false},
		{"without a quiet outro", outro, Cut(outro, 0, n+1), false, false},
		// Only the start says what belongs together.
		{"a short song", short, short, true, false},
		{"another short song", short, Cut(song, 15, 21), false, false},
		{"a short song with a hole", short, instead(short, 3, Silence(1)), false, false},
		{"a loop", loop, loop, true, false},
		{"a loop that is played less often", loop, loop[:len(loop)*39/40], false, false},
		{"a loop with a hole", loop, instead(loop, 20, Silence(1)), false, false},
		{"a loop that starts elsewhere", loop, append(append([]float32(nil), loop[Rate:]...), loop[:Rate]...), false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			info := Info{Kbps: 256}
			original, converted := track(t, test.original), track(t, test.converted)
			for fromStart, want := range map[bool]bool{true: test.fromStart, false: test.anywhere} {
				if got, err := IsConversion(t.Context(), original, converted, info, info, fromStart); err != nil || got != want {
					t.Errorf("fromStart %v: %v, %v", fromStart, got, err)
				}
			}
		})
	}
}
