// Package icloudsync brings the songs that the user uploaded to the iCloud Music Library into
// the app, and keeps them up to date. It only reads from iCloud. The other direction is
// package applemusic, and the two never run at once: see Pause.
package icloudsync

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"leaks-manager/internal/audiofile"
	"leaks-manager/internal/icloud"
	"leaks-manager/internal/library"
	"leaks-manager/internal/metadata"
	"leaks-manager/internal/models"
	"leaks-manager/internal/storage"
)

const (
	defaultInterval = 5 * time.Minute
	maxInterval     = time.Hour // after repeated errors
	focusInterval   = time.Minute

	parallelDownloads = 3
	// maxFailuresInARow ends a run, because then the problem is probably not the songs.
	maxFailuresInARow = 5
	partialPrefix     = "icloud-"
)

var errDiskFull = errors.New("the disk is full")

// Remote is what a sync needs from *icloud.Remote.
type Remote interface {
	Account() string
	Revision(ctx context.Context) (uint32, error)
	Changes(ctx context.Context, since uint32) (models.ICloudChanges, error)
	Lookup(ctx context.Context, ids []string, report func(map[string]models.ICloudLookup) error) error
	Download(ctx context.Context, id string, dst io.Writer) (artworkURL string, err error)
	Artwork(ctx context.Context, url string) ([]byte, error)
}

type Options struct {
	Library    *library.Library
	StaticPath string
	// Account identifies who is signed in, or returns "".
	Account func() (string, error)
	Open    func() (Remote, error)
	// Settle, if there is one, deals with the uploads that the other direction gave up on. Until
	// then no similar song comes here.
	Settle func(ctx context.Context, remote Remote) error
	// Report gets every new status.
	Report func(models.ICloudSyncStatus)
}

// Syncer runs one sync at a time in the background.
type Syncer struct {
	Options
	interval time.Duration // Tests change it.

	ctx  context.Context
	stop context.CancelFunc
	wg   sync.WaitGroup
	wake chan struct{}
	slot chan struct{} // full while a run or a pause is on

	mu       sync.Mutex
	status   models.ICloudSyncStatus
	remote   Remote // kept between runs, so that a check needs only one request
	cancel   context.CancelFunc
	paused   int
	failures int // runs in a row
	lastRun  time.Time
}

func New(options Options) *Syncer {
	s := &Syncer{Options: options, interval: defaultInterval, wake: make(chan struct{}, 1), slot: make(chan struct{}, 1)}
	s.status.State = models.ICloudSyncOff
	s.ctx, s.stop = context.WithCancel(context.Background())
	return s
}

// Start begins to sync, if it is turned on.
func (s *Syncer) Start() {
	partial, _ := filepath.Glob(filepath.Join(s.partialDir(), partialPrefix+"*"))
	for _, file := range partial {
		os.Remove(file)
	}
	s.wg.Go(s.loop)
}

// Close stops the sync. A song that is being added is finished first, which is quick.
func (s *Syncer) Close() {
	s.stop()
	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		slog.Warn("the iCloud sync did not stop in time")
	}
}

func (s *Syncer) loop() {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.wake:
		case <-timer.C:
		}
		if next := s.attempt(); next > 0 {
			timer.Reset(next)
		} else {
			timer.Stop()
		}
	}
}

func (s *Syncer) wakeUp() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Focus checks for changes when the user comes back to the app, if the last check was a
// while ago and nothing was wrong.
func (s *Syncer) Focus() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status.State == models.ICloudSyncIdle && time.Since(s.lastRun) > focusInterval {
		s.wakeUp()
	}
}

// Reset stops the current run and starts anew. Call it when the account or a setting changed.
func (s *Syncer) Reset(ctx context.Context) {
	s.mu.Lock()
	s.remote, s.failures = nil, 0
	if s.cancel != nil {
		s.cancel()
	}
	s.mu.Unlock()
	if _, err := s.Status(ctx); err != nil {
		slog.WarnContext(ctx, "iCloud sync status", "err", err)
	}
	s.wakeUp()
}

// Pause stops the current run and keeps the next one from starting until resume is called. A
// stopped run loses at most the files that it was downloading.
func (s *Syncer) Pause(ctx context.Context) (resume func(), err error) {
	s.mu.Lock()
	s.paused++
	if s.cancel != nil {
		s.cancel()
	}
	s.mu.Unlock()
	unpause := func() {
		s.mu.Lock()
		s.paused--
		s.mu.Unlock()
		s.wakeUp()
	}
	select {
	case s.slot <- struct{}{}:
		return sync.OnceFunc(func() { <-s.slot; unpause() }), nil
	case <-ctx.Done():
		unpause()
		return nil, ctx.Err()
	}
}

// SetEnabled turns the sync on or off for the account that is signed in. All songs stay.
func (s *Syncer) SetEnabled(ctx context.Context, enabled bool) (models.ICloudSyncStatus, error) {
	account, err := s.Account()
	if err != nil {
		return models.ICloudSyncStatus{}, err
	}
	if account == "" {
		return models.ICloudSyncStatus{}, icloud.ErrSignedOut
	}
	if err := s.Library.EnableICloudSync(ctx, account, enabled); err != nil {
		return models.ICloudSyncStatus{}, err
	}
	s.Reset(ctx)
	return s.Status(ctx)
}

// Status returns what the sync is doing, and reports it.
func (s *Syncer) Status(ctx context.Context) (models.ICloudSyncStatus, error) {
	key, err := s.Account()
	if err != nil {
		return models.ICloudSyncStatus{}, err
	}
	var account library.ICloudAccount
	waiting := 0
	if key != "" {
		if account, err = s.Library.ICloudAccount(ctx, key); err == nil {
			waiting, err = s.Library.ICloudFailures(ctx, key)
		}
		if err != nil {
			return models.ICloudSyncStatus{}, err
		}
	}
	return s.update(func(status *models.ICloudSyncStatus) {
		status.SignedIn, status.Enabled = key != "", account.Enabled
		status.SyncedAt, status.Waiting = account.SyncedAt, waiting
		if !account.Enabled {
			setState(status, models.ICloudSyncOff, nil)
		}
	}), nil
}

func (s *Syncer) update(change func(*models.ICloudSyncStatus)) models.ICloudSyncStatus {
	s.mu.Lock()
	change(&s.status)
	s.status.Revision++
	status := s.status
	s.mu.Unlock()
	if s.Report != nil {
		s.Report(status)
	}
	return status
}

func setState(status *models.ICloudSyncStatus, state models.ICloudSyncState, err error) {
	status.State, status.Error = state, nil
	status.Done, status.Total = 0, 0
	if err != nil {
		status.Error = new(err.Error())
	}
}

func (s *Syncer) libraryChanged() {
	s.update(func(status *models.ICloudSyncStatus) { status.LibraryChanges++ })
}

// attempt does one run and returns when to do the next, or 0 to wait for a wake-up.
func (s *Syncer) attempt() time.Duration {
	select {
	case s.slot <- struct{}{}:
		defer func() { <-s.slot }()
	case <-s.ctx.Done():
		return 0
	}
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	s.mu.Lock()
	if s.paused > 0 {
		s.mu.Unlock()
		return 0 // The end of the pause wakes it up.
	}
	s.cancel, s.lastRun = cancel, time.Now()
	s.mu.Unlock()

	progress, err := s.run(ctx)

	// Whoever canceled the run also wakes up the loop.
	interrupted := ctx.Err() != nil
	s.mu.Lock()
	s.cancel = nil
	if err != nil && !interrupted {
		s.remote = nil // Its session may be the problem.
		s.failures++
	}
	if err == nil || progress {
		s.failures = 0
	}
	next := min(s.interval<<min(max(s.failures-1, 0), 10), max(maxInterval, s.interval))
	s.mu.Unlock()

	state := models.ICloudSyncIdle
	switch {
	case s.ctx.Err() != nil:
		return 0
	case interrupted:
		err = nil
	case errors.Is(err, errOff):
		state, err, next = models.ICloudSyncOff, nil, 0
	case errors.Is(err, icloud.ErrExpired):
		state, next = models.ICloudSyncExpired, 0
	case err != nil:
		slog.Warn("iCloud sync", "err", err)
		state = models.ICloudSyncFailed
	}
	s.update(func(status *models.ICloudSyncStatus) { setState(status, state, err) })
	if state != models.ICloudSyncOff {
		if _, err := s.Status(s.ctx); err != nil {
			slog.Warn("iCloud sync status", "err", err)
		}
	}
	return next
}

var errOff = errors.New("the iCloud sync is off")

// run does one sync. It returns whether it added songs, even if it failed in the end.
func (s *Syncer) run(ctx context.Context) (progress bool, err error) {
	// Without this, every start of the app would sign in to Apple.
	enabled, err := s.Library.AnyICloudSync(ctx)
	if err != nil {
		return false, err
	}
	if !enabled {
		return false, errOff
	}
	settings, err := s.Library.GetSettings(ctx)
	if err != nil {
		return false, err
	}
	if settings.AppleMusicMethod != models.UnofficialSDK {
		return false, errOff // The checkbox isn't shown then either.
	}
	remote, err := s.openRemote(ctx)
	if errors.Is(err, icloud.ErrSignedOut) {
		return false, errOff
	}
	if err != nil {
		return false, err
	}
	key := remote.Account()
	account, err := s.Library.ICloudAccount(ctx, key)
	if err != nil {
		return false, err
	}
	if !account.Enabled {
		return false, errOff
	}
	s.update(func(status *models.ICloudSyncStatus) {
		status.SignedIn, status.Enabled = true, true
		setState(status, models.ICloudSyncChecking, nil)
	})

	if err := s.fetchChanges(ctx, remote, account.Revision); err != nil {
		return false, err
	}
	if err := s.Library.LinkICloudSongs(ctx, key); err != nil {
		return false, err
	}
	if err := s.applyEdits(ctx, key); err != nil {
		return false, err
	}
	if s.Settle != nil {
		if err := s.Settle(ctx, remote); err != nil {
			return false, err
		}
	}
	ids, err := s.Library.ICloudTracksToLookUp(ctx, key)
	if err != nil {
		return false, err
	}
	if len(ids) > 0 {
		err := remote.Lookup(ctx, ids, func(found map[string]models.ICloudLookup) error {
			return s.Library.SaveICloudLookups(ctx, key, found)
		})
		if err != nil {
			return false, err
		}
	}
	// Before the deletions, because a song that was uploaded again is not a deleted one.
	if err := s.Library.LinkICloudSongsByName(ctx, key); err != nil {
		return false, err
	}
	// If it isn't clear what is in the library, a download could be a song that is here.
	removed, err := s.Library.RemoveICloudDeletions(ctx, key)
	if removed > 0 {
		s.libraryChanged()
	}
	if err != nil {
		return false, err
	}
	if progress, err = s.downloadNew(ctx, remote); err != nil {
		return progress, err
	}
	return progress, s.Library.MarkICloudSynced(ctx, key)
}

func (s *Syncer) openRemote(ctx context.Context) (Remote, error) {
	s.mu.Lock()
	remote := s.remote
	s.mu.Unlock()
	if remote != nil {
		return remote, nil
	}
	remote, err := s.Open()
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil {
		return nil, ctx.Err() // Reset: this may be the wrong account by now.
	}
	s.remote = remote
	return remote, nil
}

// fetchChanges stores what is new in iCloud.
func (s *Syncer) fetchChanges(ctx context.Context, remote Remote, since uint32) error {
	unready, err := s.Library.UnreadyICloudSince(ctx, remote.Account())
	if err != nil {
		return err
	}
	revision, err := remote.Revision(ctx)
	if err != nil {
		return err
	}
	if since != 0 && revision == since && unready == nil {
		return nil
	}
	if revision < since {
		since = 0 // The library started over.
	}
	if unready != nil {
		since = min(since, *unready)
	}
	changes, err := remote.Changes(ctx, since)
	if err != nil {
		return err
	}
	changes.Since = since
	return s.Library.SaveICloudChanges(ctx, remote.Account(), changes)
}

func (s *Syncer) applyEdits(ctx context.Context, account string) error {
	edits, err := s.Library.EditedICloudTracks(ctx, account)
	if err != nil {
		return err
	}
	for _, track := range edits {
		changed, err := s.Library.UpdateFromICloud(ctx, account, track.ID)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			slog.WarnContext(ctx, "apply an edit from Apple Music", "track", track.ID, "err", err)
			if err := s.Library.DelayICloudTrack(ctx, account, track.ID, err); err != nil {
				return err
			}
		}
		if changed {
			s.libraryChanged()
		}
	}
	return nil
}

// downloadNew adds the songs that aren't here yet. A song that fails is put off and doesn't
// hold up the others.
func (s *Syncer) downloadNew(ctx context.Context, remote Remote) (progress bool, err error) {
	tracks, err := s.Library.NewICloudTracks(ctx, remote.Account())
	if err != nil || len(tracks) == 0 {
		return false, err
	}
	s.update(func(status *models.ICloudSyncStatus) {
		setState(status, models.ICloudSyncLoading, nil)
		status.Total = len(tracks)
	})

	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	queue := make(chan models.ICloudTrack)
	var mu sync.Mutex
	failed := 0 // in a row
	var wg sync.WaitGroup
	for range parallelDownloads {
		wg.Go(func() {
			for track := range queue {
				created, err := s.download(ctx, remote, track)
				if err != nil {
					err = s.putOff(ctx, remote.Account(), track, err)
				}
				mu.Lock()
				switch {
				case created:
					progress, failed = true, 0
				case err != nil && ctx.Err() == nil:
					if failed++; failed >= maxFailuresInARow || endsRun(err) {
						stop(err)
					}
				}
				mu.Unlock()
				if ctx.Err() == nil || created {
					s.update(func(status *models.ICloudSyncStatus) {
						status.Done++
						if created {
							status.LibraryChanges++
						}
					})
				}
			}
		})
	}
feed:
	for _, track := range tracks {
		select {
		case queue <- track:
		case <-ctx.Done():
			break feed
		}
	}
	close(queue)
	wg.Wait()
	return progress, context.Cause(ctx)
}

// endsRun reports whether an error would only repeat itself for the other songs.
func endsRun(err error) bool {
	return errors.Is(err, icloud.ErrExpired) || errors.Is(err, icloud.ErrOffline) || errors.Is(err, errDiskFull)
}

// putOff makes a song that failed wait. It returns the failure, or nil if it wasn't one.
func (s *Syncer) putOff(ctx context.Context, account string, track models.ICloudTrack, cause error) error {
	switch {
	case ctx.Err() != nil:
		return cause
	case storage.IsFull(cause) || strings.Contains(cause.Error(), "database or disk is full"):
		return errDiskFull // The song has nothing to do with it.
	case errors.Is(cause, icloud.ErrExpired):
		return cause
	}
	failure := cause
	if errors.Is(cause, icloud.ErrNoUpload) {
		failure = nil
	} else {
		slog.WarnContext(ctx, "download from iCloud", "track", track.ID, "err", cause)
	}
	if err := s.Library.DelayICloudTrack(ctx, account, track.ID, failure); err != nil {
		return err
	}
	return failure
}

func (s *Syncer) partialDir() string {
	return filepath.Join(s.StaticPath, storage.UploadsRoot, string(storage.Catalog))
}

// download adds one song to the library. The file only gets into the library's folder once it
// is complete.
func (s *Syncer) download(ctx context.Context, remote Remote, track models.ICloudTrack) (created bool, err error) {
	partial, err := os.CreateTemp(s.partialDir(), partialPrefix+"*")
	if err != nil {
		return false, err
	}
	path := partial.Name()
	defer func() { os.Remove(path) }() // fails harmlessly once the file is moved

	artworkURL, err := remote.Download(ctx, track.ID, partial)
	if err := errors.Join(err, partial.Close()); err != nil {
		return false, err
	}
	format, path, err := audiofile.Check(path)
	if err != nil {
		return false, err
	}
	artwork := s.artwork(ctx, remote, path, artworkURL)
	filename := audiofile.SafeName(track.Tags.Title+format.Ext, format.Ext)
	if err := os.Chmod(path, 0o644); err != nil { // temporary files are private
		return false, err
	}
	relPath, err := storage.Adopt(s.StaticPath, storage.Songs, filename, path)
	if err != nil {
		return false, err
	}
	return s.Library.ImportICloudTrack(ctx, remote.Account(), track.ID, filename, relPath, artwork)
}

// artwork gets the cover from Apple if the file has none. The one in the file is the
// original, while Apple's can be smaller. A song can do without.
func (s *Syncer) artwork(ctx context.Context, remote Remote, path, url string) *models.ArtworkData {
	if meta, err := metadata.Read(path); err != nil || meta.Artwork != nil || url == "" {
		return nil
	}
	data, err := remote.Artwork(ctx, url)
	if err != nil {
		slog.WarnContext(ctx, "download artwork from iCloud", "err", err)
		return nil
	}
	mimeType := http.DetectContentType(data)
	if mimeType != "image/jpeg" && mimeType != "image/png" {
		return nil // audio tags can only hold these two
	}
	return &models.ArtworkData{Data: base64.StdEncoding.EncodeToString(data), MimeType: mimeType}
}
