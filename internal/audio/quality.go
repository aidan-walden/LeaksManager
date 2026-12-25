package audio

// Info is what a file is encoded as.
type Info struct {
	Codec    string // "MP3", "AAC", "FLAC", …
	Lossless bool
	Kbps     int
	Channels int
	Rate     int // Hz
	// Cutoff is Track.Cutoff, or 0 if the file wasn't decoded.
	Cutoff int
}

// lossless is the bitrate that a lossless file counts as.
const lossless = 1411

// Bitrate returns the bitrate of a stereo MP3 that sounds about as good, so that different
// codecs can be compared. It is 0 if unknown.
func (i Info) Bitrate() int {
	if i.Lossless {
		return lossless
	}
	kbps := float64(i.Kbps)
	if i.Channels == 1 {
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

// expectedCutoff is where encoders leave the treble off at a bitrate, less some room.
func (i Info) expectedCutoff() int {
	for _, step := range []struct{ kbps, cutoff int }{{lossless, 20_500}, {300, 19_500}, {240, 19_000}, {180, 18_000}, {150, 17_000}, {120, 15_500}} {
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
	QualityBetter
	QualityWorse
	// QualityFake is for a higher bitrate without more in the sound: a file that was made
	// from a worse one looks like that.
	QualityFake
	// QualityUnclear is for a higher bitrate that may or may not be heard.
	QualityUnclear
)

// Higher reports whether a file claims to be clearly better than another one.
func Higher(theirs, yours Info) bool {
	return yours.Bitrate() > 0 && float64(theirs.Bitrate()) >= 1.2*float64(yours.Bitrate())
}

// JudgeQuality compares two decoded files by their bitrate and by what is left of the treble,
// because converting a file to a better format doesn't bring back what is lost.
func JudgeQuality(yours, theirs Info) Quality {
	gain := theirs.Cutoff - yours.Cutoff // in Hz
	switch {
	case Higher(theirs, yours):
		switch {
		case gain <= -1000:
			return QualityWorse
		case theirs.Cutoff < theirs.expectedCutoff():
			if gain >= 1000 {
				return QualityBetter
			}
			return QualityFake
		case gain >= 300:
			return QualityBetter
		}
		return QualityUnclear
	case Higher(yours, theirs):
		if gain >= 1500 { // Then yours is the fake one.
			return QualityBetter
		}
		return QualityWorse
	case gain >= 1500:
		return QualityBetter
	case gain <= -1500:
		return QualityWorse
	}
	return QualitySame
}
