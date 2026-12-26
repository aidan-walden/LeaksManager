package catalog

import (
	"fmt"
	"math"
	"strings"

	"leaks-manager/internal/audio"
	"leaks-manager/internal/models"
)

const (
	// minPart is the shortest missing part that is worth a question, in seconds.
	minPart = 1.0
	// lead is how much of what both files have is played before the part that only one has.
	lead = 2.0
)

// decide returns what speaks for each file if both win at something and one has more of the
// song or fewer tags than the other. Then only the user can choose. It returns nil for
// everything else, also if this may be another mix or song: nobody has to be asked about that.
func decide(c candidate, yours, theirs *audioFile, compared audio.Comparison, quality audio.Quality) *models.UpgradeDecision {
	d := compared.Detail
	if compared.Sameness != audio.Same || !c.certain && !c.unnamed || d.OtherMix(yours.info, theirs.info) {
		return nil
	}
	otherSides := false
	if d.Stereo != audio.StereoGained && d.Stereo != audio.StereoLost {
		// A copy of a worse file has other sides, as every file at a low bitrate does.
		source := theirs.info
		if !d.SoundsAsGood() {
			source.Lossless, source.Kbps = false, min(source.Kbps, 128)
		}
		if d.OtherSides(yours.info, source) {
			return nil
		}
		otherSides = d.OtherSides(yours.info, theirs.info)
	}
	result := models.UpgradeDecision{Extras: []models.UpgradeExtra{}}
	mine, sheets := &result.Yours, &result.Theirs
	// A sentence for each file. One that is empty isn't said.
	say := func(better, worse *models.UpgradeSide, plus, minus string) {
		if plus != "" {
			better.Pluses = append(better.Pluses, plus)
		}
		if minus != "" {
			worse.Minuses = append(worse.Minuses, minus)
		}
	}
	extra := func(inTheirs bool, at, length float64, where string) {
		result.Extras = append(result.Extras, models.UpgradeExtra{InTheirs: inTheirs, At: max(at, 0),
			Label: fmt.Sprintf("Hear the extra %s (%s)", where, shortLength(length))})
	}

	// How much of the song they have.
	content := false
	if s := compared.MissingStart; s >= minPart {
		content = true
		say(sheets, mine, aFewMore(s)+" more at the start, which may not belong to the song", "Without "+aFewSeconds(s)+" at the start")
		extra(true, compared.TheirsFrom, s, "start")
	}
	if s := compared.MissingEnd; s >= minPart {
		content = true
		switch {
		case !compared.CutOff || !c.fitsSheet(yours, theirs):
			say(sheets, mine, aFewMore(s)+" more at the end, which may not belong to the song", "Without "+aFewSeconds(s)+" at the end")
		case compared.ExtraStart > 0:
			say(sheets, mine, "Has the end of the song", "Missing the last "+inSeconds(s))
		default:
			say(sheets, mine, "Complete", "Missing the last "+inSeconds(s))
		}
		extra(true, compared.TheirsTo-s-lead, s, "end")
	}
	if s := compared.ExtraStart; s >= minPart {
		content = true
		say(mine, sheets, aFewMore(s)+" more at the start", "Without the first "+inSeconds(s)+" of yours")
		extra(false, compared.YoursFrom, s, "start")
	}
	if s := compared.ExtraEnd; s >= minPart {
		content = true
		say(mine, sheets, aFewMore(s)+" more at the end", "Without the last "+inSeconds(s)+" of yours")
		extra(false, compared.YoursTo-s-lead, s, "end")
	}

	// Tags and cut words.
	var tagsInYours, tagsInTheirs, gapsInYours, gapsInTheirs []string
	for _, p := range compared.Passages {
		at, atTheirs := clock(p.At), clock(p.At+compared.Offset)
		switch {
		case p.InYours:
			tagsInYours = append(tagsInYours, at)
		case p.InTheirs:
			tagsInTheirs = append(tagsInTheirs, atTheirs)
		case p.GapInYours:
			gapsInYours = append(gapsInYours, at)
		case p.GapInTheirs:
			gapsInTheirs = append(gapsInTheirs, atTheirs)
		default:
			return nil // They are different there, so it can be another mix.
		}
	}
	passages := func(better, worse *models.UpgradeSide, at []string, plus, minus string) {
		if len(at) > 0 {
			content = true
			say(better, worse, plus, minus+" at "+places(at))
		}
	}
	hasTag := "May contain a tag"
	if c.untagged { // The sheet says so, and it can be heard.
		hasTag = "Contains a tag"
	}
	passages(sheets, mine, tagsInYours, "Without the tag", hasTag)
	passages(mine, sheets, tagsInTheirs, "Without the tag", "May contain a tag")
	passages(sheets, mine, gapsInYours, "Has something that is missing in yours", "Something is missing")
	passages(mine, sheets, gapsInTheirs, "Has something that is missing in the sheet’s file", "Something is missing")

	soundsDifferent(say, mine, sheets, yours.info, theirs.info, d, quality)
	if otherSides {
		say(mine, sheets, "", "The left and right sides sound a little different")
	}
	if !content || len(mine.Pluses) == 0 || len(sheets.Pluses) == 0 {
		return nil
	}
	mine.Pluses, mine.Minuses = nonNil(mine.Pluses), nonNil(mine.Minuses)
	sheets.Pluses, sheets.Minuses = nonNil(sheets.Pluses), nonNil(sheets.Minuses)
	return &result
}

// soundsDifferent says which file sounds better, or may do so.
func soundsDifferent(say func(better, worse *models.UpgradeSide, plus, minus string), mine, sheets *models.UpgradeSide,
	yours, theirs audio.Info, d audio.Detail, quality audio.Quality) {
	reaches := func(i audio.Info) string { return fmt.Sprintf("the treble reaches %d kHz", i.Cutoff/1000) }
	ends := func(i audio.Info) string { return fmt.Sprintf("the treble ends at %d kHz", i.Cutoff/1000) }
	const clearly = 1000 // Hz
	duller := theirs.Cutoff > 0 && theirs.Cutoff <= yours.Cutoff-clearly
	const resaved = "probably saved again from a lower quality"
	switch quality {
	case audio.QualityBetter:
		say(sheets, mine, "Sounds clearer: "+reaches(theirs), "Sounds duller: "+ends(yours))
	case audio.QualityClearer:
		say(sheets, mine, "May sound clearer: "+reaches(theirs), "May sound duller: "+ends(yours))
	case audio.QualityUnclear:
		say(sheets, mine, "May sound better: "+onPaper(theirs, "a higher bitrate"), "")
	case audio.QualityMixed:
		say(sheets, mine, "May sound clearer: "+reaches(theirs), "May sound duller: "+ends(yours))
		say(mine, sheets, capital(onPaper(yours, "a higher bitrate")), "A lower bitrate")
	case audio.QualityDull:
		if duller {
			say(mine, sheets, "Sounds clearer: "+reaches(yours), "May sound worse: "+ends(theirs)+", so it was "+resaved)
		}
	case audio.QualityWorse:
		switch {
		case duller:
			say(mine, sheets, "Sounds clearer: "+reaches(yours), "Sounds duller: "+ends(theirs))
		case !d.SoundsAsGood(): // Otherwise nobody hears the lower bitrate.
			say(mine, sheets, "May sound better: "+onPaper(yours, "a higher bitrate"), "May sound worse: a lower bitrate")
		}
	case audio.QualitySame, audio.QualityCopy:
		switch {
		case d.SoundsAsGood():
		case duller:
			say(mine, sheets, "Sounds clearer: "+reaches(yours), "May sound worse: "+ends(theirs)+", so it was "+resaved)
		case min(yours.Bitrate(), theirs.Bitrate()) >= 256: // Two good copies would be alike.
			say(mine, sheets, "May sound better", "May sound worse: the treble differs, so one of the two was "+resaved)
		default:
			say(mine, sheets, "May sound better", "May sound worse: the treble differs, and the app can’t tell which one is better")
		}
	}
	switch d.Stereo {
	case audio.StereoLost:
		say(mine, sheets, "In stereo", "Not in stereo")
	case audio.StereoGained:
		say(sheets, mine, "In stereo, though that can be added afterwards", "Not in stereo")
	}
}

func onPaper(i audio.Info, higher string) string {
	if i.Lossless {
		return "lossless"
	}
	return higher
}

func capital(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

func aFewMore(s float64) string { return capital(aFewSeconds(s)) }

// shortLength is for a label.
func shortLength(s float64) string {
	if n := max(int(math.Round(s)), 1); n < 100 {
		return fmt.Sprintf("%d s", n)
	}
	return clock(s)
}

// places lists the first few times.
func places(at []string) string {
	if len(at) > 3 {
		return strings.Join(at[:3], ", ") + " and later"
	}
	if last := len(at) - 1; last > 0 {
		return strings.Join(at[:last], ", ") + " and " + at[last]
	}
	return at[0]
}
