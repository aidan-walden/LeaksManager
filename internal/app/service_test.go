package app

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"leaks-manager/internal/library"
	"leaks-manager/internal/models"
	"leaks-manager/internal/storage"
)

func newTestService(t *testing.T) *Service {
	t.Helper()
	t.Setenv(storage.DataDirEnv, t.TempDir())
	conn, paths, err := openLibrary()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return newService(library.New(conn, paths.StaticPath), paths.StaticPath)
}

// Every exported method is callable from the page, so adding one should be deliberate.
func TestServiceExposesOnlyTheRendererAPI(t *testing.T) {
	want := []string{
		"AddCatalogSource", "CancelAppleSignIn", "CancelCatalogDownloads", "ChooseCatalogAlbum", "CleanupFiles",
		"ClearFinishedCatalogDownloads", "CreateAlbum", "CreateArtist", "CreateProducerWithAliases",
		"CreateSongsWithMetadata", "DeleteAlbum", "DeleteProducer", "DeleteSong", "GetAppleAccount",
		"GetCatalogDownloads", "GetCatalogSongs", "GetCatalogSources", "GetCatalogTab", "GetInitialData",
		"GetSongsCount", "GetSongsReadable", "PreviewCatalogSource",
		"RefreshCatalogTab", "RemoveCatalogSource", "ResolveCatalogArtists", "SetCatalogMainArtist",
		"ShowInFileExplorer", "SignInToApple", "SignOutOfApple", "StartCatalogDownloads",
		"SubmitAppleCode", "SyncSongsToAppleMusic", "UpdateAlbum", "UpdateProducerWithAliases",
		"UpdateSettings", "UpdateSong", "UploadAlbumArt", "UploadAndExtractMetadata",
		"UseAppleSecurityKey", "WriteAlbumMetadata", "WriteProducerMetadata", "WriteSongMetadata",
	}
	var got []string
	for method := range reflect.TypeFor[*Service]().Methods() {
		got = append(got, method.Name)
	}
	if !slices.Equal(got, want) {
		t.Errorf("methods = %v\nwant %v", got, want)
	}
}

func TestOpenLibraryCreatesTheDataFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new")
	t.Setenv(storage.DataDirEnv, dir)
	conn, paths, err := openLibrary()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if paths.StaticPath != dir {
		t.Errorf("StaticPath = %s, want %s", paths.StaticPath, dir)
	}
	if _, err := os.Stat(filepath.Join(dir, "uploads", "songs")); err != nil {
		t.Error(err)
	}
}

func TestOpenLibraryNamesTheFileItCannotOpen(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(storage.DataDirEnv, dir)
	dbPath := filepath.Join(dir, "local.db")
	if err := os.WriteFile(dbPath, []byte(strings.Repeat("not a database", 100)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := openLibrary(); err == nil || !strings.Contains(err.Error(), dbPath) {
		t.Errorf("err = %v, want it to name %s", err, dbPath)
	}
}

func TestShowInFileExplorer(t *testing.T) {
	s := newTestService(t)
	var revealed string
	s.reveal = func(path string) error { revealed = path; return nil }

	// Not a made-up edge case: "$" is common in artist names.
	song := filepath.Join(s.staticPath, "uploads", "songs", "A$AP Rocky.mp3")
	if err := os.WriteFile(song, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.ShowInFileExplorer("uploads/songs/A$AP Rocky.mp3"); err != nil || revealed != song {
		t.Errorf("revealed %q, err %v", revealed, err)
	}

	revealed = ""
	for _, relPath := range []string{"local.db", "../x", "uploads/../local.db", "uploads/songs/missing.mp3", ""} {
		if err := s.ShowInFileExplorer(relPath); err == nil || revealed != "" {
			t.Errorf("%q: err %v, revealed %q", relPath, err, revealed)
		}
	}
}

func post(h http.Handler, target, content string) int {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, target, strings.NewReader(content)))
	return w.Code
}

func TestStagedUploadJoinsChunks(t *testing.T) {
	var staged stagedUploads
	// Lengths that aren't multiples of three catch padding between chunks.
	for _, chunk := range []string{"a", "bcde", "", "fg"} {
		if code := post(&staged, stagedUploadsPrefix+"one", chunk); code != http.StatusNoContent {
			t.Fatalf("status %d", code)
		}
	}
	post(&staged, stagedUploadsPrefix+"two", "other")

	data, err := staged.take("one")
	if want := base64.StdEncoding.EncodeToString([]byte("abcdefg")); err != nil || data != want {
		t.Errorf("take = %q, %v, want %q", data, err, want)
	}
	if _, err := staged.take("one"); err == nil {
		t.Error("an upload can be taken twice")
	}
}

func TestStagedUploadRefusesBadRequests(t *testing.T) {
	var staged stagedUploads
	if code := post(&staged, stagedUploadsPrefix, "x"); code != http.StatusBadRequest {
		t.Errorf("no ID: status %d", code)
	}
	if code := post(&staged, stagedUploadsPrefix+"big", strings.Repeat("x", maxChunkBytes+1)); code != http.StatusBadRequest {
		t.Errorf("oversized chunk: status %d", code)
	}
	if res := do(&staged, http.MethodGet, stagedUploadsPrefix+"one", nil); res.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET: status %d", res.StatusCode)
	}
}

func TestUploadAndExtractNamesTheFileThatIsMissing(t *testing.T) {
	s := newTestService(t)
	_, err := s.UploadAndExtractMetadata(context.Background(), []StagedUpload{{Filename: "a.mp3", UploadID: "nope"}}, nil)
	if err == nil || !strings.Contains(err.Error(), "a.mp3") {
		t.Errorf("err = %v", err)
	}
}

func TestFailedImportDropsEveryStagedFile(t *testing.T) {
	s := newTestService(t)
	post(&s.staged, stagedUploadsPrefix+"one", "x")
	post(&s.staged, stagedUploadsPrefix+"three", "x")
	files := []StagedUpload{{"a.mp3", "one"}, {"b.mp3", "missing"}, {"c.mp3", "three"}}
	if _, err := s.UploadAndExtractMetadata(context.Background(), files, nil); err == nil {
		t.Fatal("no error for a missing file")
	}
	if n := len(s.staged.files); n != 0 {
		t.Errorf("%d uploads are still held", n)
	}
}

func TestStagedUploadCanBeDiscarded(t *testing.T) {
	var staged stagedUploads
	post(&staged, stagedUploadsPrefix+"one", "x")
	if res := do(&staged, http.MethodDelete, stagedUploadsPrefix+"one", nil); res.StatusCode != http.StatusNoContent {
		t.Errorf("status %d", res.StatusCode)
	}
	if _, err := staged.take("one"); err == nil {
		t.Error("the upload is still held")
	}
}

func TestOnlyOneSyncRunsAtATime(t *testing.T) {
	s := newTestService(t)
	s.syncing.Lock()
	if _, err := s.SyncSongsToAppleMusic(context.Background()); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Errorf("err = %v", err)
	}
}

func TestArtworkStaysInGoBetweenImportSteps(t *testing.T) {
	s := newTestService(t)
	ctx := context.Background()
	song, err := os.ReadFile("../metadata/testdata/app-tagged.mp3")
	if err != nil {
		t.Fatal(err)
	}
	extract := func() models.SongImportDraft {
		t.Helper()
		post(&s.staged, stagedUploadsPrefix+"one", string(song))
		result, err := s.UploadAndExtractMetadata(ctx, []StagedUpload{{"a.mp3", "one"}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		draft := result.FilesData[0]
		if art := draft.Metadata.Artwork; art == nil || art.Data != "" || art.MimeType == "" {
			t.Fatalf("artwork sent to the renderer: %+v", art)
		}
		return draft
	}

	draft := extract()
	mapping := map[string]*int64{}
	for _, name := range draft.ParsedArtists {
		mapping[name] = nil
	}
	songs, err := s.CreateSongsWithMetadata(ctx, models.CreateSongsWithMetadataInput{
		FilesData: []models.SongImportDraft{draft}, ArtistMapping: mapping, UseEmbeddedArtwork: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if songs[0].ArtworkPath == nil {
		t.Fatal("the song has no artwork")
	}
	if info, err := os.Stat(filepath.Join(s.staticPath, *songs[0].ArtworkPath)); err != nil || info.Size() == 0 {
		t.Errorf("saved artwork: %v, %v", info, err)
	}
	if _, ok := s.artwork.Load(draft.Filepath); ok {
		t.Error("artwork of a finished import is still held")
	}

	cancelled := extract()
	s.CleanupFiles([]string{cancelled.Filepath})
	if _, ok := s.artwork.Load(cancelled.Filepath); ok {
		t.Error("artwork of a cancelled import is still held")
	}
}
