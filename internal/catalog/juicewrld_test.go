package catalog

import (
	"encoding/base64"
	"encoding/json"
	"image/jpeg"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"leaks-manager/internal/library"
	"leaks-manager/internal/metadata"
	"leaks-manager/internal/models"
)

const juicePath = "Compilation/2. Unreleased Discography/8. WRLD & Sessions/Shorty (with Future) [v4].mp3"

func juiceList(path, category string, page string) string {
	q := url.Values{"page": {page}, "page_size": {"100"}}
	if category != "" {
		q.Set("category", category)
	}
	return juiceAPI + path + "?" + q.Encode()
}

func (e *env) json(address string, v any) {
	e.t.Helper()
	data, err := json.Marshal(v)
	e.web.set(address, reply{status: 200, body: must(e.t, data, err), contentType: "application/json"})
}

// addJuice puts a small copy of the API on the fake web and adds it.
func (e *env) addJuice() int64 {
	e.t.Helper()
	e.json(juiceAPI+"categories/", map[string]any{"categories": []map[string]string{
		{"value": "released", "label": "Released"}, {"value": "unreleased", "label": "Unreleased"}}})
	e.json(juiceAPI+"files/channels/", map[string]any{"channels": []map[string]string{
		{"slug": "comp", "name": "Compilation"}, {"slug": "fans", "name": "Fans & Co"}}})
	e.json(juiceList("albums/", "", "1"), map[string]any{"count": 1, "next": nil, "results": []map[string]any{
		{"id": 5, "title": "WRLD ON DRUGS", "release_date": "2018-10-19", "description": "A mixtape.", "cover_url": "/assets/wod.webp"}}})
	wod := map[string]string{"name": "WOD", "description": "WRLD On Drugs", "time_frame": "May 23rd 2018 - October 19th 2018"}
	// The API's own links are http, so only their presence may count.
	e.json(juiceList("songs/", "unreleased", "1"), map[string]any{"count": 3, "next": "http://juicewrldapi.com/juicewrld/songs/?page=2", "results": []map[string]any{
		{"id": 1, "name": "Shorty (with Future) [v4]", "category": "unreleased", "era": wod, "album": "", "path": juicePath,
			"track_titles": []string{"Shorty (with Future) [v4]", "Boo"}, "credited_artists": "Juice WRLD & Future", "producers": "DT & Nick Mira",
			"engineers": "Max Lord & Unknown", "record_dates": "Recorded\r\nJuly 2, 2018.", "date_leaked": "Surfaced\nJune 28, 2023.",
			"length": "3:12", "leak_type": "Throwaway Track\n(Completed)", "file_names": "N/A", "additional_information": "Has an open verse.",
			"bitrate": "Original Files\n2117kbps (.wav)", "image_url": "/assets/wod.webp", "public_id": nil},
		{"id": 2, "name": "Skit (Two) [feat. Guest] {v1}", "category": "unreleased", "path": "Studio Sessions/Skit.zip",
			"era": map[string]string{"description": "Affliction era (February 2017-May 2017)"}, "credited_artists": "Unknown", "image_url": "Compilation/Cover & Art.webp"}}})
	e.json(juiceList("songs/", "unreleased", "2"), map[string]any{"count": 3, "next": nil, "results": []map[string]any{
		{"id": 2, "name": "moved here from the first page", "category": "unreleased"},
		{"id": 3, "name": "Alone", "category": "unreleased", "era": map[string]string{"description": "SoundCloud releases grouping"}, "credited_artists": "Juice WRLD"}}})
	cover, err := base64.StdEncoding.DecodeString("UklGRiIAAABXRUJQVlA4IBYAAAAwAQCdASoBAAEADsD+JaQAA3AAAAAA")
	must(e.t, cover, err)
	e.web.set(juiceSite+"assets/wod.webp", reply{status: 200, body: cover})

	result, err := e.Add(e.ctx, juiceSite, juiceArtist)
	must(e.t, result, err)
	if result.Problem != nil {
		e.t.Fatalf("add: %+v", result.Problem)
	}
	equal(e.t, "address", result.Source.URL, juiceSite)
	return result.Source.ID
}

func TestSourceURL(t *testing.T) {
	for link, ok := range map[string]bool{
		"https://juicewrldapi.com/":                             true,
		"https://juicewrldapi.com/juicewrld":                    true,
		"https://juicewrldapi.com/juicewrld/":                   true,
		" juicewrldapi.com ":                                    true,
		"https://juicewrldapi.com/player":                       true,
		"http://www.juicewrldapi.com/juicewrld/songs/?page=2#x": true,
		"https://juicewrldapi.com.evil.com/":                    false,
		"https://evil.com/juicewrld":                            false,
	} {
		id, gid, err := parseSourceURL(link)
		if ok && (err != nil || id != juiceWRLDID || gid != juiceFirstTab) || !ok && err == nil {
			t.Errorf("%s: %q %q %v", link, id, gid, err)
		}
	}
}

func TestJuiceWRLDSongs(t *testing.T) {
	e := newEnv(t)
	id := e.addJuice()
	preview, err := e.Preview(e.ctx, "https://juicewrldapi.com/juicewrld")
	equal(t, "preview", must(t, preview, err), models.CatalogPreview{Title: "Juice WRLD API", MainArtist: juiceArtist, TabCount: 4})

	page, err := e.Songs(e.ctx, models.CatalogQuery{SourceID: id, GID: "unreleased"}, 10, 0)
	songs := must(t, page, err).Songs
	equal(t, "songs", names(songs, func(s models.CatalogSong) string { return s.Title }), []string{"Shorty [v4]", "Skit (Two) [v1]", "Alone"})
	s := songs[0]
	equal(t, "credits", [][]string{s.Artists, s.Producers, s.Engineers, s.AltTitles},
		[][]string{{"Juice WRLD", "Future"}, {"DT", "Nick Mira"}, {"Max Lord"}, {"Boo"}})
	equal(t, "details", []string{s.AlbumName, s.Type, s.Availability, s.RecordedDate, s.SurfacedDate, s.Length, s.Notes},
		[]string{"WRLD ON DRUGS", "Throwaway Track", "Complete", "July 2, 2018", "June 28, 2023", "3:12",
			"Has an open verse.\nOriginals: Original Files 2117kbps (.wav)"})
	equal(t, "file", []any{len(s.Links), s.Links[0].Downloadable}, []any{1, true})
	equal(t, "an archive isn't a song", songs[1].Links[0].Downloadable, false)
	equal(t, "unknown artist", []any{songs[1].Artists, songs[1].Features}, []any{[]string{}, []string{"Guest"}})
	equal(t, "eras and singles", []string{songs[1].AlbumName, songs[2].AlbumName}, []string{"Affliction", ""})

	view, err := e.Tab(e.ctx, id, "unreleased")
	album := must(t, view, err).Albums[0]
	equal(t, "album", []any{album.Name, *album.Year, *album.Description, *album.Timeline},
		[]any{"WRLD ON DRUGS", 2018, "A mixtape.", "May 23rd 2018 - October 19th 2018"})
	file, err := os.Open(filepath.Join(e.dir, *album.ArtworkPath))
	must(t, file, err)
	defer file.Close()
	size, err := jpeg.DecodeConfig(file) // audio tags can't hold WebP
	equal(t, "artwork", must(t, size, err).Width, 1)
}

func TestJuiceWRLDDownload(t *testing.T) {
	e := newEnv(t)
	id := e.addJuice()
	if err := e.ChooseAlbum(e.ctx, id, "unreleased", "wrldondrugs", nil); err != nil {
		t.Fatal(err)
	}
	e.web.set(juiceFile("", juicePath), reply{status: 200, contentType: "audio/mpeg", body: tagged(t, metadata.Tags{Title: "Wrong"})})
	started, err := e.Start(e.ctx, models.CatalogDownloadInput{Query: models.CatalogQuery{SourceID: id, GID: "unreleased"}})
	equal(t, "started", must(t, started, err).Started, 1)
	done := e.wait()[0]
	if done.Status != models.DownloadDone {
		t.Fatalf("%s: %v", done.Status, *done.Error)
	}
	song := e.librarySong(*done.SongID)
	equal(t, "song", []any{song.Name, artistNames(song), producerNames(song)},
		[]any{"Shorty [v4]", []string{"Juice WRLD", "Future"}, []string{"DT", "Nick Mira"}})
	page, err := e.Songs(e.ctx, models.CatalogQuery{SourceID: id, GID: "unreleased", HideInLibrary: true}, 10, 0)
	equal(t, "left", must(t, page, err).Total, 2)
}

func TestJuiceWRLDKeepsTheOldCopy(t *testing.T) {
	e := newEnv(t)
	id := e.addJuice()
	second := juiceList("songs/", "unreleased", "2")
	for name, c := range map[string]struct {
		reply reply
		kind  models.CatalogProblemKind
		text  string
	}{
		"offline":    {reply{}, models.CatalogOffline, "Could not reach the Juice WRLD API"},
		"limited":    {reply{status: http.StatusTooManyRequests}, models.CatalogOther, "limiting"},
		"incomplete": {reply{status: 200, body: []byte(`{"count": 3, "next": null, "results": []}`)}, models.CatalogOther, "incomplete"},
		"a web page": {reply{status: 200, body: []byte(`<html>`)}, models.CatalogOther, "unknown format"},
	} {
		e.web.set(second, c.reply)
		result, err := e.Refresh(e.ctx, id, "unreleased")
		problem := must(t, result, err).Problem
		if problem == nil || problem.Kind != c.kind || !strings.Contains(problem.Message, c.text) {
			t.Errorf("%s: %+v", name, problem)
		}
		view, err := e.Tab(e.ctx, id, "unreleased")
		equal(t, name, must(t, view, err).SongCount, 3)
	}
}

// addJuiceFiles puts files in a channel, by path.
func (e *env) addJuiceFiles(channel string, paths ...string) {
	items := []map[string]string{{"type": "directory", "path": "Folder.mp3"}}
	for _, path := range paths {
		items = append(items, map[string]string{"type": "file", "path": path, "size_human": "9.5 MB"})
	}
	e.json(juiceAPI+"files/list-all/?channel="+channel, map[string]any{"items": items})
	e.json(juiceAPI+"playable_songs/", map[string]any{"results": []map[string]string{{"path": juicePath}}})
	e.json(juiceList("eras/", "", "1"), map[string]any{"count": 2, "next": nil, "results": []map[string]any{
		{"id": 1, "name": "WOD", "description": "WRLD On Drugs"}, {"id": 2, "name": "OUT", "description": "Outsiders", "time_frame": "2019"}}})
}

func TestJuiceWRLDFiles(t *testing.T) {
	e := newEnv(t)
	id := e.addJuice()
	e.addJuiceFiles("comp", juicePath, "Original Files/8. WRLD ON DRUGS (Sessions)/JUICE - Shorty (feat. Future).wav",
		"Remixes & Edits/Remaster/Shorty.mp3", "Studio Sessions/10. Outsiders (Sessions)/Shorty (ProTools).zip",
		"Snippets/Shorty.mp4", "Cover Arts/Shorty.jpg")
	e.addJuiceFiles("fans", "02. unreleased discograhpy/08. WRLD ON DRUGS SESSIONS/Shorty.mp3", "Remixes/OUT/Shorty.mp3")
	list := func(gid string) []models.CatalogSong {
		t.Helper()
		result, err := e.Refresh(e.ctx, id, gid)
		if problem := must(t, result, err).Problem; problem != nil {
			t.Fatal(problem.Message)
		}
		page, err := e.Songs(e.ctx, models.CatalogQuery{SourceID: id, GID: gid}, 10, 0)
		return must(t, page, err).Songs
	}
	describe := func(s models.CatalogSong) string {
		return strings.Join([]string{s.Title, strings.Join(s.Artists, "+"), s.AlbumName, s.Type, s.Section, s.Quality}, "|")
	}
	comp, fans := list("files:comp"), list("files:fans")
	equal(t, "files", names(comp, describe), []string{ // without the one that a song has
		"Shorty|Juice WRLD+Future|WRLD ON DRUGS|Original Files|8. WRLD ON DRUGS (Sessions)|WAV",
		"Shorty|Juice WRLD||Remixes & Edits|Remaster|MP3",
		"Shorty (ProTools)|Juice WRLD|Outsiders|Studio Sessions|10. Outsiders (Sessions)|ZIP"})
	equal(t, "downloadable", names(comp, func(s models.CatalogSong) string {
		return map[bool]string{true: "app", false: "browser"}[s.Links[0].Downloadable]
	}), []string{"app", "app", "browser"})
	equal(t, "other channel", names(fans, describe), []string{
		"Shorty|Juice WRLD|WRLD ON DRUGS|unreleased discograhpy|08. WRLD ON DRUGS SESSIONS|MP3",
		"Shorty|Juice WRLD|Outsiders|Remixes|OUT|MP3"})

	// The same path in another channel is another file.
	path := "Remixes/OUT/Shorty.mp3"
	e.web.set(juiceDownload+"?path=Remixes%2FOUT%2FShorty.mp3&channel=fans",
		reply{status: 200, contentType: "audio/mpeg", body: tagged(t, metadata.Tags{Title: "Wrong"})})
	if linkID(juiceFile("fans", path)) == linkID(juiceFile("comp", path)) {
		t.Error("the channel is lost")
	}
	e.mapAlbumIn(id, "files:fans", fans[1].AlbumKey)
	started, err := e.Start(e.ctx, models.CatalogDownloadInput{Query: models.CatalogQuery{SourceID: id, GID: "files:fans"}, SongKeys: []string{fans[1].Key}})
	equal(t, "started", must(t, started, err).Started, 1)
	if d := e.wait()[0]; d.Status != models.DownloadDone {
		t.Fatalf("%s: %v", d.Status, *d.Error)
	}
}

func (e *env) mapAlbumIn(sourceID int64, gid, key string) {
	e.t.Helper()
	if err := e.ChooseAlbum(e.ctx, sourceID, gid, key, nil); err != nil {
		e.t.Fatal(err)
	}
}

func TestJuiceFileSong(t *testing.T) {
	s := juiceFileSong("01. released discography/02. Juiced Up the EP/1- I SWEAR (Prod. Cato).mp3")
	equal(t, "song", []any{s.Title, s.Leads, s.Producers, s.Edit}, []any{"I SWEAR", []string{juiceArtist}, []string{"Cato"}, false})
	s = juiceFileSong("Instrumentals/Others/NM - Cries 150BPM.wav")
	equal(t, "instrumental", []any{s.Title, s.artists(juiceArtist), s.Edit}, []any{"NM - Cries 150BPM", []string(nil), true})
}

func TestEditsAreNoUpgrades(t *testing.T) {
	from := source{mainArtist: juiceArtist}
	x := indexEntries([]entry{
		newEntry(juiceFileSong("Original Files/Shorty.wav"), from),
		newEntry(juiceFileSong("Remixes & Edits/Remaster/Shorty.mp3"), from),
		newEntry(juiceFileSong("Instrumentals/Shorty.wav"), from),
	})
	found := x.find(library.UpgradeSong{Title: "Shorty", Artists: []string{juiceArtist}})
	equal(t, "matches", names(found, func(m match) string { return m.entry.song.Type }), []string{"Original Files"})
}

func TestDownloaders(t *testing.T) {
	for link, want := range map[string]string{
		"https://pillows.su/f/0123456789abcdef":                            "https://api.pillows.su/api/download/0123456789abcdef",
		"https://WWW.pillows.su/f/0123456789abcdef/":                       "https://api.pillows.su/api/download/0123456789abcdef",
		"https://pillows.su/about":                                         "",
		"https://evil.com/f/0123456789abcdef":                              "",
		juiceDownload + "?channel=comp&path=A+%26%2FB.MP3":                 "https://juicewrldapi.com/juicewrld/files/download/?path=A%20%26%2FB.MP3",
		"https://www.juicewrldapi.com/juicewrld/files/download?path=a.wav": "https://juicewrldapi.com/juicewrld/files/download/?path=a.wav",
		juiceDownload + "?path=a.zip":                                      "",
		juiceAPI + "files/info/?path=a.mp3":                                "",
	} {
		d, id, ok := findDownloader(link)
		if !ok {
			equal(t, link, "", want)
			continue
		}
		address, err := d.FileURL(t.Context(), nil, id)
		equal(t, link, must(t, address, err), want)
	}
}
