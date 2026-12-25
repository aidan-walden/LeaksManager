package library

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"leaks-manager/internal/models"
)

func TestCreateSong(t *testing.T) {
	f := newFixture(t)
	a, b := f.artist("A"), f.artist("B")
	p, q := f.producer("P"), f.producer("Q")
	albumID := f.album("Album", a)
	song, err := f.createSong(f.ctx, models.CreateSongInput{
		Name: "Track", Filepath: "uploads/songs/t.mp3", ArtistIDs: []int64{b, a}, ProducerIDs: []int64{q, p},
		AlbumID: &albumID, ArtworkPath: ptr("uploads/artwork/a.jpg"), Genre: ptr("Rap"), Year: ptr(2024),
		TrackNumber: ptr(3), Duration: ptr(184.5)})
	noErr(t, err)

	got := f.readable(song.ID)
	song.ChangeCount = got.ChangeCount // The artists and producers come after the song.
	equal(t, "song", got.Song, song)
	equal(t, "artist string", got.Artist, "B, A")
	equal(t, "artists", artistIDsOf(got.Artists), []int64{b, a})
	equal(t, "producers", []int64{got.Producers[0].ID, got.Producers[1].ID}, []int64{q, p})
	equal(t, "album", got.Album.Name, "Album")

	if _, err := f.createSong(f.ctx, models.CreateSongInput{Name: "Bad", ProducerIDs: []int64{999}}); err == nil {
		t.Error("a song with an unknown producer was created")
	}
	equal(t, "songs after rollback", f.int(`SELECT COUNT(*) FROM songs`), 1)
}

func TestGetMissingSong(t *testing.T) {
	f := newFixture(t)
	song, err := f.GetSongReadable(f.ctx, 1)
	noErr(t, err)
	equal(t, "song", song, (*models.SongReadable)(nil))
}

func TestSongsAreListedNewestFirstInPages(t *testing.T) {
	f := newFixture(t)
	a, b := f.artist("A"), f.artist("B")
	first := f.album("First", a)
	second := f.album("Second", b)
	for _, s := range []models.CreateSongInput{
		{Name: "old", ArtistIDs: []int64{a}, AlbumID: &first},
		{Name: "tie 1", ArtistIDs: []int64{b, a}, AlbumID: &second},
		{Name: "tie 2"},
		{Name: "new", ArtistIDs: []int64{b}, AlbumID: &second},
	} {
		f.song(s)
	}
	f.exec(`UPDATE songs SET created_at = CASE name WHEN 'old' THEN 1 WHEN 'new' THEN 3 ELSE 2 END`)

	var names, artists, albums []string
	for offset := 0; offset < 6; offset += 2 {
		page, err := f.GetSongsReadable(f.ctx, 2, offset)
		noErr(t, err)
		for _, s := range page {
			names = append(names, s.Name)
			artists = append(artists, s.Artist)
			album := ""
			if s.Album != nil {
				album = s.Album.Name
			}
			albums = append(albums, album)
		}
	}
	equal(t, "names", names, []string{"new", "tie 1", "tie 2", "old"})
	equal(t, "artists", artists, []string{"B", "B, A", "", "A"})
	equal(t, "albums", albums, []string{"Second", "Second", "", "First"})
	count, err := f.GetSongsCount(f.ctx)
	noErr(t, err)
	equal(t, "count", count, 4)
}

func (f fixture) update(in models.UpdateSongInput) models.SongReadable {
	f.t.Helper()
	song, err := f.UpdateSong(f.ctx, in)
	noErr(f.t, err)
	if song == nil {
		f.t.Fatalf("song %d not found", in.ID)
	}
	return *song
}

func TestUpdateSongChangesOnlyWhatIsSet(t *testing.T) {
	f := newFixture(t)
	a, b, p := f.artist("A"), f.artist("B"), f.producer("P")
	albumID := f.album("Album", a)
	id := f.song(models.CreateSongInput{Name: "Track", ArtistIDs: []int64{a}, ProducerIDs: []int64{p},
		AlbumID: &albumID, TrackNumber: ptr(2)})

	got := f.update(models.UpdateSongInput{ID: id, TrackNumber: ptr(4), Name: ptr("New"), ArtistIDs: []int64{b, a}})
	equal(t, "name", got.Name, "New")
	equal(t, "track", got.TrackNumber, ptr(4))
	equal(t, "artist", got.Artist, "B, A")
	equal(t, "producers untouched by nil", len(got.Producers), 1)
	equal(t, "returned state is stored", got, f.readable(id))

	unchanged := f.update(models.UpdateSongInput{ID: id})
	unchanged.UpdatedAt = got.UpdatedAt
	equal(t, "nothing set", unchanged, got)
	equal(t, "album kept", got.Album.ID, albumID)

	got = f.update(models.UpdateSongInput{ID: id, AlbumName: ptr(""), TrackNumber: ptr(0)})
	equal(t, "album cleared", got.Album, (*models.Album)(nil))
	equal(t, "track cleared", got.TrackNumber, (*int)(nil))

	got = f.update(models.UpdateSongInput{ID: id, ArtistIDs: []int64{}, ProducerIDs: []int64{}})
	equal(t, "artists cleared by empty", got.Artists, []models.Artist{})
	equal(t, "producers cleared by empty", got.Producers, []models.Producer{})
}

func TestUpdateSongResolvesAlbumName(t *testing.T) {
	f := newFixture(t)
	a, b := f.artist("A"), f.artist("B")
	existing := f.album("Album", a)
	id := f.song(models.CreateSongInput{Name: "Track", ArtistIDs: []int64{a}, ArtworkPath: ptr("uploads/artwork/s.jpg")})

	got := f.update(models.UpdateSongInput{ID: id, AlbumName: ptr("album"), ArtistIDs: []int64{a}})
	equal(t, "existing album", got.AlbumID, &existing)

	got = f.update(models.UpdateSongInput{ID: id, AlbumName: ptr("ALBUM")})
	equal(t, "nil artists use the song's own", got.AlbumID, &existing)

	got = f.update(models.UpdateSongInput{ID: id, AlbumName: ptr("Track - Single"), ArtistIDs: []int64{b}, IsSingle: ptr(true)})
	equal(t, "single", got.Album.IsSingle, true)
	equal(t, "inherited artwork", got.Album.ArtworkPath, ptr("uploads/artwork/s.jpg"))
	got = f.update(models.UpdateSongInput{ID: id, AlbumName: ptr("New - Single")})
	equal(t, "still a single", got.Album.IsSingle, true)

	got = f.update(models.UpdateSongInput{ID: id, AlbumID: &existing, AlbumName: ptr("  "), ArtistIDs: []int64{b}})
	equal(t, "blank name clears the album", got.AlbumID, (*int64)(nil))
	equal(t, "albums", f.int(`SELECT COUNT(*) FROM albums`), 3)
}

func TestUpdateSongIsAtomic(t *testing.T) {
	f := newFixture(t)
	a := f.artist("A")
	id := f.song(models.CreateSongInput{Name: "Track", ArtistIDs: []int64{a}})
	before := f.readable(id)

	_, err := f.UpdateSong(f.ctx, models.UpdateSongInput{
		ID: id, Name: ptr("New"), AlbumName: ptr("New Album"), ArtistIDs: []int64{a}, ProducerIDs: []int64{999}})
	if err == nil {
		t.Fatal("an unknown producer was accepted")
	}
	equal(t, "song", f.readable(id), before)
	equal(t, "albums", f.int(`SELECT COUNT(*) FROM albums`), 0)

	missing, err := f.UpdateSong(f.ctx, models.UpdateSongInput{ID: 999, AlbumName: ptr("New Album"), ArtistIDs: []int64{a}})
	noErr(t, err)
	equal(t, "missing song", missing, (*models.SongReadable)(nil))
	equal(t, "albums after missing song", f.int(`SELECT COUNT(*) FROM albums`), 0)
}

func TestDeleteSong(t *testing.T) {
	f := newFixture(t)
	a, p := f.artist("A"), f.producer("P")
	id := f.song(models.CreateSongInput{Name: "Track", ArtistIDs: []int64{a}, ProducerIDs: []int64{p}})
	audio := filepath.Join(f.staticPath, "uploads", "songs", "Track.mp3")
	noErr(t, os.WriteFile(audio, []byte("x"), 0o644))

	noErr(t, f.DeleteSong(f.ctx, id))
	for _, table := range []string{"songs", "song_artists", "song_producers"} {
		equal(t, table, f.int(`SELECT COUNT(*) FROM `+table), 0)
	}
	if _, err := os.Stat(audio); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("audio file still exists: %v", err)
	}

	noErr(t, f.DeleteSong(f.ctx, f.song(models.CreateSongInput{Name: "No file"})))

	err := f.DeleteSong(f.ctx, 999)
	if err == nil || err.Error() != "song 999 not found" {
		t.Errorf("err = %v", err)
	}
}
