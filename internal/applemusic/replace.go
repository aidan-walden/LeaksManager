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
	"os"
	"slices"
	"time"

	"leaks-manager/internal/audio"
	"leaks-manager/internal/audiofile"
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
// A song's track can have been found by its name only. So before the upload, and again before the
// deletion, the app listens to the old track: it must have the audio that the song had here. Two mixes
// of a song can sound almost the same. So unless the track is certainly the song's, it must have exactly
// that audio, and sounding like it isn't enough.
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
	OwnsICloudTrack(ctx context.Context, songID int64, trackID string) (bool, error)
	ICloudTrackInUse(ctx context.Context, trackID string, exceptSongID int64) (bool, error)
	ICloudArtworkChanged(ctx context.Context, account, trackID string) (bool, error)
	FilesOfICloudTrack(ctx context.Context, trackID string, exceptSongID int64) ([]string, error)
	IgnoreICloudTrack(ctx context.Context, trackID string) error
	UnshareICloudTrack(ctx context.Context, account string, songID int64, track models.ICloudTrack) error
	AudioInICloud(ctx context.Context, songID int64, relPath string) error
	SongAudio(ctx context.Context, songID int64) (current models.SongAudio, earlier []models.SongAudio, err error)
	ListedICloudTracks(ctx context.Context, account string) ([]models.ICloudTrack, error)
	SongFile(ctx context.Context, relPath string) (fullPath string, err error)
}

// Listing is a list of the tracks in iCloud, and a way to look at single ones.
type Listing interface {
	Account() string
	Tracks() []models.ICloudTrack
	Kind(ctx context.Context, id string) (models.ICloudKind, error)
	Download(ctx context.Context, id string, dst io.Writer) error
}

// Replacer is what a replacement needs from *icloud.Library, on top of a Listing.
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
	// freshList is how old Apple's list may be for the start of a replacement. Every step that
	// can't be undone gets a new one.
	freshList = 10 * time.Second
)

var (
	errNotReady   = errors.New("Apple Music isn't done with the new version yet. The old one is still there: sync again later")
	errUnknown    = errors.New("an upload of this song was interrupted, and Apple Music doesn't list it yet. Sync again in an hour: if it hasn't turned up by then, the app uploads the song again")
	errOldGone    = errors.New("Apple Music doesn't list the old version of this song, so nothing was replaced there")
	errNotUpload  = errors.New("the version in Apple Music isn't one that you uploaded, so it wasn't replaced")
	errNewGone    = errors.New("the new version isn't in Apple Music any more, so the song has the old one there. The next sync uploads the new version again")
	errNoAudio    = errors.New("an interrupted upload left a song without audio in Apple Music, which you can delete there. The next sync uploads the new version again")
	errDiffers    = errors.New("the new version in Apple Music doesn't sound like the file here, so the old one wasn't deleted")
	errSentGone   = errors.New("the file that was uploaded as this song's new version isn't here any more, so the app can't check what Apple Music has of it. The old version wasn't deleted, and the song keeps that. You can delete the new one in Apple Music")
	errGivenUp    = errors.New("Apple Music made something else of the new version, so the song has the old one there. You can delete the new one in Apple Music")
	errOtherAudio = errors.New("this song's track in Apple Music has other audio than the song had here, so nothing was replaced there and both are kept. Listen to it in Apple Music: it may belong to another song")
	errNoEarlier  = errors.New("the app has no earlier file of this song that it can compare with the track in Apple Music. So nothing was replaced there, and both are kept")
	errOnlyByName = errors.New("the app found this song's track in Apple Music by its name, and can't be certain that it isn't another version of the song. So nothing was replaced there, and both are kept. To replace it yourself, delete it in Apple Music and upload the song again")
	errNoFile     = errors.New("Apple Music has no file for the old version, so the app can't make sure that it is the same song. Nothing was replaced there, and both are kept")
	errNoFileYet  = errors.New("Apple Music has no file for the old version yet, so it wasn't replaced. Sync again later")

	// These two never reach the user.
	errShared  = errors.New("another song has the old track")
	errSettled = errors.New("there is nothing to replace")
)

func (s *Syncer) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// isOther reports whether an error means that a track isn't certainly what was sent, and never will be.
func isOther(err error) bool { return errors.Is(err, errDiffers) || errors.Is(err, errSentGone) }

// isNotOurs reports whether an error of listenToOld is final: the track must not be replaced.
func isNotOurs(err error) bool {
	return errors.Is(err, errOtherAudio) || errors.Is(err, errOnlyByName) || errors.Is(err, errNoEarlier)
}

// lost reports whether an upload won't show up any more, as far as anyone can tell.
func (s *Syncer) lost(startedAt int64) bool { return s.now().Sub(time.Unix(startedAt, 0)) > lostAfter }

// startReplacements brings the library up to date with the list of tracks: first the new versions,
// because no upload is linked to its song as long as it may be one of them.
func (s *Syncer) startReplacements(ctx context.Context, cloud CloudLibrary) error {
	if err := s.Library.RefreshICloudReplacements(ctx, cloud.Account(), cloud.Tracks()); err != nil {
		return err
	}
	if err := s.settleVersions(ctx, cloud); err != nil {
		return err
	}
	return s.Library.RefreshICloudTracks(ctx, cloud.Account(), cloud.Tracks())
}

// Remote is what SettleVersions needs from *icloud.Remote.
type Remote interface {
	icloud.Lookuper
	Account() string
	Download(ctx context.Context, id string, dst io.Writer) (artworkURL string, err error)
}

// listedRemote is what the sync to the app knows, as a Listing.
type listedRemote struct {
	Remote
	tracks []models.ICloudTrack
}

func (r listedRemote) Tracks() []models.ICloudTrack { return r.tracks }

func (r listedRemote) Kind(ctx context.Context, id string) (models.ICloudKind, error) {
	return icloud.KindOf(ctx, r.Remote, id)
}

func (r listedRemote) Download(ctx context.Context, id string, dst io.Writer) error {
	_, err := r.Remote.Download(ctx, id, dst)
	return err
}

// SettleVersions is for the sync to the app. The songs that look like an upload that the app gave
// up on would never get here if the user doesn't push.
func (s *Syncer) SettleVersions(ctx context.Context, remote Remote) error {
	_, givenUp, err := s.Library.ICloudVersions(ctx, remote.Account())
	if err != nil || len(givenUp) == 0 {
		return err
	}
	tracks, err := s.Library.ListedICloudTracks(ctx, remote.Account())
	if err != nil {
		return err
	}
	return s.settleVersions(ctx, listedRemote{remote, tracks})
}

func (s *Syncer) settleVersions(ctx context.Context, cloud Listing) error {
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
func (s *Syncer) settleVersion(ctx context.Context, cloud Listing, v models.ICloudNewVersion) error {
	found, unsure, err := s.findVersion(ctx, cloud, &v)
	if err != nil {
		return err
	}
	if found == nil && s.lost(v.StartedAt) {
		if err := s.dropUnsure(ctx, &v, unsure); err != nil {
			return err
		}
	}
	if found == nil || found.ID == "" {
		return s.Library.SaveICloudVersion(ctx, v)
	}
	switch _, sound, err := s.holds(ctx, cloud, v, found.ID); {
	case errors.Is(err, errNotReady) || errors.Is(err, icloud.ErrNoUpload):
		if !s.lost(v.StartedAt) {
			return nil // It isn't a song either, as long as this is known.
		}
	case err != nil && !isOther(err):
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

// dropUnsure is for the tracks that still have no audio after an hour. They aren't the upload any
// more, or are what is left of it.
func (s *Syncer) dropUnsure(ctx context.Context, v *models.ICloudNewVersion, unsure []models.ICloudTrack) error {
	for _, track := range unsure {
		v.Before = append(v.Before, track.CloudID)
		if track.Tags == v.Tags { // It never got its audio.
			if err := s.Library.IgnoreICloudTrack(ctx, track.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// findVersion looks for an upload in the list of tracks, and notes the similar tracks that are
// something else. unsure are those that Apple doesn't have the audio of yet. The same file can
// have been uploaded several times: then a replacement that needs one of the tracks goes first.
func (s *Syncer) findVersion(ctx context.Context, cloud Listing, v *models.ICloudNewVersion) (found *models.ICloudTrack, unsure []models.ICloudTrack, err error) {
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
			v.Found = true
			return &track, nil, nil
		default:
			v.Before = append(v.Before, track.CloudID)
		}
	}
	return nil, unsure, nil
}

// isVersion reports whether a track is an upload, whose number nobody knows. It can also be the
// user's own upload of the same song. So its details have to be those that were sent. If Apple
// has exactly the file that was sent, half of them are enough, because the user can have edited
// the track since.
func (s *Syncer) isVersion(ctx context.Context, cloud Listing, v models.ICloudNewVersion, track models.ICloudTrack, all []models.ICloudNewVersion) (bool, error) {
	if used, err := s.Library.ICloudTrackInUse(ctx, track.ID, 0); err != nil || used {
		return false, err
	}
	hash, sound, err := s.holds(ctx, cloud, v, track.ID)
	if isOther(err) {
		return false, nil
	}
	same := hash == v.Hash
	if !same && slices.ContainsFunc(all, func(o models.ICloudNewVersion) bool { return hash == o.Hash }) {
		return false, err // Another upgrade of the song can sound the same.
	}
	return track.Tags == v.Tags && sound || same && halfEqual(track.Tags, v.Tags), err
}

func halfEqual(tags, sent models.ICloudTags) bool {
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
	return equal > 0 && 2*equal >= all
}

// holds compares the audio of a track with what was sent. It also returns the hash of what Apple has.
func (s *Syncer) holds(ctx context.Context, cloud Listing, v models.ICloudNewVersion, trackID string) (hash string, sound bool, err error) {
	switch kind, err := cloud.Kind(ctx, trackID); {
	case err != nil:
		return "", false, err
	case kind == models.ICloudFromCatalog:
		return "", false, errDiffers
	case kind != models.ICloudUploaded:
		return "", false, errNotReady
	}
	file, err := download(ctx, cloud, trackID)
	if err != nil {
		return "", false, err
	}
	defer os.Remove(file)
	if hash, err = hashFile(file); err != nil || hash == v.Hash {
		return hash, err == nil, err
	}
	if v.Audio != "" { // Apple can have changed only the tags.
		if there, err := audio.Hash(ctx, file); err == nil && there == v.Audio {
			return hash, true, nil
		}
	}
	sent, err := s.Library.SongFile(ctx, v.File)
	if err != nil {
		return "", false, err
	}
	if sent == "" {
		return hash, false, cmp.Or(ctx.Err(), errSentGone)
	}
	sound, err = isConversion(ctx, sent, file)
	return hash, sound, err
}

// download returns the path of a temporary file, with the extension that fits its content if that is a song.
func download(ctx context.Context, cloud Listing, trackID string) (path string, err error) {
	file, err := os.CreateTemp("", "leaks-manager-confirm-*")
	if err != nil {
		return "", err
	}
	err = cloud.Download(ctx, trackID, file)
	if err := errors.Join(err, file.Close()); err != nil {
		os.Remove(file.Name())
		return "", err
	}
	_, path, _ = audiofile.Check(file.Name())
	return path, nil
}

// listenToOld downloads a song's old track and compares it with the files that the song had here.
// Only one of those may be replaced: it returns that, with the audio.Hash of the track. If the track
// has the song's current audio, it returns that and errSettled. For the other errors, see isNotOurs.
func (s *Syncer) listenToOld(ctx context.Context, cloud Listing, songID int64, trackID string) (heard models.SongAudio, err error) {
	file, err := download(ctx, cloud, trackID)
	if err != nil {
		return heard, err
	}
	defer os.Remove(file)
	if heard.Hash, err = audio.Hash(ctx, file); err != nil {
		return heard, cmp.Or(ctx.Err(), fmt.Errorf("%w (%w)", errOtherAudio, err))
	}
	current, earlier, err := s.Library.SongAudio(ctx, songID)
	if err != nil {
		return heard, err
	}
	if current.Path != "" {
		if now, err := audio.Hash(ctx, current.Path); err == nil && now == heard.Hash {
			heard.File = current.File
			return heard, errSettled
		}
	}
	if i := slices.IndexFunc(earlier, func(a models.SongAudio) bool { return a.Hash == heard.Hash }); i >= 0 {
		return earlier[i], ctx.Err()
	}
	// Apple can have converted what was uploaded.
	theirs, err := audio.Load(ctx, file)
	if err != nil {
		return heard, cmp.Or(ctx.Err(), fmt.Errorf("%w (%w)", errOtherAudio, err))
	}
	owns, err := s.Library.OwnsICloudTrack(ctx, songID, trackID)
	if err != nil {
		return heard, err
	}
	compared, info := false, infoOf(file)
	same := func(a models.SongAudio) (bool, error) {
		if a.Path == "" {
			return false, nil
		}
		ours, err := audio.Load(ctx, a.Path)
		if err != nil {
			return false, ctx.Err()
		}
		compared = true
		return audio.IsConversion(ctx, ours, theirs, infoOf(a.Path), info, false)
	}
	for _, a := range earlier {
		if is, err := same(a); err != nil || is {
			heard.File = a.File
			if err == nil && !owns {
				err = errOnlyByName
			}
			return heard, err
		}
	}
	if !compared && len(earlier) > 0 {
		return heard, errNoEarlier
	}
	if is, err := same(current); err != nil || is {
		heard.File = current.File
		return heard, cmp.Or(err, errSettled)
	}
	return heard, errOtherAudio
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
		if r, err = s.uploadNewVersion(ctx, cloud, songID, r); errors.Is(err, errSettled) {
			return s.Library.FinishICloudReplacement(ctx, r)
		} else if errors.Is(err, errShared) {
			track := models.ICloudTrack{ID: r.OldID, DurationMS: r.OldDurationMS}
			if listed := cloud.Track(r.OldID); listed != nil {
				track = *listed
			}
			return s.Library.UnshareICloudTrack(ctx, cloud.Account(), songID, track)
		} else if err != nil {
			return err
		}
	}
	if r.State == models.ReplacementUploaded {
		track, err := s.confirm(ctx, cloud, r)
		if err != nil {
			return err
		}
		if track.ID == r.OldID {
			return s.finishReused(ctx, cloud, songID, r)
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

// finishReused is for an upload that Apple took for the track that it was meant to replace: it kept
// that track's ID, so there is no second one to link or to delete. Whether the track got the new audio
// is up to Apple. It is only logged, because another upload would end the same way.
func (s *Syncer) finishReused(ctx context.Context, cloud CloudLibrary, songID int64, r models.ICloudReplacement) error {
	current, _, err := s.Library.SongAudio(ctx, songID)
	if err != nil {
		return err
	}
	hash, sound, err := s.holds(ctx, cloud, *r.Version, r.OldID)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	has := "other audio than the new file"
	switch {
	case hash == r.Version.Hash:
		has = "exactly the new file"
	case sound:
		has = "the new version, converted"
	case err != nil:
		has = "unknown"
	default:
		if _, err := s.listenToOld(ctx, cloud, songID, r.OldID); err == nil {
			has = "still the old version"
		}
	}
	slog.InfoContext(ctx, "Apple Music kept the track of an upgraded song instead of adding a new one", "song", songID, "it has", has, "err", err)
	if current.File != r.Version.File { // The song was upgraded again since, or that was undone.
		_, err := s.back(ctx, r, models.ReplacementWanted)
		return err
	}
	return s.Library.FinishICloudReplacement(ctx, r)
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
	if err := s.dropUnsure(ctx, r.Version, unsure); err != nil {
		return r, err
	}
	return s.back(ctx, r, models.ReplacementWanted)
}

func (s *Syncer) uploadNewVersion(ctx context.Context, cloud CloudLibrary, songID int64, r models.ICloudReplacement) (models.ICloudReplacement, error) {
	skip := func(state models.ICloudReplacementState, reason error) (models.ICloudReplacement, error) {
		_, err := s.back(ctx, r, state)
		return r, errors.Join(reason, err)
	}
	if err := cloud.RefreshOlder(ctx, freshList); err != nil {
		return r, err
	}
	if err := s.Library.RefreshICloudTracks(ctx, cloud.Account(), cloud.Tracks()); err != nil {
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
	case push.ID != r.OldID:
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
	heard, err := s.listenToOld(ctx, cloud, songID, r.OldID)
	switch {
	case isNotOurs(err):
		return skip(models.ReplacementKept, err)
	case errors.Is(err, icloud.ErrNoUpload) && r.NoFileSince == 0:
		r.NoFileSince = s.now().Unix()
		return r, cmp.Or(s.Library.SaveICloudReplacement(ctx, r), errNoFileYet)
	case errors.Is(err, icloud.ErrNoUpload) && !s.lost(r.NoFileSince):
		return r, errNoFileYet
	case errors.Is(err, icloud.ErrNoUpload):
		return skip(models.ReplacementKept, errNoFile)
	case errors.Is(err, errSettled):
		return r, cmp.Or(s.Library.AudioInICloud(ctx, songID, heard.File), err)
	case err != nil: // The next sync tries again.
		return r, fmt.Errorf("the old version couldn't be checked, so nothing was replaced yet: %w", err)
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
	r.OldDurationMS, r.HadFile = old.DurationMS, cmp.Or(r.HadFile, heard.File)
	v := &models.ICloudNewVersion{OldID: r.OldID, StartedAt: s.now().Unix(), OldTags: old.Tags, File: push.File, OldAudio: heard.Hash, Push: push}
	if v.Tags, v.DurationMS, err = cloud.Tags(version); err != nil {
		return r, err
	}
	if v.Hash, err = hashFile(path); err != nil {
		return r, err
	}
	if v.Audio, err = audio.Hash(ctx, path); err != nil {
		if ctx.Err() != nil {
			return r, ctx.Err()
		}
		v.Audio = "" // Then only its sound can be compared, or the whole file.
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
	if err == nil || !noAudio && !errors.Is(err, errNotReady) && !isOther(err) {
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
	case errors.Is(err, errSentGone):
		state, reason = models.ReplacementKept, err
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
	if found.ID == r.OldID { // See finishReused.
		return *found, nil
	}
	if !icloud.SameLength(found.DurationMS, r.Version.DurationMS) {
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

// isConversion compares what was sent with what Apple has, if that isn't the same file.
func isConversion(ctx context.Context, sent, received string) (bool, error) {
	differs := func(err error) error { return cmp.Or(ctx.Err(), fmt.Errorf("%w: %w", errDiffers, err)) }
	theirs, err := audio.Load(ctx, received)
	if err != nil {
		return false, differs(err)
	}
	ours, err := audio.Load(ctx, sent)
	if err != nil {
		return false, differs(err)
	}
	return audio.IsConversion(ctx, ours, theirs, infoOf(sent), infoOf(received), true)
}

// infoOf counts a file that can't be read as lossless, which makes a comparison the most strict.
func infoOf(path string) audio.Info {
	p, err := metadata.ReadProperties(path)
	return audio.Info{Lossless: p.Lossless || err != nil || p.Kbps == 0, Kbps: p.Kbps}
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
	// This takes a while. So it comes before the last look at the list, which finds late edits.
	checked := false
	if cloud.Track(r.OldID) != nil && cloud.Track(r.Version.TrackID) != nil {
		if used, err := s.Library.ICloudTrackInUse(ctx, r.OldID, songID); err != nil {
			return err
		} else if used {
			return s.Library.FinishICloudReplacement(ctx, r)
		}
		switch heard, err := s.listenToOld(ctx, cloud, songID, r.OldID); {
		case heard.Hash != "" && heard.Hash == r.Version.OldAudio: // It is still the one that was checked.
		case err == nil: // Apple has converted it since.
		case isNotOurs(err) || errors.Is(err, errSettled),
			errors.Is(err, icloud.ErrNoUpload) && s.lost(r.Version.StartedAt):
			return errors.Join(icloud.ErrInDoubt, s.Library.FinishICloudReplacement(ctx, r))
		default:
			return fmt.Errorf("the old version couldn't be checked, so it wasn't deleted yet: %w", err)
		}
		checked = true
	}
	err := cloud.Delete(ctx, r.OldID, r.Version.TrackID, r.OldDurationMS, func() error {
		if used, err := s.Library.ICloudTrackInUse(ctx, r.OldID, songID); err != nil || used {
			return cmp.Or(err, errShared)
		}
		if !checked {
			return errors.New("Apple Music lists it only since a moment ago. The next sync checks it first")
		}
		_, err := s.carryOver(ctx, cloud, r)
		return err
	})
	switch {
	case errors.Is(err, errShared): // The other song keeps it.
		return s.Library.FinishICloudReplacement(ctx, r)
	case errors.Is(err, icloud.ErrInDoubt): // That won't change.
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
