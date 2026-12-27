package catalog

import (
	"database/sql"
	"encoding/base64"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"leaks-manager/internal/audio"
	"leaks-manager/internal/audio/audiotest"
	"leaks-manager/internal/library"
	"leaks-manager/internal/models"
)

func TestIdentify(t *testing.T) {
	for _, group := range [][]string{ // each is one version of one song
		{"New Patek", "new patek", "New Patek (feat. Someone)", "New Patek [CDQ]", "New Patek ft. Someone", "New Patek (prod. X)"},
		{"New Patek [V1]", "New Patek (v1)", "New Patek V1", "New Patek (Version 1)"},
		{"New Patek [V2]", "New Patek v2"},
		{"New Patek (Remix)", "New Patek Remix"},
		{"New Patek (Demo)", "New Patek - Demo"},
		{"New Patek (OG)", "New Patek OG"},
		{"New Patek (Instrumental)", "New Patek Instrumental"},
		{"New Patek [V?]"},
		{"New Patek 2"},
		{"New Patek (Sped Up)", "New Patek sped up"},
		{"New Patek (Alt Mix)"},
		{"New Patek (Acapella)"},
		{"New Patek (Tunnel Vision)"},
	} {
		want, _ := identify(group[0])
		for _, title := range group {
			if got, _ := identify(title); got != want {
				t.Errorf("%q is %+v, and %q is %+v", title, got, group[0], want)
			}
		}
	}
	seen := map[songIdentity]string{}
	for _, title := range []string{"A Song", "A Song [V1]", "A Song [V2]", "A Song (Remix)", "A Song (Demo)", "A Song OG", "A Song (Instrumental)", "A Song [V?]",
		"A Song 2", "A Song (Sped Up)", "A Song (Alt Mix)", "A Song (Acapella)", "A Song (Ref Track)", "A Song (Live)", "A Song [V2] (Remix)", "A Song (Beat Only)", "Song"} {
		id, _ := identify(title)
		if other, ok := seen[id]; ok {
			t.Errorf("%q is the same as %q: %+v", title, other, id)
		}
		seen[id] = title
	}
}

func sheetSong(title, quality, availability, length string, links ...string) song {
	s := song{Title: title, Quality: quality, Availability: availability, Length: length, Links: links}
	s.Key = songKey(s)
	return s
}

func TestCandidates(t *testing.T) {
	from := source{id: 1, spreadsheetID: "sheet", title: "Tracker", mainArtist: "Star"}
	mp3 := audio.Info{Codec: "MP3", Kbps: 192, Channels: 2, Rate: 44100}
	mine := library.UpgradeSong{ID: 1, Title: "New Patek", Artists: []string{"Star"}, Seconds: 180}
	from1 := mine
	from1.Origin = &library.CatalogOrigin{SpreadsheetID: "sheet", SongKey: "k", URL: link(9), Claims: library.Claims{Availability: "Tagged"}}
	keyed := func(s song) song { s.Key = "k"; return s }
	with := func(s song, change func(*song)) song { change(&s); return s }
	for _, test := range []struct {
		name    string
		mine    library.UpgradeSong
		sheet   []song
		want    int
		certain bool
	}{
		{"better quality", mine, []song{sheetSong("New Patek", "CD Quality", "OG File", "3:00", link(1))}, 1, true},
		{"several links", mine, []song{sheetSong("New Patek", "CD Quality", "Full", "3:00", link(1), link(2)), sheetSong("New Patek", "Lossless", "Full", "3:00", link(3))}, 3, true},
		{"the same quality", mine, []song{sheetSong("New Patek", "High Quality", "Full", "3:01", link(1))}, 0, false},
		{"unknown words", mine, []song{sheetSong("New Patek", "Yes", "Yes", "3:00", link(1))}, 0, false},
		{"longer", mine, []song{sheetSong("New Patek", "Yes", "Full", "3:20", link(1))}, 1, true},
		{"shorter", mine, []song{sheetSong("New Patek", "Lossless", "Full", "2:20", link(1))}, 0, false},
		{"a snippet", mine, []song{sheetSong("New Patek", "CD Quality", "Snippet", "3:00", link(1))}, 0, false},
		{"tagged", mine, []song{sheetSong("New Patek", "CD Quality", "Tagged", "3:00", link(1))}, 0, false},
		{"a recording", mine, []song{sheetSong("New Patek", "Recording", "Full", "3:30", link(1))}, 0, false},
		{"another version", mine, []song{sheetSong("New Patek [V2]", "CD Quality", "Full", "3:00", link(1)), sheetSong("New Patek (Remix)", "CD Quality", "Full", "3:00", link(1))}, 0, false},
		{"a demo by its type", mine, []song{with(sheetSong("New Patek", "CD Quality", "Full", "3:00", link(1)), func(s *song) { s.Type = "Demo" })}, 0, false},
		{"another artist", mine, []song{with(sheetSong("New Patek", "CD Quality", "Full", "3:00", link(1)), func(s *song) { s.Leads = []string{"Other"} })}, 0, false},
		{"a missing guest", mine, []song{with(sheetSong("New Patek", "CD Quality", "Full", "3:00", link(1)), func(s *song) { s.Features = []string{"Guest"} })}, 1, false},
		{"an alternative title", mine, []song{with(sheetSong("Rolex", "CD Quality", "Full", "3:00", link(1)), func(s *song) { s.AltTitles = []string{"New Patek"} })}, 1, true},
		{"two songs with the title", mine, []song{sheetSong("New Patek", "CD Quality", "Full", "3:00", link(1)),
			with(sheetSong("Rolex", "CD Quality", "Full", "3:00", link(2)), func(s *song) { s.AltTitles = []string{"New Patek"} })}, 2, false},
		{"a player", mine, []song{sheetSong("New Patek", "CD Quality", "Full", "3:00", "https://open.spotify.com/track/1")}, 0, false},
		{"its own file", from1, []song{keyed(sheetSong("New Patek", "CD Quality", "Full", "3:00", link(9)))}, 0, false},
		{"a new link", from1, []song{keyed(sheetSong("New Patek", "High Quality", "Full", "3:00", link(1)))}, 1, true},
		{"renamed since", from1, []song{keyed(sheetSong("Something Else", "High Quality", "Full", "3:00", link(1)))}, 1, true},
	} {
		var all []entry
		for _, s := range test.sheet {
			all = append(all, newEntry(s, from))
		}
		got := candidates(test.mine, mp3, indexEntries(all).find(test.mine))
		if len(got) != test.want || len(got) > 0 && got[0].certain != test.certain {
			t.Errorf("%s: %d candidates: %+v", test.name, len(got), got)
		}
	}
}

func TestJudge(t *testing.T) {
	info := func(kbps, cutoff int) audio.Info {
		return audio.Info{Codec: "MP3", Kbps: kbps, Channels: 2, Rate: 44100, Cutoff: cutoff}
	}
	low, high, fake := info(128, 16000), info(320, 20000), info(320, 16000)
	exact := audio.Detail{Weakest: 1, Bass: 1, Sides: audio.Sides{Weakest: 1}, Treble: [2]float64{0.95, 0.9}}
	same := audio.Comparison{Sameness: audio.Same, Detail: exact}
	with := func(change func(*audio.Comparison)) audio.Comparison { c := same; change(&c); return c }
	passages := func(all ...audio.Passage) audio.Comparison {
		return with(func(c *audio.Comparison) { c.Passages = all })
	}
	stereo := func(s audio.Stereo) audio.Comparison {
		return with(func(c *audio.Comparison) { c.Detail.Stereo = s })
	}
	asGood := [2]float64{0.996, 0.99}
	cut := with(func(c *audio.Comparison) { c.MissingEnd, c.CutOff, c.Detail.Treble = 12, true, asGood })
	copies := func(all ...audio.Passage) audio.Comparison { // of the same original
		c := passages(all...)
		c.Detail.Treble = asGood
		return c
	}
	onTop := audio.Passage{At: 42, Length: 3, InYours: true}
	later := onTop
	later.At = 80

	certain := candidate{match: match{certain: true}}
	tagged := certain
	tagged.untagged = true
	listed := certain
	listed.entry.song.Length = "3:00"
	for _, test := range []struct {
		name          string
		c             candidate
		yours, theirs audio.Info
		file          string
		compared      audio.Comparison
		want          models.UpgradeCertainty
		says          string
	}{
		{"lower bitrate", certain, low, high, "a.mp3", same, models.UpgradeConfirmed, "128 → 320 kbps"},
		{"dull 320", certain, low, fake, "a.mp3", same, models.UpgradeUncertain, "The treble of the new file ends at 16 kHz, so the higher bitrate may not be heard"},
		{"a copy", certain, low, fake, "a.mp3", with(func(c *audio.Comparison) { c.Detail.Treble = [2]float64{1, 1} }), "", "sounds exactly like yours"},
		{"a small gap", certain, info(256, 18000), high, "a.mp3", same, models.UpgradeUncertain, "doesn't show whether it is better"},
		{"more treble at a lower bitrate", certain, info(320, 16000), info(128, 20000), "a.mp3", same, models.UpgradeTradeOff, "Lower bitrate"},
		{"more treble at the same bitrate", certain, fake, high, "a.mp3", same, models.UpgradeUncertain, "may not mean a better file"},
		{"mono", certain, low, high, "a.mp3", stereo(audio.StereoLost), models.UpgradeTradeOff, "isn't in stereo"},
		{"stereo", certain, low, high, "a.mp3", stereo(audio.StereoGained), models.UpgradeUncertain, "can also be added afterwards"},
		{"other sides", certain, low, high, "a.mp3", stereo(audio.StereoOther), models.UpgradeUncertain, "left and right sides sound different"},
		{"something new on the sides", certain, low, high, "a.mp3", with(func(c *audio.Comparison) { c.Detail.Sides.Weakest = 0.3 }), models.UpgradeUncertain, "left and right sides sound different"},
		{"louder drums", certain, low, high, "a.mp3", with(func(c *audio.Comparison) { c.Detail.TrebleBalance = 3 }), models.UpgradeUncertain, "another mix"},

		{"cut, as the sheet says", listed, high, high, "a.mp3", cut, models.UpgradeConfirmed, "Yours is missing the last 12 seconds"},
		{"cut, and theirs is made from a worse file", listed, high, high, "a.mp3", with(func(c *audio.Comparison) {
			c.MissingEnd, c.CutOff, c.Detail.Treble = 12, true, [2]float64{0.993, 0.99}
		}), models.UpgradeUncertain, "can't tell whether the new file sounds as good"},
		{"cut, and theirs lacks some of the highest sounds", listed, high, high, "a.mp3", with(func(c *audio.Comparison) {
			c.MissingEnd, c.CutOff, c.Detail.Treble = 12, true, [2]float64{0.996, 0.98}
		}), models.UpgradeUncertain, "can't tell whether the new file sounds as good"},
		{"cut, both at a low bitrate", listed, low, low, "a.mp3", with(func(c *audio.Comparison) { c.MissingEnd, c.CutOff = 12, true }), models.UpgradeUncertain, "can't tell whether the new file sounds as good"},
		{"cut at the start", listed, high, high, "a.mp3", with(func(c *audio.Comparison) { c.MissingStart, c.Detail.Treble = 12, asGood }), models.UpgradeUncertain, "What is new at the start may not belong to the song"},
		{"cut at the start, and a lower bitrate", listed, low, high, "a.mp3", with(func(c *audio.Comparison) { c.MissingStart = 12 }), models.UpgradeUncertain, "What is new at the start may not belong to the song"},
		{"cut, without a length in the sheet", certain, high, high, "a.mp3", cut, models.UpgradeUncertain, "may not belong to the song"},
		{"an intro", listed, high, high, "a.mp3", with(func(c *audio.Comparison) { c.MissingStart = 12 }), models.UpgradeUncertain, "The new file has 12 seconds more at the start"},
		{"a new outro", listed, high, high, "a.mp3", with(func(c *audio.Comparison) { c.MissingEnd, c.Detail.Treble = 12, asGood }), models.UpgradeUncertain, "What is new at the end may not belong"},
		{"higher bitrate but shorter", certain, low, high, "a.mp3", with(func(c *audio.Comparison) { c.ExtraEnd = 9 }), models.UpgradeTradeOff, "The new file is missing the last 9 seconds"},
		{"longer but worse", certain, high, low, "a.mp3", with(func(c *audio.Comparison) { c.MissingEnd = 9 }), models.UpgradeTradeOff, "Duller sound"},

		{"higher bitrate but tagged", certain, low, high, "a.mp3", passages(audio.Passage{At: 42, Length: 3, InTheirs: true}), models.UpgradeTradeOff, "may contain a tag at 0:42"},
		{"yours has a tag, says the sheet", tagged, high, high, "a.mp3", copies(onTop), models.UpgradeConfirmed, "Without the tag that the sheet lists for yours: it is at 0:42"},
		{"yours has a tag, and theirs is made from a worse file", tagged, high, high, "a.mp3", passages(onTop), models.UpgradeUncertain, "can't tell whether the new file sounds as good"},
		{"two tags", tagged, high, high, "a.mp3", copies(onTop, later), models.UpgradeConfirmed, "0:42 and 1:20"},
		{"three tags", tagged, high, high, "a.mp3", passages(onTop, later, onTop), models.UpgradeUncertain, "Yours may contain a tag at 0:42"},
		{"a tag, and a censored word", tagged, high, high, "a.mp3", passages(onTop, audio.Passage{At: 80, Length: 0.4, GapInTheirs: true}), models.UpgradeTradeOff, "Something is missing in the new file at 1:20"},
		{"a tag, and another word", tagged, high, high, "a.mp3", passages(onTop, audio.Passage{At: 80, Length: 1}), models.UpgradeUncertain, "They sound different at 1:20"},
		{"no tag to hear", tagged, high, high, "a.mp3", same, models.UpgradeUncertain, "The sheet lists yours as tagged"},
		{"yours may have a tag", certain, high, high, "a.mp3", passages(onTop), models.UpgradeUncertain, "The new file may be without a tag"},
		{"a word is missing in yours", certain, low, high, "a.mp3", passages(audio.Passage{At: 42, Length: 0.4, GapInYours: true}), models.UpgradeUncertain, "is missing in yours at 0:42"},
		{"only different", certain, high, high, "a.mp3", passages(audio.Passage{At: 42, Length: 3}), "", "isn't better"},

		{"another mix", certain, low, high, "a.mp3", audio.Comparison{Sameness: audio.Unsure}, models.UpgradeUncertain, "another mix"},
		{"another song", certain, low, high, "a.mp3", audio.Comparison{}, "", "another recording"},
		{"a sheet without artists", candidate{match: match{unnamed: true}}, low, high, "a.mp3", same, models.UpgradeConfirmed, "128 → 320 kbps"},
		{"another speed", certain, low, high, "a.mp3", audio.Comparison{OtherSpeed: true}, "", "another speed"},
		{"an ambiguous match", candidate{}, low, high, "a.mp3", same, models.UpgradeUncertain, "make clear"},
		{"a format that is converted", certain, low, audio.Info{Codec: "WAV", Lossless: true, Channels: 2, Rate: 44100, Cutoff: 21500}, "a.wav", same, models.UpgradeConfirmed, "lossless WAV"},
		{"surround sound", certain, low, audio.Info{Codec: "WAV", Lossless: true, Channels: 6, Rate: 44100, Cutoff: 21500}, "a.wav", same, models.UpgradeTradeOff, "can't carry"},
		{"no tags in the format", certain, low, audio.Info{Codec: "Opus", Kbps: 320, Channels: 2, Rate: 48000, Cutoff: 21500}, "a.opus", same, models.UpgradeTradeOff, "can't carry"},
	} {
		v := judge(test.c, &audioFile{info: test.yours, track: &audio.Track{}, secs: 168}, &audioFile{path: test.file, info: test.theirs, track: &audio.Track{}, secs: 180}, test.compared)
		text := strings.Join(slices.Concat(v.reasons, v.drawbacks, v.notes, []string{v.rejection}), "; ")
		if v.certainty != test.want || !strings.Contains(text, test.says) {
			t.Errorf("%s: %q: %s", test.name, v.certainty, text)
		}
	}
	v := judge(certain, &audioFile{info: low, err: audio.ErrUnsupported}, &audioFile{path: "a.mp3", info: high}, audio.Comparison{})
	if v.certainty != models.UpgradeUnchecked || len(v.notes) != 1 {
		t.Errorf("without a decoder: %+v", v)
	}
}

// --- The check, with real files ---

func soundClip(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "audio", "testdata", name))
	return must(t, data, err)
}

// sheet stores a tab with songs, as if it had just been fetched.
func (e *env) sheet(songs ...song) {
	e.t.Helper()
	err := e.inTx(e.ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO catalog_sources (id, spreadsheet_id, title, main_artist, created_at) VALUES (1, 'sheet', 'Tracker', 'Star', 0)`); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO catalog_tabs (source_id, gid, name, position) VALUES (1, '1', 'Songs', 0)`); err != nil {
			return err
		}
		return saveTab(e.ctx, tx, 1, "1", tab{HasSongs: true, Albums: []album{}, Songs: songs})
	})
	must(e.t, 0, err)
}

// own puts a song in the library.
func (e *env) own(title, file string, data []byte) int64 {
	e.t.Helper()
	stored := "uploads/songs/" + file
	if err := os.WriteFile(filepath.Join(e.dir, stored), data, 0o644); err != nil {
		e.t.Fatal(err)
	}
	var artist int64
	if err := e.db.QueryRow(`SELECT COALESCE((SELECT id FROM artists WHERE name = 'Star'), 0)`).Scan(&artist); err != nil {
		e.t.Fatal(err)
	}
	if artist == 0 {
		a, err := e.lib.CreateArtist(e.ctx, models.CreateArtistInput{Name: "Star"})
		artist = must(e.t, a, err).ID
	}
	result, err := e.db.Exec(`INSERT INTO songs (name, filepath, duration, created_at, updated_at) VALUES (?, ?, 10, 0, 0)`, title, stored)
	must(e.t, result, err)
	id, err := result.LastInsertId()
	must(e.t, id, err)
	_, err = e.db.Exec(`INSERT INTO song_artists (song_id, artist_id, "order") VALUES (?, ?, 0)`, id, artist)
	return must(e.t, id, err)
}

func (e *env) check() models.UpgradeList {
	e.t.Helper()
	if err := e.CheckUpgrades(); err != nil {
		e.t.Fatal(err)
	}
	e.waitFor(models.UpgradeCheckIdle)
	return e.offers()
}

func (e *env) waitFor(state models.UpgradeCheckState) {
	e.t.Helper()
	for e.offers().Check.State != state {
		if e.ctx.Err() != nil {
			e.t.Fatal("the check doesn't get to ", state)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func (e *env) offers() models.UpgradeList {
	e.t.Helper()
	list, err := e.Upgrades(e.ctx)
	return must(e.t, list, err)
}

// checkAgain runs a check and returns the addresses that it asked for.
func (e *env) checkAgain() []string {
	e.t.Helper()
	e.web.mu.Lock()
	e.web.requests = nil
	e.web.mu.Unlock()
	e.check()
	e.web.mu.Lock()
	defer e.web.mu.Unlock()
	return slices.Clone(e.web.requests)
}

func (e *env) offerFor(songID int64) models.Upgrade {
	e.t.Helper()
	list := e.offers().Upgrades
	i := slices.IndexFunc(list, func(u models.Upgrade) bool { return u.SongID == songID })
	if i < 0 {
		e.t.Fatalf("no offer for song %d: %+v", songID, list)
	}
	return list[i]
}

// status makes the host of a link answer with an error.
func (e *env) status(n, status int) {
	e.web.set(strings.Replace(link(n), "https://pillows.su/f/", "https://api.pillows.su/api/download/", 1), reply{status: status})
}

// choose is what the renderer sends for offers that the user saw.
func choose(offers ...models.Upgrade) (choices []models.UpgradeChoice) {
	for _, o := range offers {
		choices = append(choices, models.UpgradeChoice{ID: o.ID, Revision: o.Revision})
	}
	return choices
}

func (e *env) upgradeFiles() []string {
	files, _ := filepath.Glob(filepath.Join(e.Catalog.dir(), "*"))
	return files
}

func TestUpgradeCheck(t *testing.T) {
	e := newEnv(t)
	low := soundClip(t, "mp3-64.mp3")
	better := e.own("Better", "1-000000000000-better.mp3", low)
	e.own("Fake", "fake.mp3", low)
	e.own("Other", "other.mp3", low)
	cut := e.own("Cut", "cut.mp3", low[len(low)*15/100:])
	page := e.own("Page", "page.mp3", low)
	e.own("Fine", "fine.mp3", soundClip(t, "mp3-160.mp3"))
	e.own("Broken", "broken.mp3", low)
	e.host(1, "a.mp3", soundClip(t, "mp3-160.mp3"))
	e.host(2, "a.mp3", soundClip(t, "fake-160.mp3"))
	e.host(3, "a.mp3", testdata(t, "clip.mp3"))
	e.host(5, "a.html", []byte("<!DOCTYPE html><html>sign in</html>"))
	e.host(7, "a.mp3", []byte("nothing"))
	songs := []song{
		sheetSong("Better", "CD Quality", "Full", "0:10", link(1)),
		sheetSong("Fake", "CD Quality", "Full", "0:10", link(2)),
		sheetSong("Other", "CD Quality", "Full", "0:10", link(3)),
		sheetSong("Cut", "CD Quality", "Full", "0:10", link(1)),
		sheetSong("Page", "CD Quality", "Full", "0:10", "https://mega.nz/file/x"),
		sheetSong("Fine", "High Quality", "Full", "0:10", link(6)),
		sheetSong("Broken", "CD Quality", "Full", "0:10", link(7)),
	}
	e.sheet(songs...)

	list := e.check()
	if len(list.Upgrades) != 3 || !list.Check.Finished || list.Check.Failed != 1 {
		t.Fatalf("%+v", list)
	}
	a, b, c := list.Upgrades[0], list.Upgrades[1], list.Upgrades[2]
	if a.SongID != better || a.Certainty != models.UpgradeConfirmed || len(a.Reasons) != 1 || !strings.Contains(a.Reasons[0], "kbps") || a.Artist != "Star" {
		t.Errorf("%+v", a)
	}
	// Yours is about as long as the sheet says, so nothing shows that it lacks something.
	if b.SongID != cut || b.Certainty != models.UpgradeUncertain || len(b.Reasons) != 2 || !strings.Contains(b.Reasons[1], "2 seconds more at the start") || b.Offset < 1.3 || b.Offset > 1.7 {
		t.Errorf("%+v", b)
	}
	if c.SongID != page || c.Certainty != models.UpgradeInBrowser || c.Theirs.Path != nil {
		t.Errorf("%+v", c)
	}
	if files := e.upgradeFiles(); len(files) != 2 {
		t.Errorf("left behind: %v", files)
	}

	// Another check leaves the broken file alone for some days.
	if requests := e.checkAgain(); len(requests) != 0 || len(e.offers().Upgrades) != 3 {
		t.Errorf("%v, %+v", requests, e.offers().Upgrades)
	}
	if _, err := e.db.Exec(`UPDATE song_upgrades SET checked_at = checked_at - 8 * 24 * 3600 * 1000`); err != nil {
		t.Fatal(err)
	}
	if requests := e.checkAgain(); len(requests) != 1 || !strings.HasSuffix(requests[0], strings.TrimPrefix(link(7), "https://pillows.su/f/")) {
		t.Errorf("%v", requests)
	}

	// A file that was downloaded by hand is compared as well.
	encode := base64.StdEncoding.EncodeToString
	other, err := os.ReadFile(audiotest.WAV(t, t.TempDir(), "other.wav", audiotest.Beat(99, 10)))
	must(t, other, err)
	if err := e.UseDownloadedFile(e.ctx, c.ID, encode(other)); err == nil || !strings.Contains(err.Error(), "another recording") {
		t.Errorf("a wrong file: %v", err)
	}
	if list := e.offers(); len(list.Upgrades) != 3 {
		t.Fatalf("the offer is gone: %+v", list.Upgrades)
	}
	if err := e.UseDownloadedFile(e.ctx, c.ID, encode(soundClip(t, "mp3-160.mp3"))); err != nil {
		t.Fatal(err)
	}

	// Take two, dismiss one.
	result, err := e.TakeUpgrades(e.ctx, slices.Concat(choose(a), choose(e.offerFor(page)), []models.UpgradeChoice{{ID: 999}}))
	if must(t, result, err); result.Applied != 2 || len(result.Failures) != 1 {
		t.Fatalf("%+v", result)
	}
	if err := e.DismissUpgrades(e.ctx, choose(b)); err != nil {
		t.Fatal(err)
	}
	list = e.offers()
	if len(list.Upgrades) != 0 || list.Replaced.Files != 2 || len(list.Replaced.Songs) != 2 || len(e.upgradeFiles()) != 0 {
		t.Errorf("%+v, files %v", list, e.upgradeFiles())
	}
	song := e.librarySong(better)
	if data, err := os.ReadFile(filepath.Join(e.dir, song.Filepath)); err != nil || len(data) < 180_000 || song.Name != "Better" {
		t.Errorf("%d bytes, %v, %+v", len(data), err, song)
	}
	if list := e.check(); len(list.Upgrades) != 0 {
		t.Errorf("offered again: %+v", list.Upgrades)
	}
	if _, err := e.UndoUpgrade(e.ctx, better); err != nil {
		t.Fatal(err)
	}
	if list := e.check(); len(list.Upgrades) != 0 {
		t.Errorf("offered again after undoing: %+v", list.Upgrades)
	}
	// Something new in the sheet brings the dismissed song back.
	e.host(8, "a.mp3", soundClip(t, "mp3-160.mp3"))
	songs[3].Links = append(songs[3].Links, link(8))
	e.sheet(songs...)
	if list := e.check(); len(list.Upgrades) != 1 || list.Upgrades[0].SongID != cut {
		t.Errorf("%+v", list.Upgrades)
	}
	// Files that no offer is about go at the next start.
	orphan := filepath.Join(e.Catalog.dir(), upgradePrefix+"orphan.mp3")
	must(t, 0, os.WriteFile(orphan, nil, 0o644))
	e.CleanUpgrades(e.ctx)
	if files := e.upgradeFiles(); len(files) != 1 {
		t.Errorf("%v", files)
	}
}

func TestUpgradeFromTheCatalog(t *testing.T) {
	e := newEnv(t)
	e.host(1, "a.mp3", soundClip(t, "mp3-64.mp3"))
	id := e.own("A Song", "a.mp3", soundClip(t, "mp3-64.mp3"))
	first := sheetSong("A Song", "Low Quality", "Tagged", "0:10", link(1))
	if _, err := e.db.Exec(`INSERT INTO catalog_downloads (song_id, spreadsheet_id, song_key, url, quality, availability, length) VALUES (?, 'sheet', ?, ?, 'Low Quality', 'Tagged', '0:10')`,
		id, first.Key, link(1)); err != nil {
		t.Fatal(err)
	}
	e.sheet(first)
	if list := e.check(); len(list.Upgrades) != 0 {
		t.Fatalf("its own file: %+v", list.Upgrades)
	}
	e.host(2, "b.mp3", soundClip(t, "mp3-160.mp3"))
	first.Links, first.Quality, first.Availability = []string{link(2)}, "CD Quality", "Full"
	e.sheet(first)
	list := e.check()
	if len(list.Upgrades) != 1 || !slices.Contains(list.Upgrades[0].Reasons, "The sheet lists yours as tagged") {
		t.Fatalf("%+v", list.Upgrades)
	}
	result, err := e.TakeUpgrades(e.ctx, choose(list.Upgrades[0]))
	if must(t, result, err); result.Applied != 1 {
		t.Fatalf("%+v", result)
	}
	songs, err := e.lib.UpgradeSongs(e.ctx, id)
	if o := must(t, songs, err)[0].Origin; o == nil || o.URL != link(2) || o.Availability != "Full" || o.SongKey != first.Key {
		t.Errorf("%+v", o)
	}
}

// An offer of a WAV file from before the app converted those.
func TestStoredOfferOfWAV(t *testing.T) {
	e, id, _ := oneOffer(t)
	if _, err := e.db.Exec(`UPDATE song_upgrades SET data = json_set(data, '$.canTag', json('false'), '$.certainty', 'tradeoff', '$.theirs.format', 'WAV',
		'$.theirs.path', 'uploads/catalog/upgrade-1.wav', '$.drawbacks', json_array('WAV' || ?))`, untaggableFormat); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.staticPath, "uploads/catalog/upgrade-1.wav"), testBytes(t, audiotest.WAV(t, t.TempDir(), "a.wav", audiotest.Beat(1, 10))), 0o644); err != nil {
		t.Fatal(err)
	}
	list, err := e.Upgrades(e.ctx)
	u := must(t, list, err).Upgrades[0]
	if !u.CanTag || len(u.Drawbacks) != 0 || u.Certainty != models.UpgradeUncertain || u.ICloud == models.UpgradeWrongFormat {
		t.Fatalf("%+v", u)
	}
	result, err := e.TakeUpgrades(e.ctx, choose(u))
	if must(t, result, err); result.Applied != 1 {
		t.Fatalf("%+v", result)
	}
	songs, err := e.lib.UpgradeSongs(e.ctx, id)
	equal(t, "file", filepath.Ext(must(t, songs, err)[0].Path), ".m4a")
}

func testBytes(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	return must(t, data, err)
}

// oneOffer starts with a song and an offer for it.
func oneOffer(t *testing.T) (e *env, songID int64, offer models.Upgrade) {
	t.Helper()
	e = newEnv(t)
	songID = e.own("A Song", "a.mp3", soundClip(t, "mp3-64.mp3"))
	e.host(1, "a.mp3", soundClip(t, "mp3-160.mp3"))
	e.sheet(sheetSong("A Song", "CD Quality", "Full", "0:10", link(1)))
	list := e.check()
	if len(list.Upgrades) != 1 || list.Upgrades[0].Certainty != models.UpgradeConfirmed {
		t.Fatalf("%+v", list.Upgrades)
	}
	return e, songID, list.Upgrades[0]
}

func TestDeadLinksDontBlockTheCheck(t *testing.T) {
	t.Parallel()
	for _, status := range []int{404, 410, 503} {
		e := newEnv(t)
		var songs []song
		for i := range 6 {
			title := "Song " + strings.Repeat("x", i+3)
			e.own(title, title+".mp3", soundClip(t, "mp3-64.mp3"))
			songs = append(songs, sheetSong(title, "CD Quality", "Full", "0:10", link(i)))
			e.status(i, status)
		}
		e.host(5, "a.mp3", soundClip(t, "mp3-160.mp3"))
		e.sheet(songs...)
		list := e.check()
		if gone := status != 503; gone != (len(list.Upgrades) == 1) || gone != list.Check.Finished || list.Check.Failed != 5 {
			t.Errorf("%d: %+v", status, list)
		}
		requests := e.checkAgain()
		if status == 503 { // What failed comes last, so that the next check gets further.
			if list = e.offers(); len(list.Upgrades) != 1 || !strings.HasSuffix(requests[0], strings.TrimPrefix(link(5), "https://pillows.su/f/")) {
				t.Errorf("%v, %+v", requests, list)
			}
		} else if len(requests) != 0 {
			t.Errorf("%d: tried again: %v", status, requests)
		}
	}
}

func TestOffersSurviveAFailedCheck(t *testing.T) {
	t.Parallel()
	for _, status := range []int{503, 404} {
		e, _, before := oneOffer(t)
		e.status(1, status)
		e.sheet(sheetSong("A Song", "CD Quality", "Full", "0:11", link(1)))
		list := e.check()
		if len(list.Upgrades) != 1 || list.Upgrades[0].Certainty != before.Certainty || len(e.upgradeFiles()) != 1 {
			t.Fatalf("%d: %+v, files %v", status, list, e.upgradeFiles())
		}
		result, err := e.TakeUpgrades(e.ctx, choose(list.Upgrades...))
		if must(t, result, err); result.Applied != 1 {
			t.Errorf("%d: %+v", status, result)
		}
	}
}

// An offer follows what the sheet says about its file, and the name of the song.
func TestOffersFollowTheSheet(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name  string
		sheet song
		want  models.UpgradeCertainty
	}{
		{"nothing changed", sheetSong("A Song", "CD Quality", "Full", "0:10", link(1)), models.UpgradeConfirmed},
		{"worse now", sheetSong("A Song", "Low Quality", "Tagged", "0:10", link(1)), ""},
		{"another song now", sheetSong("Another", "CD Quality", "Full", "0:10", link(1)), ""},
		{"the link is gone", sheetSong("A Song", "CD Quality", "Full", "0:10", link(2)), models.UpgradeUncertain},
	} {
		e, _, _ := oneOffer(t)
		e.sheet(test.sheet)
		e.reviewAfterRefresh(e.ctx)
		list, files := e.offers().Upgrades, len(e.upgradeFiles())
		if test.want == "" {
			if len(list) != 0 || files != 0 {
				t.Errorf("%s: %+v, %d files", test.name, list, files)
			}
			continue
		}
		if len(list) != 1 || list[0].Certainty != test.want || files != 1 || test.want == models.UpgradeUncertain && !slices.Contains(list[0].Notes, noteUnlisted) {
			t.Errorf("%s: %+v, %d files", test.name, list, files)
		}
	}
	// Without the check, only the certainty can follow a new name.
	e, id, before := oneOffer(t)
	if _, err := e.db.Exec(`UPDATE songs SET name = 'A Song (Demo)' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	after := e.offerFor(id)
	if after.Certainty != models.UpgradeUncertain || !slices.Contains(after.Notes, noteRenamed) {
		t.Errorf("renamed: %+v", after)
	}
	if result, err := e.TakeUpgrades(e.ctx, choose(before)); must(t, result, err).Applied != 0 {
		t.Error("the offer from before the new name was applied")
	}
	if list := e.check(); slices.ContainsFunc(list.Upgrades, func(u models.Upgrade) bool { return u.Certainty == models.UpgradeConfirmed }) {
		t.Errorf("renamed, and checked again: %+v", list.Upgrades)
	}
}

func TestOnlyTheOfferThatWasSeenIsApplied(t *testing.T) {
	t.Parallel()
	e, id, before := oneOffer(t)
	e.host(1, "a.opus", soundClip(t, "opus.opus"))
	e.sheet(sheetSong("A Song", "CD Quality", "Full", "0:11", link(1)))
	after := e.check().Upgrades
	if len(after) != 1 || after[0].ID != before.ID || after[0].Revision == before.Revision {
		t.Fatalf("%+v", after)
	}
	result, err := e.TakeUpgrades(e.ctx, choose(before))
	if must(t, result, err); result.Applied != 0 || len(result.Failures) != 1 || result.Failures[0].Title != "A Song" || !strings.Contains(result.Failures[0].Error, "changed in the meantime") {
		t.Errorf("%+v", result)
	}
	if err := e.DismissUpgrades(e.ctx, choose(before)); err == nil {
		t.Error("the old offer was dismissed")
	}
	if path := e.librarySong(id).Filepath; !strings.HasSuffix(path, "a.mp3") {
		t.Error(path)
	}
	result, err = e.TakeUpgrades(e.ctx, choose(after...))
	if must(t, result, err); result.Applied != 1 {
		t.Errorf("%+v", result)
	}
}

func TestOtherLinksAreCheckedAfterADismissal(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	id := e.own("A Song", "a.mp3", soundClip(t, "mp3-64.mp3"))
	e.host(1, "a.mp3", soundClip(t, "mp3-160.mp3"))
	e.host(2, "a.mp3", soundClip(t, "mp3-160.mp3"))
	e.sheet(sheetSong("A Song", "CD Quality", "Full", "0:10", link(1), link(2)))
	first := e.check().Upgrades
	if len(first) != 1 || len(e.checkAgain()) != 0 {
		t.Fatalf("%+v", first)
	}
	if err := e.DismissUpgrades(e.ctx, choose(first...)); err != nil {
		t.Fatal(err)
	}
	if requests := e.checkAgain(); len(requests) != 1 || e.offerFor(id).URL == first[0].URL {
		t.Errorf("%v, %+v", requests, e.offers().Upgrades)
	}
}

func TestOfferOfADeletedSong(t *testing.T) {
	t.Parallel()
	e, id, _ := oneOffer(t)
	if err := e.lib.DeleteSong(e.ctx, id); err != nil {
		t.Fatal(err)
	}
	e.CleanUpgrades(e.ctx)
	if files := e.upgradeFiles(); len(files) != 0 || len(e.offers().Upgrades) != 0 {
		t.Errorf("%v", files)
	}
}

// Whatever comes at the same time, every offer keeps its file, and every file has an offer.
func TestUpgradesAtTheSameTime(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var songs []song
	for i := range 6 {
		title := "Song " + strings.Repeat("x", i+3)
		e.own(title, title+".mp3", soundClip(t, "mp3-64.mp3"))
		e.host(i, "a.mp3", soundClip(t, "mp3-160.mp3"))
		songs = append(songs, sheetSong(title, "CD Quality", "Full", "0:10", link(i)))
	}
	e.sheet(songs...)
	var wg sync.WaitGroup
	for i := range 12 {
		if err := e.CheckUpgrades(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Duration(i*37%200) * time.Millisecond)
		if list := e.offers().Upgrades; len(list) > 0 {
			wg.Go(func() { e.TakeUpgrades(e.ctx, choose(list[0])) })
			wg.Go(func() { e.DismissUpgrades(e.ctx, choose(list[len(list)-1])) })
			wg.Go(func() { e.CleanUpgrades(e.ctx) })
		}
		e.CancelUpgradeCheck()
		e.waitFor(models.UpgradeCheckIdle)
	}
	wg.Wait()
	list := e.offers()
	for _, u := range list.Upgrades {
		if _, err := os.Stat(filepath.Join(e.dir, *u.Theirs.Path)); err != nil {
			t.Error(err)
		}
	}
	if files := e.upgradeFiles(); len(files) != len(list.Upgrades) {
		t.Errorf("%d offers, files %v", len(list.Upgrades), files)
	}
	partial, _ := filepath.Glob(filepath.Join(e.Catalog.dir(), partialPrefix+"*"))
	if len(partial) != 0 {
		t.Errorf("left behind: %v", partial)
	}
}

func TestUpgradeCheckStops(t *testing.T) {
	e := newEnv(t)
	var songs []song
	for i := range askAbove + 2 {
		title := "Song " + strings.Repeat("x", i+3)
		e.own(title, title+".mp3", soundClip(t, "mp3-64.mp3"))
		songs = append(songs, sheetSong(title, "CD Quality", "Full", "0:10", link(i)))
	}
	e.host(0, "a.mp3", soundClip(t, "mp3-160.mp3"))
	never := make(chan struct{})
	e.web.set(strings.Replace(link(1), "https://pillows.su/f/", "https://api.pillows.su/api/download/", 1), reply{status: 200, body: []byte("x"), wait: never})
	e.sheet(songs...)
	if err := e.CheckUpgrades(); err != nil {
		t.Fatal(err)
	}
	e.waitFor(models.UpgradeCheckWaiting)
	if check := e.offers().Check; check.Files != len(songs) || len(e.web.requests) != 0 {
		t.Errorf("%+v, %v", check, e.web.requests)
	}
	e.ContinueUpgradeCheck()
	for e.offers().Check.Done != 1 && e.ctx.Err() == nil {
		time.Sleep(2 * time.Millisecond)
	}
	e.CancelUpgradeCheck()
	e.waitFor(models.UpgradeCheckIdle)
	list := e.offers()
	if len(list.Upgrades) != 1 || list.Check.Finished || len(list.Check.Problems) != 0 || len(e.upgradeFiles()) != 1 {
		t.Errorf("after cancelling: %+v, %v", list, e.upgradeFiles())
	}
	// The next check goes on, and leaves a host alone that asks for a pause.
	e.web.set(strings.Replace(link(1), "https://pillows.su/f/", "https://api.pillows.su/api/download/", 1), reply{status: 429})
	if err := e.CheckUpgrades(); err != nil {
		t.Fatal(err)
	}
	e.waitFor(models.UpgradeCheckWaiting)
	e.ContinueUpgradeCheck()
	e.waitFor(models.UpgradeCheckIdle)
	if check := e.offers().Check; check.Finished || len(check.Problems) != 1 || !strings.Contains(strings.ToLower(check.Problems[0]), "limiting") {
		t.Errorf("%+v", check)
	}
}

// A host that shows a page instead of the file says nothing about the copy that the offer has.
func TestOffersSurviveAPage(t *testing.T) {
	t.Parallel()
	for _, answer := range []string{"403", "a page"} {
		e, _, before := oneOffer(t)
		if answer == "403" {
			e.status(1, 403)
		} else {
			e.host(1, "a.html", []byte("<!DOCTYPE html><html>Checking your browser</html>"))
		}
		e.host(2, "a.opus", soundClip(t, "opus.opus")) // not as good
		e.sheet(sheetSong("A Song", "CD Quality", "Full", "0:11", link(1), link(2)))
		list := e.check()
		if len(list.Upgrades) != 1 || list.Upgrades[0].Certainty != before.Certainty || list.Upgrades[0].Theirs.Path == nil || len(e.upgradeFiles()) != 1 {
			t.Errorf("%s: %+v, files %v", answer, list, e.upgradeFiles())
		}
	}
}

// New links that rank higher must not push out an offer that is better than they are.
func TestABetterOfferStays(t *testing.T) {
	t.Parallel()
	e, _, before := oneOffer(t)
	e.host(2, "a.opus", soundClip(t, "opus.opus"))
	for i := 3; i <= 4; i++ {
		e.host(i, "a.mp3", soundClip(t, "fake-160.mp3"))
	}
	e.sheet(sheetSong("A Song", "Lossless", "Full", "0:10", link(2), link(3), link(4)), sheetSong("A Song", "CD Quality", "Full", "0:11", link(1)))
	for range 2 {
		list := e.check().Upgrades
		if len(list) != 1 || list[0].URL != before.URL || list[0].Certainty != models.UpgradeConfirmed {
			t.Fatalf("%+v", list)
		}
	}
}

func TestLinksThatNeverWork(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var songs []song
	for i := range 7 {
		title := "Song " + strings.Repeat("x", i+3)
		e.own(title, title+".mp3", soundClip(t, "mp3-64.mp3"))
		songs = append(songs, sheetSong(title, "CD Quality", "Full", "0:10", link(i)))
		e.status(i, 500)
	}
	// Another host still works, though its song comes last.
	other := "https://imgur.gg/f/working"
	e.own("Song z", "z.mp3", soundClip(t, "mp3-64.mp3"))
	songs = append(songs, sheetSong("Song z", "CD Quality", "Full", "0:10", other))
	e.web.set("https://imgur.gg/api/file/working/download", reply{status: 200, body: []byte(`{"url":"https://b.imgur.gg/a.mp3"}`)})
	e.web.set("https://b.imgur.gg/a.mp3", reply{status: 200, body: soundClip(t, "mp3-160.mp3"), filename: "a.mp3"})
	e.sheet(songs...)
	list := e.check()
	if len(list.Upgrades) != 1 || list.Upgrades[0].URL != other {
		t.Errorf("the other host: %+v", list)
	}
	if c := list.Check; c.Finished || c.Failed != maxHostFailures || len(c.Problems) != 1 || !strings.Contains(c.Problems[0], "pillows.su") {
		t.Errorf("%+v", c)
	}
	// The sixth and the seventh were never tried, and then every link gets its turn.
	e.check()
	e.host(6, "a.mp3", soundClip(t, "mp3-160.mp3"))
	if list = e.check(); len(list.Upgrades) != 2 {
		t.Errorf("a link that works again didn't get its turn: %+v", list)
	}
	// After a few checks nobody asks for the others any more.
	for range 4 {
		e.check()
	}
	if requests := e.checkAgain(); len(requests) != 0 || !e.offers().Check.Finished {
		t.Errorf("still tried: %v", requests)
	}
}

func TestNotesOfOffersGoAway(t *testing.T) {
	t.Parallel()
	e, id, before := oneOffer(t)
	listed := sheetSong("A Song", "CD Quality", "Full", "0:10", link(1))
	listed.AltTitles = []string{"Real Name"}

	e.sheet()
	e.reviewAfterRefresh(e.ctx)
	if o := e.offerFor(id); o.Certainty != models.UpgradeUncertain || !slices.Contains(o.Notes, noteUnlisted) {
		t.Errorf("not listed: %+v", o)
	}
	e.sheet(listed)
	e.reviewAfterRefresh(e.ctx)
	if o := e.offerFor(id); o.Certainty != before.Certainty || len(o.Notes) != 0 {
		t.Errorf("listed again: %+v", o)
	}

	// The new name is one that the sheet has for the song too.
	if _, err := e.db.Exec(`UPDATE songs SET name = 'Real Name' WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if o := e.offerFor(id); !slices.Contains(o.Notes, noteRenamed) {
		t.Errorf("renamed: %+v", o)
	}
	e.check()
	if o := e.offerFor(id); o.Certainty != before.Certainty || len(o.Notes) != 0 {
		t.Errorf("checked under the new name: %+v", o)
	}
}
