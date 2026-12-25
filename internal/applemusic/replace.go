package applemusic

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"slices"
	"time"

	"leaks-manager/internal/audio"
	"leaks-manager/internal/icloud"
	"leaks-manager/internal/metadata"
	"leaks-manager/internal/models"
	"leaks-manager/internal/storage"
)

// A song that got a better file in the app needs a new track in iCloud, because the audio of
// a track can't be changed. The steps are: upload the new version, make sure that it arrived,
// link the song to it, and only then delete the old track. Each step is stored before the
// next one, so that the next sync goes on where this one stopped. Whatever is unclear leaves
// the old track alone.
//
// Apple's list can lag behind an upload. So a track that it lacks is only gone if Apple doesn't
// find its ID either, and an upload that nobody knows anything about is only repeated after
// lostAfter. If it turns up later, the song gets it, or it is ignored.

// Replacements is where the state of the replacements is.
type Replacements interface {
	RefreshICloudReplacements(ctx context.Context, account string, tracks []models.ICloudTrack) error
	ICloudReplacements(ctx context.Context, account string, songID int64) ([]models.ICloudReplacement, error)
	StartICloudVersion(ctx context.Context, account string, r *models.ICloudReplacement) error
	SaveICloudVersion(ctx context.Context, v models.ICloudNewVersion) error
	SaveICloudReplacement(ctx context.Context, r models.ICloudReplacement) error
	ICloudVersions(ctx context.Context, account string) (active, givenUp []models.ICloudNewVersion, err error)
	AdoptICloudVersion(ctx context.Context, v models.ICloudNewVersion) (adopted bool, err error)
	ForgetICloudVersion(ctx context.Context, v models.ICloudNewVersion) error
	LinkICloudReplacement(ctx context.Context, account string, songID int64, r models.ICloudReplacement, track models.ICloudTrack, oldGone bool) error
	UnlinkICloudReplacement(ctx context.Context, account string, songID int64, r models.ICloudReplacement, old models.ICloudTrack) error
	FinishICloudReplacement(ctx context.Context, r models.ICloudReplacement) error
	ICloudTrackInUse(ctx context.Context, trackID string, exceptSongID int64) (bool, error)
	ICloudArtworkChanged(ctx context.Context, account, trackID string) (bool, error)
	IgnoreICloudTrack(ctx context.Context, trackID string) error
	SongFile(ctx context.Context, relPath string) (fullPath string, err error)
}

// Replacer is what a replacement needs from *icloud.Library.
type Replacer interface {
	Track(id string) *models.ICloudTrack
	Uploaded(cloudID uint32) *models.ICloudTrack
	Kind(ctx context.Context, id string) (models.ICloudKind, error)
	Tags(v icloud.NewVersion) (tags models.ICloudTags, ms int, err error)
	UploadNewVersion(ctx context.Context, v icloud.NewVersion) (models.ICloudTrack, error)
	Download(ctx context.Context, id string, dst io.Writer) error
	TrackArtwork(ctx context.Context, id string) ([]byte, error)
	CarryOver(ctx context.Context, oldID, newID string, uploadedWith models.ICloudTags) (models.ICloudTrack, error)
	Delete(ctx context.Context, oldID, newID string, oldMS int, last func() error) error
}

const (
	// confirmAttempts is how often to look whether Apple is done with an upload.
	confirmAttempts     = 5
	defaultConfirmDelay = 4 * time.Second
	// lostAfter is how long an upload can take to show up in Apple's list, or to get its audio.
	lostAfter = time.Hour
)

var (
	errNotReady  = errors.New("Apple Music isn't done with the new version yet. The old one is still there: sync again later")
	errUnknown   = errors.New("an upload of this song was interrupted, and Apple Music doesn't list it yet. If it doesn't turn up within an hour, the app uploads the song again")
	errOldGone   = errors.New("Apple Music doesn't list the old version of this song, so nothing was replaced there")
	errNotUpload = errors.New("the version in Apple Music isn't one that you uploaded, so it wasn't replaced")
	errNewGone   = errors.New("the new version isn't in Apple Music any more, so the song has the old one there. The next sync uploads the new version again")
	errNoAudio   = errors.New("an interrupted upload left a song without audio in Apple Music, which you can delete there. The next sync uploads the new version again")
	errDiffers   = errors.New("the new version in Apple Music doesn't sound like the file here, so the old one wasn't deleted")
	errGivenUp   = errors.New("Apple Music made something else of the new version, so the song has the old one there. You can delete the new one in Apple Music")
	errShared    = errors.New("another song here has the same track in Apple Music, so the track wasn't replaced. If the two are the same song, delete one of them here")
)

func (s *Syncer) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// lost reports whether an upload won't show up any more, as far as anyone can tell.
func (s *Syncer) lost(startedAt int64) bool { return s.now().Sub(time.Unix(startedAt, 0)) > lostAfter }

// startReplacements brings the replacements up to date with the list of tracks.
func (s *Syncer) startReplacements(ctx context.Context, cloud CloudLibrary) error {
	if err := s.Library.RefreshICloudReplacements(ctx, cloud.Account(), cloud.Tracks()); err != nil {
		return err
	}
	_, givenUp, err := s.Library.ICloudVersions(ctx, cloud.Account())
	if err != nil {
		return err
	}
	for _, v := range givenUp {
		if err := s.settleVersion(ctx, cloud, v); ctx.Err() != nil {
			return ctx.Err()
		} else if err != nil { // It can wait for the next sync.
			slog.WarnContext(ctx, "look for an earlier upload in Apple Music", "err", err)
		}
	}
	return nil
}

// settleVersion deals with an upload that turned up after the app gave up on it.
func (s *Syncer) settleVersion(ctx context.Context, cloud CloudLibrary, v models.ICloudNewVersion) error {
	found, _, err := s.findVersion(ctx, cloud, &v)
	if err != nil {
		return err
	}
	if found == nil || found.ID == "" {
		return s.Library.SaveICloudVersion(ctx, v)
	}
	switch _, sound, err := s.holds(ctx, cloud, v, found.ID); {
	case errors.Is(err, errNotReady) || errors.Is(err, icloud.ErrNoUpload):
		if !s.lost(v.StartedAt) {
			return nil // It isn't a song either, as long as this is known.
		}
	case err != nil && !errors.Is(err, errDiffers):
		return err
	case sound:
		v.CloudID, v.TrackID = found.CloudID, found.ID
		if adopted, err := s.Library.AdoptICloudVersion(ctx, v); err != nil || adopted {
			return err
		}
	}
	if err := s.Library.IgnoreICloudTrack(ctx, found.ID); err != nil {
		return err
	}
	return s.Library.ForgetICloudVersion(ctx, v)
}

// findVersion looks for an upload in the list of tracks, and notes the similar tracks that are
// something else. unsure are those that Apple doesn't have the audio of yet. The same file can
// have been uploaded several times: then a replacement that needs one of the tracks goes first.
func (s *Syncer) findVersion(ctx context.Context, cloud CloudLibrary, v *models.ICloudNewVersion) (found *models.ICloudTrack, unsure []models.ICloudTrack, err error) {
	active, givenUp, err := s.Library.ICloudVersions(ctx, cloud.Account())
	if err != nil {
		return nil, nil, err
	}
	isActive := slices.ContainsFunc(active, func(o models.ICloudNewVersion) bool { return o.ID == v.ID })
	for _, track := range cloud.Tracks() {
		if !v.MayBe(track) {
			continue
		}
		others := func(o models.ICloudNewVersion) bool { return o.ID != v.ID && o.CloudID == track.CloudID }
		wanted := func(o models.ICloudNewVersion) bool { return !isActive && o.MayBe(track) }
		if slices.ContainsFunc(active, others) || slices.ContainsFunc(givenUp, others) || slices.ContainsFunc(active, wanted) {
			continue
		}
		if v.CloudID != 0 {
			return &track, nil, nil
		}
		switch is, err := s.isVersion(ctx, cloud, *v, track, slices.Concat(active, givenUp)); {
		case errors.Is(err, errNotReady) || errors.Is(err, icloud.ErrNoUpload):
			unsure = append(unsure, track)
		case err != nil:
			return nil, nil, err
		case is:
			return &track, nil, nil
		default:
			v.Before = append(v.Before, track.CloudID)
		}
	}
	return nil, unsure, nil
}

// isVersion reports whether a track is an upload, whose number nobody knows. It can also be the
// user's own upload of the same song. So its details have to be those that were sent. If Apple
// has exactly the file that was sent, most of them are enough, because the user can have edited
// the track since.
func (s *Syncer) isVersion(ctx context.Context, cloud CloudLibrary, v models.ICloudNewVersion, track models.ICloudTrack, all []models.ICloudNewVersion) (bool, error) {
	if used, err := s.Library.ICloudTrackInUse(ctx, track.ID, 0); err != nil || used {
		return false, err
	}
	hash, sound, err := s.holds(ctx, cloud, v, track.ID)
	if errors.Is(err, errDiffers) {
		return false, nil
	}
	same := hash == v.Hash
	if !same && slices.ContainsFunc(all, func(o models.ICloudNewVersion) bool { return hash == o.Hash }) {
		return false, err // Another upgrade of the song can sound the same.
	}
	return track.Tags == v.Tags && sound || same && mostlyEqual(track.Tags, v.Tags), err
}

func mostlyEqual(tags, sent models.ICloudTags) bool {
	equal, all := 0, 0
	count := func(empty, same bool) {
		if !empty {
			all++
		}
		if !empty && same {
			equal++
		}
	}
	count(sent.Title == "", tags.Title == sent.Title)
	count(sent.Artist == "", tags.Artist == sent.Artist)
	count(sent.Album == "", tags.Album == sent.Album)
	count(sent.AlbumArtist == "", tags.AlbumArtist == sent.AlbumArtist)
	count(sent.Genre == "", tags.Genre == sent.Genre)
	count(sent.Composer == "", tags.Composer == sent.Composer)
	count(sent.Year == 0, tags.Year == sent.Year)
	count(sent.TrackNumber == 0, tags.TrackNumber == sent.TrackNumber)
	return 2*equal > all
}

// holds compares the audio of a track with what was sent. It also returns the hash of what Apple has.
func (s *Syncer) holds(ctx context.Context, cloud CloudLibrary, v models.ICloudNewVersion, trackID string) (hash string, sound bool, err error) {
	switch kind, err := cloud.Kind(ctx, trackID); {
	case err != nil:
		return "", false, err
	case kind == models.ICloudFromCatalog:
		return "", false, errDiffers
	case kind != models.ICloudUploaded:
		return "", false, errNotReady
	}
	file, err := os.CreateTemp("", "leaks-manager-confirm-*")
	if err != nil {
		return "", false, err
	}
	defer os.Remove(file.Name())
	err = cloud.Download(ctx, trackID, file)
	if err := errors.Join(err, file.Close()); err != nil {
		return "", false, err
	}
	if hash, err = hashFile(file.Name()); err != nil || hash == v.Hash {
		return hash, err == nil, err
	}
	sent, err := s.Library.SongFile(ctx, v.File)
	if err != nil {
		return "", false, err
	}
	sound, err = sameAudio(ctx, sent, file.Name(), v.DurationMS)
	return hash, sound, err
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
			replaced = true
			if err := s.replaceTrack(ctx, cloud, songID, r); err != nil {
				return replaced, err
			}
		}
	}
	return replaced, nil
}

func (s *Syncer) replaceTrack(ctx context.Context, cloud CloudLibrary, songID int64, r models.ICloudReplacement) (err error) {
	if r.State == models.ReplacementUploading {
		if r, err = s.findUpload(ctx, cloud, r); err != nil {
			return err
		}
	}
	if r.State == models.ReplacementWanted {
		if r, err = s.uploadNewVersion(ctx, cloud, songID, r); err != nil {
			return err
		}
	}
	if r.State == models.ReplacementUploaded {
		track, err := s.confirm(ctx, cloud, r)
		if err != nil {
			return err
		}
		r.Version.TrackID = track.ID
		if track, err = s.carryOver(ctx, cloud, r); err != nil {
			return err
		}
		if err := s.Library.LinkICloudReplacement(ctx, cloud.Account(), songID, r, track, cloud.Track(r.OldID) == nil); err != nil {
			return err
		}
	}
	return s.deleteOld(ctx, cloud, songID, r)
}

// back returns a replacement to an earlier state. Its upload counts as given up.
func (s *Syncer) back(ctx context.Context, r models.ICloudReplacement, state models.ICloudReplacementState) (models.ICloudReplacement, error) {
	r.State = state
	err := s.Library.SaveICloudReplacement(ctx, r)
	r.Version = nil
	return r, err
}

// findUpload finds out what became of an upload that didn't report back.
func (s *Syncer) findUpload(ctx context.Context, cloud CloudLibrary, r models.ICloudReplacement) (models.ICloudReplacement, error) {
	if err := cloud.Refresh(ctx); err != nil {
		return r, err
	}
	found, unsure, err := s.findVersion(ctx, cloud, r.Version)
	if err != nil {
		return r, err
	}
	if found != nil {
		r.State, r.Version.CloudID, r.Version.TrackID = models.ReplacementUploaded, found.CloudID, found.ID
		return r, s.Library.SaveICloudReplacement(ctx, r)
	}
	if !s.lost(r.Version.StartedAt) {
		return r, cmp.Or(s.Library.SaveICloudReplacement(ctx, r), errUnknown)
	}
	for _, track := range unsure {
		r.Version.Before = append(r.Version.Before, track.CloudID)
		if track.Tags == r.Version.Tags { // It never got its audio.
			if err := s.Library.IgnoreICloudTrack(ctx, track.ID); err != nil {
				return r, err
			}
		}
	}
	return s.back(ctx, r, models.ReplacementWanted)
}

func (s *Syncer) uploadNewVersion(ctx context.Context, cloud CloudLibrary, songID int64, r models.ICloudReplacement) (models.ICloudReplacement, error) {
	skip := func(state models.ICloudReplacementState, reason error) (models.ICloudReplacement, error) {
		_, err := s.back(ctx, r, state)
		return r, errors.Join(reason, err)
	}
	if err := s.refreshTracks(ctx, cloud); err != nil {
		return r, err
	}
	if used, err := s.Library.ICloudTrackInUse(ctx, r.OldID, songID); err != nil || used {
		return r, cmp.Or(err, errShared)
	}
	push, err := s.Library.PrepareICloudPush(ctx, cloud.Account(), songID)
	if err != nil {
		return r, fmt.Errorf("Failed to load song details: %w", err)
	}
	old := cloud.Track(r.OldID)
	switch {
	case old == nil:
		return skip(models.ReplacementElsewhere, errOldGone)
	case push.ID != r.OldID || r.OldDurationMS > 0 && !icloud.SameLength(old.DurationMS, r.OldDurationMS):
		return skip(models.ReplacementKept, errOldGone)
	}
	switch kind, err := cloud.Kind(ctx, r.OldID); {
	case err != nil:
		return r, err
	case kind == models.ICloudFromCatalog:
		return skip(models.ReplacementKept, errNotUpload)
	case kind != models.ICloudUploaded:
		return r, errors.New("Apple Music doesn't say what the old version is, so it wasn't replaced yet")
	}

	tags, _, err := s.Library.SongTags(ctx, songID)
	if err != nil {
		return r, fmt.Errorf("Failed to load song details: %w", err)
	}
	keepTrackNumber(&tags, push)
	path, err := storage.StaticFilePath(s.StaticPath, push.File)
	if err != nil {
		return r, err
	}
	if push.Edit == nil && push.Synced { // Nobody knows the baseline, but nothing changed here.
		push.Edit = &models.ICloudEdit{}
	}
	version := icloud.NewVersion{OldID: r.OldID, Edit: push.Edit, Full: tags, Path: path}
	if version.Cover, err = s.cover(ctx, cloud, *old, tags.Cover); err != nil {
		return r, fmt.Errorf("the artwork in Apple Music couldn't be read, so the new version wasn't uploaded: %w", err)
	}
	r.OldDurationMS = old.DurationMS
	v := &models.ICloudNewVersion{OldID: r.OldID, StartedAt: s.now().Unix(), OldTags: old.Tags, File: push.File, Push: push}
	if v.Tags, v.DurationMS, err = cloud.Tags(version); err != nil {
		return r, err
	}
	if v.Hash, err = hashFile(path); err != nil {
		return r, err
	}
	for _, track := range cloud.Tracks() {
		if v.MayBe(track) {
			v.Before = append(v.Before, track.CloudID)
		}
	}
	r.Version = v
	if err := s.Library.StartICloudVersion(ctx, cloud.Account(), &r); err != nil {
		return r, err
	}
	track, err := cloud.UploadNewVersion(ctx, version)
	saveCtx := context.WithoutCancel(ctx) // Apple has it, or not, whether or not the user just quit.
	if failure, ok := errors.AsType[*icloud.UploadFailure](err); ok {
		state := models.ReplacementWanted
		if errors.Is(err, icloud.ErrFormat) {
			state = models.ReplacementKept
		}
		v.CloudID = failure.CloudID // If something is left behind, it is ignored once it is listed.
		_, saveErr := s.back(saveCtx, r, state)
		if saveErr == nil && failure.CloudID == 0 {
			saveErr = s.Library.ForgetICloudVersion(saveCtx, *v)
		}
		return r, errors.Join(fmt.Errorf("Failed to upload: %w", err), saveErr)
	}
	if err != nil { // The next sync looks for it.
		return r, fmt.Errorf("Failed to upload: %w", err)
	}
	r.State, v.CloudID, v.TrackID = models.ReplacementUploaded, track.CloudID, track.ID
	return r, s.Library.SaveICloudReplacement(saveCtx, r)
}

// cover returns the artwork for a new version: that of the song here, unless it has none or the
// user chose another one in Apple Music. That one is nowhere else.
func (s *Syncer) cover(ctx context.Context, cloud CloudLibrary, old models.ICloudTrack, here *metadata.Image) ([]byte, error) {
	changed, err := s.Library.ICloudArtworkChanged(ctx, cloud.Account(), old.ID)
	if err != nil {
		return nil, err
	}
	if here != nil && !changed {
		return here.Data, nil
	}
	there, err := cloud.TrackArtwork(ctx, old.ID)
	if err == nil && there == nil && old.Artwork != "" {
		err = errors.New("Apple Music doesn't say where it is")
	}
	if err == nil && there == nil && here != nil {
		there = here.Data
	}
	return there, err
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
			break
		}
	}
	noAudio := errors.Is(err, icloud.ErrNoUpload)
	if err == nil || !noAudio && !errors.Is(err, errNotReady) && !errors.Is(err, errDiffers) {
		return track, err
	}
	if !s.lost(r.Version.StartedAt) {
		if noAudio {
			err = errNotReady
		}
		return track, err
	}
	state, reason := models.ReplacementWanted, errNewGone
	switch {
	case noAudio:
		reason = errNoAudio
	case errors.Is(err, errDiffers): // Another upload would end the same way.
		state, reason = models.ReplacementKept, errGivenUp
	case track.ID != "": // Apple lists it, but doesn't say what it is.
		return track, err
	case r.Version.TrackID != "":
		if kind, err := cloud.Kind(ctx, r.Version.TrackID); err != nil || kind != models.ICloudNotFound {
			return track, cmp.Or(err, errNotReady)
		}
	}
	if track.ID != "" {
		if err := s.Library.IgnoreICloudTrack(ctx, track.ID); err != nil {
			return track, err
		}
	}
	_, err = s.back(ctx, r, state)
	return track, errors.Join(reason, err)
}

// confirmOnce returns the new track as soon as Apple lists it, even with an error.
func (s *Syncer) confirmOnce(ctx context.Context, cloud CloudLibrary, r models.ICloudReplacement) (track models.ICloudTrack, err error) {
	if err := cloud.Refresh(ctx); err != nil {
		return track, err
	}
	found := cloud.Uploaded(r.Version.CloudID)
	if found == nil || found.ID == "" {
		return track, errNotReady
	}
	if found.ID == r.OldID || !icloud.SameLength(found.DurationMS, r.Version.DurationMS) {
		return *found, errDiffers
	}
	if _, sound, err := s.holds(ctx, cloud, *r.Version, found.ID); err != nil || !sound {
		return *found, cmp.Or(err, errDiffers)
	}
	return *found, nil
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
		return false, cmp.Or(ctx.Err(), fmt.Errorf("%w: %w", errDiffers, err))
	}
	if sent == "" {
		return math.Abs(theirs.Seconds*1000-float64(ms)) < 2000, nil
	}
	ours, err := audio.Load(ctx, sent)
	if err != nil {
		return false, cmp.Or(ctx.Err(), fmt.Errorf("%w: %w", errDiffers, err))
	}
	c, err := audio.Compare(ctx, ours, theirs)
	return c.Sameness == audio.Same && c.ExtraStart+c.ExtraEnd == 0, err
}

// carryOver brings the new track up to date with the old one, and remembers up to where. An edit
// that was carried over once can be undone in the new track.
func (s *Syncer) carryOver(ctx context.Context, cloud CloudLibrary, r models.ICloudReplacement) (models.ICloudTrack, error) {
	track, err := cloud.CarryOver(ctx, r.OldID, r.Version.TrackID, r.Version.OldTags)
	if err != nil {
		return track, err
	}
	if old := cloud.Track(r.OldID); old != nil {
		r.Version.OldTags = old.Tags
	}
	return track, s.Library.SaveICloudReplacement(ctx, r)
}

// deleteOld is the last step. The song has its new track already.
func (s *Syncer) deleteOld(ctx context.Context, cloud CloudLibrary, songID int64, r models.ICloudReplacement) error {
	r.State = models.ReplacementLinked
	err := cloud.Delete(ctx, r.OldID, r.Version.TrackID, r.OldDurationMS, func() error {
		if used, err := s.Library.ICloudTrackInUse(ctx, r.OldID, songID); err != nil || used {
			return cmp.Or(err, errShared)
		}
		_, err := s.carryOver(ctx, cloud, r)
		return err
	})
	switch {
	case errors.Is(err, icloud.ErrInDoubt) || errors.Is(err, errShared): // That won't change.
		return errors.Join(err, s.Library.FinishICloudReplacement(ctx, r))
	case errors.Is(err, icloud.ErrNotListed):
		kind, lookupErr := cloud.Kind(ctx, r.Version.TrackID)
		if old := cloud.Track(r.OldID); old != nil && lookupErr == nil && kind == models.ICloudNotFound {
			return errors.Join(errNewGone, s.Library.UnlinkICloudReplacement(ctx, cloud.Account(), songID, r, *old))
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
