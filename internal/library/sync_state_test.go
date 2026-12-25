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

func TestMarkSongSynced(t *testing.T) {
	f := newFixture(t)
	f.isMac = true
	a, b := f.song(models.CreateSongInput{Name: "A"}), f.song(models.CreateSongInput{Name: "B"})
	equal(t, "new songs", f.unsynced(), []int64{a, b})

	noErr(t, f.MarkSongSynced(f.ctx, a, "PERSISTENT"))
	equal(t, "unsynced", f.unsynced(), []int64{b})
	equal(t, "Apple Music ID", f.readable(a).AppleMusicID, ptr("PERSISTENT"))

	noErr(t, f.MarkSongUploaded(f.ctx, b, "i.b"))
	equal(t, "iCloud ID", f.readable(b).ICloudID, ptr("i.b"))
	equal(t, "Apple Music ID", f.readable(b).AppleMusicID, (*string)(nil))
	data, err := f.GetInitialData(f.ctx)
	noErr(t, err)
	equal(t, "has unsynced changes", data.HasUnsyncedChanges, false)
}
