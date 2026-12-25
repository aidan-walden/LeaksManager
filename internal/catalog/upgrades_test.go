package catalog

import (
	"database/sql"
	"encoding/base64"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
	low, high, fake := info(128, 17000), info(320, 20000), info(320, 17000)
	same := audio.Comparison{Sameness: audio.Same}
	certain := candidate{match: match{certain: true}}
	tagged := certain
	tagged.untagged = true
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
		{"fake 320", certain, low, fake, "a.mp3", same, "", "made from a worse file"},
		{"cut", certain, high, high, "a.mp3", audio.Comparison{Sameness: audio.Same, MissingStart: 12, MissingEnd: 3}, models.UpgradeConfirmed, "missing the first 12 seconds"},
		{"higher bitrate but shorter", certain, low, high, "a.mp3", audio.Comparison{Sameness: audio.Same, ExtraEnd: 9}, models.UpgradeTradeOff, "The new file is missing the last 9 seconds"},
		{"longer but worse", certain, high, low, "a.mp3", audio.Comparison{Sameness: audio.Same, MissingEnd: 9}, models.UpgradeTradeOff, "Duller sound"},
		{"higher bitrate but tagged", certain, low, high, "a.mp3", audio.Comparison{Sameness: audio.Same, Passages: []audio.Passage{{At: 42, Length: 3, InTheirs: true}}}, models.UpgradeTradeOff, "may contain a tag at 0:42"},
		{"yours has a tag, says the sheet", tagged, high, high, "a.mp3", audio.Comparison{Sameness: audio.Same, Passages: []audio.Passage{{At: 42, Length: 3, InYours: true}}}, models.UpgradeConfirmed, "The sheet lists yours as tagged"},
		{"no tag to hear", tagged, high, high, "a.mp3", same, models.UpgradeUncertain, "The sheet lists yours as tagged"},
		{"yours may have a tag", certain, high, high, "a.mp3", audio.Comparison{Sameness: audio.Same, Passages: []audio.Passage{{At: 42, Length: 3, InYours: true}}}, models.UpgradeUncertain, "may contain a tag at 0:42"},
		{"only different", certain, high, high, "a.mp3", audio.Comparison{Sameness: audio.Same, Passages: []audio.Passage{{At: 42, Length: 3}}}, "", "isn't better"},
		{"another mix", certain, low, high, "a.mp3", audio.Comparison{Sameness: audio.Unsure}, models.UpgradeUncertain, "another mix"},
		{"another song", certain, low, high, "a.mp3", audio.Comparison{}, "", "another recording"},
		{"a sheet without artists", candidate{match: match{unnamed: true}}, low, high, "a.mp3", same, models.UpgradeConfirmed, "128 → 320 kbps"},
		{"another speed", certain, low, high, "a.mp3", audio.Comparison{OtherSpeed: true}, "", "another speed"},
		{"an ambiguous match", candidate{}, low, high, "a.mp3", same, models.UpgradeUncertain, "make clear"},
		{"no tags in the format", certain, low, audio.Info{Codec: "WAV", Lossless: true, Channels: 2, Rate: 44100, Cutoff: 21500}, "a.wav", same, models.UpgradeTradeOff, "can't carry"},
	} {
		v := judge(test.c, &audioFile{info: test.yours, track: &audio.Track{}}, &audioFile{path: test.file, info: test.theirs, track: &audio.Track{}}, test.compared)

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
	if b.SongID != cut || b.Certainty != models.UpgradeConfirmed || len(b.Reasons) != 2 || !strings.Contains(b.Reasons[1], "missing the first second") || b.Offset < 1.3 || b.Offset > 1.7 {
		t.Errorf("%+v", b)
	}
	if c.SongID != page || c.Certainty != models.UpgradeInBrowser || c.Theirs.Path != nil {
		t.Errorf("%+v", c)
	}
	if files := e.upgradeFiles(); len(files) != 2 {
		t.Errorf("left behind: %v", files)
	}

	// Another check only tries what failed.
	e.web.mu.Lock()
	e.web.requests = nil
	e.web.mu.Unlock()
	if again := e.check(); len(again.Upgrades) != 3 {
		t.Errorf("%+v", again.Upgrades)
	}
	if requests := e.web.requests; len(requests) != 1 || !strings.HasSuffix(requests[0], strings.TrimPrefix(link(7), "https://pillows.su/f/")) {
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
	result, err := e.TakeUpgrades(e.ctx, []int64{a.ID, c.ID, 999})
	if must(t, result, err); result.Applied != 2 || len(result.Failures) != 1 {
		t.Fatalf("%+v", result)
	}
	if err := e.DismissUpgrades(e.ctx, []int64{b.ID}); err != nil {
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
	if err := e.UndoUpgrade(e.ctx, better); err != nil {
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
	e.cleanUpgradeFiles(e.ctx)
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
	result, err := e.TakeUpgrades(e.ctx, []int64{list.Upgrades[0].ID})
	if must(t, result, err); result.Applied != 1 {
		t.Fatalf("%+v", result)
	}
	songs, err := e.lib.UpgradeSongs(e.ctx, id)
	if o := must(t, songs, err)[0].Origin; o == nil || o.URL != link(2) || o.Availability != "Full" || o.SongKey != first.Key {
		t.Errorf("%+v", o)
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
	// The next check goes on, and a host that asks for a pause ends it.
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
