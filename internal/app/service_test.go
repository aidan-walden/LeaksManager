package app

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SyngUp/amcore-hiro-go/cloudlibrary"

	"leaks-manager/internal/applemusic"
	"leaks-manager/internal/catalog"
	"leaks-manager/internal/icloudsync"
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
	lib := library.New(conn, paths.StaticPath)
	service := newService(lib, paths.StaticPath)
	service.catalog = catalog.New(conn, lib, paths.StaticPath, nil, nil)
	return service
}

// Every exported method is callable from the page, so adding one should be deliberate.
func TestServiceExposesOnlyTheRendererAPI(t *testing.T) {
	want := []string{
		"AddCatalogSource", "ApplyUpgrades", "CancelAppleSignIn", "CancelCatalogDownloads", "CancelUpgradeCheck",
		"ChooseCatalogAlbum", "CleanupFiles", "ClearFinishedCatalogDownloads", "ContinueUpgradeCheck", "CreateAlbum",
		"CreateArtist", "CreateProducerWithAliases", "CreateSongsWithMetadata", "DecideUpgradesLater", "DeleteAlbum", "DeleteProducer",
		"DeleteReplacedFiles", "DeleteSong", "DismissUpgrades", "GetAppleAccount", "GetCatalogDownloads",
		"GetCatalogSongs", "GetCatalogSources", "GetCatalogTab", "GetICloudSync", "GetInitialData", "GetSongsCount",
		"GetSongsReadable", "GetUpgradeCandidates", "GetUpgrades", "PreviewCatalogSource", "RefreshCatalogTab", "RemoveCatalogSource",
		"ResolveCatalogArtists", "SetCatalogMainArtist", "SetICloudSync", "ShowInFileExplorer", "SignInToApple",
		"SignOutOfApple", "StartCatalogDownloads", "StartUpgradeCheck", "StartUpgradeCheckOf", "SubmitAppleCode", "SyncSongsToAppleMusic",
		"UndoUpgrade", "UpdateAlbum", "UpdateProducerWithAliases", "UpdateSettings", "UpdateSong", "UploadAlbumArt",
		"UploadAndExtractMetadata", "UploadSongAgain", "UseAppleSecurityKey", "UseFileForUpgrade",
		"WriteAlbumMetadata", "WriteProducerMetadata", "WriteSongMetadata",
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

// busyRemote is an iCloud library that never answers.
type busyRemote struct {
	icloudsync.Remote
	active *atomic.Int32
}

func (busyRemote) Account() string { return "a" }

func (r busyRemote) Revision(ctx context.Context) (uint32, error) {
	r.active.Add(1)
	defer r.active.Add(-1)
	<-ctx.Done()
	return 0, ctx.Err()
}

func TestAPushInterruptsTheICloudSync(t *testing.T) {
	s := newTestService(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	method := models.UnofficialSDK
	if _, err := s.UpdateSettings(ctx, models.UpdateSettingsInput{AppleMusicMethod: &method, ImportToAppleMusic: new(true)}); err != nil {
		t.Fatal(err)
	}
	var active atomic.Int32
	s.icloudSync.Account = func() (string, error) { return "a", nil }
	s.icloudSync.Open = func() (icloudsync.Remote, error) { return busyRemote{active: &active}, nil }
	s.icloudSync.Start()
	defer s.icloudSync.Close()
	if status, err := s.SetICloudSync(ctx, true); err != nil || !status.Enabled {
		t.Fatalf("status = %+v, %v", status, err)
	}
	waitUntilActive := func() {
		t.Helper()
		for active.Load() == 0 {
			if ctx.Err() != nil {
				t.Fatal("the sync isn't running")
			}
			time.Sleep(time.Millisecond)
		}
	}
	waitUntilActive()

	pushed := false
	refused := errors.New("stop here")
	s.syncer.OpenCloud = func(context.Context) (applemusic.CloudLibrary, error) {
		pushed = true
		time.Sleep(20 * time.Millisecond)
		if active.Load() != 0 {
			t.Error("both syncs run at once")
		}
		return nil, refused
	}
	if _, err := s.SyncSongsToAppleMusic(ctx); !errors.Is(err, refused) || !pushed {
		t.Errorf("push: %v", err)
	}
	waitUntilActive() // It goes on by itself, even after a push that failed.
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

func TestDeleteSongDeletesItsUpgrade(t *testing.T) {
	fake := newFakeApple("a")
	fake.add(cloudlibrary.TrackItem{Title: "Song", Artist: "Artist"})
	s := newSyncedApp(t, fake)
	file := filepath.Join(s.staticPath, "uploads", "catalog", "upgrade-1.mp3")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSong(t.Context(), s.song("Song").ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("the download is still there: %v", err)
	}
}
