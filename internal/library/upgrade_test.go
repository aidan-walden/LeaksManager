package library

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"leaks-manager/internal/audio"
	"leaks-manager/internal/audio/audiotest"
	"leaks-manager/internal/metadata"
	"leaks-manager/internal/models"
	"leaks-manager/internal/storage"
)

// dump returns every row of every table, except for what an upgrade is there to change.
func (f fixture) dump() map[string]string {
	f.t.Helper()
	tables, err := queryAll(f.ctx, f.db, func(s *string) []any { return []any{s} },
		`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name NOT IN ('replaced_files', 'earlier_audio', 'catalog_downloads')`)
	must(f.t, tables, err)
	all := map[string]string{}
	for _, table := range tables {
		columns, err := queryAll(f.ctx, f.db, func(s *string) []any { return []any{s} }, `SELECT name FROM pragma_table_info(?)`, table)
		must(f.t, columns, err)
		if table == "songs" {
			columns = slices.DeleteFunc(columns, func(c string) bool { return c == "filepath" || c == "duration" || c == "updated_at" })
		}
		for i := range columns {
			columns[i] = `quote("` + columns[i] + `")`
		}
		rows, err := queryAll(f.ctx, f.db, func(s *string) []any { return []any{s} }, `SELECT `+strings.Join(columns, `||'|'||`)+` FROM "`+table+`" ORDER BY rowid`)
		all[table] = strings.Join(must(f.t, rows, err), "\n")
	}
	return all
}

func (f fixture) newAudio(name string) string {
	f.t.Helper()
	path := filepath.Join(f.t.TempDir(), "new"+filepath.Ext(name))
	data, err := os.ReadFile(filepath.Join("..", "audio", "testdata", name))
	noErr(f.t, os.WriteFile(path, must(f.t, data, err), 0o644))
	return path
}

// tagged makes a song with every detail that a file and the database can have.
func (f fixture) taggedSong() (id int64, path string) {
	f.t.Helper()
	path = f.upload("app-tagged.mp3", "uploads/songs/1-0123456789ab-My Song.mp3")
	f.upload("cover.png", "uploads/artwork/cover.png")
	artist := f.artist("Star")
	id = f.song(models.CreateSongInput{Name: "My Song", AlbumID: ptr(f.album("The Album", artist)), ArtistIDs: []int64{artist, f.artist("Guest")},
		ProducerIDs: []int64{f.producer("Beatmaker")}, Filepath: path, ArtworkPath: ptr("uploads/artwork/cover.png"),
		TrackNumber: ptr(3), Genre: ptr("Rap"), Year: ptr(2017), Duration: ptr(1.0)})
	f.WriteSongMetadata(f.ctx, id)
	f.markAllSynced()
	return id, path
}

func TestReplaceAudio(t *testing.T) {
	for _, name := range []string{"mp3-160.mp3", "aac.m4a", "flac.flac", "vorbis.ogg", "opus.opus"} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			id, old := f.taggedSong()
			f.exec(`INSERT INTO catalog_downloads (song_id, spreadsheet_id, song_key, url) VALUES (?, 'sheet', 'key', 'old link')`, id)
			before, tagsBefore, bytesBefore := f.dump(), f.read(old), f.bytes(old)
			file := f.newAudio(name)

			noErr(t, f.ReplaceAudio(f.ctx, id, old, file, &CatalogOrigin{SpreadsheetID: "sheet", SongKey: "key", URL: "new link"}))
			equal(t, "the database", f.dump(), before)
			now := f.readable(id)
			if now.Filepath == old || filepath.Ext(now.Filepath) != filepath.Ext(name) || !strings.HasSuffix(now.Filepath, "-My Song"+filepath.Ext(name)) || now.Duration == nil || *now.Duration < 1.9 {
				t.Errorf("%s, %v", now.Filepath, now.Duration)
			}
			if name != "opus.opus" {
				tags := f.read(now.Filepath)
				tags.Duration, tagsBefore.Duration = nil, nil
				equal(t, "the tags", tags, tagsBefore)
			}
			equal(t, "link", f.int(`SELECT COUNT(*) FROM catalog_downloads WHERE url = 'new link'`), 1)
			if _, err := os.Stat(f.fullPath(old)); err == nil {
				t.Error("the old file is still with the songs")
			}
			if _, err := os.Stat(file); err != nil {
				t.Error("the source is gone")
			}
			list := f.replaced()
			if len(list.Songs) != 1 || list.Files != 1 || list.Bytes != int64(len(bytesBefore)) {
				t.Errorf("%+v", list)
			}

			noErr(t, f.UndoReplaceAudio(f.ctx, id))
			equal(t, "the database after undoing", f.dump(), before)
			equal(t, "file", f.readable(id).Filepath, old)
			equal(t, "tags", f.read(old).Title, tagsBefore.Title)
			equal(t, "link", f.int(`SELECT COUNT(*) FROM catalog_downloads WHERE url = 'old link'`), 1)
			equal(t, "files", f.files("songs"), []string{filepath.Base(old)})
			if err := f.UndoReplaceAudio(f.ctx, id); !errors.Is(err, ErrNoOldFile) {
				t.Errorf("undone twice: %v", err)
			}
		})
	}
}

// A song never gets WAV, which takes no tags and can't be uploaded.
func TestReplaceAudioConvertsWAV(t *testing.T) {
	f := newFixture(t)
	id, old := f.taggedSong()
	tagsBefore := f.read(old)
	wav := audiotest.WAV(t, t.TempDir(), "new.wav", audiotest.Beat(1, 3))

	noErr(t, f.ReplaceAudio(f.ctx, id, old, wav, nil))
	now := f.readable(id).Filepath
	if !strings.HasSuffix(now, "-My Song.m4a") || !UploadableToICloud(now) {
		t.Error(now)
	}
	want, err := audio.Hash(f.ctx, wav)
	noErr(t, err)
	got, err := audio.Hash(f.ctx, f.fullPath(now))
	equal(t, "the sound", must(t, got, err), want)
	properties, err := metadata.ReadProperties(f.fullPath(now))
	equal(t, "format", must(t, properties, err).Codec, "ALAC")
	tags := f.read(now)
	if tags.Artwork == nil || tagsBefore.Artwork == nil || tags.Artwork.Data != tagsBefore.Artwork.Data {
		t.Error("the artwork is gone")
	}
	tags.Duration, tagsBefore.Duration = nil, nil
	equal(t, "the tags", tags, tagsBefore)
	equal(t, "parts", len(f.files("catalog")), 0)

	// What can't be converted stays as it is.
	surround := f.bytes(now)[:0]
	surround = append(surround, "RIFF\x00\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x06\x00\x44\xac\x00\x00\x98\x13\x08\x00\x0c\x00\x10\x00data\x98\x13\x08\x00"...)
	surround = append(surround, make([]byte, 529304)...)
	binary.LittleEndian.PutUint32(surround[4:], uint32(len(surround)-8))
	file := filepath.Join(t.TempDir(), "six.wav")
	noErr(t, os.WriteFile(file, surround, 0o644))
	noErr(t, f.ReplaceAudio(f.ctx, id, now, file, nil))
	equal(t, "format", filepath.Ext(f.readable(id).Filepath), ".wav")
}

func (f fixture) bytes(relPath string) []byte {
	f.t.Helper()
	data, err := os.ReadFile(f.fullPath(relPath))
	return must(f.t, data, err)
}

func (f fixture) replaced() models.ReplacedFiles {
	f.t.Helper()
	list, err := f.ReplacedFiles(f.ctx)
	return must(f.t, list, err)
}

func TestReplaceAudioRefuses(t *testing.T) {
	f := newFixture(t)
	id, old := f.taggedSong()
	before := f.bytes(old)
	if err := f.ReplaceAudio(f.ctx, id, "uploads/songs/another.mp3", f.newAudio("mp3-160.mp3"), nil); !errors.Is(err, ErrSongChanged) {
		t.Errorf("another file: %v", err)
	}
	broken := filepath.Join(t.TempDir(), "a.mp3")
	noErr(t, os.WriteFile(broken, []byte("nothing"), 0o644))
	if f.ReplaceAudio(f.ctx, id, old, broken, nil) == nil {
		t.Error("a broken file")
	}
	if f.ReplaceAudio(f.ctx, id, old, filepath.Join(t.TempDir(), "none.mp3"), nil) == nil {
		t.Error("a missing file")
	}
	equal(t, "path", f.readable(id).Filepath, old)
	equal(t, "files", f.files("songs"), []string{filepath.Base(old)})
	equal(t, "parts", len(f.files("catalog")), 0)
	if !bytes.Equal(f.bytes(old), before) {
		t.Error("the song's file changed")
	}
}

// A crash can only end between the steps that change the disk or the database.
func TestUpgradeCrashes(t *testing.T) {
	f := newFixture(t)
	id, old := f.taggedSong()
	content := f.bytes(old)
	noErr(t, f.ReplaceAudio(f.ctx, id, old, f.newAudio("mp3-160.mp3"), nil))
	replacedID := int64(f.int(`SELECT id FROM replaced_files`))
	moved := storage.FindReplaced(f.staticPath, old, replacedID)
	playable := func(when string) {
		t.Helper()
		if _, err := os.Stat(f.fullPath(f.readable(id).Filepath)); err != nil {
			t.Errorf("%s: the song has no file: %v", when, err)
		}
	}

	// after the database, before the old file moved
	noErr(t, os.Rename(moved, f.fullPath(old)))
	playable("before the move")
	noErr(t, f.FinishUpgrades(f.ctx))
	if _, err := os.Stat(moved); err != nil {
		t.Errorf("the old file wasn't moved: %v", err)
	}
	// during undoing: the old file is back, and the database doesn't know. Then it can go
	// both ways.
	noErr(t, os.Rename(moved, f.fullPath(old)))
	playable("while undoing")
	noErr(t, f.UndoReplaceAudio(f.ctx, id))
	playable("undone")
	equal(t, "size", len(f.bytes(old)) > 0 && len(content) > 0, true)
	noErr(t, f.FinishUpgrades(f.ctx))
	playable("after the next start")
	equal(t, "path", f.readable(id).Filepath, old)
}

func TestUndoAfterDeletingTheOldFiles(t *testing.T) {
	f := newFixture(t)
	id, old := f.taggedSong()
	noErr(t, f.ReplaceAudio(f.ctx, id, old, f.newAudio("mp3-160.mp3"), nil))
	second := f.readable(id).Filepath
	noErr(t, f.ReplaceAudio(f.ctx, id, second, f.newAudio("aac.m4a"), nil))
	last := f.readable(id).Filepath
	equal(t, "files", f.replaced().Files, 2)

	noErr(t, f.DeleteReplacedFiles(f.ctx))
	if list := f.replaced(); list.Files != 0 || list.Bytes != 0 || len(list.Songs) != 0 {
		t.Errorf("%+v", list)
	}
	if err := f.UndoReplaceAudio(f.ctx, id); !errors.Is(err, ErrNoOldFile) {
		t.Errorf("%v", err)
	}
	equal(t, "path", f.readable(id).Filepath, last)
	equal(t, "files", f.files("songs"), []string{filepath.Base(last)})
}

func TestUndoStepByStep(t *testing.T) {
	f := newFixture(t)
	id, first := f.taggedSong()
	noErr(t, f.ReplaceAudio(f.ctx, id, first, f.newAudio("mp3-160.mp3"), nil))
	second := f.readable(id).Filepath
	noErr(t, f.ReplaceAudio(f.ctx, id, second, f.newAudio("aac.m4a"), nil))
	noErr(t, f.UndoReplaceAudio(f.ctx, id))
	equal(t, "path", f.readable(id).Filepath, second)
	noErr(t, f.UndoReplaceAudio(f.ctx, id))
	equal(t, "path", f.readable(id).Filepath, first)
	equal(t, "files", f.files("songs"), []string{filepath.Base(first)})
}

// The Music app may play a song from the app's folder, so that file stays where it is.
func TestUpgradeOfASongInTheMusicApp(t *testing.T) {
	f := newFixture(t)
	id, old := f.taggedSong()
	f.exec(`UPDATE songs SET apple_music_id = 'ABC' WHERE id = ?`, id)
	content := f.bytes(old)
	noErr(t, f.ReplaceAudio(f.ctx, id, old, f.newAudio("mp3-160.mp3"), nil))
	noErr(t, f.FinishUpgrades(f.ctx))
	noErr(t, f.DeleteReplacedFiles(f.ctx))
	if !bytes.Equal(f.bytes(old), content) {
		t.Error("the old file changed")
	}
	if list := f.replaced(); list.InMusicApp != 1 || list.Files != 0 || len(list.Songs) != 1 {
		t.Errorf("%+v", list)
	}
	noErr(t, f.UndoReplaceAudio(f.ctx, id))
	equal(t, "path", f.readable(id).Filepath, old)
}

// Audio that iCloud never got as this song is no reason to replace a track that has it.
func TestOnlyAudioThatWasPushedIsEarlierAudio(t *testing.T) {
	f := newFixture(t)
	id, first := f.taggedSong()
	earlier := func() (files []string) {
		_, all, err := f.SongAudio(f.ctx, id)
		noErr(t, err)
		for _, a := range all {
			files = append(files, a.File)
		}
		return files
	}
	upgrade := func(name string) string {
		noErr(t, f.ReplaceAudio(f.ctx, id, f.readable(id).Filepath, f.newAudio(name), nil))
		return f.readable(id).Filepath
	}
	upgrade("mp3-160.mp3")
	noErr(t, f.UndoReplaceAudio(f.ctx, id))
	equal(t, "after an undo", earlier(), []string{first})

	added := upgrade("mp3-160.mp3")
	noErr(t, f.MarkSongSynced(f.ctx, id, "ABC", 0)) // The Music app has it from now on.
	later := upgrade("aac.m4a")
	noErr(t, f.MarkSongSynced(f.ctx, id, "ABC", 0)) // It keeps its own file.
	upgrade("fake-160.mp3")
	equal(t, "after the Music app got a file", earlier(), []string{first, added})
	if later == added {
		t.Error("the same path")
	}
}
