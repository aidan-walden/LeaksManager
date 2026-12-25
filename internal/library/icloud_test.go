package library

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"leaks-manager/internal/metadata"
	"leaks-manager/internal/models"
	"leaks-manager/internal/storage"
)

const testAccount = "account-a"

var icloudSong = models.ICloudTags{Title: "Song", Artist: "Artist", Album: "Album", AlbumArtist: "Artist",
	Genre: "Rap", Composer: "", Year: 2020, TrackNumber: 3}

// remoteTrack is track n of the fake iCloud library.
func remoteTrack(n int, change func(*models.ICloudTags)) models.ICloudTrack {
	tags := icloudSong
	tags.Title = fmt.Sprintf("Song %d", n)
	if change != nil {
		change(&tags)
	}
	return models.ICloudTrack{ID: fmt.Sprintf("i.%d", n), CloudID: uint32(n), Tags: tags, DurationMS: 1000}
}

func (f fixture) save(account string, changes models.ICloudChanges) (int, error) {
	f.t.Helper()
	changes.Revision = max(changes.Revision, 1)
	return f.SaveICloudChanges(f.ctx, account, changes)
}

func (f fixture) saveFull(tracks ...models.ICloudTrack) {
	f.t.Helper()
	_, err := f.save(testAccount, models.ICloudChanges{Full: true, Tracks: tracks})
	noErr(f.t, err)
}

// importTracks brings the tracks in as the sync does, and returns the IDs of their songs.
func (f fixture) importTracks(tracks ...models.ICloudTrack) []int64 {
	f.t.Helper()
	f.saveFull(tracks...)
	uploaded := map[string]bool{}
	for _, track := range tracks {
		uploaded[track.ID] = true
	}
	noErr(f.t, f.SortICloudTracks(f.ctx, testAccount, tracks, uploaded))
	ids := make([]int64, len(tracks))
	for i, track := range tracks {
		f.importTrack(track, nil)
		ids[i] = f.songOf(track.ID)
	}
	return ids
}

func (f fixture) importTrack(track models.ICloudTrack, artwork *models.ArtworkData) (created bool, relPath string) {
	f.t.Helper()
	relPath, err := storage.Save(f.staticPath, storage.Songs, "file.mp3", testdata(f.t, "app-tagged.mp3"))
	noErr(f.t, err)
	created, err = f.ImportICloudTrack(f.ctx, testAccount, track.ID, "file.mp3", relPath, artwork)
	noErr(f.t, err)
	return created, relPath
}

func (f fixture) songOf(trackID string) int64 {
	f.t.Helper()
	return int64(f.int(`SELECT song_id FROM icloud_tracks WHERE track_id = ?`, trackID))
}

// edit sends a changed track and applies it.
func (f fixture) edit(track models.ICloudTrack) (changed bool) {
	f.t.Helper()
	_, err := f.save(testAccount, models.ICloudChanges{Tracks: []models.ICloudTrack{track}})
	noErr(f.t, err)
	changed, err = f.UpdateFromICloud(f.ctx, testAccount, track.ID)
	noErr(f.t, err)
	return changed
}

func (f fixture) fileOf(songID int64) string {
	f.t.Helper()
	return filepath.Join(f.staticPath, filepath.FromSlash(f.readable(songID).Filepath))
}

func (f fixture) fileTags(songID int64) *models.ExtractedMetadata {
	f.t.Helper()
	meta, err := metadata.Read(f.fileOf(songID))
	noErr(f.t, err)
	return &meta
}

func TestImportICloudTrackUsesApplesTags(t *testing.T) {
	f := newFixture(t)
	producer := f.producer("Known Producer")
	track := remoteTrack(1, func(tags *models.ICloudTags) {
		tags.Artist, tags.Composer = "Artist feat. Guest", "Known Producer"
	})
	id := f.importTracks(track)[0]
	song := f.readable(id)
	equal(t, "name", song.Name, "Song 1")
	equal(t, "artists", song.Artist, "Artist, Guest")
	equal(t, "album", song.Album.Name, "Album")
	equal(t, "genre", *song.Genre, "Rap")
	equal(t, "year", *song.Year, 2020)
	equal(t, "track number", *song.TrackNumber, 3)
	equal(t, "producers", f.int(`SELECT producer_id FROM song_producers WHERE song_id = ?`, id), int(producer))
	equal(t, "unsynced", f.unsynced(), []int64{})
	equal(t, "icloud_id", f.int(`SELECT COUNT(*) FROM songs WHERE icloud_id = 'i.1'`), 1)
	meta := f.fileTags(id)
	equal(t, "title in the file", *meta.Title, "Song 1")

	// The push must have nothing to change right after an import.
	local, err := f.pushedTags(f.ctx, id)
	noErr(t, err)
	want := track.Tags
	want.Artist = local.Artist // written the app's way
	equal(t, "tags of a push", local, want)
}

func TestImportICloudTrackReusesAlbums(t *testing.T) {
	f := newFixture(t)
	album := f.album("Album", f.artist("Artist"))
	mine := f.song(models.CreateSongInput{Name: "Mine", AlbumID: &album})
	f.markAllSynced()
	cover := base64.StdEncoding.EncodeToString(testdata(t, "cover.png"))
	track := remoteTrack(1, nil)
	f.saveFull(track, remoteTrack(2, func(tags *models.ICloudTags) { tags.Album, tags.AlbumArtist = "", "" }))
	f.importTrack(track, &models.ArtworkData{Data: cover, MimeType: "image/png"})
	f.importTrack(models.ICloudTrack{ID: "i.2"}, nil)

	song := f.readable(f.songOf("i.1"))
	equal(t, "album", song.Album.ID, album)
	if song.ArtworkPath == nil {
		t.Error("the song has no artwork")
	}
	equal(t, "song without an album", f.readable(f.songOf("i.2")).Album == nil, true)
	equal(t, "albums", f.int(`SELECT COUNT(*) FROM albums`), 1)
	equal(t, "unsynced", f.unsynced(), []int64{})
	equal(t, "my song is still there", f.readable(mine).Name, "Mine")
}

func TestImportICloudTrackLeavesNothingBehind(t *testing.T) {
	f := newFixture(t)
	track := remoteTrack(1, nil)
	id := f.importTracks(track)[0]
	created, relPath := f.importTrack(track, nil) // it is here already
	equal(t, "created", created, false)
	if _, err := os.Stat(filepath.Join(f.staticPath, relPath)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the second file is still there: %v", err)
	}
	equal(t, "songs", f.int(`SELECT COUNT(*) FROM songs`), 1)
	equal(t, "song", f.songOf("i.1"), id)
}

func TestLinkICloudSongs(t *testing.T) {
	f := newFixture(t)
	artist := f.artist("Artist")
	add := func(name string, synced int, icloudID any) int64 {
		id := f.song(models.CreateSongInput{Name: name, ArtistIDs: []int64{artist}, Duration: ptr(1.0)})
		f.exec(`UPDATE songs SET synced = ?, icloud_id = ? WHERE id = ?`, synced, icloudID, id)
		return id
	}
	pushed := add("Renamed here", 0, "i.1")
	lostID := add("Song 2", 1, nil)
	add("Song 3", 0, nil) // never went to Apple Music, so it may be another recording
	tracks := []models.ICloudTrack{remoteTrack(1, nil), remoteTrack(2, nil), remoteTrack(3, nil)}
	f.saveFull(tracks...)
	noErr(t, f.LinkICloudSongs(f.ctx, testAccount))
	noErr(t, f.SortICloudTracks(f.ctx, testAccount, tracks[1:], map[string]bool{"i.2": true, "i.3": true}))
	noErr(t, f.LinkICloudSongs(f.ctx, testAccount))

	equal(t, "pushed", f.songOf("i.1"), pushed)
	equal(t, "lost ID", f.songOf("i.2"), lostID)
	todo, err := f.NewICloudTracks(f.ctx, testAccount)
	noErr(t, err)
	if len(todo) != 1 || todo[0].ID != "i.3" {
		t.Errorf("to download: %+v", todo)
	}
	edits, err := f.EditedICloudTracks(f.ctx, testAccount)
	noErr(t, err)
	equal(t, "edits", len(edits), 0)
	equal(t, "name", f.readable(pushed).Name, "Renamed here")

	// Songs that the user added stay, whatever happens in iCloud.
	removed, err := f.save(testAccount, models.ICloudChanges{Deleted: []uint32{1, 2}})
	noErr(t, err)
	equal(t, "removed", removed, 0)
	equal(t, "songs", f.int(`SELECT COUNT(*) FROM songs`), 3)
	equal(t, "links", f.int(`SELECT COUNT(icloud_id) FROM songs`), 0)
	equal(t, "still synced, so no upload by itself", f.int(`SELECT synced FROM songs WHERE id = ?`, lostID), 1)
}

func TestRemoteEditsComeDownFieldByField(t *testing.T) {
	f := newFixture(t)
	track, other := remoteTrack(1, nil), remoteTrack(2, nil)
	ids := f.importTracks(track, other)
	album := f.readable(ids[0]).Album.ID
	// A local value that Apple writes differently isn't an edit in Apple Music.
	f.exec(`UPDATE songs SET genre = 'Hip-Hop' WHERE id = ?`, ids[0])
	f.markAllSynced()

	track.Tags.Title, track.Tags.Album, track.Tags.Artist = "New Title", "New Album", "Artist, Guest"
	equal(t, "changed", f.edit(track), true)
	song := f.readable(ids[0])
	equal(t, "name", song.Name, "New Title")
	equal(t, "genre", *song.Genre, "Hip-Hop")
	equal(t, "artists", song.Artist, "Artist, Guest")
	equal(t, "album", song.Album.Name, "New Album")
	equal(t, "the other song's album", f.readable(ids[1]).Album.Name, "Album")
	equal(t, "the other song's album ID", f.readable(ids[1]).Album.ID, album)
	equal(t, "unsynced", f.unsynced(), []int64{})
	equal(t, "title in the file", *f.fileTags(ids[0]).Title, "New Title")
	equal(t, "changed again", f.edit(track), false)

	track.Tags.Year, track.Tags.Album = 0, ""
	equal(t, "cleared", f.edit(track), true)
	song = f.readable(ids[0])
	equal(t, "year is empty", song.Year == nil, true)
	equal(t, "album is empty", song.Album == nil, true)

	track.Tags.Title = "" // incomplete, so it must not clear the rest
	track.Tags.Genre = ""
	equal(t, "incomplete entry", f.edit(track), false)
}

func TestLocalEditsWin(t *testing.T) {
	f := newFixture(t)
	track := remoteTrack(1, nil)
	id := f.importTracks(track)[0]
	_, err := f.UpdateSong(f.ctx, models.UpdateSongInput{ID: id, Name: ptr("My Title")})
	noErr(t, err)
	equal(t, "unsynced", f.unsynced(), []int64{id})
	track.Tags.Title, track.Tags.Genre = "Their Title", "Their Genre"
	equal(t, "changed", f.edit(track), false)
	equal(t, "name", f.readable(id).Name, "My Title")
	equal(t, "still to be pushed", f.unsynced(), []int64{id})
}

func TestOwnPushDoesNotEcho(t *testing.T) {
	f := newFixture(t)
	track := remoteTrack(1, nil)
	id := f.importTracks(track)[0]
	_, err := f.UpdateSong(f.ctx, models.UpdateSongInput{ID: id, Name: ptr("My Title")})
	noErr(t, err)
	noErr(t, f.MarkSongUploaded(f.ctx, id, "i.1"))
	before, err := os.Stat(f.fileOf(id))
	noErr(t, err)

	track.Tags.Title = "My Title"
	equal(t, "changed", f.edit(track), false)
	after, err := os.Stat(f.fileOf(id))
	noErr(t, err)
	equal(t, "file is untouched", after.ModTime(), before.ModTime())
	equal(t, "unsynced", f.unsynced(), []int64{})
	edits, err := f.EditedICloudTracks(f.ctx, testAccount)
	noErr(t, err)
	equal(t, "edits", len(edits), 0)
}

func TestDeletedInAppleMusic(t *testing.T) {
	f := newFixture(t)
	ids := f.importTracks(remoteTrack(1, nil), remoteTrack(2, nil), remoteTrack(3, nil))
	file := f.fileOf(ids[0])
	_, err := f.UpdateSong(f.ctx, models.UpdateSongInput{ID: ids[1], Name: ptr("Edited")})
	noErr(t, err)

	removed, err := f.save(testAccount, models.ICloudChanges{Deleted: []uint32{1, 2}, Revision: 5})
	noErr(t, err)
	equal(t, "removed", removed, 1)
	equal(t, "songs", f.int(`SELECT COUNT(*) FROM songs`), 2)
	equal(t, "unpushed edits stay", f.readable(ids[1]).Name, "Edited")
	if _, err := os.Stat(filepath.Join(f.staticPath, "removed", filepath.Base(file))); err != nil {
		t.Errorf("the file wasn't kept: %v", err)
	}
	// It can come back, because the user didn't delete it here.
	equal(t, "tombstones", f.int(`SELECT COUNT(*) FROM icloud_deleted`), 0)
	account, err := f.ICloudAccount(f.ctx, testAccount)
	noErr(t, err)
	equal(t, "revision", account.Revision, uint32(5))
}

func TestSuspiciousListsRemoveNothing(t *testing.T) {
	f := newFixture(t)
	tracks := make([]models.ICloudTrack, 30)
	for i := range tracks {
		tracks[i] = remoteTrack(i+1, nil)
	}
	f.importTracks(tracks...)

	_, err := f.save(testAccount, models.ICloudChanges{Full: true, Revision: 9})
	equal(t, "empty list", err, ErrEmptyLibrary)
	_, err = f.save(testAccount, models.ICloudChanges{Full: true, Tracks: tracks[:20], Revision: 9})
	if missing, ok := errors.AsType[*ManyMissingError](err); !ok || missing.Missing != 10 || missing.Linked != 30 {
		t.Errorf("partial list: %v", err)
	}
	many := make([]uint32, 20)
	for i := range many {
		many[i] = uint32(i + 1)
	}
	_, err = f.save(testAccount, models.ICloudChanges{Deleted: many, Revision: 9})
	if _, ok := errors.AsType[*ManyMissingError](err); !ok {
		t.Errorf("many deletions: %v", err)
	}
	equal(t, "songs", f.int(`SELECT COUNT(*) FROM songs`), 30)
	account, err := f.ICloudAccount(f.ctx, testAccount)
	noErr(t, err)
	equal(t, "revision", account.Revision, uint32(1))

	// A full list that lacks only a few is how a deletion looks after a long time offline.
	removed, err := f.save(testAccount, models.ICloudChanges{Full: true, Tracks: tracks[:28], Revision: 9})
	noErr(t, err)
	equal(t, "removed", removed, 2)
}

func TestDeletedHereStaysDeleted(t *testing.T) {
	f := newFixture(t)
	track := remoteTrack(1, nil)
	id := f.importTracks(track)[0]
	noErr(t, f.DeleteSong(f.ctx, id))
	// Neither a new full list nor turning the sync off and on brings it back.
	f.saveFull(track)
	noErr(t, f.EnableICloudSync(f.ctx, testAccount, false))
	noErr(t, f.EnableICloudSync(f.ctx, testAccount, true))
	noErr(t, f.LinkICloudSongs(f.ctx, testAccount))
	todo, err := f.NewICloudTracks(f.ctx, testAccount)
	noErr(t, err)
	equal(t, "to download", len(todo), 0)

	// The same goes for a song that was only ever pushed.
	pushed := f.song(models.CreateSongInput{Name: "Pushed"})
	noErr(t, f.MarkSongUploaded(f.ctx, pushed, "i.2"))
	noErr(t, f.DeleteSong(f.ctx, pushed))
	other := remoteTrack(2, nil)
	f.saveFull(track, other)
	unsorted, err := f.UnsortedICloudTracks(f.ctx, testAccount)
	noErr(t, err)
	equal(t, "unsorted", len(unsorted), 0)
}

func TestAccountsAreSeparate(t *testing.T) {
	f := newFixture(t)
	f.importTracks(remoteTrack(1, nil), remoteTrack(2, nil))
	noErr(t, f.EnableICloudSync(f.ctx, testAccount, true))
	removed, err := f.save("account-b", models.ICloudChanges{Full: true, Tracks: []models.ICloudTrack{remoteTrack(7, nil)}, Revision: 3})
	noErr(t, err)
	equal(t, "removed", removed, 0)
	// Numbers repeat between accounts.
	removed, err = f.save("account-b", models.ICloudChanges{Deleted: []uint32{1, 2, 7}, Revision: 4})
	noErr(t, err)
	equal(t, "removed", removed, 0)
	equal(t, "songs", f.int(`SELECT COUNT(*) FROM songs`), 2)
	b, err := f.ICloudAccount(f.ctx, "account-b")
	noErr(t, err)
	equal(t, "b", b, ICloudAccount{Revision: 4})
	a, err := f.ICloudAccount(f.ctx, testAccount)
	noErr(t, err)
	equal(t, "a", a, ICloudAccount{Enabled: true, Revision: 1})
}

func TestICloudFailuresWaitLonger(t *testing.T) {
	f := newFixture(t)
	f.saveFull(remoteTrack(1, nil))
	delay := func() int {
		noErr(t, f.DelayICloudTrack(f.ctx, testAccount, "i.1", errors.New("no luck")))
		return f.int(`SELECT retry_at - unixepoch() FROM icloud_tracks`)
	}
	first, second := delay(), delay()
	if first < 290 || first > 300 || second < 590 || second > 600 {
		t.Errorf("delays: %d, %d", first, second)
	}
	for range 100 {
		delay()
	}
	if last := delay(); last < 86390 || last > 86400 {
		t.Errorf("last delay: %d", last)
	}
	n, err := f.ICloudFailures(f.ctx, testAccount)
	noErr(t, err)
	equal(t, "failures", n, 1)
	unsorted, err := f.UnsortedICloudTracks(f.ctx, testAccount)
	noErr(t, err)
	equal(t, "due", len(unsorted), 0)
	noErr(t, f.EnableICloudSync(f.ctx, testAccount, true))
	unsorted, err = f.UnsortedICloudTracks(f.ctx, testAccount)
	noErr(t, err)
	equal(t, "due after turning it on", len(unsorted), 1)
}

func TestWholeCreditOfAKnownArtist(t *testing.T) {
	f := newFixture(t)
	tyler := f.artist("Tyler, The Creator")
	id := f.importTracks(remoteTrack(1, func(tags *models.ICloudTags) {
		tags.Artist, tags.AlbumArtist = "Tyler, The Creator", "Tyler, The Creator"
	}))[0]
	song := f.readable(id)
	if len(song.Artists) != 1 || song.Artists[0].ID != tyler {
		t.Errorf("artists: %+v", song.Artists)
	}
	equal(t, "artists", f.int(`SELECT COUNT(*) FROM artists`), 1)
}
