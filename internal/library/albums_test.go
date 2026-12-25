package library

import (
	"database/sql"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"leaks-manager/internal/db"
	"leaks-manager/internal/models"
)

func TestCreateAlbum(t *testing.T) {
	f := newFixture(t)
	a, b := f.artist("A"), f.artist("B")
	album, err := f.CreateAlbum(f.ctx, models.CreateAlbumInput{
		Name: "Album", ArtistIDs: []int64{b, a}, Year: ptr(2020), Genre: ptr("Jazz"), IsSingle: true})
	noErr(t, err)

	stored, err := getAlbumWithArtists(f.ctx, f.db, album.ID)
	noErr(t, err)
	equal(t, "stored", stored.Album, album)
	equal(t, "credit order", artistIDsOf(stored.Artists), []int64{b, a})

	if _, err := f.CreateAlbum(f.ctx, models.CreateAlbumInput{Name: "None"}); err == nil {
		t.Error("an album with no artists was created")
	}
	if _, err := f.CreateAlbum(f.ctx, models.CreateAlbumInput{Name: "Bad", ArtistIDs: []int64{a, 999}}); err == nil {
		t.Error("an album with an unknown artist was created")
	}
	equal(t, "albums", f.int(`SELECT COUNT(*) FROM albums`), 1)
}

func TestGetMissingAlbum(t *testing.T) {
	f := newFixture(t)
	album, err := getAlbumWithArtists(f.ctx, f.db, 1)
	noErr(t, err)
	equal(t, "album", album, (*models.AlbumWithArtists)(nil))
	byName, err := findAlbumByName(f.ctx, f.db, "x")
	noErr(t, err)
	equal(t, "album by name", byName, (*models.Album)(nil))
	artists, err := getArtistsForAlbum(f.ctx, f.db, 1)
	noErr(t, err)
	equal(t, "artists", artists, []models.Artist{})
}

func TestFindAlbumByNameIgnoresCase(t *testing.T) {
	f := newFixture(t)
	id := f.album("Ünder", f.artist("A"))
	album, err := findAlbumByName(f.ctx, f.db, "üNDER")
	noErr(t, err)
	if album == nil || album.ID != id {
		t.Fatalf("album = %+v, want ID %d", album, id)
	}
}

func TestUpdateAlbum(t *testing.T) {
	f := newFixture(t)
	a, b := f.artist("A"), f.artist("B")
	id := f.album("Album", a)
	inAlbum := f.song(models.CreateSongInput{Name: "In", AlbumID: &id})
	f.song(models.CreateSongInput{Name: "Out"})
	f.markAllSynced()

	noErr(t, f.UpdateAlbum(f.ctx, models.UpdateAlbumInput{ID: id, Genre: ptr("Jazz"), Year: ptr(2001)}))
	album, err := getAlbumWithArtists(f.ctx, f.db, id)
	noErr(t, err)
	equal(t, "name kept", album.Name, "Album")
	equal(t, "genre", album.Genre, ptr("Jazz"))
	equal(t, "artists kept", artistIDsOf(album.Artists), []int64{a})
	equal(t, "unsynced after metadata edit", f.unsynced(), []int64{inAlbum})

	noErr(t, f.UpdateAlbum(f.ctx, models.UpdateAlbumInput{ID: id, Name: ptr("New")}))
	f.markAllSynced()
	noErr(t, f.UpdateAlbum(f.ctx, models.UpdateAlbumInput{ID: id, ArtistIDs: []int64{b, a}}))
	album, err = getAlbumWithArtists(f.ctx, f.db, id)
	noErr(t, err)
	equal(t, "genre kept", album.Genre, ptr("Jazz"))
	equal(t, "year kept", album.Year, ptr(2001))
	equal(t, "unsynced after artist edit", f.unsynced(), []int64{inAlbum})
	noErr(t, f.UpdateAlbum(f.ctx, models.UpdateAlbumInput{ID: id, Genre: ptr(""), Year: ptr(0)}))
	album, err = getAlbumWithArtists(f.ctx, f.db, id)
	noErr(t, err)
	equal(t, "name", album.Name, "New")
	equal(t, "genre cleared", album.Genre, (*string)(nil))
	equal(t, "year cleared", album.Year, (*int)(nil))
	equal(t, "artists", artistIDsOf(album.Artists), []int64{b, a})
}

func TestUploadAlbumArt(t *testing.T) {
	f := newFixture(t)
	id := f.album("Album", f.artist("A"))
	songID := f.song(models.CreateSongInput{Name: "In", AlbumID: &id})
	f.markAllSynced()

	noErr(t, f.UploadAlbumArt(f.ctx, id, "cover.png", base64.StdEncoding.EncodeToString([]byte("png"))))
	album, err := getAlbumWithArtists(f.ctx, f.db, id)
	noErr(t, err)
	data, err := os.ReadFile(filepath.Join(f.staticPath, *album.ArtworkPath))
	noErr(t, err)
	equal(t, "file", string(data), "png")
	equal(t, "unsynced", f.unsynced(), []int64{songID})

	if err := f.UploadAlbumArt(f.ctx, id, "../x.png", ""); err == nil {
		t.Error("a path in the filename was accepted")
	}
}

func TestDeleteAlbumUnlinksAndUnsyncsItsSongs(t *testing.T) {
	f := newFixture(t)
	id := f.album("Album", f.artist("Band"))
	songID := f.song(models.CreateSongInput{Name: "In", AlbumID: &id})
	f.song(models.CreateSongInput{Name: "Out"})
	f.markAllSynced()

	noErr(t, deleteAlbum(f.ctx, f.db, id))

	equal(t, "album", f.readable(songID).AlbumID, (*int64)(nil))
	equal(t, "unsynced", f.unsynced(), []int64{songID})
	equal(t, "links", f.int(`SELECT COUNT(*) FROM album_artists`), 0)
	equal(t, "albums", f.int(`SELECT COUNT(*) FROM albums`), 0)
}

func TestInitialDataAlbums(t *testing.T) {
	f := newFixture(t)
	artist := f.artist("Band")
	for i := range 26 {
		f.album(fmt.Sprint("Album ", i), artist)
	}
	withSong := f.album("With songs", artist)
	f.song(models.CreateSongInput{Name: "1", AlbumID: &withSong})
	f.song(models.CreateSongInput{Name: "2", AlbumID: &withSong})
	f.exec(`UPDATE albums SET created_at = created_at + 10 WHERE id = ?`, withSong)

	data, err := f.GetInitialData(f.ctx)
	noErr(t, err)
	equal(t, "albums", len(data.Albums), 27)
	equal(t, "newest album", data.Albums[0].Name, "With songs")
	for _, a := range data.Albums {
		equal(t, a.Name+" artists", len(a.Artists), 1)
		want := 0
		if a.ID == withSong {
			want = 2
		}
		equal(t, a.Name+" songs", a.SongCount, want)
	}
}

func TestResolveOrCreateAlbum(t *testing.T) {
	f := newFixture(t)
	a, b := f.artist("A"), f.artist("B")
	ab := f.album("Album", a, b)
	f.album("Album", a)
	resolve := func(name string, artistIDs []int64, opts models.AlbumResolutionOpts) *models.Album {
		t.Helper()
		var album *models.Album
		noErr(t, db.InTx(f.ctx, f.db, func(tx *sql.Tx) (err error) {
			album, err = resolveOrCreateAlbum(f.ctx, tx, name, artistIDs, opts)
			return err
		}))
		return album
	}

	equal(t, "same artists", resolve(" ALBUM ", []int64{a, b}, models.AlbumResolutionOpts{}).ID, ab)
	equal(t, "blank", resolve("  ", []int64{a}, models.AlbumResolutionOpts{}), (*models.Album)(nil))
	equal(t, "marked single", resolve("album", []int64{a, b}, models.AlbumResolutionOpts{IsSingle: true}).IsSingle, true)
	equal(t, "stored single", f.int(`SELECT is_single FROM albums WHERE id = ?`, ab), 1)
	equal(t, "single stays single", resolve("album", []int64{a, b}, models.AlbumResolutionOpts{}).IsSingle, true)

	reordered := resolve(" Album ", []int64{b, a}, models.AlbumResolutionOpts{})
	equal(t, "trimmed name", reordered.Name, "Album")
	equal(t, "albums", f.int(`SELECT COUNT(*) FROM albums`), 3)
}
