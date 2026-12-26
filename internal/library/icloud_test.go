package library

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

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

func (f fixture) save(account string, changes models.ICloudChanges) error {
	f.t.Helper()
	changes.Revision = max(changes.Revision, 1)
	return f.SaveICloudChanges(f.ctx, account, changes)
}

// settle does what a sync does about tracks that Apple doesn't list, if a lookup doesn't find
// them either.
func (f fixture) settle(account string) (removed int, err error) {
	f.t.Helper()
	ids, err := f.ICloudTracksToLookUp(f.ctx, account)
	noErr(f.t, err)
	f.lookUp(account, models.ICloudNotFound, ids...)
	return f.RemoveICloudDeletions(f.ctx, account)
}

func (f fixture) lookUp(account string, kind models.ICloudKind, ids ...string) {
	f.t.Helper()
	found := map[string]models.ICloudLookup{}
	for _, id := range ids {
		found[id] = models.ICloudLookup{Kind: kind}
	}
	noErr(f.t, f.SaveICloudLookups(f.ctx, account, found))
}

func (f fixture) presence(trackID string) string {
	f.t.Helper()
	var presence string
	noErr(f.t, f.db.QueryRowContext(f.ctx, `SELECT presence FROM icloud_tracks WHERE track_id = ?`, trackID).Scan(&presence))
	return presence
}

func (f fixture) saveFull(tracks ...models.ICloudTrack) {
	f.t.Helper()
	noErr(f.t, f.save(testAccount, models.ICloudChanges{Full: true, Tracks: tracks}))
}

// importTracks brings the tracks in as the sync does, and returns the IDs of their songs.
func (f fixture) importTracks(tracks ...models.ICloudTrack) []int64 {
	f.t.Helper()
	f.saveFull(tracks...)
	ids := make([]int64, len(tracks))
	for i, track := range tracks {
		f.lookUp(testAccount, models.ICloudUploaded, track.ID)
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
	noErr(f.t, f.save(testAccount, models.ICloudChanges{Tracks: []models.ICloudTrack{track}}))
	changed, err := f.UpdateFromICloud(f.ctx, testAccount, track.ID)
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
	push, err := f.PrepareICloudPush(f.ctx, testAccount, id)
	noErr(t, err)
	equal(t, "edit", *push.Edit, models.ICloudEdit{})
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
	f.lookUp(testAccount, models.ICloudUploaded, "i.2", "i.3")
	noErr(t, f.LinkICloudSongsByName(f.ctx, testAccount))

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
	noErr(t, f.save(testAccount, models.ICloudChanges{Deleted: []uint32{1, 2}}))
	removed, err := f.settle(testAccount)
	noErr(t, err)
	equal(t, "removed", removed, 0)
	equal(t, "songs", f.int(`SELECT COUNT(*) FROM songs`), 3)
	equal(t, "deleted in Apple Music", f.readable(pushed).DeletedInAppleMusic && f.readable(lostID).DeletedInAppleMusic, true)
	f.exec(`UPDATE songs SET year = 1999`)
	equal(t, "to push", len(f.unsynced()), 1) // Song 3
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

func TestLocalEditsWinWithoutHoldingUpTheRest(t *testing.T) {
	f := newFixture(t)
	track := remoteTrack(1, nil)
	id := f.importTracks(track)[0]
	_, err := f.UpdateSong(f.ctx, models.UpdateSongInput{ID: id, Name: ptr("My Title")})
	noErr(t, err)
	equal(t, "unsynced", f.unsynced(), []int64{id})
	track.Tags.Title, track.Tags.Genre = "Their Title", "Their Genre"
	equal(t, "changed", f.edit(track), true)
	equal(t, "name", f.readable(id).Name, "My Title")
	equal(t, "genre", *f.readable(id).Genre, "Their Genre")
	equal(t, "still to be pushed", f.unsynced(), []int64{id})

	// Without the edit here, the one in Apple Music is still there.
	f.exec(`UPDATE songs SET name = 'Song 1' WHERE id = ?`, id)
	equal(t, "changed", f.edit(track), true)
	equal(t, "name", f.readable(id).Name, "Their Title")
}

func TestOwnPushDoesNotEcho(t *testing.T) {
	f := newFixture(t)
	track := remoteTrack(1, nil)
	id := f.importTracks(track)[0]
	_, err := f.UpdateSong(f.ctx, models.UpdateSongInput{ID: id, Name: ptr("My Title")})
	noErr(t, err)
	push, err := f.PrepareICloudPush(f.ctx, testAccount, id)
	noErr(t, err)
	push.Edit.Apply(&track.Tags)
	noErr(t, f.MarkSongUploaded(f.ctx, testAccount, id, track, push))
	before, err := os.Stat(f.fileOf(id))
	noErr(t, err)

	equal(t, "title", track.Tags.Title, "My Title")
	equal(t, "changed", f.edit(track), false)
	after, err := os.Stat(f.fileOf(id))
	noErr(t, err)
	equal(t, "file is untouched", after.ModTime(), before.ModTime())
	equal(t, "unsynced", f.unsynced(), []int64{})
	edits, err := f.EditedICloudTracks(f.ctx, testAccount)
	noErr(t, err)
	equal(t, "edits", len(edits), 0)
}

func TestLinkByNameTellsSongsWithOneNameApart(t *testing.T) {
	f := newFixture(t)
	artist := f.artist("A")
	add := func(album string, seconds float64) int64 {
		return f.song(models.CreateSongInput{Name: "Song", AlbumID: ptr(f.album(album, artist)), ArtistIDs: []int64{artist}, Duration: &seconds})
	}
	first, second, upgraded := add("One", 100), add("Two", 100), add("Three", 200)
	_, err := f.db.ExecContext(f.ctx, `INSERT INTO earlier_audio (song_id, path, duration, hash) VALUES (?, 'a', 100, '')`, upgraded)
	noErr(t, err)
	f.markAllSynced()
	track := func(n int, album string) models.ICloudTrack {
		track := remoteTrack(n, func(tags *models.ICloudTags) { tags.Title, tags.Artist, tags.Album = "Song", "A", album })
		track.DurationMS = 100_000
		return track
	}
	f.saveFull(track(1, "Three"), track(2, "Two"), track(3, "One"))
	f.lookUp(testAccount, models.ICloudUploaded, "i.1", "i.2", "i.3")
	noErr(t, f.LinkICloudSongsByName(f.ctx, testAccount))
	equal(t, "Three", f.songOf("i.1"), upgraded)
	equal(t, "Two", f.songOf("i.2"), second)
	equal(t, "One", f.songOf("i.3"), first)
}

func TestARemovedSongLeavesNoUpgradeBehind(t *testing.T) {
	f := newFixture(t)
	id := f.importTracks(remoteTrack(1, nil), remoteTrack(2, nil))[0]
	download := f.upload("app-tagged.mp3", "uploads/catalog/upgrade-1.mp3")
	_, err := f.db.ExecContext(f.ctx, `INSERT INTO song_upgrades (song_id, url, fingerprint, state, file, data, checked_at) VALUES (?, 'u', 'f', 'offer', ?, '{}', 1)`, id, download)
	noErr(t, err)
	noErr(t, f.save(testAccount, models.ICloudChanges{Deleted: []uint32{1}, Revision: 5}))
	removed, err := f.settle(testAccount)
	noErr(t, err)
	equal(t, "removed", removed, 1)
	if _, err := os.Stat(filepath.Join(f.staticPath, download)); !os.IsNotExist(err) {
		t.Errorf("the download is still there: %v", err)
	}
}

func TestDeletedInAppleMusic(t *testing.T) {
	f := newFixture(t)
	ids := f.importTracks(remoteTrack(1, nil), remoteTrack(2, nil), remoteTrack(3, nil))
	file := f.fileOf(ids[0])
	_, err := f.UpdateSong(f.ctx, models.UpdateSongInput{ID: ids[1], Name: ptr("Edited")})
	noErr(t, err)

	noErr(t, f.save(testAccount, models.ICloudChanges{Deleted: []uint32{1, 2}, Revision: 5}))
	removed, err := f.settle(testAccount)
	noErr(t, err)
	equal(t, "removed", removed, 1)
	equal(t, "songs", f.int(`SELECT COUNT(*) FROM songs`), 2)
	equal(t, "unpushed edits stay", f.readable(ids[1]).Name, "Edited")
	equal(t, "but aren't uploaded by themselves", f.unsynced(), []int64{})
	equal(t, "deleted in Apple Music", f.readable(ids[1]).DeletedInAppleMusic, true)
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

	equal(t, "empty list", f.save(testAccount, models.ICloudChanges{Full: true, Revision: 9}), ErrEmptyLibrary)
	revision := func() uint32 {
		account, err := f.ICloudAccount(f.ctx, testAccount)
		noErr(t, err)
		return account.Revision
	}
	equal(t, "revision", revision(), uint32(1))

	noErr(t, f.save(testAccount, models.ICloudChanges{Full: true, Tracks: tracks[:20], Revision: 9}))
	_, err := f.settle(testAccount)
	if missing, ok := errors.AsType[*ManyMissingError](err); !ok || missing.Missing != 10 || missing.Linked != 30 {
		t.Errorf("partial list: %v", err)
	}
	equal(t, "revision", revision(), uint32(0)) // to get the whole list again
	f.saveFull(tracks...)

	many := make([]uint32, 20)
	for i := range many {
		many[i] = uint32(i + 1)
	}
	noErr(t, f.save(testAccount, models.ICloudChanges{Deleted: many, Revision: 9}))
	_, err = f.settle(testAccount)
	if _, ok := errors.AsType[*ManyMissingError](err); !ok {
		t.Errorf("many deletions: %v", err)
	}
	equal(t, "songs", f.int(`SELECT COUNT(*) FROM songs`), 30)
	f.saveFull(tracks...)

	// A full list that lacks only a few is how a deletion looks after a long time offline.
	noErr(t, f.save(testAccount, models.ICloudChanges{Full: true, Tracks: tracks[:28], Revision: 9}))
	removed, err := f.RemoveICloudDeletions(f.ctx, testAccount)
	noErr(t, err)
	equal(t, "removed without a lookup", removed, 0)
	removed, err = f.settle(testAccount)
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
	noErr(t, f.MarkSongUploaded(f.ctx, testAccount, pushed, remoteTrack(2, nil), models.ICloudPush{}))
	noErr(t, f.DeleteSong(f.ctx, pushed))
	other := remoteTrack(2, nil)
	f.saveFull(track, other)
	unsorted, err := f.ICloudTracksToLookUp(f.ctx, testAccount)
	noErr(t, err)
	equal(t, "unsorted", len(unsorted), 0)

	// And for one that is deleted while it is being uploaded.
	noErr(t, f.MarkSongUploaded(f.ctx, testAccount, 999, remoteTrack(3, nil), models.ICloudPush{}))
	f.saveFull(track, other, remoteTrack(3, nil))
	unsorted, err = f.ICloudTracksToLookUp(f.ctx, testAccount)
	noErr(t, err)
	equal(t, "unsorted", len(unsorted), 0)
}

func TestAccountsAreSeparate(t *testing.T) {
	f := newFixture(t)
	f.importTracks(remoteTrack(1, nil), remoteTrack(2, nil))
	noErr(t, f.EnableICloudSync(f.ctx, testAccount, true))
	noErr(t, f.save("account-b", models.ICloudChanges{Full: true, Tracks: []models.ICloudTrack{remoteTrack(7, nil)}, Revision: 3}))
	removed, err := f.settle("account-b")
	noErr(t, err)
	equal(t, "removed", removed, 0)
	// Numbers repeat between accounts.
	noErr(t, f.save("account-b", models.ICloudChanges{Deleted: []uint32{1, 2, 7}, Revision: 4}))
	removed, err = f.settle("account-b")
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
	unsorted, err := f.ICloudTracksToLookUp(f.ctx, testAccount)
	noErr(t, err)
	equal(t, "due", len(unsorted), 0)
	noErr(t, f.EnableICloudSync(f.ctx, testAccount, true))
	unsorted, err = f.ICloudTracksToLookUp(f.ctx, testAccount)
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

func TestAFullListOnlyRaisesASuspicion(t *testing.T) {
	f := newFixture(t)
	tracks := make([]models.ICloudTrack, 10)
	for i := range tracks {
		tracks[i] = remoteTrack(i+1, nil)
	}
	ids := f.importTracks(tracks...)
	missing := func() int {
		todo, err := f.ICloudTracksToLookUp(f.ctx, testAccount)
		noErr(t, err)
		return len(todo)
	}

	// Its number is enough, even without the ID.
	noErr(t, f.save(testAccount, models.ICloudChanges{Full: true, Tracks: tracks[1:], Unready: []uint32{1}}))
	equal(t, "to look up", missing(), 0)

	f.saveFull(tracks[1:]...)
	equal(t, "to look up", missing(), 1)
	noErr(t, f.SaveICloudLookups(f.ctx, testAccount, map[string]models.ICloudLookup{"i.1": {Err: errors.New("no answer")}}))
	removed, err := f.RemoveICloudDeletions(f.ctx, testAccount)
	noErr(t, err)
	equal(t, "removed after a failed lookup", removed, 0)
	equal(t, "due again at once", missing(), 0)
	f.lookUp(testAccount, models.ICloudUnclear, "i.1")
	equal(t, "after it was found", f.presence("i.1"), "listed")

	f.saveFull(tracks[1:]...)
	removed, err = f.settle(testAccount)
	noErr(t, err)
	equal(t, "removed", removed, 1)
	equal(t, "song", f.int(`SELECT COUNT(*) FROM songs WHERE id = ?`, ids[0]), 0)
}

func TestTracksWithoutAnIDAreAskedForAgain(t *testing.T) {
	f := newFixture(t)
	due := func(want *uint32) {
		t.Helper()
		since, err := f.UnreadyICloudSince(f.ctx, testAccount)
		noErr(t, err)
		equal(t, "since", since, want)
	}
	waiting := func(want int) {
		t.Helper()
		equal(t, "waiting", f.int(`SELECT COUNT(*) FROM icloud_unready`), want)
	}
	due(nil)
	noErr(t, f.save(testAccount, models.ICloudChanges{Since: 5, Revision: 8, Unready: []uint32{1, 2, 3}}))
	due(nil)
	delay := f.int(`SELECT MAX(retry_at) - unixepoch() FROM icloud_unready`)
	if delay < 290 || delay > 300 {
		t.Errorf("first delay = %d", delay)
	}
	f.exec(`UPDATE icloud_unready SET retry_at = 0`)
	due(ptr(uint32(5)))

	// Other changes say nothing about them. The same question again does.
	noErr(t, f.save(testAccount, models.ICloudChanges{Since: 8, Revision: 9}))
	due(ptr(uint32(5)))
	noErr(t, f.save(testAccount, models.ICloudChanges{Since: 5, Revision: 9, Unready: []uint32{2, 3}, Tracks: []models.ICloudTrack{remoteTrack(1, nil)}}))
	due(nil)
	waiting(2)
	if delay = f.int(`SELECT MAX(retry_at) - unixepoch() FROM icloud_unready`); delay < 590 || delay > 600 {
		t.Errorf("second delay = %d", delay)
	}
	noErr(t, f.save(testAccount, models.ICloudChanges{Since: 9, Revision: 10, Deleted: []uint32{2}}))
	waiting(1)
	f.saveFull(remoteTrack(1, nil))
	waiting(0)
}

func TestLinkByNameToTheRightSong(t *testing.T) {
	f := newFixture(t)
	artists := []int64{f.artist("A"), f.artist("B")}
	add := func(name string, seconds float64) int64 {
		return f.song(models.CreateSongInput{Name: name, ArtistIDs: artists, Duration: &seconds})
	}
	short, long, other := add("Song", 100), add("Song", 101.5), add("Song", 200)
	f.markAllSynced()
	track := func(n, ms int) models.ICloudTrack {
		track := remoteTrack(n, func(tags *models.ICloudTags) { tags.Title, tags.Artist = "Song", "A & B" })
		track.DurationMS = ms
		return track
	}
	f.saveFull(track(1, 101_400), track(2, 100_100), track(3, 150_000))
	f.lookUp(testAccount, models.ICloudUploaded, "i.1", "i.2", "i.3")
	noErr(t, f.LinkICloudSongsByName(f.ctx, testAccount))
	equal(t, "closest to 101.4 s", f.songOf("i.1"), long)
	equal(t, "closest to 100.1 s", f.songOf("i.2"), short)
	equal(t, "another recording", f.int(`SELECT COUNT(song_id) FROM icloud_tracks WHERE track_id = 'i.3'`), 0)
	equal(t, "the song of another length", f.readable(other).ICloudID, (*string)(nil))

	// While it isn't clear whether a song's own track is there, one like it has to wait.
	f.saveFull(track(2, 100_100), track(4, 101_400))
	f.lookUp(testAccount, models.ICloudUploaded, "i.4")
	noErr(t, f.LinkICloudSongsByName(f.ctx, testAccount))
	todo, err := f.NewICloudTracks(f.ctx, testAccount)
	noErr(t, err)
	equal(t, "downloads", len(todo), 0)
	f.lookUp(testAccount, models.ICloudNotFound, "i.1")
	f.setHere(long, "title", "Renamed") // the song keeps its baseline
	noErr(t, f.LinkICloudSongsByName(f.ctx, testAccount))
	equal(t, "the new track", f.songOf("i.4"), long)
	equal(t, "tracks", f.int(`SELECT COUNT(*) FROM icloud_tracks`), 2)
	push, err := f.PrepareICloudPush(f.ctx, testAccount, long)
	noErr(t, err)
	equal(t, "push", push.ID, "i.4")
	equal(t, "edit", *push.Edit, models.ICloudEdit{Title: ptr("Renamed")})
}

func TestUploadSongAgain(t *testing.T) {
	f := newFixture(t)
	ids := f.importTracks(remoteTrack(1, nil), remoteTrack(2, nil))
	f.setHere(ids[0], "title", "Mine")
	noErr(t, f.UploadSongAgain(f.ctx, ids[1])) // It is still there.
	equal(t, "iCloud ID", f.readable(ids[1]).ICloudID, ptr("i.2"))

	// Without the sync, only a push can notice.
	noErr(t, f.MissICloudSong(f.ctx, testAccount, "i.1"))
	equal(t, "unsynced", f.unsynced(), []int64{})
	noErr(t, f.RefreshICloudTracks(f.ctx, testAccount, []models.ICloudTrack{remoteTrack(1, nil)}))
	equal(t, "unsynced after it is back", f.unsynced(), []int64{ids[0]})
	noErr(t, f.EnableICloudSync(f.ctx, testAccount, true))
	noErr(t, f.MissICloudSong(f.ctx, testAccount, "i.1"))
	equal(t, "the sync has to check that", f.presence("i.1"), "unlisted")
	_, err := f.settle(testAccount)
	noErr(t, err)
	equal(t, "unsynced", f.unsynced(), []int64{})
	noErr(t, f.UploadSongAgain(f.ctx, ids[0]))
	equal(t, "unsynced after the user asked", f.unsynced(), []int64{ids[0]})
	push, err := f.PrepareICloudPush(f.ctx, testAccount, ids[0])
	noErr(t, err)
	equal(t, "push", push.ID == "" && !push.Known && push.Edit == nil, true)
}

// The full list lacks a song that was pushed before the sync was on.
func TestDeletedBeforeTheSyncWasOn(t *testing.T) {
	f := newFixture(t)
	add := func(name, icloudID string) int64 {
		id := f.song(models.CreateSongInput{Name: name, ArtistIDs: []int64{f.artist("Artist")}, Duration: ptr(1.0)})
		f.exec(`UPDATE songs SET icloud_id = ?, synced = 1 WHERE id = ?`, icloudID, id)
		return id
	}
	missing, late := add("Missing", "i.1"), add("Late", "i.2")
	for i := range 10 {
		add(fmt.Sprintf("In another account %d", i), fmt.Sprintf("i.other%d", i))
	}
	f.saveFull(remoteTrack(9, nil))
	noErr(t, f.LinkICloudSongs(f.ctx, testAccount))
	f.setHere(missing, "title", "Edited")
	push, err := f.PrepareICloudPush(f.ctx, testAccount, missing)
	noErr(t, err)
	equal(t, "known, so it isn't uploaded", push.Known, true)

	todo, err := f.ICloudTracksToLookUp(f.ctx, testAccount)
	noErr(t, err)
	equal(t, "to look up", len(todo), 13)
	f.lookUp(testAccount, models.ICloudUploaded, "i.2", "i.9")
	removed, err := f.settle(testAccount) // Many are missing, but nobody expected them.
	noErr(t, err)
	equal(t, "removed", removed, 0)
	equal(t, "deleted in Apple Music", f.readable(missing).DeletedInAppleMusic, true)
	equal(t, "found", f.readable(late).DeletedInAppleMusic, false)
	equal(t, "unsynced", f.unsynced(), []int64{})

	// The other account knows better.
	noErr(t, f.RefreshICloudTracks(f.ctx, "account-b", []models.ICloudTrack{{ID: "i.other3"}}))
	equal(t, "gone", f.int(`SELECT COUNT(*) FROM icloud_tracks WHERE presence = 'gone'`), 10)

	// Once Apple lists the one that it found, both sides are compared.
	track := remoteTrack(2, nil)
	f.edit(track)
	equal(t, "name", f.readable(late).Name, "Late")
	noErr(t, f.UploadSongAgain(f.ctx, missing))
	equal(t, "unsynced after the user asked", f.unsynced(), []int64{missing})
}

// Two tracks look like the song whose upload got no answer. Only one is from after it.
func TestALostUploadIsNotAnOlderTrack(t *testing.T) {
	f := newFixture(t)
	id := f.song(models.CreateSongInput{Name: "Song 1", ArtistIDs: []int64{f.artist("Artist")}, Duration: ptr(1.0)})
	official, uploaded := remoteTrack(1, nil), remoteTrack(1, nil)
	uploaded.ID, uploaded.CloudID = "i.2", 2
	upload := func(tracks ...models.ICloudTrack) {
		t.Helper()
		push, err := f.PrepareICloudPush(f.ctx, "account-b", id)
		noErr(t, err)
		equal(t, "push", push.ID, "")
		noErr(t, f.StartICloudUpload(f.ctx, "account-b", id, push, tracks, time.Now()))
	}
	upload(official)
	noErr(t, f.RefreshICloudTracks(f.ctx, "account-b", []models.ICloudTrack{official}))
	upload(official, uploaded) // It must not take its own first attempt for another song.
	noErr(t, f.RefreshICloudTracks(f.ctx, "account-b", []models.ICloudTrack{official, uploaded}))
	equal(t, "iCloud ID", f.readable(id).ICloudID, ptr("i.2"))
	// The second attempt can arrive as well, and must not become a song.
	late := remoteTrack(1, nil)
	late.ID, late.CloudID = "i.3", 3
	noErr(t, f.RefreshICloudTracks(f.ctx, "account-b", []models.ICloudTrack{official, uploaded, late}))
	equal(t, "iCloud ID", f.readable(id).ICloudID, ptr("i.2"))
	equal(t, "ignored", f.int(`SELECT COUNT(*) FROM icloud_deleted WHERE track_id = 'i.3'`), 1)
	equal(t, "uploads left", f.int(`SELECT COUNT(*) FROM icloud_uploads`), 0)
}

// An upload that didn't turn up in a month never will. So a track that looks like it is the
// user's, even if nothing has cleaned up since.
func TestOldUploadsHideNoSongs(t *testing.T) {
	for days, want := range map[int]int{29: 0, 31: 1} {
		f := newFixture(t)
		track := remoteTrack(1, nil)
		started := time.Now().Add(-time.Duration(days) * 24 * time.Hour).Unix()
		data, err := json.Marshal(models.ICloudNewVersion{Tags: track.Tags, DurationMS: track.DurationMS, StartedAt: started})
		noErr(t, err)
		_, err = f.db.ExecContext(f.ctx, `INSERT INTO icloud_new_versions (account, started_at, data) VALUES (?, ?, ?)`, testAccount, started, string(data))
		noErr(t, err)
		f.saveFull(track)
		f.lookUp(testAccount, models.ICloudUploaded, track.ID)
		found, err := f.NewICloudTracks(f.ctx, testAccount)
		noErr(t, err)
		equal(t, fmt.Sprintf("new songs next to a version of %d days ago", days), len(found), want)

		// The song of this upload was deleted.
		f = newFixture(t)
		seen, err := json.Marshal(track.Tags)
		noErr(t, err)
		_, err = f.db.ExecContext(f.ctx, `INSERT INTO icloud_uploads (account, duration_ms, seen, base, others, started_at) VALUES (?, ?, ?, '{}', '[]', ?)`,
			testAccount, track.DurationMS, string(seen), started)
		noErr(t, err)
		f.saveFull(track)
		f.lookUp(testAccount, models.ICloudUploaded, track.ID)
		noErr(t, f.LinkICloudSongsByName(f.ctx, testAccount))
		found, err = f.NewICloudTracks(f.ctx, testAccount)
		noErr(t, err)
		equal(t, fmt.Sprintf("new songs next to an upload of %d days ago", days), len(found), want)
	}
}
