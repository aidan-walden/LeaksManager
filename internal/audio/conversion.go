package audio

import (
	"context"
	"math"
)

const (
	// MaxFade is how many seconds of a long fade can get lost when a song is converted.
	MaxFade = 1.5
	// fadeLevel is the power of the loudest moment in that, next to silence: 25 dB below the
	// loud parts of the song.
	fadeLevel = 300
	// sameClock is how much longer an encoder can make a file, in seconds.
	sameClock = 0.15
	// shortSong is how many seconds Compare needs, and OtherMix too: it goes by the worst moments,
	// and with only a few of them one says nothing.
	shortSong = 8
)

// IsConversion reports whether converted can be nothing else than original in another format:
// the same mix, without a passage that differs, and complete. Only the last bit of a fade can be
// missing.
//
// fromStart is for a file that must begin where the original does. Then it also works for a short
// song, and for one that repeats itself, which Compare can't line up.
func IsConversion(ctx context.Context, original, converted *Track, ofOriginal, ofConverted Info, fromStart bool) (bool, error) {
	m := newMatcher(original, converted)
	var c Comparison
	if fromStart && math.Abs(original.Seconds-converted.Seconds) <= sameClock {
		m.short = true
		offset := 0
		for range 2 { // An encoder can add a moment at the start, which the second round makes up for.
			all, err := m.segments(ctx, offset, 1)
			if err != nil {
				return false, err
			}
			if len(all) == 0 {
				break
			}
			c = m.judge(all, offset)
			offset = int(math.Round(c.Offset * lowRate))
		}
	}
	if c.Sameness != Same || c.Matching < 1 {
		var err error
		if c, err = Compare(ctx, original, converted); err != nil {
			return false, err
		}
	}
	if c.Sameness != Same || len(c.Passages) > 0 {
		return false, nil
	}
	if original.Seconds >= shortSong && c.Detail.OtherMix(ofOriginal, ofConverted) {
		return false, nil
	}
	return original.fades(c.YoursFrom, c.ExtraStart, m.quietYours) && original.fades(c.YoursTo-c.ExtraEnd, c.ExtraEnd, m.quietYours) &&
		converted.fades(c.TheirsFrom, c.MissingStart, m.quietTheirs) && converted.fades(c.TheirsTo-c.MissingEnd, c.MissingEnd, m.quietTheirs), nil
}

// fades reports whether a part at the start or the end is short, and too quiet to be missed.
func (t *Track) fades(from, length, quiet float64) bool {
	if length > MaxFade {
		return false
	}
	const block = lowRate / 20
	to := min(int((from+length)*lowRate), len(t.low))
	for at := max(int(from*lowRate), 0); at < to; at += block {
		if power(t.low[at:min(at+block, to)]) > quiet*fadeLevel {
			return false
		}
	}
	return true
}
