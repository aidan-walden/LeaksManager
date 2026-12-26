package catalog

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"leaks-manager/internal/audio"
	"leaks-manager/internal/models"
)

func TestDecide(t *testing.T) {
	info := func(kbps, cutoff int) audio.Info {
		return audio.Info{Codec: "MP3", Kbps: kbps, Channels: 2, Rate: 44100, Cutoff: cutoff}
	}
	low, high, dull := info(128, 16000), info(320, 20000), info(320, 16000)
	lossless := audio.Info{Codec: "FLAC", Lossless: true, Channels: 2, Rate: 44100, Cutoff: 21500}
	asGood, other := [2]float64{0.996, 0.99}, [2]float64{0.95, 0.9}
	of := func(treble [2]float64, change func(*audio.Comparison)) audio.Comparison {
		c := audio.Comparison{Sameness: audio.Same, YoursTo: 168, TheirsTo: 180,
			Detail: audio.Detail{Weakest: 1, Bass: 1, Sides: audio.Sides{Weakest: 1}, Treble: treble}}
		change(&c)
		return c
	}
	cut := func(c *audio.Comparison) { c.MissingEnd, c.CutOff = 9, true }
	with := func(all ...audio.Passage) func(*audio.Comparison) {
		return func(c *audio.Comparison) { c.Passages = all }
	}
	tag := audio.Passage{At: 42, Length: 3, InYours: true}
	theirTag := audio.Passage{At: 42, Length: 3, InTheirs: true}
	certain := candidate{match: match{certain: true}}
	tagged := certain
	tagged.untagged = true
	listed := certain
	listed.entry.song.Length = "3:00"

	for _, test := range []struct {
		name          string
		c             candidate
		yours, theirs audio.Info
		compared      audio.Comparison
		// What each file has, or nothing if nobody is asked.
		mine, sheets string
	}{
		{"cut, and theirs is maybe worse", listed, high, high, of(other, cut),
			"+May sound better -Missing the last 9 seconds", "+Complete -May sound worse: the treble differs, so one of the two was probably saved again from a lower quality"},
		{"the same at a low bitrate", listed, low, low, of(other, cut),
			"+May sound better -Missing the last 9 seconds", "+Complete -May sound worse: the treble differs, and the app can’t tell which one is better"},
		{"cut, and theirs is dull", listed, high, dull, of(other, cut),
			"+Sounds clearer: the treble reaches 20 kHz -Missing the last 9 seconds", "+Complete -Sounds duller: the treble ends at 16 kHz"},
		{"cut, and theirs is dull at a higher bitrate", listed, info(192, 18000), dull, of(other, cut),
			"+Sounds clearer: the treble reaches 18 kHz -Missing the last 9 seconds", "+Complete -May sound worse: the treble ends at 16 kHz, so it was probably saved again from a lower quality"},
		{"cut, and theirs has a lower bitrate", listed, lossless, info(320, 20600), of(other, cut),
			"+May sound better: lossless -Missing the last 9 seconds", "+Complete -May sound worse: a lower bitrate"},
		{"a lower bitrate that nobody hears", listed, lossless, info(320, 20600), of(asGood, cut), "", ""},
		{"cut, without a length in the sheet", certain, high, high, of(other, cut),
			"+May sound better -Without 9 seconds at the end", "+9 seconds more at the end, which may not belong to the song -May sound worse: the treble differs, so one of the two was probably saved again from a lower quality"},
		{"a start", listed, high, high, of(other, func(c *audio.Comparison) { c.MissingStart = 9 }),
			"+May sound better -Without 9 seconds at the start", "+9 seconds more at the start, which may not belong to the song -May sound worse: the treble differs, so one of the two was probably saved again from a lower quality"},
		{"a tag, and theirs is maybe worse", tagged, high, high, of(other, with(tag)),
			"+May sound better -Contains a tag at 0:42", "+Without the tag -May sound worse: the treble differs, so one of the two was probably saved again from a lower quality"},
		{"a tag in theirs, which is better", certain, low, high, of(other, with(theirTag)),
			"+Without the tag -Sounds duller: the treble ends at 16 kHz", "+Sounds clearer: the treble reaches 20 kHz -May contain a tag at 0:42"},
		{"theirs is shorter and better", certain, low, high, of(other, func(c *audio.Comparison) { c.ExtraEnd = 9 }),
			"+9 seconds more at the end -Sounds duller: the treble ends at 16 kHz", "+Sounds clearer: the treble reaches 20 kHz -Without the last 9 seconds of yours"},
		{"each has a part of its own", listed, high, high, of(asGood, func(c *audio.Comparison) { cut(c); c.ExtraStart = 4 }),
			"+4 seconds more at the start -Missing the last 9 seconds", "+Has the end of the song -Without the first 4 seconds of yours"},
		{"cut, and theirs is mono", listed, high, high, of(asGood, func(c *audio.Comparison) { cut(c); c.Detail.Stereo = audio.StereoLost }),
			"+In stereo -Missing the last 9 seconds", "+Complete -Not in stereo"},

		{"cut, and theirs is as good", listed, high, high, of(asGood, cut), "", ""},
		{"cut, and theirs is better", listed, low, high, of(other, cut), "", ""},
		{"cut, and nothing shows that theirs is worse", listed, low, dull, of(other, cut), "", ""},
		{"only maybe better", certain, low, dull, of(other, func(*audio.Comparison) {}), "", ""},
		{"only the sound differs", certain, info(320, 16000), info(128, 20000), of(other, func(*audio.Comparison) {}), "", ""},
		{"less than a second", listed, high, high, of(other, func(c *audio.Comparison) { cut(c); c.MissingEnd = 0.6 }), "", ""},
		{"maybe another mix", listed, high, high, of(other, func(c *audio.Comparison) { cut(c); c.Detail.TrebleBalance = 3 }), "", ""},
		{"other sides, as after saving it at 128 kbps", listed, high, high, of(other, func(c *audio.Comparison) { cut(c); c.Detail.Sides.Weakest = 0.7 }),
			"+May sound better -Missing the last 9 seconds", "+Complete -May sound worse: the treble differs, so one of the two was probably saved again from a lower quality -The left and right sides sound a little different"},
		{"other sides, though the rest is the same", listed, high, high, of(asGood, func(c *audio.Comparison) { cut(c); c.Detail.Sides.Weakest = 0.7 }), "", ""},
		{"something else on the sides", listed, high, high, of(other, func(c *audio.Comparison) { cut(c); c.Detail.Sides.Weakest = 0.3 }), "", ""},
		{"another passage", listed, high, high, of(other, func(c *audio.Comparison) { cut(c); c.Passages = []audio.Passage{{At: 42, Length: 3}} }), "", ""},
		{"maybe another recording", listed, high, high, of(other, func(c *audio.Comparison) { cut(c); c.Sameness = audio.Unsure }), "", ""},
		{"maybe another song", candidate{entry: listed.entry}, high, high, of(other, cut), "", ""},
	} {
		v := judge(test.c, &audioFile{info: test.yours, track: &audio.Track{}, secs: 168}, &audioFile{path: "a.mp3", info: test.theirs, track: &audio.Track{}, secs: 180}, test.compared)
		text := func(s models.UpgradeSide) string {
			var all []string
			for _, p := range s.Pluses {
				all = append(all, "+"+p)
			}
			for _, m := range s.Minuses {
				all = append(all, "-"+m)
			}
			return strings.Join(all, " ")
		}
		var mine, sheets string
		if v.decision != nil {
			mine, sheets = text(v.decision.Yours), text(v.decision.Theirs)
			if v.certainty != models.UpgradeUncertain && v.certainty != models.UpgradeTradeOff {
				t.Errorf("%s: nobody can choose between files of which one is %q", test.name, v.certainty)
			}
		}
		if mine != test.mine || sheets != test.sheets {
			t.Errorf("%s:\n mine   %q\n sheets %q", test.name, mine, sheets)
		}
	}

	// Where to listen to what only one of them has.
	parts := decide(listed, &audioFile{info: high, secs: 168}, &audioFile{info: high, secs: 180}, of(asGood, func(c *audio.Comparison) {
		cut(c)
		c.ExtraStart, c.YoursFrom = 4, 0.5
	}), audio.QualitySame).Extras
	if got := fmt.Sprint(parts); got != "[{true 169 Hear the extra end (9 s)} {false 0.5 Hear the extra start (4 s)}]" {
		t.Error(got)
	}
	if got := places([]string{"0:10", "0:20", "0:30", "0:40"}) + "; " + places([]string{"0:10", "0:20"}); got != "0:10, 0:20, 0:30 and later; 0:10 and 0:20" {
		t.Error(got)
	}
}

// cutSong starts with a song that stops too early, and a complete file made from a worse one.
func cutSong(t *testing.T) (e *env, songID int64, offer models.Upgrade) {
	t.Helper()
	e = newEnv(t)
	good := soundClip(t, "mp3-160.mp3")
	songID = e.own("A Song", "a.mp3", good[:len(good)*88/100])
	e.host(1, "a.mp3", soundClip(t, "fake-160.mp3"))
	e.sheet(sheetSong("A Song", "Lossless", "Full", "0:10", link(1)))
	list := e.check()
	if len(list.Upgrades) != 1 || list.Upgrades[0].Decision == nil || list.Upgrades[0].Asked {
		t.Fatalf("%+v", list.Upgrades)
	}
	return e, songID, list.Upgrades[0]
}

func TestChoiceBetweenTwoFiles(t *testing.T) {
	t.Parallel()
	e, id, offer := cutSong(t)
	extras := offer.Decision.Extras
	if len(extras) != 1 || !extras[0].InTheirs || extras[0].At < 4 || extras[0].At > 9 {
		t.Errorf("%+v", offer.Decision)
	}

	// Never with others: that one is only for the user to choose.
	other := e.own("Other", "b.mp3", soundClip(t, "mp3-64.mp3"))
	e.host(2, "a.mp3", soundClip(t, "mp3-160.mp3"))
	e.sheet(sheetSong("A Song", "Lossless", "Full", "0:10", link(1)), sheetSong("Other", "CD Quality", "Full", "0:10", link(2)))
	e.check()
	offer = e.offerFor(id)
	result, err := e.TakeUpgrades(e.ctx, choose(e.offerFor(other), offer))
	if must(t, result, err); result.Applied != 1 || len(result.Failures) != 1 || result.Failures[0].Title != "A Song" {
		t.Errorf("%+v", result)
	}

	// Later: it stays, and nobody asks again, also after another check.
	must(t, 0, e.DecideUpgradesLater(e.ctx, choose(offer)))
	if later := e.offerFor(id); !later.Asked || later.Revision != offer.Revision {
		t.Errorf("%+v", later)
	}
	e.check()
	if !e.offerFor(id).Asked {
		t.Error("asked again after a check without news")
	}
	// Then the sheet says something else, but the file is the same one.
	e.sheet(sheetSong("A Song", "Lossless", "Full", "0:11", link(1)))
	e.check()
	if again := e.offerFor(id); !again.Asked || *again.Theirs.Path == *offer.Theirs.Path {
		t.Errorf("asked again about the same choice: %+v", again)
	}
	// Another file is another choice.
	e.host(1, "a.mp3", soundClip(t, "mp3-64.mp3"))
	e.sheet(sheetSong("A Song", "Lossless", "Full", "0:12", link(1)))
	e.check()
	changed := e.offerFor(id)
	if changed.Asked || changed.Decision == nil {
		t.Errorf("another file: %+v", changed)
	}
	// What the user saw before is no answer about this one.
	must(t, 0, e.DecideUpgradesLater(e.ctx, choose(offer)))
	if e.offerFor(id).Asked {
		t.Error("an old answer was taken for the new choice")
	}

	// Under another name it can be another version, which nobody has to choose between.
	if _, err := e.db.Exec(`UPDATE songs SET name = 'A Song (Remix)' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if renamed := e.offerFor(id); renamed.Decision != nil || !slices.Contains(renamed.Notes, noteRenamed) {
		t.Errorf("%+v", renamed)
	}
	if _, err := e.db.Exec(`UPDATE songs SET name = 'A Song' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}

	// Alone it is taken like any other.
	result, err = e.TakeUpgrades(e.ctx, choose(e.offerFor(id)))
	if must(t, result, err); result.Applied != 1 || len(e.offers().Upgrades) != 0 {
		t.Errorf("%+v", result)
	}
}

func TestKeepMineIsForGood(t *testing.T) {
	t.Parallel()
	e, _, offer := cutSong(t)
	must(t, 0, e.DismissUpgrades(e.ctx, choose(offer)))
	if list := e.check(); len(list.Upgrades) != 0 {
		t.Errorf("%+v", list.Upgrades)
	}
}
