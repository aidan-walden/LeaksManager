package catalog

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"runtime/metrics"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"leaks-manager/internal/db"
	"leaks-manager/internal/library"
	"leaks-manager/internal/metadata"
	"leaks-manager/internal/models"
	"leaks-manager/internal/storage"
)

const sheetID = "1abcdefghijklmnopqrstuvwxyz0123456789ABCDEFG"

var sheetLink = sheetsRoot + sheetID + "/edit?gid=111#gid=111"

// reply is what the fake web answers. A nil body with status 0 is a network failure.
type reply struct {
	status      int
	body        []byte
	contentType string
	filename    string
	wait        <-chan struct{} // holds the body back
}

type netFailure struct{}

func (netFailure) Error() string   { return "no route to host" }
func (netFailure) Timeout() bool   { return false }
func (netFailure) Temporary() bool { return false }

// web is a fake internet, by URL without its query.
type web struct {
	mu       sync.Mutex
	replies  map[string]reply
	requests []string
}

func (w *web) set(url string, r reply) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.replies[url] = r
}

func (w *web) RoundTrip(req *http.Request) (*http.Response, error) {
	u := *req.URL
	query := u.Query()
	u.RawQuery = ""
	key := u.String()
	if gid := query.Get("gid"); gid != "" {
		key += "?gid=" + gid
	}
	w.mu.Lock()
	w.requests = append(w.requests, req.Method+" "+key)
	r, ok := w.replies[key]
	w.mu.Unlock()
	if !ok {
		r = reply{status: http.StatusNotFound}
	}
	if r.status == 0 {
		return nil, netFailure{}
	}
	header := http.Header{"Content-Type": {r.contentType}}
	if r.filename != "" {
		header.Set("Content-Disposition", `attachment; filename="`+r.filename+`"`)
	}
	var body io.Reader = bytes.NewReader(r.body)
	if r.wait != nil {
		body = &waitingReader{ctx: req.Context(), wait: r.wait, r: body}
	}
	return &http.Response{StatusCode: r.status, Header: header, Body: io.NopCloser(body),
		ContentLength: int64(len(r.body)), Request: req}, nil
}

type waitingReader struct {
	ctx  context.Context
	wait <-chan struct{}
	r    io.Reader
}

func (w *waitingReader) Read(p []byte) (int, error) {
	select {
	case <-w.wait:
		return w.r.Read(p)
	case <-w.ctx.Done():
		return 0, w.ctx.Err()
	}
}

type env struct {
	*Catalog
	t   *testing.T
	ctx context.Context
	web *web
	dir string
}

func must[T any](t *testing.T, v T, err error) T {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	dir := t.TempDir()
	paths := storage.Paths{DBPath: filepath.Join(dir, "local.db"), StaticPath: dir}
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(ctx, paths.DBPath)
	must(t, conn, err)
	t.Cleanup(func() { conn.Close() })

	e := &env{t: t, ctx: ctx, dir: dir, web: &web{replies: map[string]reply{}}}
	e.Catalog = New(conn, library.New(conn, dir), dir, func([]models.CatalogDownload) {})
	e.http = &http.Client{Transport: e.web}
	t.Cleanup(e.Close)

	cover := testdata(t, "cover.png")
	e.web.set(sheetsRoot+sheetID+"/htmlview", reply{status: 200, body: fixture(t, "workbook.html")})
	e.web.set(sheetsRoot+sheetID+"/htmlview/sheet?gid=111", reply{status: 200, body: fixture(t, "tab.html")})
	e.web.set("https://docs.google.com/sheets-images-rt/glass=s1200", reply{status: 200, body: cover})
	return e
}

// testdata reads one of the metadata package's files.
func testdata(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "metadata", "testdata", name))
	return must(t, data, err)
}

// tagged returns an MP3 with the given tags.
func tagged(t *testing.T, tags metadata.Tags) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "a.mp3")
	if err := os.WriteFile(path, testdata(t, "clip.mp3"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := metadata.Write(path, tags); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	return must(t, data, err)
}

// add adds the fixture sheet and returns its ID.
func (e *env) add(mainArtist string) int64 {
	e.t.Helper()
	result, err := e.Add(e.ctx, sheetLink, mainArtist)
	must(e.t, result, err)
	if result.Problem != nil || result.Source == nil {
		e.t.Fatalf("add: %+v", result.Problem)
	}
	return result.Source.ID
}

// host puts a file on the first host, under the number of a fixture link.
func (e *env) host(n int, filename string, data []byte) {
	e.web.set(strings.Replace(link(n), "https://pillows.su/f/", "https://api.pillows.su/api/download/", 1),
		reply{status: 200, body: data, filename: filename, contentType: "audio/mpeg"})
}

func (e *env) query(sourceID int64) models.CatalogQuery {
	return models.CatalogQuery{SourceID: sourceID, GID: "111"}
}

func (e *env) songs(sourceID int64) []models.CatalogSong {
	e.t.Helper()
	page, err := e.Songs(e.ctx, e.query(sourceID), 100, 0)
	return must(e.t, page, err).Songs
}

func (e *env) start(sourceID int64, keys ...string) models.CatalogDownloadStart {
	e.t.Helper()
	result, err := e.Start(e.ctx, models.CatalogDownloadInput{Query: e.query(sourceID), SongKeys: keys})
	return must(e.t, result, err)
}

func (e *env) list() []models.CatalogDownload { return e.Downloads().Downloads }

// wait returns the downloads once each is finished or waits for the user.
func (e *env) wait() []models.CatalogDownload {
	e.t.Helper()
	for e.ctx.Err() == nil {
		list := e.list()
		if !slices.ContainsFunc(list, func(d models.CatalogDownload) bool {
			return isActive(d.Status) && d.Status != models.DownloadNeedsArtists
		}) {
			return list
		}
		time.Sleep(5 * time.Millisecond)
	}
	e.t.Fatal("downloads did not finish")
	return nil
}

// fetch downloads one song, which must work, and returns it from the library.
func (e *env) fetch(sourceID int64, key string) models.SongReadable {
	e.t.Helper()
	if result := e.start(sourceID, key); result.Started != 1 {
		e.t.Fatalf("started %+v", result)
	}
	list := e.wait()
	last := list[len(list)-1]
	if last.Status != models.DownloadDone {
		msg := ""
		if last.Error != nil {
			msg = *last.Error
		}
		e.t.Fatalf("status %s: %s", last.Status, msg)
	}
	return e.librarySong(*last.SongID)
}

func (e *env) librarySong(id int64) models.SongReadable {
	e.t.Helper()
	song, err := e.lib.GetSongReadable(e.ctx, id)
	return *must(e.t, song, err)
}

func (e *env) mapAlbum(sourceID int64, key string, localID *int64) {
	e.t.Helper()
	if err := e.ChooseAlbum(e.ctx, sourceID, "111", key, localID); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) albumView(sourceID int64, key string) models.CatalogAlbum {
	e.t.Helper()
	view, err := e.Tab(e.ctx, sourceID, "111")
	must(e.t, view, err)
	i := slices.IndexFunc(view.Albums, func(a models.CatalogAlbum) bool { return a.Key == key })
	return view.Albums[i]
}

func (e *env) count(table string) int {
	e.t.Helper()
	var n int
	err := e.db.QueryRowContext(e.ctx, `SELECT COUNT(*) FROM `+table).Scan(&n)
	return must(e.t, n, err)
}

// hold puts a file on the first host that only arrives once the returned function is called.
func (e *env) hold(n int, data []byte) (release func()) {
	wait := make(chan struct{})
	e.web.set(strings.Replace(link(n), "https://pillows.su/f/", "https://api.pillows.su/api/download/", 1),
		reply{status: 200, body: data, filename: "a.mp3", wait: wait})
	return func() { close(wait) }
}

func (e *env) files(category storage.Category) []string {
	e.t.Helper()
	entries, err := os.ReadDir(filepath.Join(e.dir, storage.UploadsRoot, string(category)))
	must(e.t, entries, err)
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func (e *env) exec(query string, args ...any) {
	e.t.Helper()
	_, err := e.db.ExecContext(e.ctx, query, args...)
	must(e.t, 0, err)
}

func names[T any](items []T, name func(T) string) []string {
	list := []string{}
	for _, item := range items {
		list = append(list, name(item))
	}
	return list
}

func artistNames(s models.SongReadable) []string {
	return names(s.Artists, func(a models.Artist) string { return a.Name })
}

func producerNames(s models.SongReadable) []string {
	return names(s.Producers, func(p models.Producer) string { return p.Name })
}

// --- The rule for metadata: what the sheet lists wins, field by field ---

func TestSheetMetadataSkipsTheAliasSystem(t *testing.T) {
	e := newEnv(t)
	id := e.add("Nova Quill")
	e.mapAlbum(id, "glassharborv1", nil)
	// An alias that would match the filename, and one for a name the sheet spells out.
	alias := func(name string, aliases ...string) int64 {
		in := models.CreateProducerInput{Name: name}
		for _, a := range aliases {
			in.Aliases = append(in.Aliases, models.AliasInput{Name: a})
		}
		p, err := e.lib.CreateProducerWithAliases(e.ctx, in)
		return must(t, p, err).ID
	}
	alias("Decoy", "boats", "mira voss")
	tam := alias("TAM")
	e.host(1, "boats decoy.mp3", tagged(t, metadata.Tags{Title: "Embedded", Artist: "Somebody & Else", Album: "Embedded Album",
		Genre: "Rap", Year: 1999, TrackNumber: 7}))

	song := e.fetch(id, e.songs(id)[0].Key)
	equal(t, "title", song.Name, "Paper Boats [V2]")
	equal(t, "artists", artistNames(song), []string{"Nova Quill", "Sol Reyes", "Ines K"})
	equal(t, "producers", producerNames(song), []string{"Mira Voss", "TAM"})
	equal(t, "existing producer", song.Producers[1].ID, tam)
	equal(t, "album", song.Album.Name, "Glass Harbor [V1]")
	equal(t, "year", *song.Year, 2016)      // the album's
	equal(t, "genre", *song.Genre, "Rap")   // the sheet has none
	equal(t, "track", *song.TrackNumber, 7) // nor this

	tags, err := metadata.Read(filepath.Join(e.dir, song.Filepath))
	must(t, tags, err)
	equal(t, "file", []any{*tags.Title, *tags.Artist, *tags.Album, *tags.Year, tags.Artwork != nil},
		[]any{"Paper Boats [V2]", "Nova Quill, Sol Reyes, Ines K", "Glass Harbor [V1]", 2016, true})
}

func TestOnlyMissingFieldsUseTheAliasSystem(t *testing.T) {
	e := newEnv(t)
	id := e.add("Nova Quill")
	e.mapAlbum(id, "glassharborv1", nil)
	p, err := e.lib.CreateProducerWithAliases(e.ctx, models.CreateProducerInput{Name: "Mira Voss", Aliases: []models.AliasInput{{Name: "mv"}}})
	must(t, p, err)
	// Its producer is "???".
	e.host(2, "low tide mv.mp3", tagged(t, metadata.Tags{Title: "Embedded", Artist: "Wrong"}))
	song := e.fetch(id, e.songs(id)[1].Key)
	equal(t, "title", song.Name, "Low Tide (Remix)")
	equal(t, "artists", artistNames(song), []string{"Rook Alder", "The Pines", "Nova Quill"})
	equal(t, "producers from the filename", producerNames(song), []string{"Mira Voss"})

	// Its title is "???", but its producer is known.
	e.host(5, "mv.mp3", tagged(t, metadata.Tags{Title: "Embedded Title"}))
	song = e.fetch(id, e.songs(id)[3].Key)
	equal(t, "title from the file", song.Name, "Embedded Title")
	equal(t, "producers from the sheet", producerNames(song), []string{"Tam"})

	// Neither the sheet nor the file knows this title.
	e.host(4, "Some File.mp3", testdata(t, "clip.mp3"))
	song = e.fetch(id, e.songs(id)[2].Key)
	equal(t, "title from the filename", song.Name, "Some File")
	equal(t, "no producers", producerNames(song), []string{})
}

func TestUnknownArtistsGoThroughMapping(t *testing.T) {
	e := newEnv(t)
	id := e.add("Nova Quill")
	e.mapAlbum(id, "glassharborv1", nil)
	if err := e.SetMainArtist(e.ctx, id, " "); err != nil {
		t.Fatal(err)
	}
	known, err := e.lib.CreateArtist(e.ctx, models.CreateArtistInput{Name: "Known"})
	must(t, known, err)
	file := tagged(t, metadata.Tags{Artist: "Known, New One & Alias"})
	e.host(1, "a.mp3", file)
	e.host(4, "b.mp3", file)
	songs := e.songs(id)
	equal(t, "artists when the lead is unknown", songs[0].Artists, []string{})

	e.start(id, songs[0].Key)
	waiting := e.wait()[0]
	equal(t, "status", []any{waiting.Status, waiting.UnmappedArtists}, []any{models.DownloadNeedsArtists, []string{"New One", "Alias"}})
	e.ResolveArtists(map[string]*int64{"New One": nil, "Alias": &known.ID})
	done := e.wait()[0]
	equal(t, "status", done.Status, models.DownloadDone)
	song := e.librarySong(*done.SongID)
	equal(t, "artists, with the guests that the sheet lists", artistNames(song), []string{"Known", "New One", "Sol Reyes", "Ines K"})
	equal(t, "producers", producerNames(song), []string{"Mira Voss", "Tam"})

	// An answer that lacks a name changes nothing, and cancelling deletes the file.
	e.exec(`DELETE FROM artists WHERE name = 'New One'`)
	e.start(id, songs[2].Key)
	e.wait()
	e.ResolveArtists(nil)
	equal(t, "status", e.wait()[1].Status, models.DownloadNeedsArtists)
	e.Cancel(nil)
	equal(t, "status", e.wait()[1].Status, models.DownloadCancelled)
	equal(t, "files", len(e.files(storage.Songs)), 1)
}

func TestDownloadsRespectClearTrackNumbers(t *testing.T) {
	e := newEnv(t)
	id := e.add("Nova Quill")
	e.mapAlbum(id, "glassharborv1", nil)
	settings, err := e.lib.UpdateSettings(e.ctx, models.UpdateSettingsInput{ClearTrackNumberOnUpload: new(true)})
	must(t, settings, err)
	e.host(1, "a.mp3", tagged(t, metadata.Tags{TrackNumber: 4}))
	equal(t, "track", e.fetch(id, e.songs(id)[0].Key).TrackNumber, (*int)(nil))
}

// --- The rule for albums: ask once, remember, and ask again if the album is gone ---

func TestAlbumIsAskedForOnce(t *testing.T) {
	e := newEnv(t)
	id := e.add("Nova Quill")
	for _, n := range []int{1, 2, 4, 5, 6} {
		e.host(n, "a.mp3", testdata(t, "clip.mp3"))
	}

	// A whole batch asks once per album and starts nothing yet.
	result := e.start(id)
	equal(t, "unmapped", names(result.UnmappedAlbums, func(a models.CatalogAlbum) string { return a.Key }),
		[]string{"glassharborv1", "supertidal"})
	equal(t, "started", []int{result.Started, len(e.list())}, []int{0, 0})

	e.mapAlbum(id, "glassharborv1", nil)
	equal(t, "unmapped", len(e.start(id).UnmappedAlbums), 1)
	e.fetch(id, e.songs(id)[0].Key)
	created := *e.albumView(id, "glassharborv1").LocalAlbumID
	album := e.localAlbum(created)
	equal(t, "created album", []any{album.Name, *album.Year, names(album.Artists, func(a models.Artist) string { return a.Name })},
		[]any{"Glass Harbor [V1]", 2016, []string{"Nova Quill", "Rook Alder"}})
	if album.ArtworkPath == nil || !strings.HasPrefix(*album.ArtworkPath, "uploads/artwork/") {
		t.Errorf("artwork = %v, want a copy of its own", album.ArtworkPath)
	}

	// Several catalog albums can go to one local album.
	e.mapAlbum(id, "supertidal", &created)
	equal(t, "started", e.start(id).Started, 4)
	for _, d := range e.wait() {
		if d.Status != models.DownloadDone {
			t.Fatalf("%+v", d)
		}
		song := e.librarySong(*d.SongID)
		equal(t, "song's album and artwork", []any{*song.AlbumID, song.ArtworkPath}, []any{created, album.ArtworkPath})
	}

	// The answer survives a refresh, and removing the sheet and adding it again.
	refreshed, err := e.Refresh(e.ctx, id, "111")
	must(t, refreshed, err)
	if err := e.Remove(e.ctx, id); err != nil {
		t.Fatal(err)
	}
	count, err := e.lib.GetSongsCount(e.ctx)
	equal(t, "songs after removing the sheet", must(t, count, err), 5)
	id = e.add("Nova Quill")
	view := e.albumView(id, "glassharborv1")
	equal(t, "mapping", *view.LocalAlbumID, created)
	equal(t, "in library", view.InLibraryCount, 4)
}

func (e *env) localAlbum(id int64) models.AlbumSummary {
	e.t.Helper()
	albums, err := e.lib.Albums(e.ctx)
	must(e.t, albums, err)
	i := slices.IndexFunc(albums, func(a models.AlbumSummary) bool { return a.ID == id })
	if i < 0 {
		e.t.Fatalf("no album %d", id)
	}
	return albums[i]
}

func TestSongsInheritAnExistingAlbum(t *testing.T) {
	e := newEnv(t)
	id := e.add("Nova Quill")
	artist, err := e.lib.CreateArtist(e.ctx, models.CreateArtistInput{Name: "Collector"})
	must(t, artist, err)
	album, err := e.lib.CreateAlbum(e.ctx, models.CreateAlbumInput{Name: "Harbor", ArtistIDs: []int64{artist.ID}, Year: new(2020), Genre: new("Dub")})
	must(t, album, err)
	e.exec(`UPDATE albums SET artwork_path = 'uploads/artwork/mine.png' WHERE id = ?`, album.ID)
	if err := os.WriteFile(filepath.Join(e.dir, "uploads/artwork/mine.png"), testdata(t, "cover.png"), 0o644); err != nil {
		t.Fatal(err)
	}
	view, err := e.Tab(e.ctx, id, "111")
	equal(t, "suggestion", *must(t, view, err).Albums[0].SuggestedAlbumID, album.ID)
	equal(t, "nothing is chosen silently", view.Albums[0].LocalAlbumID, (*int64)(nil))

	e.mapAlbum(id, "glassharborv1", &album.ID)
	e.host(1, "a.mp3", tagged(t, metadata.Tags{Year: 1999, Genre: "Rap", Album: "X",
		Cover: &metadata.Image{Data: testdata(t, "cover.png"), MimeType: "image/png"}}))
	song := e.fetch(id, e.songs(id)[0].Key)
	equal(t, "inherited", []any{*song.AlbumID, *song.Year, *song.Genre, *song.ArtworkPath},
		[]any{album.ID, 2020, "Dub", "uploads/artwork/mine.png"})
	equal(t, "still the sheet's", artistNames(song), []string{"Nova Quill", "Sol Reyes", "Ines K"})
	tags, err := metadata.Read(filepath.Join(e.dir, song.Filepath))
	equal(t, "file's album", *must(t, tags, err).Album, "Harbor")

	// Changing the choice affects the next download only.
	e.mapAlbum(id, "glassharborv1", nil)
	e.host(4, "b.mp3", testdata(t, "clip.mp3"))
	other := e.fetch(id, e.songs(id)[2].Key)
	equal(t, "new album", []any{other.Album.Name, *other.AlbumID == album.ID}, []any{"Glass Harbor [V1]", false})
	equal(t, "old song's album", *e.librarySong(song.ID).AlbumID, album.ID)
}

func (e *env) createAlbum(name string, year int) int64 {
	e.t.Helper()
	artist, err := e.lib.CreateArtist(e.ctx, models.CreateArtistInput{Name: "Artist of " + name})
	must(e.t, artist, err)
	album, err := e.lib.CreateAlbum(e.ctx, models.CreateAlbumInput{Name: name, ArtistIDs: []int64{artist.ID}, Year: &year})
	return must(e.t, album, err).ID
}

func (e *env) deleteAlbum(id int64) {
	e.t.Helper()
	result, err := e.lib.DeleteAlbum(e.ctx, id)
	must(e.t, result, err)
}

func TestDeletedAlbumIsAskedForAgain(t *testing.T) {
	e := newEnv(t)
	id := e.add("Nova Quill")
	local := e.createAlbum("Mine", 2001)
	e.mapAlbum(id, "glassharborv1", &local)
	e.deleteAlbum(local)
	key := e.songs(id)[0].Key
	equal(t, "unmapped", len(e.start(id, key).UnmappedAlbums), 1)

	// The same while the download is on its way.
	local = e.createAlbum("Mine too", 2001)
	e.mapAlbum(id, "glassharborv1", &local)
	release := e.hold(1, testdata(t, "clip.mp3"))
	e.start(id, key)
	e.deleteAlbum(local)
	release()
	d := e.wait()[0]
	equal(t, "status", []any{d.Status, *d.Error}, []any{models.DownloadFailed, library.ErrAlbumGone.Error()})
	equal(t, "files", e.files(storage.Songs), []string{})
	equal(t, "unmapped", len(e.start(id, key).UnmappedAlbums), 1)

	if err := e.ChooseAlbum(e.ctx, id, "111", "glassharborv1", &local); err == nil {
		t.Error("mapped to an album that is gone")
	}
}

func TestNewAlbumIsCreatedByTheFirstSuccessfulDownload(t *testing.T) {
	e := newEnv(t)
	id := e.add("Nova Quill")
	e.mapAlbum(id, "glassharborv1", nil)
	e.mapAlbum(id, "glassharborv1", nil) // confirmed twice
	songs := e.songs(id)
	empty := func(when string) {
		t.Helper()
		view := e.albumView(id, "glassharborv1")
		equal(t, when, []any{e.count("albums"), e.count("artists"), len(e.files(storage.Artwork)), view.CreatesAlbum, view.LocalAlbumID},
			[]any{0, 0, 0, true, (*int64)(nil)})
	}
	empty("after choosing")
	e.start(id, songs[0].Key) // its links are dead
	equal(t, "status", e.wait()[0].Status, models.DownloadFailed)
	empty("after a failed download")
	e.hold(1, nil)
	e.start(id, songs[0].Key)
	e.Cancel(nil)
	e.wait()
	empty("after a cancelled download")

	// Songs that finish at the same time share the album.
	for _, n := range []int{2, 4, 5} {
		e.host(n, "a.mp3", testdata(t, "clip.mp3"))
	}
	e.host(1, "a.mp3", testdata(t, "clip.mp3"))
	e.start(id, songs[0].Key, songs[1].Key, songs[2].Key, songs[3].Key)
	for _, d := range e.wait() {
		equal(t, d.Title, d.Status, models.DownloadDone)
	}
	view := e.albumView(id, "glassharborv1")
	equal(t, "albums", []any{e.count("albums"), e.count("catalog_new_albums"), view.InLibraryCount, view.CreatesAlbum}, []any{1, 0, 4, false})

	// Choosing a new album again later does make another one.
	e.mapAlbum(id, "glassharborv1", nil)
	song, err := e.lib.GetSongReadable(e.ctx, *e.songs(id)[0].LibrarySongID)
	must(t, song, err)
	if err := e.lib.DeleteSong(e.ctx, song.ID); err != nil {
		t.Fatal(err)
	}
	again := e.fetch(id, songs[0].Key)
	equal(t, "another album", []any{e.count("albums"), *again.AlbumID == *song.AlbumID}, []any{2, false})
}

func TestAlbumIsLookedUpAgainAfterWaitingForArtists(t *testing.T) {
	e := newEnv(t)
	id := e.add("")
	first, second := e.createAlbum("First", 2001), e.createAlbum("Second", 2002)
	artists := e.count("artists")
	e.host(1, "a.mp3", tagged(t, metadata.Tags{Artist: "Stranger"}))
	key := e.songs(id)[0].Key
	mapping := map[string]*int64{"Stranger": nil}

	// Its album goes away while it waits.
	e.mapAlbum(id, "glassharborv1", &first)
	e.start(id, key)
	equal(t, "status", e.wait()[0].Status, models.DownloadNeedsArtists)
	e.deleteAlbum(first)
	e.ResolveArtists(mapping)
	d := e.wait()[0]
	equal(t, "status", []any{d.Status, *d.Error}, []any{models.DownloadFailed, library.ErrAlbumGone.Error()})
	equal(t, "nothing was created", []int{e.count("artists"), e.count("producers"), e.count("songs"), len(e.files(storage.Songs))},
		[]int{artists, 0, 0, 0})

	// The user chooses another album while it waits.
	first = e.createAlbum("First again", 2001)
	e.mapAlbum(id, "glassharborv1", &first)
	e.start(id, key)
	e.wait()
	e.mapAlbum(id, "glassharborv1", &second)
	e.ResolveArtists(mapping)
	song := e.librarySong(*e.wait()[0].SongID)
	equal(t, "album and year", []any{*song.AlbumID, *song.Year}, []any{second, 2002})
}

func TestNewAlbumNeedsAnArtist(t *testing.T) {
	e := newEnv(t)
	id := e.add("")
	e.exec(`UPDATE catalog_tabs SET data = REPLACE(data, '"with":["Rook Alder"],', '') WHERE gid = '111'`)
	if err := e.ChooseAlbum(e.ctx, id, "111", "glassharborv1", nil); !errors.Is(err, library.ErrNoAlbumArtist) {
		t.Errorf("err = %v", err)
	}
	equal(t, "choices", e.count("catalog_new_albums"), 0)
}

// addRows adds a sheet whose only tab has these rows.
func (e *env) addRows(mainArtist string, rows ...string) int64 {
	e.t.Helper()
	e.web.set(sheetsRoot+sheetID+"/htmlview/sheet?gid=111",
		reply{status: 200, body: []byte("<table>" + strings.Join(rows, "") + "</table>")})
	return e.add(mainArtist)
}

func TestUnknownLeadArtistIsAskedForAndGuestsAreKept(t *testing.T) {
	e := newEnv(t)
	id := e.addRows("Nova Quill", row("Era", "Name", "Length", "Quality", "Links"),
		row("Harbor", "??? - Foo (feat. Bex)", "1:00", "CDQ", link(1)))
	song := e.songs(id)[0]
	equal(t, "artists", []any{song.Artists, song.Features}, []any{[]string{}, []string{"Bex"}})
	equal(t, "search by guest", len(must(t, e.search(id, "bex"), nil).Songs), 1)
	e.mapAlbum(id, "harbor", nil)

	e.host(1, "a.mp3", tagged(t, metadata.Tags{Artist: "Stranger & bex"}))
	e.start(id, song.Key)
	equal(t, "asks for", e.wait()[0].UnmappedArtists, []string{"Stranger"})
	e.ResolveArtists(map[string]*int64{"Stranger": nil})
	first := e.librarySong(*e.wait()[0].SongID)
	equal(t, "artists", artistNames(first), []string{"Stranger", "Bex"})

	// A file without tags gets its album's artist, as in any import, and never Bex alone.
	if err := e.lib.DeleteSong(e.ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	e.host(1, "a.mp3", testdata(t, "clip.mp3"))
	equal(t, "artists", artistNames(e.fetch(id, song.Key)), []string{"Nova Quill", "Bex"})
}

func (e *env) search(sourceID int64, words string) models.CatalogSongPage {
	e.t.Helper()
	q := e.query(sourceID)
	q.Search = words
	page, err := e.Songs(e.ctx, q, 100, 0)
	return must(e.t, page, err)
}

func TestFileThatIsListedTwiceIsImportedOnce(t *testing.T) {
	e := newEnv(t)
	id := e.addRows("Nova Quill", row("Era", "Name", "Length", "Quality", "Links"),
		row("Harbor", "Foo", "1:00", "CDQ", link(1)+" "+link(2)),
		row("Harbor", "Foo (Alt)", "1:00", "CDQ", link(2)),
		row("Harbor", "Bar", "1:00", "CDQ", link(3)))
	e.mapAlbum(id, "harbor", nil)
	songs := e.songs(id)
	equal(t, "rows", len(songs), 3)
	release := e.hold(1, testdata(t, "clip.mp3"))
	e.host(2, "a.mp3", testdata(t, "clip.mp3"))
	e.host(3, "a.mp3", testdata(t, "clip.mp3"))
	equal(t, "started", e.start(id).Started, 2)
	equal(t, "started while the other row downloads", e.start(id, songs[1].Key).Started, 0)
	release()
	e.wait()
	equal(t, "songs", e.count("songs"), 2)
	songs = e.songs(id)
	if songs[0].LibrarySongID == nil || songs[1].LibrarySongID == nil || *songs[0].LibrarySongID != *songs[1].LibrarySongID {
		t.Errorf("in library: %v, %v", songs[0].LibrarySongID, songs[1].LibrarySongID)
	}
	equal(t, "nothing left to download", e.start(id).Started, 0)
}

func TestDownloadRevisionsGrow(t *testing.T) {
	e := newEnv(t)
	reports := make(chan []models.CatalogDownload, 100)
	e.downloads.report = func(list []models.CatalogDownload) { reports <- list }
	id := e.add("Nova Quill")
	e.mapAlbum(id, "glassharborv1", nil)
	e.host(1, "a.mp3", testdata(t, "clip.mp3"))
	e.start(id, e.songs(id)[0].Key)
	started := e.Downloads()
	e.wait()
	done := e.Downloads()
	if started.Revision == 0 || done.Revision <= started.Revision || done.Downloads[0].Revision != done.Revision {
		t.Errorf("revisions: %d, then %d with a download at %d", started.Revision, done.Revision, done.Downloads[0].Revision)
	}
	var last models.CatalogDownload
	for last.Status != models.DownloadDone {
		select {
		case list := <-reports:
			last = list[0]
		case <-e.ctx.Done():
			t.Fatal("the end was not reported")
		}
	}
	equal(t, "reported revision", last.Revision, done.Revision)
	e.ClearFinished()
	if cleared := e.Downloads(); cleared.Revision <= done.Revision {
		t.Error("clearing the list is not a new revision")
	}
}

func TestArtworkDoesNotPileUpInMemory(t *testing.T) {
	const count, size = 60, 8 << 20
	e := newEnv(t)
	var rows strings.Builder
	rows.WriteString(row("Era", "Name", "Length", "Quality", "Links"))
	for i := range count {
		imageURL := fmt.Sprintf("https://docs.google.com/sheets-images-rt/%d", i)
		fmt.Fprintf(&rows, `<tr><td>1 Full</td><td>Album %d<img src="%s=w9"></td></tr>`, i, imageURL)
		rows.WriteString(row(fmt.Sprintf("Album %d", i), "Foo", "1:00", "CDQ", link(i)))
		// All of them share one large body here, but the app reads a copy of each.
		e.web.set(imageURL+"=s1200", reply{status: 200, body: bigImage(t, size)})
	}
	stop, peak := make(chan struct{}), make(chan uint64)
	go func() {
		var highest uint64
		for {
			select {
			case <-stop:
				peak <- highest
				return
			case <-time.After(2 * time.Millisecond):
				// The live heap is what the last collection kept. The rest is garbage, and
				// how much of that there is depends on how busy the machine is.
				runtime.GC()
				live := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
				metrics.Read(live)
				highest = max(highest, live[0].Value.Uint64())
			}
		}
	}()
	id := e.addRows("Nova Quill", rows.String())
	close(stop)
	highest := <-peak
	t.Logf("held at most %d MB", highest>>20)
	if highest > count*size*3/4 {
		t.Errorf("the heap grew to %d MB for %d MB of images", highest>>20, count*size>>20)
	}
	view, err := e.Tab(e.ctx, id, "111")
	must(t, view, err)
	for _, a := range view.Albums {
		if a.ArtworkPath == nil {
			t.Fatalf("%s has no artwork", a.Name)
		}
	}
	equal(t, "files, since the images are equal", len(e.files(storage.Catalog)), 1)
}

var bigImage = func() func(*testing.T, int) []byte {
	var data []byte
	return func(t *testing.T, size int) []byte {
		if data == nil {
			data = append(testdata(t, "cover.png"), make([]byte, size)...)
		}
		return data
	}
}()

func TestSuggestAlbum(t *testing.T) {
	local := []models.AlbumSummary{}
	for i, name := range []string{"Pink Tape", "Luv Is Rage", "Luv Is Rage 2", "Other"} {
		var a models.AlbumSummary
		a.ID, a.Name = int64(i+1), name
		local = append(local, a)
	}
	for _, c := range []struct {
		album album
		want  *int64
	}{
		{album{Name: "Delta Pink Tape"}, new(int64(1))},
		{album{Name: "Delta Pink [V1]", AltNames: []string{"The Pink Tape"}}, new(int64(1))},
		{album{Name: "LUV Is Rage 2 [V2]"}, new(int64(3))},
		{album{Name: "Luv Is Rage 3"}, nil},
		{album{Name: "Something Else"}, nil},
	} {
		equal(t, c.album.Name, suggestAlbum(c.album, local), c.want)
	}
}

// --- Downloads ---

func TestSongIsDownloadableAgainAfterItIsDeleted(t *testing.T) {
	e := newEnv(t)
	id := e.add("Nova Quill")
	e.mapAlbum(id, "glassharborv1", nil)
	e.host(1, "a.mp3", testdata(t, "clip.mp3"))
	key := e.songs(id)[0].Key
	song := e.fetch(id, key)
	equal(t, "in library", *e.songs(id)[0].LibrarySongID, song.ID)
	equal(t, "a second download", e.start(id, key).Started, 0)

	// An editor renames the song. The link still identifies it.
	e.web.set(sheetsRoot+sheetID+"/htmlview/sheet?gid=111",
		reply{status: 200, body: bytes.ReplaceAll(fixture(t, "tab.html"), []byte("Paper Boats*"), []byte("Steel Boats"))})
	refreshed, err := e.Refresh(e.ctx, id, "111")
	must(t, refreshed, err)
	renamed := e.songs(id)[0]
	equal(t, "renamed", []any{renamed.Title, *renamed.LibrarySongID}, []any{"Steel Boats [V2]", song.ID})

	if err := e.lib.DeleteSong(e.ctx, song.ID); err != nil {
		t.Fatal(err)
	}
	equal(t, "in library after deleting it", e.songs(id)[0].LibrarySongID, (*int64)(nil))
	e.fetch(id, renamed.Key)
}

func TestSecondLinkIsTriedWhenTheFirstFails(t *testing.T) {
	e := newEnv(t)
	id := e.add("Nova Quill")
	e.mapAlbum(id, "glassharborv1", nil)
	key := e.songs(id)[0].Key

	e.start(id, key)
	d := e.wait()[0]
	equal(t, "both links dead", []any{d.Status, *d.Error, *d.BrowserURL},
		[]any{models.DownloadFailed, "the file no longer exists on the host", link(1)})

	e.web.set("https://imgur.gg/api/file/AbCd123/download", reply{status: 200, body: []byte(`{"url":"https://b.imgur.gg/AbCd123-x.flac?download=x"}`)})
	e.web.set("https://b.imgur.gg/AbCd123-x.flac", reply{status: 200, body: testdata(t, "clip.flac"), filename: "x.mp3"})
	song := e.fetch(id, key)
	equal(t, "extension fits the content", filepath.Ext(song.Filepath), ".flac")
	equal(t, "the retry replaced the failure", len(e.list()), 1)
}

func TestRefusedDownloads(t *testing.T) {
	mp4 := func(handler string) []byte {
		box := func(kind string, content []byte) []byte {
			b := binary.BigEndian.AppendUint32(nil, uint32(8+len(content)))
			return append(append(b, kind...), content...)
		}
		hdlr := box("hdlr", append(make([]byte, 8), handler...))
		return slices.Concat(box("ftyp", []byte("isom0000")), box("free", make([]byte, 40)), box("moov", box("trak", hdlr)))
	}
	for name, c := range map[string]struct {
		reply reply
		want  string
	}{
		"web page":     {reply{status: 200, body: []byte("<html>Are you human?"), contentType: "text/html; charset=utf-8"}, "browser"},
		"disguised":    {reply{status: 200, body: []byte("<!DOCTYPE html><html>x"), contentType: "audio/mpeg"}, "browser"},
		"forbidden":    {reply{status: 403}, "browser"},
		"video":        {reply{status: 200, body: mp4("vide"), filename: "a.mp3"}, "video"},
		"damaged":      {reply{status: 200, body: mp4("soun"), filename: "a.m4a"}, "damaged"},
		"archive":      {reply{status: 200, body: []byte("PK\x03\x04aaaaaaaa"), filename: "a.mp3"}, "archive"},
		"program":      {reply{status: 200, body: []byte("MZ\x90\x00aaaaaaaa"), filename: "a.mp3"}, "supported"},
		"empty":        {reply{status: 200, filename: "a.mp3"}, "empty"},
		"fake mp3":     {reply{status: 200, body: []byte("ID3aaaaaaaaaaaaa"), filename: "a.mp3"}, "damaged"},
		"rate limited": {reply{status: 429}, "limiting"},
		"offline":      {reply{}, "internet"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			id := e.add("Nova Quill")
			e.mapAlbum(id, "glassharborv1", nil)
			e.web.set(strings.Replace(link(1), "https://pillows.su/f/", "https://api.pillows.su/api/download/", 1), c.reply)
			e.start(id, e.songs(id)[0].Key)
			d := e.wait()[0]
			if d.Status != models.DownloadFailed || !strings.Contains(*d.Error, c.want) || d.BrowserURL == nil {
				t.Errorf("%s: %v", d.Status, *d.Error)
			}
			equal(t, "song files", e.files(storage.Songs), []string{})
			equal(t, "partial files", len(e.files(storage.Catalog)), 1) // only the artwork
		})
	}
}

func wav() []byte {
	samples := make([]byte, 44100)
	b := append([]byte("RIFF"), binary.LittleEndian.AppendUint32(nil, uint32(36+len(samples)))...)
	b = append(b, "WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00"...)
	b = binary.LittleEndian.AppendUint32(b, 44100)
	b = binary.LittleEndian.AppendUint32(b, 88200)
	b = append(b, "\x02\x00\x10\x00data"...)
	b = binary.LittleEndian.AppendUint32(b, uint32(len(samples)))
	return append(b, samples...)
}

func TestWAVIsImportedWithACaveat(t *testing.T) {
	e := newEnv(t)
	id := e.add("Nova Quill")
	e.mapAlbum(id, "glassharborv1", nil)
	e.host(1, "My Song.wav", wav())
	song := e.fetch(id, e.songs(id)[0].Key)
	equal(t, "song", []any{song.Name, *song.Duration, filepath.Ext(song.Filepath)}, []any{"Paper Boats [V2]", 0.5, ".wav"})
	if note := e.list()[0].Note; note == nil || !strings.Contains(*note, "WAV") {
		t.Errorf("note = %v", note)
	}
}

func TestCancelDeletesPartialFiles(t *testing.T) {
	e := newEnv(t)
	id := e.add("Nova Quill")
	e.mapAlbum(id, "glassharborv1", nil)
	e.mapAlbum(id, "supertidal", nil)
	never := make(chan struct{})
	for _, n := range []int{1, 2, 3, 4, 5, 6} {
		e.web.set(strings.Replace(link(n), "https://pillows.su/f/", "https://api.pillows.su/api/download/", 1),
			reply{status: 200, body: []byte("x"), wait: never})
	}
	equal(t, "started", e.start(id).Started, 5)
	equal(t, "starting twice", e.start(id).Started, 0)
	for len(e.files(storage.Catalog)) < 3 && e.ctx.Err() == nil { // the artwork and two partial files
		time.Sleep(time.Millisecond)
	}
	e.Cancel(nil)
	for _, d := range e.wait() {
		equal(t, "status", d.Status, models.DownloadCancelled)
	}
	equal(t, "partial files", len(e.files(storage.Catalog)), 1)
	e.ClearFinished()
	equal(t, "list", len(e.list()), 0)
}

func TestStalledDownloadEnds(t *testing.T) {
	e := newEnv(t)
	e.stallTimeout = 20 * time.Millisecond
	id := e.add("Nova Quill")
	e.mapAlbum(id, "glassharborv1", nil)
	e.web.set(strings.Replace(link(1), "https://pillows.su/f/", "https://api.pillows.su/api/download/", 1),
		reply{status: 200, body: []byte("x"), wait: make(chan struct{})})
	e.start(id, e.songs(id)[0].Key)
	equal(t, "error", *e.wait()[0].Error, errStalled.Error())
}

func TestDownloadsAreReported(t *testing.T) {
	e := newEnv(t)
	reports := make(chan []models.CatalogDownload, 100)
	e.downloads.report = func(list []models.CatalogDownload) { reports <- list }
	id := e.add("Nova Quill")
	e.mapAlbum(id, "glassharborv1", nil)
	e.host(1, "a.mp3", testdata(t, "clip.mp3"))
	e.start(id, e.songs(id)[0].Key)
	for {
		select {
		case list := <-reports:
			if list[0].Status == models.DownloadDone {
				return
			}
		case <-e.ctx.Done():
			t.Fatal("the end was not reported")
		}
	}
}

// --- Sources and browsing ---

func TestFailedRefreshKeepsTheOldCopy(t *testing.T) {
	e := newEnv(t)
	id := e.add("Nova Quill")
	tabURL := sheetsRoot + sheetID + "/htmlview/sheet?gid=111"
	for kind, r := range map[models.CatalogProblemKind]reply{
		models.CatalogOffline: {},
		models.CatalogPrivate: {status: 401},
		models.CatalogMissing: {status: 404},
		models.CatalogOther:   {status: 200, body: []byte("<table></table>")},
	} {
		e.web.set(tabURL, r)
		result, err := e.Refresh(e.ctx, id, "111")
		must(t, result, err)
		if result.Problem == nil || result.Problem.Kind != kind || result.Source == nil {
			t.Errorf("%s: %+v", kind, result.Problem)
		}
		equal(t, "songs", len(e.songs(id)), 7)
	}

	// The image's link has expired, but the old file is still there.
	e.web.set(tabURL, reply{status: 200, body: fixture(t, "tab.html")})
	e.web.set("https://docs.google.com/sheets-images-rt/glass=s1200", reply{status: 403})
	result, err := e.Refresh(e.ctx, id, "111")
	equal(t, "problem", must(t, result, err).Problem, (*models.CatalogProblem)(nil))
	view, err := e.Tab(e.ctx, id, "111")
	if art := must(t, view, err).Albums[0].ArtworkPath; art == nil {
		t.Error("the artwork is gone")
	}
	equal(t, "artwork files", len(e.files(storage.Catalog)), 1)

	if err := e.Remove(e.ctx, id); err != nil {
		t.Fatal(err)
	}
	equal(t, "artwork files after removing the sheet", len(e.files(storage.Catalog)), 0)
}

func TestPreviewExplainsProblems(t *testing.T) {
	e := newEnv(t)
	preview, err := e.Preview(e.ctx, sheetLink)
	equal(t, "preview", must(t, preview, err), models.CatalogPreview{
		Title: "Updated Nova Quill & Friends Tracker", MainArtist: "Nova Quill & Friends", TabCount: 3})

	e.http.CheckRedirect = nil
	for link, kind := range map[string]models.CatalogProblemKind{
		"https://example.com/x": models.CatalogInvalid,
		"nonsense":              models.CatalogInvalid,
		"https://docs.google.com/spreadsheets/d/e/2PACX-abcdefghijklmnopqrstuvwxyz/pubhtml": models.CatalogInvalid,
		"https://docs.google.com.evil.example/spreadsheets/d/" + sheetID:                    models.CatalogInvalid,
		sheetsRoot + "1zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz/edit":                                models.CatalogMissing,
	} {
		preview, err := e.Preview(e.ctx, link)
		must(t, preview, err)
		if preview.Problem == nil || preview.Problem.Kind != kind {
			t.Errorf("%s: %+v", link, preview.Problem)
		}
	}
}

func TestSearchAndFilters(t *testing.T) {
	e := newEnv(t)
	id := e.add("Nova Quill")
	for name, c := range map[string]struct {
		change func(*models.CatalogQuery)
		want   []string
	}{
		"words in any order": {func(q *models.CatalogQuery) { q.Search = "MIRA boats" }, []string{"Paper Boats [V2]"}},
		"notes":              {func(q *models.CatalogQuery) { q.Search = "never surfaced" }, []string{"Lost Reel"}},
		"album":              {func(q *models.CatalogQuery) { q.AlbumKey = new("supertidal") }, []string{"Undertow (Interlude)", "Riptide"}},
		"downloadable": {func(q *models.CatalogQuery) { q.AlbumKey, q.DownloadableOnly = new("supertidal"), true },
			[]string{"Riptide"}},
		"type":    {func(q *models.CatalogQuery) { q.Type = "Feature" }, []string{"Low Tide (Remix)"}},
		"quality": {func(q *models.CatalogQuery) { q.Quality = "Lossless" }, []string{"Paper Boats [V2]"}},
		"nothing": {func(q *models.CatalogQuery) { q.Search = "zzz" }, []string{}},
	} {
		q := e.query(id)
		c.change(&q)
		page, err := e.Songs(e.ctx, q, 100, 0)
		must(t, page, err)
		equal(t, name, names(page.Songs, func(s models.CatalogSong) string { return s.Title }), c.want)
		equal(t, name+" total", page.Total, len(c.want))
	}
	page, err := e.Songs(e.ctx, e.query(id), 2, 6)
	equal(t, "last page", []int{len(must(t, page, err).Songs), page.Total, page.DownloadableTotal}, []int{1, 7, 5})
}

func TestTabsShareAlbumDetails(t *testing.T) {
	e := newEnv(t)
	id := e.add("Nova Quill")
	e.web.set(sheetsRoot+sheetID+"/htmlview/sheet?gid=222", reply{status: 200, body: []byte("<table>" +
		row("Era", "Name", "Notes", "Track Length", "Quality", "Links") +
		row("Glass Harbor [V1]", "⭐ Paper Boats [V2]", "", "5:16", "Lossless", link(1)) + "</table>")})
	result, err := e.Refresh(e.ctx, id, "222")
	must(t, result, err)
	view, err := e.Tab(e.ctx, id, "222")
	a := must(t, view, err).Albums[0]
	equal(t, "album", []any{a.Key, *a.Year, a.ArtworkPath != nil, a.Artists}, []any{"glassharborv1", 2016, true, []string{"Nova Quill", "Rook Alder"}})
	page, err := e.Songs(e.ctx, models.CatalogQuery{SourceID: id, GID: "222"}, 10, 0)
	equal(t, "the same song", must(t, page, err).Songs[0].Key, e.songs(id)[0].Key)
}

func TestParseSheetURL(t *testing.T) {
	for in, want := range map[string][2]string{
		sheetLink: {sheetID, "111"},
		"docs.google.com/spreadsheets/d/" + sheetID:                           {sheetID, ""},
		"https://docs.google.com/spreadsheets/u/1/d/" + sheetID + "/htmlview": {sheetID, ""},
		sheetsRoot + sheetID + "/edit#gid=42":                                 {sheetID, "42"},
		sheetsRoot + sheetID + "/edit?gid=1%26x":                              {sheetID, ""},
	} {
		id, gid, err := parseSheetURL(in)
		equal(t, in, []any{[2]string{id, gid}, err}, []any{want, nil})
	}
}

// --- Safety ---

func TestPrivateAddressesAreRefused(t *testing.T) {
	for address, public := range map[string]bool{
		"8.8.8.8": true, "2606:4700::1111": true, "64:ff9b::808:808": true,
		"127.0.0.1": false, "10.1.2.3": false, "192.168.1.1": false, "172.16.0.1": false, "169.254.169.254": false,
		"100.100.100.100": false, "0.0.0.0": false, "255.255.255.255": false, "224.0.0.1": false, "198.18.0.1": false,
		"::1": false, "::": false, "fe80::1": false, "fd00::1": false, "::ffff:127.0.0.1": false, "64:ff9b::7f00:1": false,
		"2002:7f00:1::": false, "64:ff9b:1::808:808": false, "::808:808": false, "::7f00:1": false,
	} {
		if isPublic(netip.MustParseAddr(address)) != public {
			t.Errorf("isPublic(%s) = %v", address, !public)
		}
	}

	// The real client, against a real local server.
	server := httptest.NewTLSServer(http.NotFoundHandler())
	defer server.Close()
	c := &Catalog{http: newHTTPClient()}
	if _, err := c.http.Get(server.URL); !errors.Is(err, errBlockedAddress) {
		t.Errorf("local address: %v", err)
	}
	for _, link := range []string{"http://example.com/", "ftp://example.com/", "https://example.com:8080/", "https://a:b@example.com/"} {
		if _, err := c.request(context.Background(), http.MethodGet, link, nil); !errors.Is(err, errInsecureURL) {
			t.Errorf("%s: %v", link, err)
		}
	}
	redirect := func(target string) error {
		req, err := http.NewRequest(http.MethodGet, target, nil)
		must(t, req, err)
		return c.http.CheckRedirect(req, nil)
	}
	equal(t, "redirects", []error{redirect("http://example.com/"), redirect("https://accounts.google.com/x"), redirect("https://example.com/")},
		[]error{errInsecureURL, errLoginPage, nil})
}

func TestSafeFilename(t *testing.T) {
	for in, want := range map[string]string{
		"Song (feat. Tam).mp3":   "Song (feat. Tam).flac",
		"../../etc/passwd":       ".._.._etc_passwd.flac"[2:],
		`C:\x\con?.wav`:          "C__x_con_.flac",
		"a\x00b\u202egnp.mp3":    "abgnp.flac",
		" . ":                    "song.flac",
		"":                       "song.flac",
		strings.Repeat("é", 200): strings.Repeat("é", 75) + ".flac",
	} {
		equal(t, in, safeFilename(in, ".flac"), want)
	}
}
