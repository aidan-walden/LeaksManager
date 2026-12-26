package audio

import "math"

// Info is what a file is encoded as.
type Info struct {
	Codec    string // "MP3", "AAC", "FLAC", …
	Lossless bool
	Kbps     int
	Channels int
	Rate     int // Hz
	// Cutoff is Track.Cutoff, or 0 if the file wasn't decoded.
	Cutoff int
	// Mono means that both channels are the same.
	Mono bool
}

// lossless is the bitrate that a lossless file counts as.
const lossless = 1411

// Bitrate returns the bitrate of a stereo MP3 that sounds about as good, so that different
// codecs can be compared. It is 0 if unknown.
func (i Info) Bitrate() int { return i.bitrate(i.Channels == 1) }

func (i Info) mono() bool { return i.Mono || i.Channels == 1 }

func (i Info) bitrate(mono bool) int {
	if i.Lossless {
		return lossless
	}
	kbps := float64(i.Kbps)
	if mono {
		kbps *= 2
	}
	switch i.Codec {
	case "AAC":
		kbps *= 1.25
	case "Opus", "Vorbis":
		kbps *= 1.3
	}
	return min(int(kbps), lossless-1)
}

// expectedCutoff is how far the treble reaches at least in a file that is as good as its
// bitrate, if the music has any.
func (i Info) expectedCutoff() int {
	for _, step := range []struct{ kbps, cutoff int }{{lossless, 21_000}, {300, 19_500}, {230, 19_000}, {180, 18_000}, {150, 17_000}, {120, 15_500}} {
		if i.Bitrate() >= step.kbps {
			return min(step.cutoff, i.Rate/2-1000)
		}
	}
	return 0
}

// Quality says how the sound of a file compares with that of the user's.
type Quality int

const (
	QualitySame Quality = iota
	// QualityBetter is only for what can be measured without a doubt.
	QualityBetter
	QualityWorse
	// QualityCopy is for a higher bitrate with exactly the sound of yours: a copy of it.
	QualityCopy
	// QualityUnclear is for a higher bitrate that may or may not be heard, and QualityDull
	// for one whose treble ends too early for it, as in a copy of a worse file. Some music
	// has no treble, so that proves nothing.
	QualityUnclear
	QualityDull
	// QualityClearer is for more treble at the same bitrate, and QualityMixed for more treble
	// at a lower one.
	QualityClearer
	QualityMixed
)

// ratio returns how many times the bitrate of yours theirs has. Mono only needs half of it,
// but that is no gain if the other file is in stereo.
func ratio(yours, theirs Info) float64 {
	twiceYours, twiceTheirs := yours.mono(), theirs.mono() && yours.mono()
	if y := yours.bitrate(twiceYours); y > 0 {
		return float64(theirs.bitrate(twiceTheirs)) / float64(y)
	}
	return 0
}

// Higher reports whether a file claims to be clearly better than another one.
func Higher(theirs, yours Info) bool {
	return ratio(yours, theirs) >= 1.2
}

// maxEdge is the largest Edge that music has by itself.
const maxEdge = 5.6 // dB

// JudgeQuality compares two decoded files by their bitrate and by what is left of the treble,
// because converting a file to a better format doesn't bring back what is lost.
func JudgeQuality(yours, theirs Info, d Detail) Quality {
	gain := theirs.Cutoff - yours.Cutoff // in Hz
	times := ratio(yours, theirs)
	lower := times > 0 && times <= 1/1.2
	switch {
	case times >= 1.2:
		// Encoding the original again leaves out other things, so this is made from yours.
		alike := !yours.Lossless && yours.Kbps < 200 && d.Treble[0] >= 0.998 && d.Treble[1] >= 0.995
		// The higher a sound is, the more of it an encoder changes. If it is the other way round,
		// the top was made up, for example by clipping a copy.
		madeUp := d.Treble[1] > d.Treble[0]+0.003
		// The bitrate that a better one can be told from. An MP3 at 320 kbps can be made from Opus
		// at 128 kbps, and nothing in it shows that.
		largest := 180
		if theirs.Lossless {
			largest = 256
		}
		switch {
		case alike && gain < 500 && gain > -500:
			return QualityCopy
		case theirs.Cutoff < theirs.expectedCutoff(), gain <= -1500:
			return QualityDull
		case times >= 1.6 && !alike && !madeUp && yours.Bitrate() < largest && gain >= 1000 && d.Edge < maxEdge && d.clean(yours):
			return QualityBetter
		}
		return QualityUnclear
	case gain >= 1500 && lower:
		return QualityMixed
	case gain >= 1500:
		return QualityClearer
	case gain <= -1500 || lower:
		return QualityWorse
	}
	return QualitySame
}

// clean reports whether theirs has as much of the original as a good copy. What Opus leaves
// out of the treble at a low bitrate is replaced by noise, so that nothing is missing there at
// first sight, and it isn't as exact in the bass either.
func (d Detail) clean(yours Info) bool {
	low, high, bass := 0.965, 0.93, 0.9984
	switch b := yours.Bitrate(); { // Less can be compared if yours isn't good itself.
	case b < 80:
		low, high, bass = 0.5, 0, 0.98
	case b < 120:
		low, high, bass = 0.86, 0.6, 0.99
	case b < 180:
		low, high = 0.905, 0.85
	}
	return d.Treble[0] >= low && d.Treble[1] >= high && d.Bass >= bass
}

// OtherMix reports whether the same recording sounds mixed differently in both files: with
// other drums, louder vocals, an equalizer or an echo.
func (d Detail) OtherMix(yours, theirs Info) bool {
	weakest, bass, level, treble, match := 0.97, 0.99, 0.6, 0.6, 0.75
	switch kbps := min(yours.kbps(), theirs.kbps()); { // The less there is, the less is the same.
	case kbps < 80:
		weakest, bass, level, treble, match = 0.9, 0.97, 0.9, 1.2, 0.5
	case kbps < 120:
		weakest, bass, level, treble, match = 0.95, 0.98, 0.9, 1.2, 0.5
	}
	return d.Weakest < weakest || d.Bass < bass || max(d.Balance, d.Wobble) > level || max(d.TrebleBalance, d.TrebleWobble) > treble ||
		d.Treble[0] > 0 && d.Treble[0] < match
}

// OtherSides reports whether something else plays on the left or on the right.
func (d Detail) OtherSides(yours, theirs Info) bool {
	weakest, width, jumps := 0.4, 2.5, 6
	switch kbps := min(yours.kbps(), theirs.kbps()); { // Below 192 kbps little is left as it was.
	case kbps >= 190:
		weakest, width, jumps = 0.88, 1, 4
	case kbps >= 120:
		weakest, width, jumps = 0.55, 1, 4
	}
	s := d.Sides
	return d.Stereo == StereoOther || s.Weakest < weakest || math.Abs(s.Width) > width || s.Swapped || s.Jumps >= jumps || s.Longest >= 1
}

// SoundsAsGood reports whether theirs has all of the treble of yours. Only two copies of one
// original at a high bitrate do, or a copy of yours: a conversion loses some of it.
func (d Detail) SoundsAsGood() bool { return d.Treble[0] >= 0.995 && d.Treble[1] >= 0.988 }

func (i Info) kbps() int {
	if i.Lossless {
		return lossless
	}
	return i.Kbps
}
