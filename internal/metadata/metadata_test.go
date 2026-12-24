package metadata

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"go.senan.xyz/taglib"
)

const producers = "Prod One, Prod Two"

// clips has one untagged file per container and codec.
var clips = []string{"clip.mp3", "clip.m4a", "clip.flac", "clip.ogg", "vorbis.ogg"}

func forEachClip(t *testing.T, test func(t *testing.T, path string)) {
	for _, name := range clips {
		t.Run(name, func(t *testing.T) { test(t, fixture(t, name)) })
	}
}

// fixture copies a testdata file into a directory of its own.
func fixture(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	writeFile(t, path, readFile(t, filepath.Join("testdata", name)))
	return path
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, path string, tags Tags) {
	t.Helper()
	if err := Write(path, tags); err != nil {
		t.Fatal(err)
	}
}

func rawTags(t *testing.T, path string) map[string][]string {
	t.Helper()
	tags, err := taglib.ReadTags(path)
	if err != nil {
		t.Fatal(err)
	}
	return tags
}

func properties(t *testing.T, path string) taglib.Properties {
	t.Helper()
	props, err := taglib.ReadProperties(path)
	if err != nil {
		t.Fatal(err)
	}
	return props
}

func imageData(t *testing.T, path string, index int) string {
	t.Helper()
	data, err := taglib.ReadImageOptions(path, index)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func assertOnlyFile(t *testing.T, path string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("directory has %v, want only %s", entries, filepath.Base(path))
	}
}

func equal(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

func sampleTags(t *testing.T) Tags {
	return Tags{
		Title:       "Test Title é",
		Artist:      "Test Artist",
		AlbumArtist: "Various Artists",
		Album:       "Test Album",
		Genre:       "Hip-Hop",
		Producers:   producers,
		Year:        2024,
		TrackNumber: 3,
		TrackTotal:  10,
		Cover:       &Image{Data: readFile(t, "testdata/cover.png"), MimeType: "image/png"},
	}
}

func isVorbis(path string) bool {
	ext := filepath.Ext(path)
	return ext == ".flac" || ext == ".ogg"
}

// track returns the track number and total as "number/total", however the format stores them.
func track(t *testing.T, path string) string {
	t.Helper()
	tags := rawTags(t, path)
	number := first(tags, "TRACKNUMBER")
	if isVorbis(path) {
		return number + "/" + first(tags, "TRACKTOTAL")
	}
	return number
}

func TestRoundTrip(t *testing.T) {
	forEachClip(t, func(t *testing.T, path string) {
		before := properties(t, path)
		tags := sampleTags(t)
		write(t, path, tags)

		got, err := Read(path)
		if err != nil {
			t.Fatal(err)
		}
		equal(t, "title", *got.Title, tags.Title)
		equal(t, "artist", *got.Artist, tags.Artist)
		equal(t, "album", *got.Album, tags.Album)
		equal(t, "genre", *got.Genre, tags.Genre)
		equal(t, "year", *got.Year, tags.Year)
		equal(t, "track number", *got.TrackNumber, tags.TrackNumber)
		equal(t, "duration", *got.Duration, before.Length.Seconds())
		equal(t, "artwork type", got.Artwork.MimeType, "image/png")
		equal(t, "artwork", got.Artwork.Data, base64.StdEncoding.EncodeToString(tags.Cover.Data))
		equal(t, "album artist", first(rawTags(t, path), "ALBUMARTIST"), tags.AlbumArtist)
		equal(t, "track", track(t, path), "3/10")
		assertOnlyFile(t, path)

		file := readFile(t, path)
		field := "PRODUCER=" + producers
		switch filepath.Ext(path) {
		case ".mp3":
			field = "TCOM"
		case ".m4a":
			field = "\xa9wrt"
		}
		equal(t, field+" fields", bytes.Count(file, []byte(field)), 1)
		equal(t, "producer values", bytes.Count(file, []byte(producers)), 1)
	})
}

func TestReadUntagged(t *testing.T) {
	forEachClip(t, func(t *testing.T, path string) {
		got, err := Read(path)
		if err != nil {
			t.Fatal(err)
		}
		if got.Duration == nil || *got.Duration <= 0 {
			t.Errorf("duration = %v, want a positive one", got.Duration)
		}
		got.Duration = nil
		if !reflect.ValueOf(got).IsZero() {
			t.Errorf("got %+v, want nil fields", got)
		}
	})
}

func TestReadNormalizes(t *testing.T) {
	for _, tc := range []struct {
		date, track string
		year, num   *int
	}{
		{"2024-03-01", "3/12", new(2024), new(3)},
		{"20240301", "03", new(2024), new(3)},
		{"soon", "A1", nil, nil},
		{"", "0/12", nil, nil},
	} {
		path := fixture(t, "clip.flac")
		if err := taglib.WriteTags(path, map[string][]string{"DATE": {tc.date}, "TRACKNUMBER": {tc.track}}, 0); err != nil {
			t.Fatal(err)
		}
		got, err := Read(path)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got.Year, tc.year) || !reflect.DeepEqual(got.TrackNumber, tc.num) {
			t.Errorf("%+v: got year %v, track %v", tc, got.Year, got.TrackNumber)
		}
	}
}

// The library's existing files were tagged by the Electron app. The M4A holds PCM, for which
// TagLib reports no sample rate.
func TestElectronTaggedFiles(t *testing.T) {
	for _, ext := range []string{"mp3", "m4a", "flac", "ogg"} {
		t.Run(ext, func(t *testing.T) {
			path := fixture(t, "app-tagged."+ext)
			write(t, path, Tags{Title: "New"})
			got, err := Read(path)
			if err != nil {
				t.Fatal(err)
			}
			equal(t, "title", *got.Title, "New")
			equal(t, "artist", *got.Artist, "Artist A, Artist B")
			equal(t, "album", *got.Album, "App Album")
			equal(t, "year", *got.Year, 2023)
			equal(t, "track", track(t, path), "3/10")
			if got.Artwork == nil {
				t.Error("artwork is gone")
			}
		})
	}
}

func TestZeroFieldsKeepTags(t *testing.T) {
	forEachClip(t, func(t *testing.T, path string) {
		write(t, path, sampleTags(t))
		want := rawTags(t, path)
		want["TITLE"] = []string{"New"}

		write(t, path, Tags{Title: "New"})
		equal(t, "tags", rawTags(t, path), want)
		equal(t, "images", len(properties(t, path).Images), 1)
	})
}

func TestUnrelatedTagsSurvive(t *testing.T) {
	forEachClip(t, func(t *testing.T, path string) {
		custom := map[string][]string{"CUSTOM": {"one", "two"}, "COMMENT": {"hi"}, "DATE": {"2024-03-01"}}
		if isVorbis(path) {
			custom["COMPOSER"] = []string{"Bach"}
		}
		if err := taglib.WriteTags(path, custom, 0); err != nil {
			t.Fatal(err)
		}
		write(t, path, sampleTags(t))
		write(t, path, Tags{ClearAlbumTags: true})
		got := rawTags(t, path)
		for key, want := range custom {
			equal(t, key, got[key], want)
		}
	})
}

func TestNativeID3FramesSurvive(t *testing.T) {
	path := fixture(t, "clip.mp3")
	frame := func(id, body string) string {
		return id + "\x00\x00\x00" + string(rune(len(body))) + "\x00\x00" + body
	}
	frames := []string{
		frame("PRIV", "owner\x00\x01\x02"),
		frame("POPM", "a@b\x00\x7f\x00\x00\x00\x01"),
		frame("GEOB", "\x03x/y\x00f\x00d\x00data"),
		frame("COMM", "\x03deu\x00hallo"),
		frame("COMM", "\x03engiTunNORM\x00 0000"),
	}
	insertID3(t, path, strings.Join(frames, ""))

	write(t, path, sampleTags(t))
	file := readFile(t, path)
	for _, want := range frames {
		if !bytes.Contains(file, []byte(want)) {
			t.Errorf("%q is gone", want)
		}
	}
}

// insertID3 puts raw frames in front of those the file already has.
func insertID3(t *testing.T, path, frames string) {
	t.Helper()
	file := readFile(t, path)
	size := int(file[8])<<7 | int(file[9])
	size += len(frames)
	file[8], file[9] = byte(size>>7), byte(size&0x7f)
	writeFile(t, path, slices.Concat(file[:10], []byte(frames), file[10:]))
}

func TestNativeMP4AtomsSurvive(t *testing.T) {
	path := fixture(t, "clip.m4a")
	write(t, path, Tags{Title: "Old"})
	atom := func(name string, body ...string) string {
		content := strings.Join(body, "")
		return string(binary.BigEndian.AppendUint32(nil, uint32(8+len(content)))) + name + content
	}
	atoms := []string{
		atom("xtra", atom("data", "\x00\x00\x00\x01\x00\x00\x00\x00text")),
		atom("rtng", atom("data", "\x00\x00\x00\x15\x00\x00\x00\x00\x04")),
		atom("----",
			atom("mean", "\x00\x00\x00\x00com.apple.iTunes"),
			atom("name", "\x00\x00\x00\x00iTunNORM"),
			atom("data", "\x00\x00\x00\x01\x00\x00\x00\x00 0000")),
	}
	added := strings.Join(atoms, "")

	// The clip's moov is last, so growing it moves no audio.
	file := readFile(t, path)
	for _, name := range []string{"moov", "udta", "meta", "ilst"} {
		size := file[bytes.LastIndex(file, []byte(name))-4:]
		binary.BigEndian.PutUint32(size, binary.BigEndian.Uint32(size)+uint32(len(added)))
	}
	at := bytes.LastIndex(file, []byte("ilst")) + 4
	writeFile(t, path, slices.Concat(file[:at], []byte(added), file[at:]))

	write(t, path, sampleTags(t))
	file = readFile(t, path)
	for _, want := range atoms {
		if !bytes.Contains(file, []byte(want)) {
			t.Errorf("%q is gone", want)
		}
	}
}

func TestClearAlbumTags(t *testing.T) {
	forEachClip(t, func(t *testing.T, path string) {
		duration := properties(t, path).Length
		write(t, path, sampleTags(t))
		write(t, path, Tags{ClearAlbumTags: true})

		got := rawTags(t, path)
		for _, key := range []string{"ALBUM", "GENRE", "TRACKNUMBER", "TRACKTOTAL"} {
			if got[key] != nil {
				t.Errorf("%s = %v, want it gone", key, got[key])
			}
		}
		equal(t, "title", first(got, "TITLE"), "Test Title é")
		equal(t, "album artist", first(got, "ALBUMARTIST"), "Various Artists")
		equal(t, "images", len(properties(t, path).Images), 0)
		equal(t, "duration", properties(t, path).Length, duration)
		// Covers copies such as an ID3v1 tag.
		if bytes.Contains(readFile(t, path), []byte("Test Album")) {
			t.Error("the album is still in the file")
		}
	})
}

func TestClearKeepsSetFields(t *testing.T) {
	forEachClip(t, func(t *testing.T, path string) {
		write(t, path, sampleTags(t))
		write(t, path, Tags{Genre: "Rap", TrackNumber: 1, ClearAlbumTags: true})
		equal(t, "genre", first(rawTags(t, path), "GENRE"), "Rap")
		want := "1"
		if isVorbis(path) {
			want = "1/"
		}
		equal(t, "track", track(t, path), want)
	})
}

func TestPartialTrack(t *testing.T) {
	forEachClip(t, func(t *testing.T, path string) {
		write(t, path, Tags{TrackTotal: 10})
		write(t, path, Tags{Title: "x"})
		if got, err := Read(path); err != nil || got.TrackNumber != nil {
			t.Errorf("track number = %v (%v), want nil", got.TrackNumber, err)
		}
		write(t, path, Tags{TrackNumber: 3})
		equal(t, "track", track(t, path), "3/10")
		write(t, path, Tags{TrackNumber: 5})
		equal(t, "track", track(t, path), "5/10")
		write(t, path, Tags{TrackTotal: 12})
		equal(t, "track", track(t, path), "5/12")
	})
}

func TestVorbisTrackVariants(t *testing.T) {
	for _, existing := range []map[string][]string{
		{"TRACKNUMBER": {"3/12"}},
		{"TRACKNUMBER": {"3"}, "TOTALTRACKS": {"12"}},
	} {
		for _, tc := range []struct {
			tags          Tags
			number, total string
		}{
			{Tags{TrackNumber: 5}, "5", "12"},
			{Tags{TrackTotal: 20}, "3", "20"},
			{Tags{ClearAlbumTags: true}, "", ""},
		} {
			path := fixture(t, "clip.ogg")
			if err := taglib.WriteTags(path, existing, 0); err != nil {
				t.Fatal(err)
			}
			write(t, path, tc.tags)
			got := rawTags(t, path)
			equal(t, "TRACKNUMBER", first(got, "TRACKNUMBER"), tc.number)
			equal(t, "TRACKTOTAL", first(got, "TRACKTOTAL"), tc.total)
			equal(t, "TOTALTRACKS", first(got, "TOTALTRACKS"), "")
		}
	}
}

func TestCoverKeepsOtherImages(t *testing.T) {
	png := func(name string) []byte { return []byte("\x89PNG\r\n\x1a\n" + name) }
	add := func(t *testing.T, path string, index int, kind string) {
		t.Helper()
		if err := taglib.WriteImageOptions(path, png(kind), index, kind, "", "image/png"); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"clip.mp3", "clip.flac", "clip.ogg"} {
		t.Run(name, func(t *testing.T) {
			path := fixture(t, name)
			add(t, path, 0, "Back Cover")
			write(t, path, Tags{Cover: &Image{Data: png("one")}})
			write(t, path, Tags{Cover: &Image{Data: png("two")}})
			equal(t, "images", len(properties(t, path).Images), 2)
			equal(t, "first image", imageData(t, path, 0), string(png("two")))
			equal(t, "second image", imageData(t, path, 1), string(png("Back Cover")))

			write(t, path, Tags{ClearAlbumTags: true})
			images := properties(t, path).Images
			if len(images) != 1 || images[0].Type != "Back Cover" {
				t.Errorf("images = %v, want the back cover", images)
			}
		})
	}
	t.Run("clip.m4a", func(t *testing.T) {
		path := fixture(t, "clip.m4a")
		add(t, path, 0, "a")
		add(t, path, 1, "b")
		write(t, path, Tags{Cover: &Image{Data: png("new")}})
		equal(t, "first image", imageData(t, path, 0), string(png("new")))
		equal(t, "second image", imageData(t, path, 1), string(png("b")))
	})
	t.Run("type from data", func(t *testing.T) {
		path := fixture(t, "clip.mp3")
		write(t, path, Tags{Cover: &Image{Data: png("x"), MimeType: "image/jpeg"}})
		equal(t, "type", properties(t, path).Images[0].MIMEType, "image/png")
	})
}

func TestCorruptFile(t *testing.T) {
	for _, ext := range []string{"mp3", "m4a", "flac", "ogg", "oga"} {
		contents := map[string][]byte{"text": []byte("not audio"), "empty": nil, "bad FLAC": []byte("fLaC, but not really")}
		for name, content := range contents {
			t.Run(ext+"/"+name, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "corrupt."+ext)
				writeFile(t, path, content)
				if _, err := Read(path); err == nil {
					t.Error("Read succeeded")
				}
				if err := Write(path, sampleTags(t)); err == nil {
					t.Error("Write succeeded")
				}
				if !bytes.Equal(readFile(t, path), content) {
					t.Error("the file changed")
				}
				assertOnlyFile(t, path)
			})
		}
	}
}

func TestMisnamedFile(t *testing.T) {
	clips := []string{"mp3", "m4a", "flac", "ogg"}
	for _, content := range clips {
		for _, ext := range clips {
			t.Run(content+" named "+ext, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "song."+ext)
				writeFile(t, path, readFile(t, "testdata/clip."+content))
				write(t, path, sampleTags(t))
				got, err := Read(path)
				if err != nil {
					t.Fatal(err)
				}
				equal(t, "title", *got.Title, sampleTags(t).Title)
				if got.Duration == nil || got.Artwork == nil {
					t.Errorf("duration %v, artwork %v", got.Duration, got.Artwork)
				}
				assertOnlyFile(t, path)
			})
		}
	}
}

func TestMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.mp3")
	if _, err := Read(path); !os.IsNotExist(err) {
		t.Errorf("Read: %v", err)
	}
	if err := Write(path, Tags{Title: "x"}); !os.IsNotExist(err) {
		t.Errorf("Write: %v", err)
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 0 {
		t.Errorf("left %v", entries)
	}
}

func TestExtensions(t *testing.T) {
	for ext, clip := range map[string]string{
		".MP3": "clip.mp3", ".mp4": "clip.m4a", ".m4b": "clip.m4a", ".M4P": "clip.m4a", ".Flac": "clip.flac", ".oga": "clip.ogg",
	} {
		path := filepath.Join(t.TempDir(), "song"+ext)
		writeFile(t, path, readFile(t, "testdata/"+clip))
		if err := Write(path, Tags{Title: "x"}); err != nil {
			t.Errorf("%s: %v", ext, err)
		}
	}

	path := filepath.Join(t.TempDir(), "song.wav")
	writeFile(t, path, []byte("RIFF"))
	err := Write(path, Tags{Title: "x"})
	if err == nil || err.Error() != "writing support for .wav not yet implemented" {
		t.Errorf("got %v", err)
	}
	assertOnlyFile(t, path)
}

func TestWriteKeepsMode(t *testing.T) {
	path := fixture(t, "clip.mp3")
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	write(t, path, Tags{Title: "x"})
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	equal(t, "mode", info.Mode().Perm(), os.FileMode(0o444))
}

func TestConcurrentWrites(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	for i := range 20 {
		clip := clips[i%len(clips)]
		path := filepath.Join(dir, fmt.Sprintf("%d%s", i, filepath.Ext(clip)))
		writeFile(t, path, readFile(t, "testdata/"+clip))
		tags := sampleTags(t)
		tags.Title = fmt.Sprint("Song ", i)
		wg.Go(func() {
			if err := Write(path, tags); err != nil {
				t.Error(err)
				return
			}
			got, err := Read(path)
			if err != nil || got.Title == nil || *got.Title != tags.Title || got.Artwork == nil {
				t.Errorf("%s: got %+v, %v", path, got, err)
			}
		})
	}
	wg.Wait()
}
