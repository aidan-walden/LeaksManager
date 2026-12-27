package catalog

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"leaks-manager/internal/models"
)

func (e *env) candidates() models.UpgradeCandidates {
	e.t.Helper()
	list, err := e.UpgradeCandidates(e.ctx)
	return must(e.t, list, err)
}

func (e *env) candidateFor(songID int64) models.UpgradeCandidate {
	e.t.Helper()
	list := e.candidates().Songs
	i := slices.IndexFunc(list, func(c models.UpgradeCandidate) bool { return c.SongID == songID })
	if i < 0 {
		e.t.Fatalf("song %d isn't in the list: %+v", songID, list)
	}
	return list[i]
}

// checkChosen compares songs and returns the numbers of the links that it asked for.
func (e *env) checkChosen(songIDs ...int64) []int {
	e.t.Helper()
	e.forgetRequests()
	if err := e.CheckChosen(models.UpgradeSelection{SongIDs: songIDs, Files: len(songIDs)}); err != nil {
		e.t.Fatal(err)
	}
	e.waitFor(models.UpgradeCheckIdle)
	return e.requestedLinks()
}

func (e *env) forgetRequests() {
	e.web.mu.Lock()
	defer e.web.mu.Unlock()
	e.web.requests = nil
}

func (e *env) requestedLinks() (links []int) {
	e.t.Helper()
	e.web.mu.Lock()
	defer e.web.mu.Unlock()
	for _, request := range e.web.requests {
		n := -1
		for i := range 40 {
			if strings.HasSuffix(request, strings.TrimPrefix(link(i), "https://pillows.su/f/")) {
				n = i
			}
		}
		if n < 0 {
			e.t.Fatalf("asked for something else: %s", request)
		}
		links = append(links, n)
	}
	return links
}

// stored describes everything that is stored about the upgrades of all songs but the given ones.
func (e *env) stored(except ...int64) (rows []string) {
	e.t.Helper()
	result, err := e.db.Query(`SELECT id, song_id, url, fingerprint, state, dismissed, COALESCE(asked, ''), COALESCE(file, ''), data, checked_at FROM song_upgrades ORDER BY id`)
	must(e.t, result, err)
	defer result.Close()
	for result.Next() {
		var id, songID, dismissed, checkedAt int64
		var url, fingerprint, state, asked, file, data string
		if err := result.Scan(&id, &songID, &url, &fingerprint, &state, &dismissed, &asked, &file, &data, &checkedAt); err != nil {
			e.t.Fatal(err)
		}
		if slices.Contains(except, songID) {
			continue
		}
		if file != "" {
			if _, err := os.Stat(e.dir + "/" + file); err != nil {
				e.t.Errorf("the file of an offer is gone: %v", err)
			}
		}
		rows = append(rows, fmt.Sprint(id, songID, url, fingerprint, state, dismissed, asked, file, data, checkedAt))
	}
	return rows
}

func TestChoosingSongsDownloadsNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if list := e.candidates(); list.LibrarySongs != 0 || list.SheetSongs != 0 || list.FetchedAt != nil || list.Songs == nil {
		t.Errorf("without anything: %+v", list)
	}
	low := soundClip(t, "mp3-64.mp3")
	one, two, page := e.own("One", "one.mp3", low), e.own("Two", "two.mp3", low), e.own("Web Page", "page.mp3", low)
	e.own("Not Listed", "none.mp3", low)
	e.own("Snippet", "snippet.mp3", low)
	e.sheet(
		sheetSong("One", "CD Quality", "OG File", "0:10", link(1)),
		sheetSong("Two", "Lossless", "Full", "0:10", link(2), link(3), link(4), link(5)),
		sheetSong("Web Page", "CD Quality", "Full", "0:10", "https://mega.nz/file/x"),
		sheetSong("Snippet", "CD Quality", "Snippet", "0:10", link(6)),
	)
	list := e.candidates()
	if len(list.Songs) != 3 || list.LibrarySongs != 5 || list.SheetSongs != 4 || list.FetchedAt == nil {
		t.Fatalf("%+v", list)
	}
	c := e.candidateFor(one)
	if c.Title != "One" || c.Artist != "Star" || c.Yours.Format != "MP3" || c.Yours.Kbps != 64 || c.SheetTitle != "One" || c.SheetName != "Tracker" ||
		c.Quality != "CD Quality" || c.Availability != "OG File" || c.Length != "0:10" || !c.Certain || c.Files != 1 || c.State != models.UpgradeCandidateNew {
		t.Errorf("%+v", c)
	}
	if c := e.candidateFor(two); c.Files != maxFilesPerSong {
		t.Errorf("several links: %+v", c)
	}
	if c := e.candidateFor(page); c.Files != 0 || c.State != models.UpgradeCandidateNew {
		t.Errorf("only for a browser: %+v", c)
	}
	if err := e.CheckChosen(models.UpgradeSelection{}); err == nil || e.offers().Check.State != models.UpgradeCheckIdle {
		t.Errorf("without a song: %v", err)
	}
	if len(e.web.requests) != 0 || len(e.stored()) != 0 || len(e.upgradeFiles()) != 0 {
		t.Errorf("requests %v, results %v, files %v", e.web.requests, e.stored(), e.upgradeFiles())
	}
}

func TestOnlyTheChosenSongsAreChecked(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	low, high := soundClip(t, "mp3-64.mp3"), soundClip(t, "mp3-160.mp3")
	titles := []string{"Chosen", "Offered", "Dismissed", "Dead", "Failing", "Renamed", "Unlisted", "Deleted Later", "Outdated"}
	ids := map[string]int64{}
	sheet := func(change func(title string, s *song)) {
		var songs []song
		for i, title := range titles {
			s := sheetSong(title, "CD Quality", "Full", "0:10", link(i))
			change(title, &s)
			songs = append(songs, s)
		}
		e.sheet(songs...)
	}
	for i, title := range titles {
		ids[title] = e.own(title, fmt.Sprint(i, ".mp3"), low)
		e.host(i, "a.mp3", high)
	}
	e.status(3, 404)
	e.status(4, 503)
	sheet(func(title string, s *song) {
		if title == "Chosen" {
			s.Availability = "Snippet" // for now
		}
	})
	if list := e.check(); len(list.Upgrades) != 6 {
		t.Fatalf("%+v", list)
	}
	must(t, 0, e.DismissUpgrades(e.ctx, choose(e.offerFor(ids["Dismissed"]))))
	e.exec(`UPDATE songs SET name = 'Something Else' WHERE id = ?`, ids["Renamed"])
	// A check of all songs would take back or judge again what doesn't fit the sheet any more.
	sheet(func(title string, s *song) {
		switch title {
		case "Unlisted":
			s.Links = nil
		case "Outdated":
			s.Length = "0:11"
		}
	})
	// It would also refresh the sheet and delete files that no offer is about.
	e.exec(`UPDATE catalog_tabs SET fetched_at = 1`)

	before, files := e.stored(), len(e.upgradeFiles())
	if links := e.checkChosen(ids["Chosen"]); !slices.Equal(links, []int{0}) {
		t.Errorf("asked for %v", links)
	}
	check := e.offers().Check
	if !check.Finished || check.Chosen != 1 || check.Total != 1 || e.offerFor(ids["Chosen"]).Certainty != models.UpgradeConfirmed {
		t.Errorf("%+v", check)
	}
	if after := e.stored(ids["Chosen"]); !slices.Equal(before, after) || len(e.upgradeFiles()) != files+1 {
		t.Errorf("other songs changed:\n%s\n\n%s", strings.Join(before, "\n"), strings.Join(after, "\n"))
	}

	// What was compared is up to date, except for what can turn out differently.
	for title, want := range map[string]models.UpgradeCandidateState{"Chosen": models.UpgradeCandidateDone, "Offered": models.UpgradeCandidateDone,
		"Dismissed": models.UpgradeCandidateDone, "Dead": models.UpgradeCandidateBroken, "Failing": models.UpgradeCandidateFailed, "Outdated": models.UpgradeCandidateMore} {
		if c := e.candidateFor(ids[title]); c.State != want || c.Offered != slices.Contains([]string{"Chosen", "Offered", "Outdated"}, title) || (c.Files == 0) != (want == models.UpgradeCandidateDone) {
			t.Errorf("%s: %+v", title, c)
		}
	}
	if links := e.checkChosen(ids["Chosen"], ids["Offered"], ids["Dismissed"]); len(links) != 0 {
		t.Errorf("compared again: %v", links)
	}
	if check := e.offers().Check; !check.Finished || check.Chosen != 3 || check.Total != 0 {
		t.Errorf("nothing to compare: %+v", check)
	}
	// A dead link is left alone for days, unless the user wants it.
	e.host(3, "a.mp3", high)
	if links := e.checkChosen(ids["Dead"]); !slices.Equal(links, []int{3}) || e.offerFor(ids["Dead"]).Certainty != models.UpgradeConfirmed {
		t.Errorf("the dead link: %v", links)
	}
	// What happens between choosing and starting.
	e.exec(`DELETE FROM songs WHERE id = ?`, ids["Deleted Later"])
	if links := e.checkChosen(ids["Deleted Later"], ids["Renamed"], ids["Unlisted"], 999); len(links) != 0 || !e.offers().Check.Finished {
		t.Errorf("deleted, renamed or no longer listed: %v, %+v", links, e.offers().Check)
	}
}

func TestAStoppedCheckKeepsToTheChosenSongs(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	var ids []int64
	songs := make([]song, askAbove+4)
	set := func(availability string) {
		for i := range songs {
			songs[i] = sheetSong("Song "+strings.Repeat("x", i+3), "CD Quality", availability, "0:10", link(i))
		}
		e.sheet(songs...)
	}
	set("Full")
	for i, s := range songs {
		ids = append(ids, e.own(s.Title, fmt.Sprint(i, ".mp3"), soundClip(t, "mp3-64.mp3")))
		e.host(i, "a.mp3", soundClip(t, "mp3-160.mp3"))
	}
	chosen := ids[:askAbove+2]
	start := func(files int) {
		t.Helper()
		if err := e.CheckChosen(models.UpgradeSelection{SongIDs: chosen, Files: files}); err != nil {
			t.Fatal(err)
		}
	}

	// The user agreed to fewer files, so the check asks before it starts.
	start(askAbove + 1)
	e.waitFor(models.UpgradeCheckWaiting)
	if check := e.offers().Check; check.Files != len(chosen) || check.Total != len(chosen) || len(e.web.requests) != 0 {
		t.Errorf("%+v, %v", check, e.web.requests)
	}
	if err := e.CheckChosen(models.UpgradeSelection{SongIDs: ids}); err == nil {
		t.Error("a second check was accepted")
	}
	e.CancelUpgradeCheck()
	e.waitFor(models.UpgradeCheckIdle)

	// Stopped at the second song, as by closing the app. Its results stay, and going on
	// neither starts over nor takes others.
	release := e.hold(1, soundClip(t, "mp3-160.mp3"))
	start(len(chosen))
	for e.offers().Check.Done != 1 && e.ctx.Err() == nil {
		time.Sleep(2 * time.Millisecond)
	}
	e.CancelUpgradeCheck()
	e.waitFor(models.UpgradeCheckIdle)
	release()
	if list := e.offers(); len(list.Upgrades) != 1 || list.Check.Finished || len(list.Check.Problems) != 0 {
		t.Errorf("after cancelling: %+v", list)
	}
	e.host(1, "a.mp3", soundClip(t, "mp3-160.mp3"))
	e.status(2, 429) // The host wants a pause.
	if links := e.checkChosen(chosen...); !slices.Equal(links, []int{1, 2}) {
		t.Errorf("went on with %v", links)
	}
	if check := e.offers().Check; check.Finished || len(check.Problems) != 1 {
		t.Errorf("%+v", check)
	}
	e.host(2, "a.mp3", soundClip(t, "mp3-160.mp3"))
	if links := e.checkChosen(chosen...); len(links) != len(chosen)-2 || slices.Contains(links, askAbove+2) || slices.Contains(links, askAbove+3) || slices.Contains(links, 0) {
		t.Errorf("after the pause: %v", links)
	}
	if n := len(e.offers().Upgrades); n != len(chosen) {
		t.Errorf("%d offers", n)
	}
}
