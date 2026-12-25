package applemusic

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"time"

	"leaks-manager/internal/audio"
	"leaks-manager/internal/icloud"
	"leaks-manager/internal/models"
	"leaks-manager/internal/storage"
)

// A song that got a better file in the app needs a new track in iCloud, because the audio of
// a track can't be changed. The steps are: upload the new version, make sure that it arrived,
// link the song to it, and only then delete the old track. Each step is stored before the
// next one, so that the next sync goes on where this one stopped. Whatever is unclear leaves
// the old track alone.

// Replacements is where the state of the replacements is.
type Replacements interface {
	RefreshICloudReplacements(ctx context.Context, account string, tracks []models.ICloudTrack) error
	ICloudReplacements(ctx context.Context, account string, songID int64) ([]models.ICloudReplacement, error)
	OrphanedICloudReplacements(ctx context.Context, account string) ([]models.ICloudReplacement, error)
	SaveICloudReplacement(ctx context.Context, r models.ICloudReplacement) error
	SkipICloudReplacement(ctx context.Context, oldID string) error
	LinkICloudReplacement(ctx context.Context, account string, r models.ICloudReplacement, track models.ICloudTrack) (linked bool, err error)
	FinishICloudReplacement(ctx context.Context, r models.ICloudReplacement) error
	IgnoreICloudTrack(ctx context.Context, trackID string) error
	SongFile(ctx context.Context, relPath string) (fullPath string, err error)
}

// Replacer is what a replacement needs from *icloud.Library.
type Replacer interface {
	Refresh(ctx context.Context) error
	Track(id string) *models.ICloudTrack
	Uploaded(cloudID uint32) *models.ICloudTrack
	WithTitle(title string) []models.ICloudTrack
	Kind(ctx context.Context, id string) (models.ICloudKind, error)
	Tags(v icloud.NewVersion) (tags models.ICloudTags, ms int, err error)
	UploadNewVersion(ctx context.Context, v icloud.NewVersion) (models.ICloudTrack, error)
	Download(ctx context.Context, id string, dst io.Writer) error
	CarryOver(ctx context.Context, oldID, newID string, uploadedWith models.ICloudTags) (models.ICloudTrack, error)
	Delete(ctx context.Context, oldID, newID string, oldMS int, uploadedWith models.ICloudTags) error
}

const (
	// confirmAttempts is how often to look whether Apple is done with an upload.
	confirmAttempts     = 5
	defaultConfirmDelay = 4 * time.Second
	// giveUpAfter is how long an upload that never reported back may lack its audio.
	giveUpAfter = time.Hour
)

var (
	errNotReady  = errors.New("Apple Music isn't done with the new version yet. The old one is still there: sync again later")
	errOldGone   = errors.New("Apple Music doesn't list the old version of this song, so nothing was replaced there")
	errNotUpload = errors.New("the version in Apple Music isn't one that you uploaded, so it wasn't replaced")
	errManyNew   = errors.New("Apple Music has several new songs with this title, so the app can't tell which one it uploaded. Delete the ones that you don't want there")
	errNewGone   = errors.New("the new version was deleted in Apple Music, so the old one was kept there")
	errNoAudio   = errors.New("an interrupted upload left a song without audio in Apple Music, which you can delete there. The next sync uploads the new version again")
	errDiffers   = errors.New("the new version in Apple Music doesn't sound like the file here, so the old one wasn't deleted")
)

// startReplacements brings the replacements up to date with the list of tracks.
func (s *Syncer) startReplacements(ctx context.Context, cloud CloudLibrary) error {
	if err := s.Library.RefreshICloudReplacements(ctx, cloud.Account(), cloud.Tracks()); err != nil {
		return err
	}
	orphans, err := s.Library.OrphanedICloudReplacements(ctx, cloud.Account())
	if err != nil {
		return err
	}
	// The user deleted these songs here, which leaves iCloud as it is. Only make sure that
	// what was uploaded doesn't come back as a new song.
	for _, r := range orphans {
		ids := []string{r.NewTrackID}
		if r.State == models.ReplacementUploading {
			for _, track := range newcomers(cloud, r) {
				ids = append(ids, track.ID)
			}
		} else if track := cloud.Uploaded(r.NewCloudID); track != nil && r.NewCloudID != 0 {
			ids = append(ids, track.ID)
		}
		for _, id := range ids {
			if id == "" {
				continue
			}
			if err := s.Library.IgnoreICloudTrack(ctx, id); err != nil {
				return err
			}
		}
		if err := s.Library.FinishICloudReplacement(ctx, r); err != nil {
			return err
		}
	}
	return nil
}

// newcomers are the tracks that can be from an upload that didn't report back.
func newcomers(cloud Replacer, r models.ICloudReplacement) (tracks []models.ICloudTrack) {
	for _, track := range cloud.WithTitle(r.Title) {
		if track.ID != r.OldID && !slices.Contains(r.Before, track.CloudID) && icloud.SameLength(track.DurationMS, r.DurationMS) {
			tracks = append(tracks, track)
		}
	}
	return tracks
}

// replaceTracks gives the song's track in iCloud the audio that the song has here. It returns
// whether there was anything to do.
func (s *Syncer) replaceTracks(ctx context.Context, cloud CloudLibrary, songID int64) (replaced bool, err error) {
	// A song that was upgraded again during an upload needs a second round.
	for range 3 {
		todo, err := s.Library.ICloudReplacements(ctx, cloud.Account(), songID)
		if err != nil || len(todo) == 0 {
			return replaced, err
		}
		for _, r := range todo {
			if err := s.replaceTrack(ctx, cloud, songID, r); err != nil {
				return replaced, err
			}
			replaced = true
		}
	}
	return replaced, nil
}

func (s *Syncer) replaceTrack(ctx context.Context, cloud CloudLibrary, songID int64, r models.ICloudReplacement) (err error) {
	if r.State == models.ReplacementUploading {
		if r, err = s.findUpload(ctx, cloud, songID, r); err != nil || r.State == "" {
			return err
		}
	}
	if r.State == models.ReplacementWanted {
		if r, err = s.uploadNewVersion(ctx, cloud, songID, r); err != nil || r.State == "" {
			return err
		}
	}
	if r.State == models.ReplacementUploaded {
		track, err := s.confirm(ctx, cloud, r)
		if err != nil {
			return err
		}
		r.NewTrackID = track.ID
		if err := s.Library.SaveICloudReplacement(ctx, r); err != nil {
			return err
		}
		if track, err = cloud.CarryOver(ctx, r.OldID, track.ID, r.OldTags); err != nil {
			return err
		}
		linked, err := s.Library.LinkICloudReplacement(ctx, cloud.Account(), r, track)
		if err != nil || !linked {
			return err
		}
	}
	return s.deleteOld(ctx, cloud, r)
}

// findUpload finds out what became of an upload that didn't report back. The state of the
// result is empty if there is nothing left to do.
func (s *Syncer) findUpload(ctx context.Context, cloud CloudLibrary, songID int64, r models.ICloudReplacement) (models.ICloudReplacement, error) {
	none := models.ICloudReplacement{}
	if err := cloud.Refresh(ctx); err != nil {
		return none, err
	}
	switch found := newcomers(cloud, r); len(found) {
	case 1:
		r.State, r.NewCloudID, r.NewTrackID, r.AdoptedAt = models.ReplacementUploaded, found[0].CloudID, found[0].ID, time.Now().Unix()
	case 0:
		r.State = models.ReplacementWanted
		song, err := s.Library.GetSongReadable(ctx, songID)
		if err != nil {
			return none, err
		}
		if song != nil && song.Filepath == r.HadFile { // The user undid the upgrade.
			return none, s.Library.FinishICloudReplacement(ctx, r)
		}
	default:
		return none, errManyNew
	}
	return r, s.Library.SaveICloudReplacement(ctx, r)
}

func (s *Syncer) uploadNewVersion(ctx context.Context, cloud CloudLibrary, songID int64, r models.ICloudReplacement) (models.ICloudReplacement, error) {
	none := models.ICloudReplacement{}
	skip := func(reason error) (models.ICloudReplacement, error) {
		return none, errors.Join(reason, s.Library.SkipICloudReplacement(ctx, r.OldID))
	}
	push, err := s.Library.PrepareICloudPush(ctx, cloud.Account(), songID)
	if err != nil {
		return none, fmt.Errorf("Failed to load song details: %w", err)
	}
	if err := cloud.Refresh(ctx); err != nil {
		return none, err
	}
	old := cloud.Track(r.OldID)
	if old == nil || push.ID != r.OldID || r.OldDurationMS > 0 && !icloud.SameLength(old.DurationMS, r.OldDurationMS) {
		return skip(errOldGone)
	}
	switch kind, err := cloud.Kind(ctx, r.OldID); {
	case err != nil:
		return none, err
	case kind == models.ICloudFromCatalog:
		return skip(errNotUpload)
	case kind != models.ICloudUploaded:
		return none, errors.New("Apple Music doesn't say what the old version is, so it wasn't replaced yet")
	}

	tags, _, err := s.Library.SongTags(ctx, songID)
	if err != nil {
		return none, fmt.Errorf("Failed to load song details: %w", err)
	}
	keepTrackNumber(&tags, push)
	path, err := storage.StaticFilePath(s.StaticPath, push.File)
	if err != nil {
		return none, err
	}
	if push.Edit == nil && push.Synced { // Nobody knows the baseline, but nothing changed here.
		push.Edit = &models.ICloudEdit{}
	}
	version := icloud.NewVersion{OldID: r.OldID, Edit: push.Edit, Full: tags, Path: path}
	if tags.Cover != nil {
		version.Cover = tags.Cover.Data
	}
	next, ms, err := cloud.Tags(version)
	if err != nil {
		return none, err
	}

	r.State, r.OldDurationMS, r.OldTags = models.ReplacementUploading, old.DurationMS, old.Tags
	r.Title, r.DurationMS, r.SentFile, r.Push = next.Title, ms, push.File, push
	r.NewCloudID, r.NewTrackID, r.AdoptedAt, r.Before = 0, "", 0, nil
	if r.SentHash, err = hashFile(path); err != nil {
		return none, err
	}
	for _, track := range cloud.WithTitle(next.Title) {
		r.Before = append(r.Before, track.CloudID)
	}
	if err := s.Library.SaveICloudReplacement(ctx, r); err != nil {
		return none, err
	}
	track, err := cloud.UploadNewVersion(ctx, version)
	saveCtx := context.WithoutCancel(ctx) // Apple has it, or not, whether or not the user just quit.
	if failure, ok := errors.AsType[*icloud.UploadFailure](err); ok {
		if failure.CloudID != 0 {
			r.Before = append(r.Before, failure.CloudID)
			if left := cloud.Uploaded(failure.CloudID); left != nil && left.ID != "" {
				err = errors.Join(err, s.Library.IgnoreICloudTrack(saveCtx, left.ID))
			}
		}
		r.State = models.ReplacementWanted
		return none, errors.Join(fmt.Errorf("Failed to upload: %w", err), s.Library.SaveICloudReplacement(saveCtx, r))
	}
	if err != nil { // The next sync looks for it.
		return none, fmt.Errorf("Failed to upload: %w", err)
	}
	r.State, r.NewCloudID, r.NewTrackID = models.ReplacementUploaded, track.CloudID, track.ID
	return r, s.Library.SaveICloudReplacement(saveCtx, r)
}

// confirm makes sure that the new track is there with the audio that was sent.
func (s *Syncer) confirm(ctx context.Context, cloud CloudLibrary, r models.ICloudReplacement) (track models.ICloudTrack, err error) {
	for attempt := range confirmAttempts {
		if attempt > 0 {
			if err := s.wait(ctx); err != nil {
				return track, err
			}
		}
		track, err = s.confirmOnce(ctx, cloud, r)
		if !errors.Is(err, errNotReady) && !errors.Is(err, icloud.ErrNoUpload) {
			return track, err
		}
	}
	if cloud.Uploaded(r.NewCloudID) == nil {
		gone := r.NewTrackID == ""
		if !gone {
			kind, err := cloud.Kind(ctx, r.NewTrackID)
			gone = err == nil && kind == models.ICloudNotFound
		}
		if gone {
			r.State = models.ReplacementWanted
			return track, errors.Join(errNewGone, s.Library.SaveICloudReplacement(ctx, r))
		}
	}
	if errors.Is(err, icloud.ErrNoUpload) && r.AdoptedAt > 0 && time.Since(time.Unix(r.AdoptedAt, 0)) > giveUpAfter {
		r.State = models.ReplacementWanted
		return track, errors.Join(errNoAudio, s.Library.IgnoreICloudTrack(ctx, track.ID), s.Library.SaveICloudReplacement(ctx, r))
	}
	return track, errNotReady
}

func (s *Syncer) confirmOnce(ctx context.Context, cloud CloudLibrary, r models.ICloudReplacement) (track models.ICloudTrack, err error) {
	if err := cloud.Refresh(ctx); err != nil {
		return track, err
	}
	found := cloud.Uploaded(r.NewCloudID)
	if found == nil || found.ID == "" {
		return track, errNotReady
	}
	track = *found
	if track.ID == r.OldID || !icloud.SameLength(track.DurationMS, r.DurationMS) {
		return track, errDiffers
	}
	switch kind, err := cloud.Kind(ctx, track.ID); {
	case err != nil:
		return track, err
	case kind == models.ICloudFromCatalog:
		return track, errDiffers
	case kind != models.ICloudUploaded:
		return track, errNotReady
	}

	file, err := os.CreateTemp("", "leaks-manager-confirm-*")
	if err != nil {
		return track, err
	}
	defer os.Remove(file.Name())
	err = cloud.Download(ctx, track.ID, file)
	if err := errors.Join(err, file.Close()); err != nil {
		return track, err
	}
	// The file here can have got other tags since then.
	if hash, err := hashFile(file.Name()); err != nil || hash == r.SentHash {
		return track, err
	}
	sent, err := s.Library.SongFile(ctx, r.SentFile)
	if err != nil {
		return track, err
	}
	same, err := sameAudio(ctx, sent, file.Name(), r.DurationMS)
	if err == nil && !same {
		err = errDiffers
	}
	return track, err
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	_, err = io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), err
}

// sameAudio compares what was sent with what Apple has, if that isn't the same file.
// If the file that was sent is gone, what Apple has must at least play for as long.
func sameAudio(ctx context.Context, sent, received string, ms int) (bool, error) {
	theirs, err := audio.Load(ctx, received)
	if err != nil {
		return false, fmt.Errorf("check the new version in Apple Music: %w", err)
	}
	if sent == "" {
		return math.Abs(theirs.Seconds*1000-float64(ms)) < 2000, nil
	}
	ours, err := audio.Load(ctx, sent)
	if err != nil {
		return false, fmt.Errorf("check the new version in Apple Music: %w", err)
	}
	c, err := audio.Compare(ctx, ours, theirs)
	return c.Sameness == audio.Same && c.ExtraStart+c.ExtraEnd == 0, err
}

// deleteOld is the last step. The song has its new track already.
func (s *Syncer) deleteOld(ctx context.Context, cloud CloudLibrary, r models.ICloudReplacement) error {
	err := cloud.Delete(ctx, r.OldID, r.NewTrackID, r.OldDurationMS, r.OldTags)
	switch {
	case errors.Is(err, icloud.ErrInDoubt): // That won't change.
		return errors.Join(err, s.Library.FinishICloudReplacement(ctx, r))
	case errors.Is(err, icloud.ErrNotListed):
		if kind, lookupErr := cloud.Kind(ctx, r.NewTrackID); lookupErr == nil && kind == models.ICloudNotFound {
			return errors.Join(errNewGone, s.Library.FinishICloudReplacement(ctx, r))
		}
		return err
	case err != nil:
		return fmt.Errorf("Failed to delete the old version: %w", err)
	}
	if cloud.Track(r.OldID) != nil {
		return errors.New("Apple Music still lists the old version. The next sync tries again to delete it")
	}
	// A list can lack a track by mistake.
	for attempt := range confirmAttempts {
		if attempt > 0 {
			if err := s.wait(ctx); err != nil {
				return err
			}
		}
		kind, err := cloud.Kind(ctx, r.OldID)
		if err != nil {
			return err
		}
		if kind == models.ICloudNotFound {
			return s.Library.FinishICloudReplacement(ctx, r)
		}
	}
	return errors.New("Apple Music isn't done deleting the old version. The next sync looks again")
}

func (s *Syncer) wait(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(cmp.Or(s.ConfirmDelay, defaultConfirmDelay)):
		return nil
	}
}
