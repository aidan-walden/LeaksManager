package library

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"leaks-manager/internal/metadata"
	"leaks-manager/internal/models"
)

// files lists the uploads in a category.
func (f fixture) files(category string) []string {
	f.t.Helper()
	entries, err := os.ReadDir(f.fullPath("uploads/" + category))
	noErr(f.t, err)
	names := []string{}
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func (f fixture) artistNames() []string {
	f.t.Helper()
	artists, err := getArtists(f.ctx, f.db)
	noErr(f.t, err)
	names := []string{}
	for _, a := range artists {
		names = append(names, a.Name)
	}
	return names
}

func fileUpload(name string, data []byte) models.FileUpload {
	return models.FileUpload{Filename: name, Base64Data: base64.StdEncoding.EncodeToString(data)}
}

// tagged returns a clip upload that carries the given tags.
func tagged(t *testing.T, name string, tags metadata.Tags) models.FileUpload {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	noErr(t, os.WriteFile(path, testdata(t, "clip"+filepath.Ext(name)), 0o644))
	noErr(t, metadata.Write(path, tags))
	data, err := os.ReadFile(path)
	return fileUpload(name, must(t, data, err))
}

func (f fixture) extract(albumID *int64, files ...models.FileUpload) models.UploadAndExtractResult {
	f.t.Helper()
	result, err := f.UploadAndExtractMetadata(f.ctx, files, albumID)
	return must(f.t, result, err)
}

func (f fixture) create(in models.CreateSongsWithMetadataInput) []models.Song {
	f.t.Helper()
	songs, err := f.CreateSongsWithMetadata(f.ctx, in)
	noErr(f.t, err)
	if songs == nil {
		f.t.Error("songs is nil")
	}
	return songs
}

// draft returns a draft whose audio file exists.
func (f fixture) draft(name string, artists ...string) models.SongImportDraft {
	f.t.Helper()
	return models.SongImportDraft{OriginalFilename: name, ParsedArtists: artists,
		Filepath: f.upload("clip.mp3", "uploads/songs/"+name)}
}

func TestExtractKeepsUnreadableFiles(t *testing.T) {
	f := newFixture(t)
	result := f.extract(nil, fileUpload("demo.txt", []byte("not audio metadata")))
	draft := result.FilesData[0]
	equal(t, "result", result, models.UploadAndExtractResult{
		FilesData:       []models.SongImportDraft{{OriginalFilename: "demo.txt", Filepath: draft.Filepath, ParsedArtists: []string{}}},
		UnmappedArtists: []string{},
	})
	data, err := os.ReadFile(f.fullPath(draft.Filepath))
	equal(t, "saved file", string(must(t, data, err)), "not audio metadata")

	equal(t, "no files", f.extract(nil),
		models.UploadAndExtractResult{FilesData: []models.SongImportDraft{}, UnmappedArtists: []string{}})
}

func TestExtractFlagsUnknownArtistsAndLinksAlbums(t *testing.T) {
	f := newFixture(t)
	known := f.artist("Known Artist")
	album := f.album("Known Album", known)
	files := []models.FileUpload{
		tagged(t, "0.mp3", metadata.Tags{Artist: "known artist", Album: "KNOWN ALBUM",
			Cover: &metadata.Image{Data: testdata(t, "cover.png"), MimeType: "image/png"}}),
		tagged(t, "1.mp3", metadata.Tags{Artist: "Zed, Known Artist & Abe", Album: "Other Album"}),
		tagged(t, "2.mp3", metadata.Tags{Artist: "Abe feat. New"}),
	}

	result := f.extract(nil, files...)
	equal(t, "unmapped", result.UnmappedArtists, []string{"Zed", "Abe", "New"})
	equal(t, "files with artwork", result.FilesWithArtwork, 1)
	var flags []bool
	var albums []*int64
	for _, d := range result.FilesData {
		flags = append(flags, d.HasUnmappedArtists)
		albums = append(albums, d.AlbumID)
	}
	equal(t, "flags", flags, []bool{false, true, true})
	equal(t, "albums", albums, []*int64{&album, nil, nil})

	selected := f.album("Selected", known)
	equal(t, "album when one was selected", f.extract(&selected, files[0]).FilesData[0].AlbumID, (*int64)(nil))
}

func TestExtractDeletesSavedFilesOnError(t *testing.T) {
	f := newFixture(t)
	good := fileUpload("good.mp3", testdata(t, "clip.mp3"))
	for _, bad := range []models.FileUpload{{Filename: "bad.mp3", Base64Data: "%"}, {Filename: "a/b.mp3"}} {
		if _, err := f.UploadAndExtractMetadata(f.ctx, []models.FileUpload{good, good, bad}, nil); err == nil {
			t.Errorf("no error for %+v", bad)
		}
		equal(t, "files", f.files("songs"), []string{})
	}
}

func TestCreateSongsInheritsFromAlbum(t *testing.T) {
	f := newFixture(t)
	existing := f.artist("Existing Artist")
	album, other := f.album("Inherited", existing), f.album("Other", f.artist("Other Artist"))
	f.exec(`UPDATE albums SET artwork_path = 'uploads/artwork/' || name || '.jpg'`)
	producer := f.producer("Metro")

	first := f.draft("first metro.mp3", "Existing Artist", "New Artist")
	first.Metadata = models.ExtractedMetadata{Title: ptr("Imported"), Genre: ptr("Rap"), Year: ptr(2024),
		TrackNumber: ptr(2), Duration: ptr(184.5)}
	first.AlbumID = &album
	second := f.draft("second.mp3")
	second.Metadata = models.ExtractedMetadata{Title: ptr(""), Genre: ptr(""), Year: ptr(0), TrackNumber: ptr(-1), Duration: ptr(0.0)}
	second.AlbumID = &other

	// The tag writes fail because the artwork is missing, but the songs stay.
	songs := f.create(models.CreateSongsWithMetadataInput{FilesData: []models.SongImportDraft{first, second},
		ArtistMapping: map[string]*int64{"New Artist": nil}})
	got := f.readable(songs[0].ID)
	equal(t, "first artist", got.Artist, "Existing Artist, New Artist")
	equal(t, "first producer", got.Producers[0].ID, producer)
	equal(t, "first", songs[0], models.Song{ID: songs[0].ID, Name: "Imported", AlbumID: &album,
		ArtworkPath: ptr("uploads/artwork/Inherited.jpg"), Genre: ptr("Rap"), Year: ptr(2024), TrackNumber: ptr(2),
		Duration: ptr(184.5), Filepath: first.Filepath, CreatedAt: songs[0].CreatedAt, UpdatedAt: songs[0].UpdatedAt})
	equal(t, "second artist", f.readable(songs[1].ID).Artist, "Other Artist")
	equal(t, "second", songs[1], models.Song{ID: songs[1].ID, Name: "second.mp3", AlbumID: &other,
		ArtworkPath: ptr("uploads/artwork/Other.jpg"), Filepath: second.Filepath,
		CreatedAt: songs[1].CreatedAt, UpdatedAt: songs[1].UpdatedAt})

	// An album chosen for the whole import wins over the one in a draft.
	third := f.draft("third.mp3")
	third.AlbumID = &other
	songs = f.create(models.CreateSongsWithMetadataInput{FilesData: []models.SongImportDraft{third}, AlbumID: &album})
	equal(t, "third album", songs[0].AlbumID, &album)
}

func TestCreateSongsCanClearTrackNumbers(t *testing.T) {
	f := newFixture(t)
	_, err := f.UpdateSettings(f.ctx, models.UpdateSettingsInput{ClearTrackNumberOnUpload: ptr(true)})
	noErr(t, err)
	draft := f.draft("a.mp3")
	draft.Metadata.TrackNumber = ptr(4)
	songs := f.create(models.CreateSongsWithMetadataInput{FilesData: []models.SongImportDraft{draft}})
	equal(t, "track number", songs[0].TrackNumber, (*int)(nil))
}

func TestCreateSongsCreatesEachArtistOnce(t *testing.T) {
	f := newFixture(t)
	existing := f.artist("Existing")
	songs := f.create(models.CreateSongsWithMetadataInput{
		FilesData: []models.SongImportDraft{
			f.draft("0.mp3", "Zed", "Drake", "Unknown"),
			f.draft("1.mp3", "drake", "EXISTING", "Alias", "Drake", "existing"),
		},
		ArtistMapping: map[string]*int64{"b": nil, "a": nil, "Drake": nil, "drake": nil, "Zed": nil, "EXISTING": nil, "Alias": &existing},
	})
	equal(t, "artists", f.artistNames(), []string{"Existing", "Zed", "Drake", "a", "b"})
	equal(t, "first song", f.readable(songs[0].ID).Artist, "Zed, Drake")
	equal(t, "second song", f.readable(songs[1].ID).Artist, "Drake, Existing")
}

func TestCreateSongsSkipsFailures(t *testing.T) {
	f := newFixture(t)
	artwork := &models.ArtworkData{Data: base64.StdEncoding.EncodeToString(testdata(t, "cover.png")), MimeType: "image/png"}
	bad, good, unreadable := f.draft("bad.mp3", "Nobody"), f.draft("good.mp3"), f.draft("text.txt")
	bad.Metadata.Artwork, good.Metadata.Artwork = artwork, artwork
	unreadable.Metadata.Artwork = &models.ArtworkData{Data: "%"}

	songs := f.create(models.CreateSongsWithMetadataInput{
		FilesData:          []models.SongImportDraft{bad, good, unreadable},
		ArtistMapping:      map[string]*int64{"Nobody": ptr(int64(999))},
		UseEmbeddedArtwork: true,
	})
	equal(t, "songs", len(songs), 2)
	equal(t, "names", []string{songs[0].Name, songs[1].Name}, []string{"good.mp3", "text.txt"})
	equal(t, "song files", f.files("songs"), []string{"good.mp3", "text.txt"})
	equal(t, "artwork", f.files("artwork"), []string{strings.TrimPrefix(*songs[0].ArtworkPath, "uploads/artwork/")})
	equal(t, "unsaved artwork", songs[1].ArtworkPath, (*string)(nil))
	if f.read(good.Filepath).Artwork == nil {
		t.Error("the artwork was not written to the file")
	}
}

func TestCreateSongsRejectsUntrustedPaths(t *testing.T) {
	f := newFixture(t)
	f.upload("cover.png", "uploads/artwork/keep.png")
	f.upload("clip.mp3", "outside.mp3")
	owner := f.song(models.CreateSongInput{Name: "Owner", Filepath: f.upload("clip.mp3", "uploads/songs/owned.mp3")})
	// Some old rows store their path with a leading slash.
	f.exec(`UPDATE songs SET filepath = '/' || filepath`)

	var drafts []models.SongImportDraft
	for _, path := range []string{"", "outside.mp3", "local.db", "../x.mp3", "uploads/songs", "uploads/artwork/keep.png",
		"uploads/songs/../artwork/keep.png", "uploads/songs/../../outside.mp3", "uploads/songs/./owned.mp3"} {
		// The unknown artist would make the import fail and delete the file.
		drafts = append(drafts, models.SongImportDraft{Filepath: path, OriginalFilename: path, ParsedArtists: []string{"X"}})
	}
	songs := f.create(models.CreateSongsWithMetadataInput{FilesData: drafts, ArtistMapping: map[string]*int64{"X": ptr(int64(999))}})
	equal(t, "songs", songs, []models.Song{})
	for _, path := range []string{"outside.mp3", "local.db", "uploads/artwork/keep.png", f.readable(owner).Filepath} {
		if _, err := os.Stat(f.fullPath(path)); err != nil {
			t.Error(err)
		}
	}

	f.upload("clip.mp3", "uploads/songs/new.mp3")
	songs = f.create(models.CreateSongsWithMetadataInput{
		FilesData: []models.SongImportDraft{{Filepath: `/uploads\songs/../songs/new.mp3`, OriginalFilename: "new"}}})
	equal(t, "stored path", songs[0].Filepath, "uploads/songs/new.mp3")
}

func TestCancelledImportDeletesUploads(t *testing.T) {
	f := newFixture(t)
	draft := f.draft("a.mp3")
	ctx, cancel := context.WithCancel(f.ctx)
	cancel()
	if _, err := f.importSong(ctx, draft, nil, nil); err == nil {
		t.Error("no error")
	}
	equal(t, "files", f.files("songs"), []string{})
}

func TestImportEditDeleteRoundTrip(t *testing.T) {
	for _, ext := range []string{".mp3", ".m4a", ".flac", ".ogg"} {
		t.Run(ext, func(t *testing.T) {
			f := newFixture(t)
			staged := f.extract(nil, tagged(t, "leak metro"+ext, metadata.Tags{Title: "Demo", Artist: "Drake, drake",
				Year: 2020, Cover: &metadata.Image{Data: testdata(t, "cover.png"), MimeType: "image/png"}}))
			equal(t, "unmapped", staged.UnmappedArtists, []string{"Drake", "drake"})
			f.producer("Metro")

			songs := f.create(models.CreateSongsWithMetadataInput{FilesData: staged.FilesData, UseEmbeddedArtwork: true,
				ArtistMapping: map[string]*int64{"Drake": nil, "drake": nil}})
			equal(t, "songs", len(songs), 1)
			id, path := songs[0].ID, songs[0].Filepath
			equal(t, "imported artist", *f.read(path).Artist, "Drake")

			edited, err := f.UpdateSong(f.ctx, models.UpdateSongInput{ID: id, Name: ptr("Final"), AlbumName: ptr("Album"), TrackNumber: ptr(3)})
			noErr(t, err)
			f.exec(`UPDATE albums SET genre = 'Rap'`)
			noErr(t, f.WriteSongTags(f.ctx, id))
			meta := f.read(path)
			equal(t, "edited", []any{*meta.Title, *meta.Album, *meta.Genre, *meta.TrackNumber}, []any{"Final", "Album", "Rap", 3})

			result, err := f.DeleteAlbum(f.ctx, *edited.AlbumID)
			equal(t, "delete", must(t, result, err), models.BatchResult{})
			// The song has its own copy of the artwork, so that survives.
			equal(t, "final tags", f.read(path), models.ExtractedMetadata{Title: ptr("Final"), Artist: ptr("Drake"),
				Year: ptr(2020), Duration: meta.Duration, Artwork: staged.FilesData[0].Metadata.Artwork})
		})
	}
}
