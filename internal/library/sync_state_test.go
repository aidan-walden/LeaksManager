package library

import (
	"testing"

	"leaks-manager/internal/models"
)

// Each edit must unsync exactly the song it affects, through the migration triggers.
func TestEditsUnsyncOnlyAffectedSongs(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(f fixture, song, artist, album int64)
		want bool
	}{
		{"song metadata", func(f fixture, song, _, _ int64) { f.exec(`UPDATE songs SET genre = 'Rap' WHERE id = ?`, song) }, true},
		{"unchanged metadata", func(f fixture, song, _, _ int64) { f.exec(`UPDATE songs SET genre = genre WHERE id = ?`, song) }, false},
		{"song album", func(f fixture, song, artist, _ int64) {
			f.exec(`UPDATE songs SET album_id = ? WHERE id = ?`, f.album("Other", artist), song)
		}, true},
		{"song artist added", func(f fixture, song, _, _ int64) {
			f.exec(`INSERT INTO song_artists (song_id, artist_id, "order") VALUES (?, ?, 1)`, song, f.artist("Feature"))
		}, true},
		{"artist rename", func(f fixture, _, artist, _ int64) { f.exec(`UPDATE artists SET name = 'New' WHERE id = ?`, artist) }, true},
		{"album metadata", func(f fixture, _, _, album int64) { f.exec(`UPDATE albums SET genre = 'Jazz' WHERE id = ?`, album) }, true},
		{"deleted album with no artists", func(f fixture, _, _, album int64) {
			f.exec(`DELETE FROM album_artists WHERE album_id = ?`, album)
			f.markAllSynced()
			noErr(f.t, deleteAlbum(f.ctx, f.db, album))
		}, true},
		{"song producer added", func(f fixture, song, _, _ int64) {
			f.exec(`INSERT INTO song_producers (song_id, producer_id, "order") VALUES (?, ?, 1)`, song, f.producer("New"))
		}, true},
		{"song producer removed", func(f fixture, song, _, _ int64) {
			f.exec(`INSERT INTO song_producers (song_id, producer_id, "order") VALUES (?, ?, 1)`, song, f.producer("New"))
			f.markAllSynced()
			f.exec(`DELETE FROM song_producers`)
		}, true},
		{"producer rename", func(f fixture, song, _, _ int64) {
			f.exec(`INSERT INTO song_producers (song_id, producer_id, "order") VALUES (?, ?, 1)`, song, f.producer("New"))
			f.markAllSynced()
			f.exec(`UPDATE producers SET name = 'Newer'`)
		}, true},
		{"UpdateSong track number", func(f fixture, song, _, album int64) {
			f.update(models.UpdateSongInput{ID: song, AlbumID: &album, TrackNumber: ptr(2)})
		}, true},
		{"UpdateSong same artists", func(f fixture, song, artist, album int64) {
			f.update(models.UpdateSongInput{ID: song, AlbumID: &album, ArtistIDs: []int64{artist}})
		}, true},
		{"UpdateSong with no change", func(f fixture, song, _, album int64) {
			f.update(models.UpdateSongInput{ID: song, AlbumID: &album})
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			artist, otherArtist := f.artist("A"), f.artist("B")
			album := f.album("Album", artist)
			song := f.song(models.CreateSongInput{Name: "Affected", ArtistIDs: []int64{artist}, AlbumID: &album})
			f.song(models.CreateSongInput{Name: "Unrelated", ArtistIDs: []int64{otherArtist}})
			f.markAllSynced()

			tc.edit(f, song, artist, album)

			want := []int64{}
			if tc.want {
				want = append(want, song)
			}
			equal(t, "unsynced", f.unsynced(), want)
		})
	}
}

func TestASongDeletedInICloudStillGoesToTheMusicApp(t *testing.T) {
	f := newFixture(t)
	f.isMac = true
	id := f.importTracks(remoteTrack(1, nil))[0]
	f.setHere(id, "title", "Edited")
	noErr(t, f.save(testAccount, models.ICloudChanges{Deleted: []uint32{1}}))
	_, err := f.settle(testAccount)
	noErr(t, err)
	for method, want := range map[models.AppleMusicMethod]int{models.UnofficialSDK: 0, models.AppleScript: 1} {
		_, err := f.UpdateSettings(f.ctx, models.UpdateSettingsInput{AppleMusicMethod: &method, ImportToAppleMusic: ptr(true)})
		noErr(t, err)
		equal(t, string(method), len(f.unsynced()), want)
		data, err := f.GetInitialData(f.ctx)
		noErr(t, err)
		equal(t, "has unsynced changes", data.HasUnsyncedChanges, want == 1)
	}
}

func TestMarkSongSynced(t *testing.T) {
	f := newFixture(t)
	f.isMac = true
	a, b := f.song(models.CreateSongInput{Name: "A"}), f.song(models.CreateSongInput{Name: "B"})
	equal(t, "new songs", f.unsynced(), []int64{a, b})

	noErr(t, f.MarkSongSynced(f.ctx, a, "PERSISTENT", f.readable(a).ChangeCount))
	equal(t, "unsynced", f.unsynced(), []int64{b})
	equal(t, "Apple Music ID", f.readable(a).AppleMusicID, ptr("PERSISTENT"))

	noErr(t, f.MarkSongUploaded(f.ctx, "account", b, models.ICloudTrack{ID: "i.b"}, models.ICloudPush{ChangeCount: f.readable(b).ChangeCount}))
	equal(t, "iCloud ID", f.readable(b).ICloudID, ptr("i.b"))
	equal(t, "Apple Music ID", f.readable(b).AppleMusicID, (*string)(nil))
	data, err := f.GetInitialData(f.ctx)
	noErr(t, err)
	equal(t, "has unsynced changes", data.HasUnsyncedChanges, false)
}

func TestAnEditDuringASyncIsNotMarkedAsSynced(t *testing.T) {
	for name, edit := range map[string]func(f fixture, song, artist, album int64){
		"title":       func(f fixture, song, _, _ int64) { f.exec(`UPDATE songs SET name = 'New' WHERE id = ?`, song) },
		"artist name": func(f fixture, _, artist, _ int64) { f.exec(`UPDATE artists SET name = 'New' WHERE id = ?`, artist) },
		"album genre": func(f fixture, _, _, album int64) { f.exec(`UPDATE albums SET genre = 'New' WHERE id = ?`, album) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			artist := f.artist("A")
			album := f.album("Album", artist)
			song := f.song(models.CreateSongInput{Name: "Song", ArtistIDs: []int64{artist}, AlbumID: &album})
			count := f.readable(song).ChangeCount
			push, err := f.PrepareICloudPush(f.ctx, testAccount, song)
			noErr(t, err)
			edit(f, song, artist, album)
			noErr(t, f.MarkSongSynced(f.ctx, song, "PERSISTENT", count))
			equal(t, "to push to the Music app", f.unsynced(), []int64{song})
			noErr(t, f.MarkSongUploaded(f.ctx, testAccount, song, remoteTrack(1, nil), push))
			equal(t, "to push to iCloud", f.unsynced(), []int64{song})
			equal(t, "Apple Music ID", f.readable(song).AppleMusicID, ptr("PERSISTENT"))
			equal(t, "iCloud ID", f.readable(song).ICloudID, ptr("i.1"))
		})
	}
}
