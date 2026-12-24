package library

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"leaks-manager/internal/metadata"
	"leaks-manager/internal/models"
)

func testdata(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "metadata", "testdata", name))
	return must(t, data, err)
}

func (f fixture) fullPath(relPath string) string {
	return filepath.Join(f.staticPath, filepath.FromSlash(relPath))
}

// upload copies a testdata file to relPath in the library and returns relPath.
func (f fixture) upload(testdataName, relPath string) string {
	f.t.Helper()
	noErr(f.t, os.WriteFile(f.fullPath(relPath), testdata(f.t, testdataName), 0o644))
	return relPath
}

func (f fixture) read(relPath string) models.ExtractedMetadata {
	f.t.Helper()
	meta, err := metadata.Read(f.fullPath(relPath))
	return must(f.t, meta, err)
}

func (f fixture) tags(songID int64) metadata.Tags {
	f.t.Helper()
	tags, _, err := f.songTags(f.ctx, songID)
	return must(f.t, tags, err)
}

func (f fixture) makeSingles(on bool) {
	f.t.Helper()
	_, err := f.UpdateSettings(f.ctx, models.UpdateSettingsInput{AutomaticallyMakeSingles: &on})
	noErr(f.t, err)
}

func TestSongTagsWithoutAlbum(t *testing.T) {
	f := newFixture(t)
	id := f.song(models.CreateSongInput{Name: "Solo Track", ArtistIDs: []int64{f.artist("Solo Artist")}, TrackNumber: ptr(7)})

	f.makeSingles(true)
	equal(t, "single", f.tags(id), metadata.Tags{Title: "Solo Track", Artist: "Solo Artist", AlbumArtist: "Solo Artist",
		Album: "Solo Track - Single", TrackNumber: 1, TrackTotal: 1})
	f.makeSingles(false)
	equal(t, "no album", f.tags(id), metadata.Tags{Title: "Solo Track", Artist: "Solo Artist", AlbumArtist: "Solo Artist"})
}

func TestSongTagsWithAlbum(t *testing.T) {
	f := newFixture(t)
	f.makeSingles(true)
	a, b, c := f.artist("A"), f.artist("B"), f.artist("C")
	p, q := f.producer("P"), f.producer("Q")
	album := f.album("Real Album", b, a)
	f.upload("cover.png", "uploads/artwork/album.PNG")
	f.exec(`UPDATE albums SET genre = 'Jazz', artwork_path = 'uploads/artwork/album.PNG' WHERE id = ?`, album)

	// An empty string counts as missing, so both fall back to the album.
	inherits := f.song(models.CreateSongInput{Name: "1", ArtistIDs: []int64{c, b}, ProducerIDs: []int64{q, p},
		AlbumID: &album, TrackNumber: ptr(2), Year: ptr(2024), Genre: ptr(""), ArtworkPath: ptr("")})
	noErr(t, os.WriteFile(f.fullPath("uploads/artwork/own.jpg"), []byte("own"), 0o644))
	own := f.song(models.CreateSongInput{Name: "2", AlbumID: &album, Genre: ptr("Rap"), ArtworkPath: ptr("uploads/artwork/own.jpg")})

	equal(t, "inherited", f.tags(inherits), metadata.Tags{Title: "1", Artist: "C, B", AlbumArtist: "B, A",
		Album: "Real Album", Genre: "Jazz", Producers: "Q, P", Year: 2024, TrackNumber: 2, TrackTotal: 2,
		Cover: &metadata.Image{Data: testdata(t, "cover.png"), MimeType: "image/png"}})
	equal(t, "own", f.tags(own), metadata.Tags{Title: "2", AlbumArtist: "B, A", Album: "Real Album", Genre: "Rap",
		Cover: &metadata.Image{Data: []byte("own"), MimeType: "image/jpeg"}})
}

func TestWriteSongMetadata(t *testing.T) {
	f := newFixture(t)
	path := f.upload("clip.flac", "uploads/songs/a.flac")
	id := f.song(models.CreateSongInput{Name: "New Title", Filepath: path})
	equal(t, "result", f.WriteSongMetadata(f.ctx, id), models.SongProcessingResult{SongID: id, Success: true})
	equal(t, "title", *f.read(path).Title, "New Title")

	f.exec(`UPDATE songs SET name = 'Newer', artwork_path = 'uploads/artwork/missing.jpg' WHERE id = ?`, id)
	if err := f.WriteSongTags(f.ctx, id); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("error for missing artwork = %v", err)
	}
	equal(t, "title after a failed write", *f.read(path).Title, "New Title")

	for _, missing := range []int64{999, -1} {
		result := f.WriteSongMetadata(f.ctx, missing)
		if result.Success || result.Error == "" {
			t.Errorf("result for song %d = %+v, want a failure", missing, result)
		}
	}
}

func TestWritingKeepsTagsTheSongLacks(t *testing.T) {
	f := newFixture(t)
	path := f.upload("app-tagged.mp3", "uploads/songs/a.mp3")
	want := f.read(path)
	want.Title = ptr("Renamed")
	noErr(t, f.WriteSongTags(f.ctx, f.song(models.CreateSongInput{Name: "Renamed", Filepath: path})))
	equal(t, "tags", f.read(path), want)
}

func TestBatchWrites(t *testing.T) {
	f := newFixture(t)
	artist, producer := f.artist("Artist"), f.producer("Producer")
	album, empty := f.album("Album", artist), f.album("Empty", artist)
	var paths []string
	for i := range 10 {
		path := fmt.Sprintf("uploads/songs/%d.mp3", i)
		if i != 3 && i != 7 {
			paths = append(paths, f.upload("clip.mp3", path))
		}
		f.song(models.CreateSongInput{Name: "Song", Filepath: path, AlbumID: &album, ProducerIDs: []int64{producer}})
	}

	result, err := f.WriteAlbumMetadata(f.ctx, album)
	equal(t, "album", must(t, result, err), models.BatchResult{SongsFailed: 2})
	for _, path := range paths {
		equal(t, path, *f.read(path).Album, "Album")
	}
	result, err = f.WriteProducerMetadata(f.ctx, producer)
	equal(t, "producer", must(t, result, err), models.BatchResult{SongsFailed: 2})
	result, err = f.WriteAlbumMetadata(f.ctx, empty)
	equal(t, "empty album", must(t, result, err), models.BatchResult{})

	ctx, cancel := context.WithCancel(f.ctx)
	cancel()
	if _, err := f.writeSongsTags(ctx, []int64{1, 2, 3, 4, 5, 6}, false); !errors.Is(err, context.Canceled) {
		t.Errorf("error after cancelling = %v", err)
	}
}

// Whichever write runs last must have read the newest values.
func TestConcurrentWritesLeaveTheNewestTags(t *testing.T) {
	f := newFixture(t)
	path := f.upload("clip.mp3", "uploads/songs/a.mp3")
	id := f.song(models.CreateSongInput{Name: "0", Filepath: path})
	var wg sync.WaitGroup
	for i := range 20 {
		f.exec(`UPDATE songs SET name = ? WHERE id = ?`, fmt.Sprint(i), id)
		wg.Go(func() {
			if err := f.WriteSongTags(f.ctx, id); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	equal(t, "title", *f.read(path).Title, "19")
}

func TestDeleteSongWaitsForTagWrite(t *testing.T) {
	f := newFixture(t)
	path := f.upload("clip.mp3", "uploads/songs/a.mp3")
	id := f.song(models.CreateSongInput{Name: "a", Filepath: path})

	lock := f.songFileLock(id) // stands in for a tag write in progress
	lock.Lock()
	var wg sync.WaitGroup
	wg.Go(func() {
		if err := f.DeleteSong(f.ctx, id); err != nil {
			t.Error(err)
		}
	})
	for f.int(`SELECT COUNT(*) FROM songs`) > 0 {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond) // time for a delete that doesn't wait
	f.upload("clip.mp3", path)        // the write's final rename
	lock.Unlock()
	wg.Wait()
	equal(t, "files", f.files("songs"), []string{})
}

func TestDeleteAlbum(t *testing.T) {
	f := newFixture(t)
	artist := f.artist("Band")
	album := f.album("Gone", artist)
	f.upload("cover.png", "uploads/artwork/a.png")
	f.exec(`UPDATE albums SET genre = 'Jazz', artwork_path = 'uploads/artwork/a.png'`)
	path := f.upload("clip.flac", "uploads/songs/real.flac")
	f.song(models.CreateSongInput{Name: "Track", Filepath: path, ArtistIDs: []int64{artist}, AlbumID: &album, TrackNumber: ptr(2)})
	f.song(models.CreateSongInput{Name: "Missing", ArtistIDs: []int64{artist}, AlbumID: &album})
	_, err := f.WriteAlbumMetadata(f.ctx, album)
	noErr(t, err)
	before := f.read(path)
	equal(t, "album before", *before.Album, "Gone")
	equal(t, "genre before", *before.Genre, "Jazz")
	equal(t, "track before", *before.TrackNumber, 2)
	if before.Artwork == nil {
		t.Error("no artwork before the delete")
	}
	f.markAllSynced()

	result, err := f.DeleteAlbum(f.ctx, album)
	equal(t, "result", must(t, result, err), models.BatchResult{SongsFailed: 1})
	equal(t, "tags after", f.read(path),
		models.ExtractedMetadata{Title: ptr("Track"), Artist: ptr("Band"), Duration: before.Duration})
	equal(t, "albums", f.int(`SELECT COUNT(*) FROM albums`), 0)
	equal(t, "unsynced", len(f.unsynced()), 2)
}
