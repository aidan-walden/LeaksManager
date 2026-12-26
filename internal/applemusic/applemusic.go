// Package applemusic syncs songs to Apple Music: to the Music app on macOS through
// osascript, or to the iCloud Music Library through package icloud.
//
// Song titles, IDs and paths are untrusted, so they are never interpolated into a script:
// they reach osascript as arguments and are read inside its `on run argv` handler.
package applemusic

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"

	"leaks-manager/internal/audio"
	"leaks-manager/internal/icloud"
	"leaks-manager/internal/metadata"
	"leaks-manager/internal/models"
	"leaks-manager/internal/storage"
)

const (
	openAttempts     = 20
	defaultPollDelay = 250 * time.Millisecond
)

// Library is what a sync needs from *library.Library.
type Library interface {
	GetSettings(ctx context.Context) (models.Settings, error)
	UnsyncedSongIDs(ctx context.Context) ([]int64, error)
	GetSongReadable(ctx context.Context, songID int64) (*models.SongReadable, error)
	EffectiveAlbumName(ctx context.Context, song models.SongReadable) (string, error)
	WriteSongTags(ctx context.Context, songID int64) error
	MarkSongSynced(ctx context.Context, songID int64, appleMusicID string, changeCount int64) error
	SongTags(ctx context.Context, songID int64) (tags metadata.Tags, fullPath string, err error)
	RefreshICloudTracks(ctx context.Context, account string, tracks []models.ICloudTrack) error
	PrepareICloudPush(ctx context.Context, account string, songID int64) (models.ICloudPush, error)
	StartICloudUpload(ctx context.Context, account string, songID int64, push models.ICloudPush, tracks []models.ICloudTrack, startedAt time.Time) error
	LastICloudUpload(ctx context.Context, account string, songID int64) (startedAt *time.Time, err error)
	FailICloudUpload(ctx context.Context, account string, songID int64) error
	MarkSongUploaded(ctx context.Context, account string, songID int64, track models.ICloudTrack, push models.ICloudPush) error
	MissICloudSong(ctx context.Context, account, trackID string) error
	Replacements
}

// CloudLibrary is what a sync needs from *icloud.Library.
type CloudLibrary interface {
	Account() string
	Tracks() []models.ICloudTrack
	Refresh(ctx context.Context) error
	RefreshOlder(ctx context.Context, age time.Duration) error
	Push(ctx context.Context, song icloud.Song) (track models.ICloudTrack, added bool, err error)
	Replacer
}

// Runner runs a command and returns its stdout. Tests replace it.
type Runner func(ctx context.Context, name string, args ...string) (stdout string, err error)

type Syncer struct {
	Library    Library
	StaticPath string
	// ConfirmOpen asks the user whether to open the Music app.
	ConfirmOpen func(ctx context.Context) (bool, error)
	// OpenCloud loads the iCloud Music Library for a sync through the unofficial SDK.
	OpenCloud func(ctx context.Context) (CloudLibrary, error)
	// Run defaults to running the real command.
	Run Runner
	// GOOS defaults to runtime.GOOS.
	GOOS string

	// ConfirmDelay is how long to wait before looking again whether Apple is done with a
	// change. It has a default, like pollDelay. Tests shorten both.
	ConfirmDelay time.Duration
	// Now defaults to time.Now.
	Now       func() time.Time
	pollDelay time.Duration
}

// Sync pushes every unsynced song to Apple Music. One song's failure is recorded in its
// result and leaves that song unsynced; the rest still sync. If ctx is cancelled, Sync
// stops and returns its error with the results so far.
func (s *Syncer) Sync(ctx context.Context) (models.SyncResult, error) {
	result := models.SyncResult{Results: []models.SyncItemResult{}}
	err := s.sync(ctx, &result)
	result.CompletedAt = time.Now().Unix()
	return result, err
}

func (s *Syncer) sync(ctx context.Context, result *models.SyncResult) error {
	settings, err := s.Library.GetSettings(ctx)
	if err != nil {
		return err
	}
	if !settings.ImportToAppleMusic {
		return nil
	}
	push := s.pushToMusicApp
	if settings.AppleMusicMethod == models.UnofficialSDK {
		cloud, err := s.OpenCloud(ctx)
		if err != nil {
			return err
		}
		if err := s.startReplacements(ctx, cloud); err != nil {
			return err
		}
		push = func(ctx context.Context, song *models.SongReadable) (string, bool, error) {
			return s.pushToCloud(ctx, cloud, song)
		}
	} else {
		if cmp.Or(s.GOOS, runtime.GOOS) != "darwin" {
			return errors.New("AppleScript sync is only available on macOS")
		}
		if err := s.ensureMusicRunning(ctx); err != nil {
			return err
		}
	}
	ids, err := s.Library.UnsyncedSongIDs(ctx)
	if err != nil {
		return err
	}

	result.TotalSongs = len(ids)
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return err
		}
		item := s.syncSong(ctx, id, push, settings.AppleMusicMethod == models.UnofficialSDK)
		if err := ctx.Err(); err != nil && item.Status == models.SyncFailed {
			return err // The song was interrupted; it didn't fail.
		}
		result.Results = append(result.Results, item)
		switch item.Status {
		case models.SyncFailed:
			result.FailureCount++
		case models.SyncAdded:
			result.SuccessCount++
			result.AddedCount++
		case models.SyncUpdated:
			result.SuccessCount++
			result.UpdatedCount++
		}
	}
	return nil
}

func (s *Syncer) ensureMusicRunning(ctx context.Context) error {
	running, err := s.musicRunning(ctx)
	if err != nil || running {
		return err
	}
	open, err := s.ConfirmOpen(ctx)
	if err != nil {
		return err
	}
	if !open {
		return errors.New("Apple Music must be open to continue")
	}
	if _, err := s.run(ctx, "open", "-a", "Music"); err != nil {
		return fmt.Errorf("failed to open Apple Music: %w", err)
	}
	for range openAttempts {
		running, err := s.musicRunning(ctx)
		if err != nil || running {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(cmp.Or(s.pollDelay, defaultPollDelay)):
		}
	}
	return errors.New("Apple Music did not finish opening")
}

// musicRunning fails only when ctx is cancelled, so that a killed pgrep isn't mistaken for
// "not running" and doesn't prompt the user.
func (s *Syncer) musicRunning(ctx context.Context) (bool, error) {
	_, err := s.run(ctx, "pgrep", "-x", "Music")
	return err == nil, ctx.Err()
}

// pushFunc adds a song to Apple Music or updates it, and saves its ID there.
type pushFunc func(ctx context.Context, song *models.SongReadable) (id string, added bool, err error)

func (s *Syncer) syncSong(ctx context.Context, songID int64, push pushFunc, toCloud bool) models.SyncItemResult {
	item := models.SyncItemResult{SongID: songID, Status: models.SyncFailed}
	failed := func(err error) models.SyncItemResult {
		slog.ErrorContext(ctx, "Apple Music sync failed", "song_id", songID, "song", item.SongName, "error", err)
		item.ErrorMessage = err.Error()
		return item
	}

	song, err := s.Library.GetSongReadable(ctx, songID)
	if err == nil && song == nil {
		err = errors.New("song not found")
	}
	if err != nil {
		return failed(fmt.Errorf("Failed to load song details: %w", err))
	}
	item.SongName = song.Name

	// A file that can't have tags can be the latest version of a song that has another one on
	// its way to iCloud. The upload itself refuses such files.
	if err := s.Library.WriteSongTags(ctx, songID); err != nil && !(toCloud && !metadata.CanWrite(song.Filepath)) {
		return failed(fmt.Errorf("Failed to write source metadata: %w", err))
	}
	var added bool
	if item.AppleMusicID, added, err = push(ctx, song); err != nil {
		return failed(err)
	}
	item.Status = models.SyncUpdated
	if added {
		item.Status = models.SyncAdded
	}
	return item
}

func (s *Syncer) pushToMusicApp(ctx context.Context, song *models.SongReadable) (id string, added bool, err error) {
	if id, err = s.findExistingTrack(ctx, song); err != nil {
		return "", false, fmt.Errorf("Failed to look up track: %w", err)
	}
	if id != "" {
		if err := s.updateTrack(ctx, id, song); err != nil {
			return "", false, fmt.Errorf("Failed to update track: %w", err)
		}
	} else {
		if id, err = s.addTrack(ctx, song); err != nil {
			return "", false, fmt.Errorf("Failed to add track: %w", err)
		}
		added = true
	}
	return id, added, markSynced(ctx, func(ctx context.Context) error {
		return s.Library.MarkSongSynced(ctx, song.ID, id, song.ChangeCount)
	})
}

// keepTrackNumber is for a song without an album: its file has no number, or that of a single. In
// Apple Music it keeps its own, as the sync to the app would otherwise take that for an edit.
func keepTrackNumber(tags *metadata.Tags, push models.ICloudPush) {
	if tags.TrackNumber != push.Values.TrackNumber {
		tags.TrackNumber, tags.TrackTotal = push.Values.TrackNumber, 0
	}
}

func (s *Syncer) refreshTracks(ctx context.Context, cloud CloudLibrary) error {
	if err := cloud.Refresh(ctx); err != nil {
		return err
	}
	return s.Library.RefreshICloudTracks(ctx, cloud.Account(), cloud.Tracks())
}

func (s *Syncer) pushToCloud(ctx context.Context, cloud CloudLibrary, song *models.SongReadable) (id string, added bool, err error) {
	replaced, replaceErr := s.replaceTracks(ctx, cloud, song.ID)
	if ctx.Err() != nil {
		return "", false, ctx.Err()
	}
	if replaced {
		// The list is newer now. With it, an album that was renamed as a whole is seen as such.
		if err := s.Library.RefreshICloudTracks(ctx, cloud.Account(), cloud.Tracks()); err != nil {
			return "", false, errors.Join(replaceErr, err)
		}
	}
	// The change count is read first: a change after that is pushed too, and once more later.
	push, err := s.Library.PrepareICloudPush(ctx, cloud.Account(), song.ID)
	if err != nil {
		return "", false, errors.Join(replaceErr, fmt.Errorf("Failed to load song details: %w", err))
	}
	// The details go to the song's current track, even if that can't get the new audio.
	if replaced && push.Synced || replaceErr != nil && cloud.Track(push.ID) == nil {
		return push.ID, false, replaceErr
	}
	if cloud.Track(push.ID) == nil && !push.Known {
		// An upload without an answer can be listed by now, even if it wasn't when the push began.
		if last, err := s.Library.LastICloudUpload(ctx, cloud.Account(), song.ID); err != nil {
			return "", false, errors.Join(replaceErr, err)
		} else if last != nil {
			if err := cloud.Refresh(ctx); err != nil {
				return "", false, errors.Join(replaceErr, err)
			}
			if err := s.startReplacements(ctx, cloud); err != nil {
				return "", false, errors.Join(replaceErr, err)
			}
			if push, err = s.Library.PrepareICloudPush(ctx, cloud.Account(), song.ID); err != nil {
				return "", false, errors.Join(replaceErr, fmt.Errorf("Failed to load song details: %w", err))
			}
		}
	}
	if push.MadeUp { // The user can have set the album in Apple Music since the push began.
		if err := s.refreshTracks(ctx, cloud); err != nil {
			return "", false, errors.Join(replaceErr, err)
		}
		if push, err = s.Library.PrepareICloudPush(ctx, cloud.Account(), song.ID); err != nil {
			return "", false, errors.Join(replaceErr, fmt.Errorf("Failed to load song details: %w", err))
		}
	}
	tags, _, err := s.Library.SongTags(ctx, song.ID)
	if err != nil {
		return "", false, errors.Join(replaceErr, fmt.Errorf("Failed to load song details: %w", err))
	}
	path, err := storage.StaticFilePath(s.StaticPath, push.File)
	if err != nil {
		return "", false, errors.Join(replaceErr, err)
	}
	keepTrackNumber(&tags, push)
	track, added, err := cloud.Push(ctx, icloud.Song{
		ID: push.ID, Known: push.Known, Edit: push.Edit, InMusicApp: deref(song.AppleMusicID) != "", EarlierMS: push.EarlierMS,
		Taken: func(id string) (taken, shared bool, err error) { return s.taken(ctx, cloud, id, song.ID, path) },
		Path:  path, Tags: tags,
		BeforeUpload: func() error { return cmp.Or(replaceErr, s.startUpload(ctx, cloud, song.ID, push)) },
	})
	if errors.Is(err, icloud.ErrMissing) {
		return "", false, errors.Join(replaceErr, err, s.Library.MissICloudSong(ctx, cloud.Account(), push.ID))
	}
	if _, failed := errors.AsType[*icloud.UploadFailure](err); failed {
		err = errors.Join(err, s.Library.FailICloudUpload(context.WithoutCancel(ctx), cloud.Account(), song.ID))
	}
	if errors.Is(err, errUnknown) || errors.Is(err, errNotListed) || errors.Is(err, errNotKnown) {
		return "", false, err
	}
	if err != nil {
		return "", false, errors.Join(replaceErr, fmt.Errorf("Failed to upload: %w", err))
	}
	if !added && push.ID == "" {
		push.File = "" // It was found by its name, and can have an earlier file of the song.
	}
	return track.ID, added, errors.Join(replaceErr, markSynced(ctx, func(ctx context.Context) error {
		return s.Library.MarkSongUploaded(ctx, cloud.Account(), song.ID, track, push)
	}))
}

// taken reports whether another song has a track, and whether that has the same audio as this one.
// Otherwise two different songs with one name would end up with one of the two in iCloud. The new
// version of another song counts too, before that is linked to it.
func (s *Syncer) taken(ctx context.Context, cloud CloudLibrary, trackID string, songID int64, path string) (taken, shared bool, err error) {
	active, givenUp, err := s.Library.ICloudVersions(ctx, cloud.Account())
	if err != nil {
		return false, false, err
	}
	// The old track of a replacement can be deleted already, if Apple's answer to that got lost.
	if slices.ContainsFunc(active, func(v models.ICloudNewVersion) bool { return v.OldID == trackID }) {
		return true, false, nil
	}
	for _, v := range slices.Concat(active, givenUp) {
		if track := cloud.Track(trackID); track == nil || !v.MayBe(*track) {
			continue
		} else if v.CloudID == 0 {
			return false, false, errNotKnown
		}
		return true, false, nil
	}
	files, err := s.Library.FilesOfICloudTrack(ctx, trackID, songID)
	if err != nil || len(files) == 0 {
		return false, false, err
	}
	ours, err := audio.Hash(ctx, path)
	if err != nil {
		return true, false, ctx.Err()
	}
	for _, file := range files {
		full, err := storage.StaticFilePath(s.StaticPath, file)
		if err != nil {
			continue
		}
		if theirs, err := audio.Hash(ctx, full); err == nil && theirs == ours {
			return true, true, nil
		}
	}
	return true, false, ctx.Err()
}

var errNotKnown = errors.New("a track in Apple Music is this song or the new version of a similar one, and the app can't tell yet. Sync again later")

var errNotListed = errors.New("Apple Music doesn't list this song at the moment, so it wasn't uploaded again")

// startUpload makes sure that Apple doesn't have the song yet, and notes that it is uploaded now.
// A list that lacks the song proves nothing, because it can lag behind.
func (s *Syncer) startUpload(ctx context.Context, cloud CloudLibrary, songID int64, push models.ICloudPush) error {
	if push.ID != "" { // It can be from another account.
		if kind, err := cloud.Kind(ctx, push.ID); err != nil || kind != models.ICloudNotFound {
			return cmp.Or(err, errNotListed)
		}
	}
	last, err := s.Library.LastICloudUpload(ctx, cloud.Account(), songID)
	if err != nil {
		return err
	}
	if last != nil && !s.lost(last.Unix()) {
		return errUnknown
	}
	return s.Library.StartICloudUpload(ctx, cloud.Account(), songID, push, cloud.Tracks(), s.now())
}

// markSynced ignores cancellation: Apple Music already has the track, so its ID must be
// saved even if the sync was just cancelled.
func markSynced(ctx context.Context, mark func(context.Context) error) error {
	if err := mark(context.WithoutCancel(ctx)); err != nil {
		return fmt.Errorf("Failed to mark as synced: %w", err)
	}
	return nil
}

// findExistingTrack looks for the song's track by its saved persistent ID, then by name and
// artist. It returns "" only when the lookups succeed and find nothing: after an error the
// track may still exist, and adding it could create a duplicate.
func (s *Syncer) findExistingTrack(ctx context.Context, song *models.SongReadable) (string, error) {
	if id := deref(song.AppleMusicID); id != "" {
		exists, err := s.trackExists(ctx, id)
		if err != nil {
			return "", err
		}
		if exists {
			return id, nil
		}
	}

	var args argv
	return s.tellMusic(ctx, fmt.Sprintf(`
		set matches to (every track of playlist "Library" whose name is %s and artist is %s)
		if (count of matches) > 0 then
			return persistent ID of first item of matches
		else
			return ""
		end if`, args.add(song.Name), args.add(song.Artist)), args)
}

func (s *Syncer) trackExists(ctx context.Context, trackID string) (bool, error) {
	var args argv
	// Only errAENoSuchObject (-1728) means "missing". Any other error, such as a timeout,
	// must fail the script.
	out, err := s.tellMusic(ctx, fmt.Sprintf(`
		try
			get first track whose persistent ID is %s
			return "true"
		on error number -1728
			return "false"
		end try`, args.add(trackID)), args)
	if err != nil {
		return false, err
	}
	switch out {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	return false, fmt.Errorf("unexpected track lookup output %q", out)
}

func (s *Syncer) updateTrack(ctx context.Context, trackID string, song *models.SongReadable) error {
	album, err := s.Library.EffectiveAlbumName(ctx, *song)
	if err != nil {
		return err
	}
	var args argv
	find := "set t to first track whose persistent ID is " + args.add(trackID)
	metadata := metadataScript(&args, "t", song, album)
	artwork, err := s.artworkScript(&args, "t", song)
	if err != nil {
		return err
	}
	_, err = s.tellMusic(ctx, find+"\n"+metadata+"\n"+artwork, args)
	return err
}

// addTrack returns the new track's persistent ID.
func (s *Syncer) addTrack(ctx context.Context, song *models.SongReadable) (string, error) {
	album, err := s.Library.EffectiveAlbumName(ctx, *song)
	if err != nil {
		return "", err
	}
	path, err := storage.StaticFilePath(s.StaticPath, song.Filepath)
	if err != nil {
		return "", err
	}
	var args argv
	add := "set newTrack to add POSIX file " + args.add(path)
	metadata := metadataScript(&args, "newTrack", song, album)
	id, err := s.tellMusic(ctx, add+"\n"+metadata+"\nreturn persistent ID of newTrack", args)
	if err != nil {
		return "", err
	}
	if id == "" {
		return "", errors.New("Apple Music returned no track ID")
	}
	return id, nil
}

// argv collects the untrusted values of a script.
type argv []string

// add appends a value and returns the AppleScript expression that reads it.
func (a *argv) add(value string) string {
	*a = append(*a, value)
	return fmt.Sprintf("(item %d of argv)", len(*a))
}

func metadataScript(args *argv, track string, song *models.SongReadable, album string) string {
	lines := []string{
		fmt.Sprintf("set name of %s to %s", track, args.add(song.Name)),
		fmt.Sprintf("set artist of %s to %s", track, args.add(song.Artist)),
		// Always set, so an empty name clears the album of a song that left one.
		fmt.Sprintf("set album of %s to %s", track, args.add(album)),
	}
	if song.Genre != nil {
		lines = append(lines, fmt.Sprintf("set genre of %s to %s", track, args.add(*song.Genre)))
	}
	if song.Year != nil {
		lines = append(lines, fmt.Sprintf("set year of %s to %d", track, *song.Year))
	}
	if song.TrackNumber != nil {
		lines = append(lines, fmt.Sprintf("set track number of %s to %d", track, *song.TrackNumber))
	}
	return strings.Join(lines, "\n")
}

func (s *Syncer) artworkScript(args *argv, track string, song *models.SongReadable) (string, error) {
	artwork := deref(song.ArtworkPath)
	if artwork == "" && song.Album != nil {
		artwork = deref(song.Album.ArtworkPath)
	}
	if artwork == "" {
		return fmt.Sprintf("if (count of artworks of %[1]s) > 0 then delete every artwork of %[1]s", track), nil
	}
	path, err := storage.StaticFilePath(s.StaticPath, artwork)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(`set artworkFile to POSIX file %[2]s
		set artworkData to read artworkFile as picture
		if (count of artworks of %[1]s) = 0 then
			make new artwork at end of artworks of %[1]s with properties {data:artworkData}
		else
			set data of artwork 1 of %[1]s to artworkData
		end if`, track, args.add(path)), nil
}

func (s *Syncer) tellMusic(ctx context.Context, body string, args argv) (string, error) {
	return s.osascript(ctx, "on run argv\ntell application \"Music\"\n"+body+"\nend tell\nend run", args)
}

// osascript runs a script and returns its trimmed output.
func (s *Syncer) osascript(ctx context.Context, script string, args argv) (string, error) {
	// Without "--", osascript would read a song titled "-e" as an option and run the next
	// value, the artist, as script source.
	out, err := s.run(ctx, "osascript", append([]string{"-e", script, "--"}, args...)...)
	return strings.TrimSpace(out), err
}

func (s *Syncer) run(ctx context.Context, name string, args ...string) (string, error) {
	if s.Run != nil {
		return s.Run(ctx, name, args...)
	}
	return runCommand(ctx, name, args...)
}

func runCommand(ctx context.Context, name string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, name, args...).Output()
	if err != nil {
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			if stderr := strings.TrimSpace(string(exit.Stderr)); stderr != "" {
				return "", fmt.Errorf("%s: %w: %s", name, err, stderr)
			}
		}
		return "", fmt.Errorf("%s: %w", name, err)
	}
	return string(out), nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
