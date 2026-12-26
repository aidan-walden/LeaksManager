package applemusic

import (
	"math"
	"testing"

	. "leaks-manager/internal/audio/audiotest"
)

// Encoders leave out the last bit of a long fade, which nobody can hear.
func TestAConversionMayLoseTheEndOfAFade(t *testing.T) {
	song := Mix(Beat(21, 30), Voice(21, 30), 0)
	for i := range song {
		song[i] *= float32(math.Exp(-3 * max(0, float64(i)/Rate-10) / 10))
	}
	dir := t.TempDir()
	sent := WAV(t, dir, "sent.wav", song)
	for _, test := range []struct {
		name    string
		seconds float64
		want    bool
	}{{"all", 30, true}, {"a second less", 28.9, true}, {"much less", 26, false}} {
		got, err := sameAudio(t.Context(), sent, WAV(t, dir, "received.wav", append(Cut(song, 0, test.seconds), Silence(30-test.seconds)...)), 30_000)
		if err != nil || got != test.want {
			t.Errorf("%s: %v, %v", test.name, got, err)
		}
	}
}
