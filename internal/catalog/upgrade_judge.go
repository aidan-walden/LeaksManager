package catalog

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"leaks-manager/internal/audio"
	"leaks-manager/internal/metadata"
	"leaks-manager/internal/models"
)

// audioFile is a file with what is known about its sound.
type audioFile struct {
	path  string // full
	info  audio.Info
	secs  float64
	track *audio.Track // nil if it can't be decoded
	err   error        // why not
}

func infoOf(p metadata.Properties) audio.Info {
	return audio.Info{Codec: p.Codec, Lossless: p.Lossless, Kbps: p.Kbps, Channels: p.Channels, Rate: p.SampleRate}
}

func (f *audioFile) describe(storedPath string) models.UpgradeFile {
	return models.UpgradeFile{Path: &storedPath, Format: f.info.Codec, Lossless: f.info.Lossless, Kbps: f.info.Kbps, Seconds: f.secs}
}

// verdict is what a comparison comes to. An empty certainty means that the file isn't better.
type verdict struct {
	certainty                 models.UpgradeCertainty
	reasons, drawbacks, notes []string
	offset                    float64
	rejection                 string
}

// judge decides whether a file is an upgrade. Only what is certain counts as confirmed:
// everything else is for the user to hear.
func judge(c candidate, yours, theirs *audioFile, compared audio.Comparison) (v verdict) {
	canTag := metadata.CanWrite(theirs.path)
	untaggable := fmt.Sprintf("%s files can't carry the title, artwork and other details, so those stay in the library only", theirs.info.Codec)
	if yours.track == nil || theirs.track == nil {
		// Without the sound there is only what the files and the sheet say.
		if err := theirs.err; err != nil && !errors.Is(err, audio.ErrUnsupported) && !errors.Is(err, audio.ErrTooLong) && !errors.Is(err, context.DeadlineExceeded) {
			return verdict{rejection: "The file is damaged."}
		}
		v.certainty = models.UpgradeUnchecked
		if audio.Higher(theirs.info, yours.info) {
			v.reasons = append(v.reasons, bitrates(yours.info, theirs.info))
		} else if audio.Higher(yours.info, theirs.info) {
			v.drawbacks = append(v.drawbacks, "Lower quality: "+bitrates(yours.info, theirs.info))
		}
		if longer := theirs.secs - yours.secs; longer > lengthMargin {
			v.reasons = append(v.reasons, fmt.Sprintf("The new file is %s longer", inSeconds(longer)))
		} else if longer < -lengthMargin {
			v.drawbacks = append(v.drawbacks, fmt.Sprintf("The new file is %s shorter", inSeconds(-longer)))
		}
		v.reasons = append(v.reasons, c.tagReason()...)
		if len(v.reasons) == 0 {
			return verdict{rejection: "Nothing shows that the file is better."}
		}
		v.notes = append(v.notes, "The app couldn't compare how they sound")
		if !canTag {
			v.drawbacks = append(v.drawbacks, untaggable)
		}
		return v
	}

	v.offset = compared.Offset
	switch {
	case compared.OtherSpeed:
		return verdict{rejection: "It plays at another speed."}
	case compared.Sameness == audio.Different:
		return verdict{rejection: "It is another recording."}
	}
	unsure := func(note string) { v.notes = append(v.notes, note) }
	for _, f := range []*audioFile{yours, theirs} {
		f.info.Cutoff = cmp.Or(f.info.Cutoff, f.track.Cutoff())
	}
	switch audio.JudgeQuality(yours.info, theirs.info) {
	case audio.QualityBetter:
		if audio.Higher(theirs.info, yours.info) {
			v.reasons = append(v.reasons, bitrates(yours.info, theirs.info))
		} else {
			v.reasons = append(v.reasons, fmt.Sprintf("Clearer sound: the treble reaches %d kHz, and %d kHz in yours",
				theirs.info.Cutoff/1000, yours.info.Cutoff/1000))
		}
	case audio.QualityWorse:
		if theirs.info.Cutoff < yours.info.Cutoff-1000 {
			v.drawbacks = append(v.drawbacks, fmt.Sprintf("Duller sound: the treble reaches only %d kHz, and %d kHz in yours",
				theirs.info.Cutoff/1000, yours.info.Cutoff/1000))
		} else {
			v.drawbacks = append(v.drawbacks, "Lower quality: "+bitrates(yours.info, theirs.info))
		}
	case audio.QualityUnclear:
		v.reasons = append(v.reasons, bitrates(yours.info, theirs.info))
		unsure("The bitrate is higher, but the sound doesn't show whether it is better")
	}
	if compared.MissingStart > 0 {
		v.reasons = append(v.reasons, fmt.Sprintf("Yours is missing the first %s", inSeconds(compared.MissingStart)))
	}
	if compared.MissingEnd > 0 {
		v.reasons = append(v.reasons, fmt.Sprintf("Yours is missing the last %s", inSeconds(compared.MissingEnd)))
	}
	if compared.ExtraStart > 0 {
		v.drawbacks = append(v.drawbacks, fmt.Sprintf("The new file is missing the first %s", inSeconds(compared.ExtraStart)))
	}
	if compared.ExtraEnd > 0 {
		v.drawbacks = append(v.drawbacks, fmt.Sprintf("The new file is missing the last %s", inSeconds(compared.ExtraEnd)))
	}

	inYours := slices.DeleteFunc(slices.Clone(compared.Passages), func(p audio.Passage) bool { return !p.InYours })
	if c.untagged {
		v.reasons = append(v.reasons, c.tagReason()...)
		if len(compared.Passages) == 0 && compared.Sameness == audio.Same {
			unsure("Both files sound the same, so the tag may be in both or in neither")
		}
	}
	if compared.Sameness == audio.Unsure {
		unsure("They sound alike, but not like the same recording. It can be another mix or version")
	} else {
		for i, p := range compared.Passages {
			if i == 3 {
				unsure("They differ in more places")
				break
			}
			at := clock(p.At)
			switch {
			case p.InTheirs:
				v.drawbacks = append(v.drawbacks, "The new file may contain a tag at "+clock(p.At+compared.Offset))
			case p.InYours && !c.untagged:
				unsure("Yours may contain a tag at " + at)
			case !p.InYours:
				unsure("They sound different at " + at)
			}
		}
	}
	if !c.certain && !(c.unnamed && compared.Sameness == audio.Same) {
		unsure("The sheet doesn't make clear that this is the same song")
	}

	tagExplained := c.untagged && len(inYours) == len(compared.Passages)
	switch {
	case len(v.reasons) == 0 && len(inYours) > 0 && len(inYours) == len(compared.Passages) && len(v.drawbacks) == 0 && compared.Sameness == audio.Same:
		v.certainty = models.UpgradeUncertain // The tag is the only difference.
		v.reasons = []string{"The new file may be without a tag"}
	case len(v.reasons) == 0:
		rejection := "It isn't better than yours."
		if audio.JudgeQuality(yours.info, theirs.info) == audio.QualityFake {
			rejection = "It has a higher bitrate, but doesn't sound better: it was probably made from a worse file."
		}
		return verdict{rejection: rejection}
	case len(v.drawbacks) > 0:
		v.certainty = models.UpgradeTradeOff
	case len(v.notes) > 0 || len(compared.Passages) > 0 && !tagExplained:
		v.certainty = models.UpgradeUncertain
	default:
		v.certainty = models.UpgradeConfirmed
	}
	if !canTag {
		v.drawbacks = append(v.drawbacks, untaggable)
		if v.certainty == models.UpgradeConfirmed {
			v.certainty = models.UpgradeTradeOff
		}
	}
	return v
}

func (c candidate) tagReason() []string {
	if !c.untagged {
		return nil
	}
	return []string{"The sheet lists yours as tagged"}
}

// claimedReasons is for a file that only the sheet knows.
func (c candidate) claimedReasons() (reasons []string) {
	s := c.entry.song
	if c.bitrate {
		reasons = append(reasons, "The sheet lists it as "+s.Quality)
	}
	if c.longer {
		reasons = append(reasons, "The sheet lists it as longer: "+s.Length)
	}
	if c.complete {
		reasons = append(reasons, "The sheet lists yours as incomplete")
	}
	reasons = append(reasons, c.tagReason()...)
	if len(reasons) == 0 {
		reasons = append(reasons, "The sheet has a new file for this song")
	}
	return reasons
}

func bitrates(yours, theirs audio.Info) string {
	if yours.Codec == theirs.Codec && !yours.Lossless && !theirs.Lossless {
		return fmt.Sprintf("%d → %d kbps", yours.Kbps, theirs.Kbps)
	}
	return describeInfo(yours) + " → " + describeInfo(theirs)
}

func describeInfo(i audio.Info) string {
	if i.Lossless {
		return "lossless " + i.Codec
	}
	return strings.TrimSpace(fmt.Sprintf("%d kbps %s", i.Kbps, i.Codec))
}

func inSeconds(s float64) string {
	n := max(int(math.Round(s)), 1)
	switch {
	case n == 1:
		return "second"
	case n < 100:
		return fmt.Sprintf("%d seconds", n)
	}
	return clock(s) + " minutes"
}

func clock(s float64) string {
	n := max(int(math.Round(s)), 0)
	return fmt.Sprintf("%d:%02d", n/60, n%60)
}
