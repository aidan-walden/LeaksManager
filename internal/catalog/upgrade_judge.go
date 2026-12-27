package catalog

import (
	"context"
	"errors"
	"fmt"
	"math"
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

// canTag reports whether the song's file will have its tags. ReplaceAudio converts some formats.
func (f *audioFile) canTag() bool {
	return metadata.CanWrite(f.path) || audio.CanConvert(f.info.Codec, f.info.Channels)
}

// untaggableFormat follows the name of a format.
const untaggableFormat = " files can't carry the title, artwork and other details, so those stay in the library only"

// verdict is what a comparison comes to. An empty certainty means that the file isn't better.
type verdict struct {
	certainty                 models.UpgradeCertainty
	reasons, drawbacks, notes []string
	offset                    float64
	rejection                 string
	decision                  *models.UpgradeDecision // if only the user can choose
}

// judge decides whether a file is an upgrade. Only what is certain counts as confirmed:
// everything else is for the user to hear.
func judge(c candidate, yours, theirs *audioFile, compared audio.Comparison) (v verdict) {
	canTag := theirs.canTag()
	untaggable := theirs.info.Codec + untaggableFormat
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
			v.reasons = append(v.reasons, fmt.Sprintf("The new file is %s longer", aFewSeconds(longer)))
		} else if longer < -lengthMargin {
			v.drawbacks = append(v.drawbacks, fmt.Sprintf("The new file is %s shorter", aFewSeconds(-longer)))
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
	d := compared.Detail
	yours.info.Mono, theirs.info.Mono = d.YoursMono, d.TheirsMono
	quality := audio.JudgeQuality(yours.info, theirs.info, d)
	higher, treble := bitrates(yours.info, theirs.info), theirs.info.Cutoff/1000
	clearer := fmt.Sprintf("Clearer sound: the treble reaches %d kHz, and %d kHz in yours", treble, yours.info.Cutoff/1000)
	switch quality {
	case audio.QualityBetter:
		v.reasons = append(v.reasons, higher)
	case audio.QualityUnclear:
		v.reasons = append(v.reasons, higher)
		unsure("The bitrate is higher, but the sound doesn't show whether it is better")
	case audio.QualityDull:
		v.reasons = append(v.reasons, higher)
		unsure(fmt.Sprintf("The treble of the new file ends at %d kHz, so the higher bitrate may not be heard", treble))
	case audio.QualityClearer:
		v.reasons = append(v.reasons, clearer)
		unsure("The bitrate isn't higher, so more treble may not mean a better file")
	case audio.QualityMixed:
		v.reasons = append(v.reasons, clearer)
		v.drawbacks = append(v.drawbacks, "Lower bitrate: "+higher)
	case audio.QualityWorse:
		if theirs.info.Cutoff < yours.info.Cutoff-1000 {
			v.drawbacks = append(v.drawbacks, fmt.Sprintf("Duller sound: the treble reaches only %d kHz, and %d kHz in yours", treble, yours.info.Cutoff/1000))
		} else {
			v.drawbacks = append(v.drawbacks, "Lower quality: "+higher)
		}
	}
	// If yours is cut or has a tag, the other one can still be a copy of a worse file.
	if (quality == audio.QualitySame || quality == audio.QualityCopy) && compared.Sameness == audio.Same && !d.SoundsAsGood() {
		unsure("The app can't tell whether the new file sounds as good as yours")
	}
	switch {
	case d.Stereo == audio.StereoLost:
		v.drawbacks = append(v.drawbacks, "The new file isn't in stereo, and yours is")
	case d.Stereo == audio.StereoGained:
		v.reasons = append(v.reasons, "The new file is in stereo, and yours isn't")
		unsure("Stereo can also be added afterwards")
	case compared.Sameness == audio.Same && d.OtherSides(yours.info, theirs.info):
		unsure("The left and right sides sound different. It can be another mix")
	}

	// More music isn't always more of the song: it can be an intro, talk or the next one.
	more := func(length float64, where string) {
		v.reasons = append(v.reasons, fmt.Sprintf("The new file has %s more at the %s", aFewSeconds(length), where))
		unsure(fmt.Sprintf("What is new at the %s may not belong to the song", where))
	}
	if compared.MissingStart > 0 {
		more(compared.MissingStart, "start")
	}
	switch {
	case compared.MissingEnd == 0:
	case compared.CutOff && c.fitsSheet(yours, theirs):
		v.reasons = append(v.reasons, "Yours is missing the last "+inSeconds(compared.MissingEnd))
	default:
		more(compared.MissingEnd, "end")
	}
	if compared.ExtraStart > 0 {
		v.drawbacks = append(v.drawbacks, fmt.Sprintf("The new file is missing the first %s", inSeconds(compared.ExtraStart)))
	}
	if compared.ExtraEnd > 0 {
		v.drawbacks = append(v.drawbacks, fmt.Sprintf("The new file is missing the last %s", inSeconds(compared.ExtraEnd)))
	}

	var tags []string // when something is on top of the music in yours
	for _, p := range compared.Passages {
		if p.InYours {
			tags = append(tags, clock(p.At))
		}
	}
	onlyTags := compared.Sameness == audio.Same && len(tags) > 0 && len(tags) == len(compared.Passages)
	tagGone := c.untagged && onlyTags && len(tags) <= 2
	switch {
	case tagGone:
		v.reasons = append(v.reasons, fmt.Sprintf("Without the tag that the sheet lists for yours: it is at %s", strings.Join(tags, " and ")))
	case c.untagged:
		v.reasons = append(v.reasons, c.tagReason()...)
		if len(compared.Passages) == 0 && compared.Sameness == audio.Same {
			unsure("Both files sound the same, so the tag may be in both or in neither")
		}
	}
	if compared.Sameness == audio.Unsure {
		unsure("They sound alike, but not like the same recording. It can be another mix or version")
	} else {
		if d.OtherMix(yours.info, theirs.info) {
			unsure("Some of it sounds different or isn't as loud. It can be another mix")
		}
		for i, p := range compared.Passages {
			if tagGone {
				break
			}
			if i == 3 {
				unsure("They differ in more places")
				break
			}
			at, atTheirs := clock(p.At), clock(p.At+compared.Offset)
			switch {
			case p.InTheirs:
				v.drawbacks = append(v.drawbacks, "The new file may contain a tag at "+atTheirs)
			case p.GapInTheirs:
				v.drawbacks = append(v.drawbacks, "Something is missing in the new file at "+atTheirs)
			case p.InYours:
				unsure("Yours may contain a tag at " + at)
			case p.GapInYours:
				unsure("Something in the new file is missing in yours at " + at)
			default:
				unsure("They sound different at " + at)
			}
		}
	}
	if !c.certain && !(c.unnamed && compared.Sameness == audio.Same) {
		unsure("The sheet doesn't make clear that this is the same song")
	}

	switch {
	case len(v.reasons) == 0 && onlyTags && len(v.drawbacks) == 0:
		v.certainty = models.UpgradeUncertain // The tag is the only difference.
		v.reasons = []string{"The new file may be without a tag"}
	case len(v.reasons) == 0 && quality == audio.QualityCopy:
		return verdict{rejection: "It has a higher bitrate, but sounds exactly like yours."}
	case len(v.reasons) == 0:
		return verdict{rejection: "It isn't better than yours."}
	case len(v.drawbacks) > 0:
		v.certainty = models.UpgradeTradeOff
	case len(v.notes) > 0:
		v.certainty = models.UpgradeUncertain
	default:
		v.certainty = models.UpgradeConfirmed
	}
	v.decision = decide(c, yours, theirs, compared, quality)
	if !canTag {
		v.drawbacks = append(v.drawbacks, untaggable)
		if v.certainty == models.UpgradeConfirmed {
			v.certainty = models.UpgradeTradeOff
		}
	}
	return v
}

// fitsSheet reports whether the new file is as long as the sheet says, and yours isn't.
func (c candidate) fitsSheet(yours, theirs *audioFile) bool {
	const margin = 2 // seconds
	listed := float64(seconds(c.entry.song.Length))
	return listed > 0 && math.Abs(theirs.secs-listed) <= margin && math.Abs(yours.secs-listed) > margin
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

func aFewSeconds(s float64) string {
	if s < 1.5 {
		return "a second"
	}
	return inSeconds(s)
}

func clock(s float64) string {
	n := max(int(math.Round(s)), 0)
	return fmt.Sprintf("%d:%02d", n/60, n%60)
}
