package icloudsync

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"leaks-manager/internal/db"
	"leaks-manager/internal/icloud"
	"leaks-manager/internal/library"
	"leaks-manager/internal/models"
	"leaks-manager/internal/storage"
)

// cloud is a fake iCloud library, with one revision per change.
type cloud struct {
	mu        sync.Mutex
	account   string
	revision  uint32
	tracks    map[string]models.ICloudTrack
	catalog   map[string]bool // songs that the user didn't upload
	changed   map[string]uint32
	deleted   map[uint32]uint32 // CloudID to revision
	alwaysAll bool              // answers with the whole library

	err       error            // of every request
	failures  map[string]error // of a download
	hold      chan struct{}    // downloads wait until it is closed
	song      []byte
	revisions int // requests
	changes   []uint32
	downloads []string
	loading   int
	most      int // downloads at once
}

func newCloud(t *testing.T, songs int) *cloud {
	t.Helper()
	song, err := os.ReadFile("../metadata/testdata/app-tagged.mp3")
	if err != nil {
		t.Fatal(err)
	}
	c := &cloud{account: "a", song: song, tracks: map[string]models.ICloudTrack{}, catalog: map[string]bool{},
		changed: map[string]uint32{}, deleted: map[uint32]uint32{}, failures: map[string]error{}, revision: 1}
	for n := range songs {
		c.put(n+1, fmt.Sprintf("Song %d", n+1))
	}
	return c
}

func (c *cloud) put(n int, title string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.revision++
	id := fmt.Sprintf("i.%d", n)
	c.tracks[id] = models.ICloudTrack{ID: id, CloudID: uint32(n), DurationMS: 1000,
		Tags: models.ICloudTags{Title: title, Artist: "Artist", Album: "Album"}}
	c.changed[id] = c.revision
}

func (c *cloud) remove(n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.revision++
	delete(c.tracks, fmt.Sprintf("i.%d", n))
	c.deleted[uint32(n)] = c.revision
}

func (c *cloud) set(change func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	change()
}

func (c *cloud) Account() string { return c.account }

func (c *cloud) Revision(context.Context) (uint32, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.revisions++
	return c.revision, c.err
}

func (c *cloud) Changes(_ context.Context, since uint32) (models.ICloudChanges, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.changes = append(c.changes, since)
	changes := models.ICloudChanges{Revision: c.revision, Full: since == 0 || c.alwaysAll}
	for _, track := range slices.SortedFunc(maps.Values(c.tracks), func(a, b models.ICloudTrack) int {
		return cmp.Compare(a.CloudID, b.CloudID)
	}) {
		if changes.Full || c.changed[track.ID] > since {
			changes.Tracks = append(changes.Tracks, track)
		}
	}
	for id, revision := range c.deleted {
		if !changes.Full && revision > since {
			changes.Deleted = append(changes.Deleted, id)
		}
	}
	return changes, c.err
}

func (c *cloud) Lookup(_ context.Context, ids []string, report func(map[string]models.ICloudLookup) error) error {
	c.mu.Lock()
	found := map[string]models.ICloudLookup{}
	for _, id := range ids {
		kind := models.ICloudUploaded
		if _, listed := c.tracks[id]; !listed {
			kind = models.ICloudNotFound
		} else if c.catalog[id] {
			kind = models.ICloudFromCatalog
		}
		found[id] = models.ICloudLookup{Kind: kind}
	}
	err := c.err
	c.mu.Unlock()
	return errors.Join(report(found), err)
}

func (c *cloud) Download(ctx context.Context, id string, dst io.Writer) (string, error) {
	c.mu.Lock()
	c.downloads = append(c.downloads, id)
	c.loading++
	c.most = max(c.most, c.loading)
	hold, err := c.hold, c.failures[id]
	c.mu.Unlock()
	defer c.set(func() { c.loading-- })
	if _, err := dst.Write(c.song[:100]); err != nil {
		return "", err
	}
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if err != nil {
		return "", err
	}
	_, err = dst.Write(c.song[100:])
	return "", err
}

func (c *cloud) Artwork(context.Context, string) ([]byte, error) { return nil, errors.New("none") }

func (c *cloud) downloaded() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Sorted(slices.Values(c.downloads))
}

type env struct {
	*Syncer
	t     *testing.T
	conn  *sql.DB
	dir   string
	mu    sync.Mutex
	cloud *cloud // of the account that is signed in, or nil
	opens int
}

func newEnv(t *testing.T, c *cloud) *env {
	t.Helper()
	dir := t.TempDir()
	paths := storage.Paths{DBPath: filepath.Join(dir, "local.db"), StaticPath: dir}
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(t.Context(), paths.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	e := &env{t: t, conn: conn, dir: dir, cloud: c}
	lib := library.New(conn, dir)
	method := models.UnofficialSDK
	if _, err := lib.UpdateSettings(t.Context(), models.UpdateSettingsInput{AppleMusicMethod: &method}); err != nil {
		t.Fatal(err)
	}
	e.start(lib)
	return e
}

// start is the app starting.
func (e *env) start(lib *library.Library) {
	e.Syncer = New(Options{Library: lib, StaticPath: e.dir,
		Account: func() (string, error) {
			e.mu.Lock()
			defer e.mu.Unlock()
			if e.cloud == nil {
				return "", nil
			}
			return e.cloud.account, nil
		},
		Open: func() (Remote, error) {
			e.mu.Lock()
			defer e.mu.Unlock()
			e.opens++
			if e.cloud == nil {
				return nil, icloud.ErrSignedOut
			}
			return e.cloud, nil
		},
	})
	e.interval = time.Hour // Only a wake-up starts a run.
	e.Start()
	e.t.Cleanup(e.Close)
}

func (e *env) signIn(c *cloud) {
	e.t.Helper()
	e.mu.Lock()
	e.cloud = c
	e.mu.Unlock()
	e.Reset(e.t.Context())
}

func (e *env) enable(enabled bool) {
	e.t.Helper()
	if _, err := e.SetEnabled(e.t.Context(), enabled); err != nil {
		e.t.Fatal(err)
	}
}

// waitFor waits until the condition holds.
func (e *env) waitFor(what string, condition func() bool) {
	e.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !condition(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			e.t.Fatalf("no %s; status %+v", what, e.current())
		}
	}
}

func (e *env) current() models.ICloudSyncStatus {
	e.Syncer.mu.Lock()
	defer e.Syncer.mu.Unlock()
	return e.status
}

// check does one run now and waits for its end.
func (e *env) check() models.ICloudSyncStatus {
	e.t.Helper()
	e.Syncer.mu.Lock()
	before := e.lastRun
	e.Syncer.mu.Unlock()
	e.wakeUp()
	e.waitFor("run", func() bool {
		e.Syncer.mu.Lock()
		defer e.Syncer.mu.Unlock()
		return e.lastRun.After(before) && e.cancel == nil && len(e.slot) == 0
	})
	return e.current()
}

func (e *env) idle() {
	e.t.Helper()
	e.waitFor("end of the sync", func() bool {
		status := e.current()
		return status.State == models.ICloudSyncIdle && status.SyncedAt != nil && len(e.slot) == 0 && len(e.wake) == 0
	})
}

func (e *env) songs() []string {
	e.t.Helper()
	rows, err := e.conn.QueryContext(e.t.Context(), `SELECT name FROM songs ORDER BY id`)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	names := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			e.t.Fatal(err)
		}
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

func (e *env) exec(query string) {
	e.t.Helper()
	if _, err := e.conn.ExecContext(e.t.Context(), query); err != nil {
		e.t.Fatal(err)
	}
}

// files counts the files in a folder below the data folder.
func (e *env) files(dir string) int {
	e.t.Helper()
	entries, err := os.ReadDir(filepath.Join(e.dir, filepath.FromSlash(dir)))
	if err != nil && !os.IsNotExist(err) {
		e.t.Fatal(err)
	}
	return len(entries)
}

func (e *env) wantSongs(want ...string) {
	e.t.Helper()
	if got := e.songs(); !slices.Equal(got, want) {
		e.t.Errorf("songs = %v, want %v", got, want)
	}
}

func TestFirstSyncThenOnlyChanges(t *testing.T) {
	c := newCloud(t, 8)
	c.catalog["i.8"] = true
	e := newEnv(t, c)
	e.check()
	if e.opens != 0 {
		t.Error("it signed in to Apple while it was off")
	}
	e.enable(true)
	e.idle()
	e.wantSongs("Song 1", "Song 2", "Song 3", "Song 4", "Song 5", "Song 6", "Song 7")
	if c.most > parallelDownloads || slices.Contains(c.downloads, "i.8") {
		t.Errorf("%d downloads at once: %v", c.most, c.downloads)
	}
	if e.files("uploads/songs") != 7 || e.files("uploads/catalog") != 0 {
		t.Error("wrong files")
	}
	if status := e.current(); status.LibraryChanges != 7 || !status.Enabled || !status.SignedIn {
		t.Errorf("status = %+v", status)
	}

	// Without a change, a check is one request.
	revisions, opens := c.revisions, e.opens
	e.check()
	if c.revisions != revisions+1 || len(c.changes) != 1 || e.opens != opens {
		t.Errorf("idle check: %d revisions, changes %v, %d opens", c.revisions-revisions, c.changes, e.opens-opens)
	}

	c.put(9, "New")
	c.put(1, "Renamed")
	c.remove(2)
	e.check()
	e.wantSongs("New", "Renamed", "Song 3", "Song 4", "Song 5", "Song 6", "Song 7")
	if e.files("removed") != 1 {
		t.Error("the removed song's file wasn't kept")
	}

	// Apple may answer with everything instead.
	c.set(func() { c.alwaysAll = true })
	c.put(10, "Newer")
	c.remove(9)
	e.check()
	e.wantSongs("Newer", "Renamed", "Song 3", "Song 4", "Song 5", "Song 6", "Song 7")
	if len(c.downloads) != 9 {
		t.Errorf("downloads: %v", c.downloads)
	}
	if n := c.changes; n[0] != 0 || n[1] == 0 || n[2] == 0 {
		t.Errorf("asked for changes since %v", n)
	}
}

func TestOneFailureDoesNotBlockTheRest(t *testing.T) {
	c := newCloud(t, 6)
	c.failures["i.2"] = errors.New("broken")
	c.failures["i.3"] = icloud.ErrNoUpload
	e := newEnv(t, c)
	e.enable(true)
	e.idle()
	e.wantSongs("Song 1", "Song 4", "Song 5", "Song 6")
	if status := e.current(); status.Waiting != 1 {
		t.Errorf("waiting = %d, want only the broken song", status.Waiting)
	}
	c.set(func() { clear(c.failures) })
	e.check() // not due yet
	e.wantSongs("Song 1", "Song 4", "Song 5", "Song 6")
	e.exec(`UPDATE icloud_tracks SET retry_at = 0`)
	e.check()
	e.wantSongs("Song 1", "Song 2", "Song 3", "Song 4", "Song 5", "Song 6")
	if status := e.current(); status.Waiting != 0 || len(c.changes) != 1 {
		t.Errorf("waiting = %d, changes = %v", status.Waiting, c.changes)
	}
}

func TestResumesAfterAProblem(t *testing.T) {
	for name, test := range map[string]struct {
		err     error
		state   models.ICloudSyncState
		message string
	}{
		"offline":   {icloud.ErrOffline, models.ICloudSyncFailed, "internet"},
		"full disk": {&os.PathError{Op: "write", Err: syscall.ENOSPC}, models.ICloudSyncFailed, "disk is full"},
		"expired":   {icloud.ErrExpired, models.ICloudSyncExpired, "sign-in expired"},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCloud(t, 20)
			for n := 10; n <= 20; n++ {
				c.failures[fmt.Sprintf("i.%d", n)] = test.err
			}
			e := newEnv(t, c)
			e.enable(true)
			e.waitFor("problem", func() bool { return e.current().State == test.state })
			status := e.current()
			if status.Error == nil || !strings.Contains(*status.Error, test.message) {
				t.Errorf("error = %v", status.Error)
			}
			if len(c.downloads) > 9+parallelDownloads {
				t.Errorf("it went on after the problem: %v", c.downloads)
			}
			if e.files("uploads/catalog") != 0 {
				t.Error("partial files are left")
			}

			c.set(func() { clear(c.failures) })
			done := len(e.songs())
			before := len(c.downloads)
			e.Reset(t.Context()) // as after a sign-in
			e.idle()
			want := 20
			if test.err == icloud.ErrOffline {
				// The songs that it noticed this with wait, in case it is only them.
				want -= e.current().Waiting
			}
			if n := len(e.songs()); n != want || n < 20-parallelDownloads {
				t.Errorf("%d songs, want %d", n, want)
			}
			if loaded := len(c.downloads) - before; loaded > 20-done {
				t.Errorf("%d downloads for %d songs", loaded, 20-done)
			}
		})
	}
}

func TestMissingSongsAreReportedNotRemoved(t *testing.T) {
	c := newCloud(t, 8)
	e := newEnv(t, c)
	e.enable(true)
	e.idle()
	c.set(func() { c.alwaysAll = true })
	for n := 1; n <= 5; n++ {
		c.remove(n)
	}
	c.put(9, "New")
	status := e.check()
	if status.State != models.ICloudSyncFailed || status.Error == nil || !strings.Contains(*status.Error, "5 of the 8") {
		t.Errorf("status = %+v", status)
	}
	if n := len(e.songs()); n != 8 || len(c.downloads) != 8 {
		t.Errorf("%d songs and %d downloads, want only the first 8", n, len(c.downloads))
	}
	tracks := maps.Clone(c.tracks)
	c.set(func() { clear(c.tracks) })
	if status := e.check(); status.State != models.ICloudSyncFailed || len(e.songs()) != 8 {
		t.Errorf("empty library: %+v", status)
	}

	// The next good list settles it.
	c.set(func() { c.tracks = tracks })
	for n := 1; n <= 5; n++ {
		c.put(n, fmt.Sprintf("Song %d", n))
	}
	if status := e.check(); status.State != models.ICloudSyncIdle || len(e.songs()) != 9 {
		t.Errorf("complete list: %+v, songs %v", status, e.songs())
	}
}

func TestRestartResumesAndCleansUp(t *testing.T) {
	c := newCloud(t, 5)
	c.hold = make(chan struct{})
	e := newEnv(t, c)
	e.enable(true)
	e.waitFor("downloads", func() bool { return len(c.downloaded()) == parallelDownloads })
	start := time.Now()
	e.Close()
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("quitting took %v", took)
	}
	if e.files("uploads/catalog") != 0 || e.files("uploads/songs") != 0 {
		t.Error("files are left")
	}
	// What a crash leaves.
	leftover := filepath.Join(e.dir, "uploads", "catalog", partialPrefix+"1.mp3")
	if err := os.WriteFile(leftover, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	close(c.hold)
	e.start(e.Library)
	e.idle()
	if len(e.songs()) != 5 || e.files("uploads/catalog") != 0 || len(c.changes) != 1 {
		t.Errorf("songs %v, changes %v", e.songs(), c.changes)
	}
}

func TestTurningOffStopsAndKeepsTheSongs(t *testing.T) {
	c := newCloud(t, 6)
	e := newEnv(t, c)
	e.enable(true)
	e.idle()
	c.set(func() { c.hold = make(chan struct{}) })
	c.put(7, "Song 7")
	e.wakeUp()
	e.waitFor("download", func() bool { return e.current().State == models.ICloudSyncLoading })
	e.enable(false)
	e.waitFor("stop", func() bool { return e.current().State == models.ICloudSyncOff && len(e.slot) == 0 })
	if len(e.songs()) != 6 || e.current().Enabled {
		t.Errorf("songs %v, status %+v", e.songs(), e.current())
	}
	before := c.revisions
	e.check()
	if c.revisions != before {
		t.Error("it still asks Apple")
	}
	close(c.hold)
	e.enable(true)
	e.idle()
	e.wantSongs("Song 1", "Song 2", "Song 3", "Song 4", "Song 5", "Song 6", "Song 7")
}

func TestAccountSwitch(t *testing.T) {
	a, b := newCloud(t, 4), newCloud(t, 0)
	b.account = "b"
	b.put(50, "Theirs")
	e := newEnv(t, a)
	e.enable(true)
	e.idle()
	e.signIn(nil)
	if status := e.check(); status.State != models.ICloudSyncOff || status.SignedIn || status.Enabled {
		t.Errorf("signed out: %+v", status)
	}
	if _, err := e.SetEnabled(t.Context(), true); !errors.Is(err, icloud.ErrSignedOut) {
		t.Errorf("enabled without an account: %v", err)
	}
	e.signIn(b)
	if status := e.check(); status.Enabled || !status.SignedIn || len(b.changes) != 0 {
		t.Errorf("another account: %+v", status)
	}
	e.enable(true)
	e.waitFor("their song", func() bool { return slices.Contains(e.songs(), "Theirs") })
	e.idle()
	e.wantSongs("Song 1", "Song 2", "Song 3", "Song 4", "Theirs")
	a.put(5, "Song 5")
	e.signIn(a)
	e.waitFor("the first account's news", func() bool { return len(e.songs()) == 6 })
	if n := len(a.downloads); n != 5 {
		t.Errorf("%d downloads", n)
	}
}

func TestPauseStopsTheRunAndResumes(t *testing.T) {
	c := newCloud(t, 10)
	c.hold = make(chan struct{})
	e := newEnv(t, c)
	e.enable(true)
	e.waitFor("downloads", func() bool { return len(c.downloaded()) == parallelDownloads })

	start := time.Now()
	resume, err := e.Pause(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("a push waited %v", took)
	}
	close(c.hold)
	e.wakeUp() // such as by the window
	time.Sleep(50 * time.Millisecond)
	if n := len(c.downloaded()); n != parallelDownloads || len(e.songs()) != 0 {
		t.Errorf("%d downloads and %d songs during a pause", n, len(e.songs()))
	}
	resume()
	e.idle()
	if n := len(e.songs()); n != 10 {
		t.Errorf("%d songs, want 10", n)
	}
	if status := e.current(); status.Waiting != 0 || status.Error != nil {
		t.Errorf("the pause counts as a failure: %+v", status)
	}
}

func TestErrorsBackOff(t *testing.T) {
	c := newCloud(t, 1)
	c.err = icloud.ErrOffline
	e := newEnv(t, c)
	e.Close() // The test calls attempt itself.
	e.Syncer = New(e.Options)
	if err := e.Library.EnableICloudSync(t.Context(), "a", true); err != nil {
		t.Fatal(err)
	}
	for i, want := range []time.Duration{5, 10, 20, 40, 60, 60} {
		if got := e.attempt(); got != want*time.Minute {
			t.Errorf("wait after failure %d = %v, want %v minutes", i+1, got, want)
		}
	}
	e.Focus()
	if len(e.wake) != 0 {
		t.Error("the window started a run in spite of the errors")
	}
	c.err = nil
	if got := e.attempt(); got != defaultInterval {
		t.Errorf("wait after a success = %v", got)
	}
	e.Focus()
	if len(e.wake) != 0 {
		t.Error("the window started a run right after another")
	}
	e.lastRun = time.Now().Add(-2 * focusInterval)
	e.Focus()
	if len(e.wake) != 1 {
		t.Error("the window started no run")
	}
	c.err = icloud.ErrExpired
	if got := e.attempt(); got != 0 {
		t.Errorf("wait after the sign-in expired = %v", got)
	}
}
