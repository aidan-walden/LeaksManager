package applemusic

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"leaks-manager/internal/icloud"
	"leaks-manager/internal/metadata"
	"leaks-manager/internal/models"
)

var errTimeout = errors.New("osascript: exit status 1: AppleEvent timed out. (-1712)")

// fake is both the Library and the Runner, so that calls records their relative order.
type fake struct {
	Replacements
	importOff bool
	method    models.AppleMusicMethod
	songs     []*models.SongReadable // nil at index i means song i+1 is missing
	album     string
	errs      map[string]error  // by call name
	out       map[string]string // stdout by call name
	calls     []string
	argv      map[string][]string // the script's own arguments, by call name
	scripts   map[string]string
	marked    map[int64]string
	uploaded  map[int64]string
	pushes    map[int64]models.ICloudPush
	onCall    func(call string) error
}

func (f *fake) call(name string) error {
	f.calls = append(f.calls, name)
	if f.onCall != nil {
		if err := f.onCall(name); err != nil {
			return err
		}
	}
	return f.errs[name]
}

// Without replacements. Package app tests those.

func (f *fake) RefreshICloudReplacements(context.Context, string, []models.ICloudTrack) error {
	return nil
}

func (f *fake) ICloudReplacements(context.Context, string, int64) ([]models.ICloudReplacement, error) {
	return nil, nil
}

func (f *fake) ICloudVersions(context.Context, string) (active, givenUp []models.ICloudNewVersion, err error) {
	return nil, nil, nil
}

func (f *fake) LastICloudUpload(context.Context, string, int64) (*time.Time, error) { return nil, nil }

func (f *fake) FailICloudUpload(context.Context, string, int64) error { return f.call("upload failed") }

func (f *fake) GetSettings(context.Context) (models.Settings, error) {
	return models.Settings{ImportToAppleMusic: !f.importOff, AppleMusicMethod: f.method}, f.errs["settings"]
}

func (f *fake) UnsyncedSongIDs(context.Context) ([]int64, error) {
	var ids []int64
	for i := range f.songs {
		ids = append(ids, int64(i+1))
	}
	return ids, f.errs["ids"]
}

func (f *fake) GetSongReadable(_ context.Context, id int64) (*models.SongReadable, error) {
	return f.songs[id-1], f.errs["load"]
}

func (f *fake) EffectiveAlbumName(context.Context, models.SongReadable) (string, error) {
	return f.album, f.errs["album"]
}

func (f *fake) WriteSongTags(context.Context, int64) error { return f.call("tags") }

func (f *fake) MarkSongSynced(ctx context.Context, id int64, trackID string, _ int64) error {
	if err := errors.Join(f.call("mark"), ctx.Err()); err != nil {
		return err
	}
	f.marked[id] = trackID
	return nil
}

func (f *fake) SongTags(context.Context, int64) (metadata.Tags, string, error) {
	return metadata.Tags{Title: "Song"}, "/static/song.mp3", nil
}

func (f *fake) RefreshICloudTracks(_ context.Context, _ string, tracks []models.ICloudTrack) error {
	return f.call(fmt.Sprintf("refresh %d", len(tracks)))
}

func (f *fake) PrepareICloudPush(_ context.Context, _ string, id int64) (models.ICloudPush, error) {
	push := f.pushes[id]
	push.File = "song.mp3"
	return push, f.call("prepare")
}

func (f *fake) MarkSongUploaded(_ context.Context, _ string, id int64, track models.ICloudTrack, push models.ICloudPush) error {
	push.File = ""
	if !reflect.DeepEqual(push, f.pushes[id]) {
		return fmt.Errorf("another push: %+v", push)
	}
	f.uploaded[id] = track.ID
	return f.call("upload mark")
}

func (f *fake) StartICloudUpload(_ context.Context, _ string, _ int64, _ models.ICloudPush, tracks []models.ICloudTrack, _ time.Time) error {
	return f.call(fmt.Sprintf("start upload %d", len(tracks)))
}

func (f *fake) MissICloudSong(_ context.Context, account, trackID string) error {
	return f.call("missing " + account + " " + trackID)
}

func (f *fake) run(_ context.Context, name string, args ...string) (string, error) {
	step := name
	if name == "osascript" {
		if len(args) < 3 || args[0] != "-e" || args[2] != "--" {
			return "", fmt.Errorf("unexpected osascript arguments %q", args)
		}
		script := args[1]
		switch {
		case strings.Contains(script, `return "true"`):
			step = "verify"
		case strings.Contains(script, `playlist "Library"`):
			step = "find"
		case strings.Contains(script, "set newTrack to add"):
			step = "add"
		default:
			step = "update"
		}
		f.scripts[step], f.argv[step] = script, args[3:]
	} else {
		step = strings.Join(append([]string{name}, args...), " ")
	}
	err := f.call(step)
	return f.out[step] + "\n", err
}

func newFake(songs ...*models.SongReadable) *fake {
	return &fake{
		songs:    songs,
		errs:     map[string]error{},
		out:      map[string]string{"verify": "false", "add": "NEWID"},
		argv:     map[string][]string{},
		scripts:  map[string]string{},
		marked:   map[int64]string{},
		uploaded: map[int64]string{},
	}
}

func (f *fake) syncer() *Syncer {
	return &Syncer{
		Library:    f,
		StaticPath: "/static",
		ConfirmOpen: func(context.Context) (bool, error) {
			return true, f.call("confirm")
		},
		Run:       f.run,
		GOOS:      "darwin",
		pollDelay: time.Nanosecond,
	}
}

func newSong(id int64, trackID string) *models.SongReadable {
	song := &models.SongReadable{Artist: "Artist"}
	song.ID, song.Name, song.Filepath = id, "Song", "uploads/songs/song.mp3"
	if trackID != "" {
		song.AppleMusicID = &trackID
	}
	return song
}

func mustSync(t *testing.T, f *fake) models.SyncResult {
	t.Helper()
	result, err := f.syncer().Sync(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func wantEqual[T any](t *testing.T, what string, got, want T) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n got %+v\nwant %+v", what, got, want)
	}
}

func wantError(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || err.Error() != want {
		t.Errorf("got error %v, want %q", err, want)
	}
}

const pgrep, openMusic = "pgrep -x Music", "open -a Music"

func TestSyncFailsOffMacOS(t *testing.T) {
	f := newFake(newSong(1, ""))
	s := f.syncer()
	s.GOOS = "linux"
	result, err := s.Sync(t.Context())
	wantError(t, err, "AppleScript sync is only available on macOS")
	if result.Results == nil {
		t.Error("Results is nil")
	}
	wantEqual(t, "calls", f.calls, nil)
}

type fakeCloud struct {
	Replacer // not called without a replacement
	pushed   []icloud.Song
	err      error
}

func (c *fakeCloud) Account() string { return "a" }

func (c *fakeCloud) Tracks() []models.ICloudTrack { return make([]models.ICloudTrack, 3) }

func (c *fakeCloud) Track(string) *models.ICloudTrack { return nil }

func (c *fakeCloud) Refresh(context.Context) error { return nil }

func (c *fakeCloud) RefreshOlder(context.Context, time.Duration) error { return nil }

func (c *fakeCloud) Push(_ context.Context, song icloud.Song) (models.ICloudTrack, bool, error) {
	if song.ID == "" {
		if err := song.BeforeUpload(); err != nil {
			return models.ICloudTrack{}, false, err
		}
	}
	song.BeforeUpload, song.Taken = nil, nil // so that songs can be compared
	c.pushed = append(c.pushed, song)
	return models.ICloudTrack{ID: "i.1"}, song.ID == "", c.err
}

func TestUnofficialSDKUploadsWithoutTheMusicApp(t *testing.T) {
	f := newFake(newSong(1, "MUSICAPP"), newSong(2, ""))
	edit := &models.ICloudEdit{Title: new("Song")}
	f.pushes = map[int64]models.ICloudPush{2: {ID: "i.old", Known: true, Edit: edit, ChangeCount: 4}}
	f.method = models.UnofficialSDK
	var cloud fakeCloud
	s := f.syncer()
	s.GOOS = "linux"
	s.OpenCloud = func(context.Context) (CloudLibrary, error) { return &cloud, nil }
	result, err := s.Sync(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	wantEqual(t, "added", result.AddedCount, 1)
	wantEqual(t, "updated", result.UpdatedCount, 1)
	wantEqual(t, "calls", f.calls, []string{"refresh 3", "tags", "prepare", "start upload 3", "upload mark", "tags", "prepare", "upload mark"})
	wantEqual(t, "uploaded", f.uploaded, map[int64]string{1: "i.1", 2: "i.1"})
	tags := metadata.Tags{Title: "Song"}
	wantEqual(t, "pushed", cloud.pushed, []icloud.Song{
		{InMusicApp: true, Path: "/static/song.mp3", Tags: tags},
		{ID: "i.old", Known: true, Edit: edit, Path: "/static/song.mp3", Tags: tags},
	})
}

func TestUnofficialSDKFailures(t *testing.T) {
	boom := errors.New("boom")
	f := newFake(newSong(1, ""))
	f.method = models.UnofficialSDK
	s := f.syncer()
	s.OpenCloud = func(context.Context) (CloudLibrary, error) { return nil, boom }
	_, err := s.Sync(t.Context())
	wantError(t, err, "boom")

	s.OpenCloud = func(context.Context) (CloudLibrary, error) { return &fakeCloud{err: boom}, nil }
	result, err := s.Sync(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	wantEqual(t, "message", result.Results[0].ErrorMessage, "Failed to upload: boom")
	wantEqual(t, "uploaded", len(f.uploaded), 0)

	f.pushes = map[int64]models.ICloudPush{1: {ID: "i.old", Known: true}}
	f.calls = nil
	s.OpenCloud = func(context.Context) (CloudLibrary, error) { return &fakeCloud{err: icloud.ErrMissing}, nil }
	if result, err = s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	wantEqual(t, "message", result.Results[0].ErrorMessage, icloud.ErrMissing.Error())
	wantEqual(t, "calls", f.calls, []string{"refresh 3", "tags", "prepare", "missing a i.old"})
}

func TestSyncDoesNothingWhenImportIsOff(t *testing.T) {
	f := newFake(newSong(1, ""))
	f.importOff = true
	result := mustSync(t, f)
	if result.CompletedAt == 0 {
		t.Error("CompletedAt is not set")
	}
	result.CompletedAt = 0
	wantEqual(t, "result", result, models.SyncResult{Results: []models.SyncItemResult{}})
	wantEqual(t, "calls", f.calls, nil)
}

func TestSyncReturnsLibraryErrors(t *testing.T) {
	for _, step := range []string{"settings", "ids"} {
		f := newFake(newSong(1, ""))
		f.errs[step] = errors.New("db is locked")
		result, err := f.syncer().Sync(t.Context())
		wantError(t, err, "db is locked")
		if result.Results == nil {
			t.Error("Results is nil")
		}
	}
}

func TestSyncOpensMusic(t *testing.T) {
	f := newFake()
	checks := 0
	f.onCall = func(call string) error {
		if call == pgrep {
			if checks++; checks < 4 {
				return errors.New("exit status 1")
			}
		}
		return nil
	}
	mustSync(t, f)
	wantEqual(t, "calls", f.calls, []string{pgrep, "confirm", openMusic, pgrep, pgrep, pgrep})
}

func TestSyncFailsWhenMusicStaysClosed(t *testing.T) {
	closed := errors.New("exit status 1")

	t.Run("refused", func(t *testing.T) {
		f := newFake()
		f.errs[pgrep] = closed
		s := f.syncer()
		s.ConfirmOpen = func(context.Context) (bool, error) { return false, nil }
		_, err := s.Sync(t.Context())
		wantError(t, err, "Apple Music must be open to continue")
		wantEqual(t, "calls", f.calls, []string{pgrep})
	})
	t.Run("prompt fails", func(t *testing.T) {
		f := newFake()
		f.errs[pgrep], f.errs["confirm"] = closed, errors.New("no window")
		_, err := f.syncer().Sync(t.Context())
		wantError(t, err, "no window")
	})
	t.Run("open fails", func(t *testing.T) {
		f := newFake()
		f.errs[pgrep], f.errs[openMusic] = closed, errors.New("no such app")
		_, err := f.syncer().Sync(t.Context())
		wantError(t, err, "failed to open Apple Music: no such app")
	})
	t.Run("never starts", func(t *testing.T) {
		f := newFake()
		f.errs[pgrep] = closed
		_, err := f.syncer().Sync(t.Context())
		wantError(t, err, "Apple Music did not finish opening")
		wantEqual(t, "number of calls", len(f.calls), 3+openAttempts)
	})
}

func TestSyncStopsPollingWhenCancelled(t *testing.T) {
	f := newFake()
	f.errs[pgrep] = errors.New("exit status 1")
	s := f.syncer()
	s.pollDelay = time.Hour
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := s.Sync(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got error %v, want DeadlineExceeded", err)
	}
	wantEqual(t, "calls", f.calls, []string{pgrep, "confirm", openMusic, pgrep})
}

func TestSyncDoesNotPromptWhenCancelledDuringCheck(t *testing.T) {
	f := newFake()
	ctx, cancel := context.WithCancel(t.Context())
	f.onCall = func(string) error {
		cancel()
		return errors.New("signal: killed")
	}
	if _, err := f.syncer().Sync(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("got error %v, want Canceled", err)
	}
	wantEqual(t, "calls", f.calls, []string{pgrep})
}

func TestSyncChoosesBetweenUpdateAndAdd(t *testing.T) {
	for _, tt := range []struct {
		name, savedID, verify, find string
		wantStatus                  models.SyncStatus
		wantID                      string
		wantCalls                   []string
	}{
		{"saved ID exists", "OLDID", "true", "", models.SyncUpdated, "OLDID", []string{"verify", "update"}},
		{"found by name", "OLDID", "false", "FOUND", models.SyncUpdated, "FOUND", []string{"verify", "find", "update"}},
		{"no saved ID", "", "", "FOUND", models.SyncUpdated, "FOUND", []string{"find", "update"}},
		{"missing", "OLDID", "false", "", models.SyncAdded, "NEWID", []string{"verify", "find", "add"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFake(newSong(1, tt.savedID))
			f.out["verify"], f.out["find"] = tt.verify, tt.find
			result := mustSync(t, f)
			wantEqual(t, "results", result.Results, []models.SyncItemResult{
				{SongID: 1, SongName: "Song", Status: tt.wantStatus, AppleMusicID: tt.wantID},
			})
			wantEqual(t, "calls", f.calls, slices.Concat([]string{pgrep, "tags"}, tt.wantCalls, []string{"mark"}))
			wantEqual(t, "marked", f.marked, map[int64]string{1: tt.wantID})
		})
	}
}

func TestSyncRecordsFailedStep(t *testing.T) {
	boom := errors.New("boom")
	for _, tt := range []struct {
		name     string
		setup    func(*fake)
		want     string
		wantID   string
		lastCall string
	}{
		{"load", func(f *fake) { f.errs["load"] = boom }, "Failed to load song details: boom", "", pgrep},
		{"tags", func(f *fake) { f.errs["tags"] = boom }, "Failed to write source metadata: boom", "", "tags"},
		{"verify", func(f *fake) { f.errs["verify"] = errTimeout }, "Failed to look up track: " + errTimeout.Error(), "", "verify"},
		{"verify output", func(f *fake) { f.out["verify"] = "" }, `Failed to look up track: unexpected track lookup output ""`, "", "verify"},
		{"find", func(f *fake) { f.errs["find"] = errTimeout }, "Failed to look up track: " + errTimeout.Error(), "", "find"},
		{"update", func(f *fake) { f.out["verify"] = "true"; f.errs["update"] = boom }, "Failed to update track: boom", "", "update"},
		{"update album name", func(f *fake) { f.out["verify"] = "true"; f.errs["album"] = boom }, "Failed to update track: boom", "", "verify"},
		{"add", func(f *fake) { f.errs["add"] = boom }, "Failed to add track: boom", "", "add"},
		{"add without ID", func(f *fake) { f.out["add"] = "" }, "Failed to add track: Apple Music returned no track ID", "", "add"},
		{"add traversal", func(f *fake) { f.songs[0].Filepath = "../x.mp3" }, "Failed to add track: path traversal not allowed: ../x.mp3", "", "find"},
		{"mark", func(f *fake) { f.errs["mark"] = boom }, "Failed to mark as synced: boom", "NEWID", "mark"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newFake(newSong(1, "OLDID"))
			tt.setup(f)
			result := mustSync(t, f)
			item := result.Results[0]
			wantEqual(t, "status", item.Status, models.SyncFailed)
			wantEqual(t, "message", item.ErrorMessage, tt.want)
			wantEqual(t, "track ID", item.AppleMusicID, tt.wantID)
			wantEqual(t, "last call", f.calls[len(f.calls)-1], tt.lastCall)
			wantEqual(t, "marked", f.marked, map[int64]string{})
		})
	}
}

func TestSyncContinuesAfterFailure(t *testing.T) {
	f := newFake(nil, newSong(2, ""), newSong(3, ""), newSong(4, "OLDID"))
	f.out["verify"] = "true"
	adds := 0
	f.onCall = func(call string) error {
		if call == "add" {
			if adds++; adds == 1 {
				return errors.New("boom")
			}
		}
		return nil
	}
	result := mustSync(t, f)
	result.CompletedAt = 0
	wantEqual(t, "result", result, models.SyncResult{
		TotalSongs: 4, SuccessCount: 2, FailureCount: 2, AddedCount: 1, UpdatedCount: 1,
		Results: []models.SyncItemResult{
			{SongID: 1, Status: models.SyncFailed, ErrorMessage: "Failed to load song details: song not found"},
			{SongID: 2, SongName: "Song", Status: models.SyncFailed, ErrorMessage: "Failed to add track: boom"},
			{SongID: 3, SongName: "Song", Status: models.SyncAdded, AppleMusicID: "NEWID"},
			{SongID: 4, SongName: "Song", Status: models.SyncUpdated, AppleMusicID: "OLDID"},
		},
	})
}

func TestSyncStopsWhenCancelled(t *testing.T) {
	t.Run("during a lookup", func(t *testing.T) {
		f := newFake(newSong(1, ""), newSong(2, ""))
		ctx, cancel := context.WithCancel(t.Context())
		f.onCall = func(call string) error {
			if call == "find" {
				cancel()
				return errors.New("signal: killed")
			}
			return nil
		}
		result, err := f.syncer().Sync(ctx)
		if !errors.Is(err, context.Canceled) {
			t.Errorf("got error %v, want Canceled", err)
		}
		wantEqual(t, "results", result.Results, []models.SyncItemResult{})
		wantEqual(t, "calls", f.calls, []string{pgrep, "tags", "find"})
	})
	t.Run("after adding a track", func(t *testing.T) {
		f := newFake(newSong(1, ""), newSong(2, ""))
		ctx, cancel := context.WithCancel(t.Context())
		f.onCall = func(call string) error {
			if call == "add" {
				cancel()
			}
			return nil
		}
		result, err := f.syncer().Sync(ctx)
		if !errors.Is(err, context.Canceled) {
			t.Errorf("got error %v, want Canceled", err)
		}
		wantEqual(t, "added", result.AddedCount, 1)
		wantEqual(t, "marked", f.marked, map[int64]string{1: "NEWID"})
	})
}

func TestVerifyCatchesOnlyMissingObject(t *testing.T) {
	f := newFake(newSong(1, "OLDID"))
	mustSync(t, f)
	script := f.scripts["verify"]
	if strings.Count(script, "on error") != 1 || !strings.Contains(script, "on error number -1728\n") {
		t.Errorf("verify must catch only error -1728:\n%s", script)
	}
}

func TestUntrustedValuesReachScriptsOnlyAsArguments(t *testing.T) {
	const evil = "\" & (do shell script \"pwned\")\nend tell -- "
	song := newSong(1, evil+"id")
	song.Name, song.Artist, song.Filepath = "-e", evil+"artist", "uploads/songs/"+evil+"x.mp3"
	genre, artwork := evil+"genre", "uploads/artwork/"+evil+"x.png"
	year, trackNumber := 2024, 7
	song.Genre, song.ArtworkPath, song.Year, song.TrackNumber = &genre, &artwork, &year, &trackNumber

	f := newFake(song)
	f.album = evil + "album"
	mustSync(t, f)
	f.out["verify"] = "true"
	mustSync(t, f)

	metadata := []string{"-e", evil + "artist", evil + "album", evil + "genre"}
	wantEqual(t, "argv", f.argv, map[string][]string{
		"verify": {evil + "id"},
		"find":   {"-e", evil + "artist"},
		"add":    append([]string{"/static/uploads/songs/" + evil + "x.mp3"}, metadata...),
		"update": slices.Concat([]string{evil + "id"}, metadata, []string{"/static/uploads/artwork/" + evil + "x.png"}),
	})
	for step, script := range f.scripts {
		if strings.Contains(script, "pwned") {
			t.Errorf("%s script contains an untrusted value:\n%s", step, script)
		}
	}
	for _, line := range []string{
		"whose persistent ID is (item 1 of argv)\n",
		"set name of t to (item 2 of argv)\n",
		"set artist of t to (item 3 of argv)\n",
		"set album of t to (item 4 of argv)\n",
		"set genre of t to (item 5 of argv)\n",
		"set year of t to 2024\n",
		"set track number of t to 7\n",
		"set artworkFile to POSIX file (item 6 of argv)\n",
	} {
		if !strings.Contains(f.scripts["update"], line) {
			t.Errorf("update script lacks %q:\n%s", line, f.scripts["update"])
		}
	}
}

func TestUpdateArtworkAndEmptyAlbum(t *testing.T) {
	const deleteArtwork = "then delete every artwork of t"
	empty, own, albums := "", "uploads/artwork/song.png", "uploads/artwork/album.png"
	for _, tt := range []struct {
		name        string
		song, album *string
		wantArgs    []string
	}{
		{"song", &own, &albums, []string{"/static/" + own}},
		{"album", &empty, &albums, []string{"/static/" + albums}},
		{"none", nil, nil, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			song := newSong(1, "OLDID")
			song.ArtworkPath, song.Album = tt.song, &models.Album{ArtworkPath: tt.album}
			f := newFake(song)
			f.out["verify"] = "true"
			mustSync(t, f)
			// The empty string is the album name, which clears the track's album.
			wantEqual(t, "argv", f.argv["update"], append([]string{"OLDID", "Song", "Artist", ""}, tt.wantArgs...))
			wantEqual(t, "deletes artwork", strings.Contains(f.scripts["update"], deleteArtwork), tt.wantArgs == nil)
		})
	}
}

func TestAddLeavesArtworkAlone(t *testing.T) {
	f := newFake(newSong(1, ""))
	mustSync(t, f)
	if strings.Contains(f.scripts["add"], "artwork") {
		t.Errorf("add script touches artwork:\n%s", f.scripts["add"])
	}
}

func TestRunCommandIncludesStderr(t *testing.T) {
	out, err := runCommand(t.Context(), "sh", "-c", "echo hello")
	if err != nil || out != "hello\n" {
		t.Errorf("got %q, %v", out, err)
	}
	_, err = runCommand(t.Context(), "sh", "-c", "echo details >&2; exit 3")
	wantError(t, err, "sh: exit status 3: details")
}
