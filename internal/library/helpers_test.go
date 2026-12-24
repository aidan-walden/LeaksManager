package library

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"leaks-manager/internal/db"
	"leaks-manager/internal/models"
	"leaks-manager/internal/storage"
)

// fixture wraps a Library with helpers that fail the test on error.
type fixture struct {
	*Library
	t   *testing.T
	ctx context.Context
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	// A leaked or doubled connection shows up as a timeout instead of a hung test.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	dir := t.TempDir()
	paths := storage.Paths{DBPath: filepath.Join(dir, "local.db"), StaticPath: dir}
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(ctx, paths.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return fixture{New(conn, dir), t, ctx}
}

func must[T any](t *testing.T, v T, err error) T {
	t.Helper()
	noErr(t, err)
	return v
}

func noErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func equal(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %+v, want %+v", what, got, want)
	}
}

func ptr[T any](v T) *T { return &v }

func (f fixture) exec(query string, args ...any) {
	f.t.Helper()
	_, err := f.db.ExecContext(f.ctx, query, args...)
	noErr(f.t, err)
}

func (f fixture) int(query string, args ...any) int {
	f.t.Helper()
	var n int
	noErr(f.t, f.db.QueryRowContext(f.ctx, query, args...).Scan(&n))
	return n
}

func (f fixture) artist(name string) int64 {
	f.t.Helper()
	a, err := f.CreateArtist(f.ctx, models.CreateArtistInput{Name: name})
	return must(f.t, a, err).ID
}

func (f fixture) album(name string, artistIDs ...int64) int64 {
	f.t.Helper()
	a, err := f.CreateAlbum(f.ctx, models.CreateAlbumInput{Name: name, ArtistIDs: artistIDs})
	return must(f.t, a, err).ID
}

func (f fixture) producer(name string, aliases ...models.AliasInput) int64 {
	f.t.Helper()
	p, err := f.CreateProducerWithAliases(f.ctx, models.CreateProducerInput{Name: name, Aliases: aliases})
	return must(f.t, p, err).ID
}

func (f fixture) song(in models.CreateSongInput) int64 {
	f.t.Helper()
	if in.Filepath == "" {
		in.Filepath = "uploads/songs/" + in.Name + ".mp3"
	}
	s, err := f.createSong(f.ctx, in)
	return must(f.t, s, err).ID
}

func (f fixture) readable(id int64) models.SongReadable {
	f.t.Helper()
	s, err := f.GetSongReadable(f.ctx, id)
	noErr(f.t, err)
	if s == nil {
		f.t.Fatalf("song %d not found", id)
	}
	return *s
}

func (f fixture) markAllSynced() {
	f.t.Helper()
	f.exec(`UPDATE songs SET synced = 1`)
	f.exec(`UPDATE albums SET synced = 1`)
	f.exec(`UPDATE artists SET synced = 1`)
}

func (f fixture) unsynced() []int64 {
	f.t.Helper()
	ids, err := f.UnsyncedSongIDs(f.ctx)
	return must(f.t, ids, err)
}
