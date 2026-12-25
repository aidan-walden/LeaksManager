package icloud

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/SyngUp/amcore-hiro-go/cloudlibrary"

	"leaks-manager/internal/metadata"
	"leaks-manager/internal/models"
)

// This file has what it takes to replace a track, because the protocol can't change the audio
// of one. Package applemusic decides about the steps. Nothing here goes by a song's name to
// change or delete a track.

// Reader is what a Library needs from *Remote to make sure of a track.
type Reader interface {
	Lookup(ctx context.Context, ids []string, report func(map[string]models.ICloudLookup) error) error
	Download(ctx context.Context, id string, dst io.Writer) (artworkURL string, err error)
}

// ReadWith gives the library a way to look at single tracks.
func (l *Library) ReadWith(reader Reader) { l.reader = reader }

var errFormat = errors.New("Apple Music doesn't accept this file's format")

var errNoReader = errors.New("Apple Music can't be asked about single songs right now")

// Refresh loads the list of tracks again.
func (l *Library) Refresh(ctx context.Context) error {
	tracks, _, err := l.cloud.ListTracks(ctx)
	if err != nil {
		return friendly(err)
	}
	l.tracks = tracks
	return nil
}

func (l *Library) item(id string) *cloudlibrary.TrackItem {
	if i := slices.IndexFunc(l.tracks, func(t cloudlibrary.TrackItem) bool { return id != "" && t.UniversalID == id }); i >= 0 {
		return &l.tracks[i]
	}
	return nil
}

// Track returns a track of the list, or nil.
func (l *Library) Track(id string) *models.ICloudTrack {
	if found := l.item(id); found != nil {
		return new(toTrack(*found))
	}
	return nil
}

// Uploaded returns a track by its number. It has no ID as long as Apple isn't done with it.
func (l *Library) Uploaded(cloudID uint32) *models.ICloudTrack {
	if i := slices.IndexFunc(l.tracks, func(t cloudlibrary.TrackItem) bool { return t.CloudID == cloudID }); i >= 0 {
		return new(toTrack(l.tracks[i]))
	}
	return nil
}

// WithTitle returns the tracks that have a title.
func (l *Library) WithTitle(title string) (tracks []models.ICloudTrack) {
	for _, t := range l.tracks {
		if t.Title == title {
			tracks = append(tracks, toTrack(t))
		}
	}
	return tracks
}

// Kind asks Apple what a track is.
func (l *Library) Kind(ctx context.Context, id string) (models.ICloudKind, error) {
	if l.reader == nil {
		return "", errNoReader
	}
	answer := models.ICloudLookup{Err: errNoReader}
	err := l.reader.Lookup(ctx, []string{id}, func(found map[string]models.ICloudLookup) error {
		if a, ok := found[id]; ok {
			answer = a
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return answer.Kind, answer.Err
}

// Download writes the file of an uploaded track to dst.
func (l *Library) Download(ctx context.Context, id string, dst io.Writer) error {
	if l.reader == nil {
		return errNoReader
	}
	_, err := l.reader.Download(ctx, id, dst)
	return err
}

// NewVersion is a file to upload next to the track that it will replace.
type NewVersion struct {
	OldID string
	// Edit has the only values that the new track doesn't take over from the old one.
	Edit *models.ICloudEdit
	// Full is used without an Edit: everything that the song says.
	Full  metadata.Tags
	Path  string
	Cover []byte
}

// UploadFailure says what is left of an upload that failed.
type UploadFailure struct {
	// CloudID is of a track without audio that is still there, or 0.
	CloudID uint32
	Err     error
}

func (e *UploadFailure) Error() string { return e.Err.Error() }
func (e *UploadFailure) Unwrap() error { return e.Err }

// Tags returns the values that a new version will have, and its duration in milliseconds.
func (l *Library) Tags(v NewVersion) (tags models.ICloudTags, ms int, err error) {
	old := l.item(v.OldID)
	if old == nil {
		return tags, 0, ErrMissing
	}
	tags = toTrack(*old).Tags
	edit := v.Edit
	if edit == nil {
		edit = fullEdit(v.Full)
	}
	edit.Apply(&tags)
	if ms = durationMS(v.Path); ms == 0 {
		return tags, 0, errors.New("the new file has no readable length")
	}
	return tags, ms, nil
}

// UploadNewVersion adds a track that takes over what the old one says now. The old one stays.
// The answer can lack the ID. After any error other than an *UploadFailure, nobody knows
// whether there is a new track.
func (l *Library) UploadNewVersion(ctx context.Context, v NewVersion) (models.ICloudTrack, error) {
	old := l.item(v.OldID)
	tags, ms, err := l.Tags(v)
	if err != nil {
		return models.ICloudTrack{}, &UploadFailure{Err: err}
	}
	audio, err := os.ReadFile(v.Path)
	if err != nil {
		return models.ICloudTrack{}, &UploadFailure{Err: err}
	}
	if !uploadable(audio) {
		return models.ICloudTrack{}, &UploadFailure{Err: errFormat}
	}
	req := cloudlibrary.UploadRequest{Audio: audio, Artwork: v.Cover, Metadata: cloudlibrary.UploadMetadata{
		Title: tags.Title, Artist: tags.Artist, Album: tags.Album, AlbumArtist: tags.AlbumArtist, Genre: tags.Genre,
		Composer: tags.Composer, Year: tags.Year, TrackNumber: tags.TrackNumber, Comment: old.Comment, TrackCount: int(old.TrackCount),
		DiscNumber: int(old.DiscNumber), DiscCount: int(old.DiscCount), Compilation: old.Compilation, DurationMS: ms, Filename: filepath.Base(v.Path),
	}}
	if v.Edit == nil && v.Full.TrackTotal > 0 {
		req.Metadata.TrackCount = v.Full.TrackTotal
	}
	ctx, cancel := context.WithTimeout(ctx, uploadTimeout)
	defer cancel()
	result, err := l.cloud.Upload(ctx, req)
	if partial, ok := errors.AsType[*cloudlibrary.PartialUploadError](err); ok {
		if partial.AudioUploaded {
			return models.ICloudTrack{CloudID: partial.CloudID, DurationMS: ms, Tags: tags}, nil
		}
		failure := &UploadFailure{Err: friendly(partial.Err)}
		if !partial.CleanedUp {
			failure.CloudID = partial.CloudID
		}
		return models.ICloudTrack{}, failure
	}
	if err != nil {
		return models.ICloudTrack{}, friendly(err)
	}
	return models.ICloudTrack{ID: result.UniversalID, CloudID: result.CloudID, DurationMS: ms, Tags: tags}, nil
}

// uploadable goes by the content: the SDK would send anything that it doesn't know as MP3.
func uploadable(audio []byte) bool {
	head := string(audio[:min(12, len(audio))])
	switch {
	case len(head) < 12, head[:4] == "OggS", head[:4] == "RIFF", head[:4] == "RF64", head[:4] == "FORM":
		return false
	}
	return true
}

var (
	// ErrInDoubt means that a track is not what it should be, so it wasn't deleted.
	ErrInDoubt = errors.New("the old version in Apple Music isn't what the app expected, so it wasn't deleted: delete it there yourself if you don't want it")
	// ErrNotListed means that the list lacks the new track, so the old one has to stay.
	ErrNotListed = errors.New("Apple Music doesn't list the new version, so the old one wasn't deleted")
)

// Delete removes the track with exactly this ID, if it is an upload of the expected length.
// newID is the track that takes its place, and must be there. It works on a new list, because
// the numbers that a deletion needs belong to that. A track that isn't listed is no error.
//
// What the user edited on the old track after the upload goes to the new one first: see CarryOver.
func (l *Library) Delete(ctx context.Context, oldID, newID string, oldMS int, uploadedWith models.ICloudTags) error {
	if err := l.Refresh(ctx); err != nil {
		return err
	}
	old, replacement := l.item(oldID), l.item(newID)
	switch {
	case old == nil:
		return nil
	case replacement == nil:
		return ErrNotListed
	case oldID == newID || old.CloudID == 0 || old.CloudID == replacement.CloudID || !SameLength(int(old.DurationMS), oldMS):
		return ErrInDoubt
	}
	switch kind, err := l.Kind(ctx, oldID); {
	case err != nil:
		return err
	case kind == models.ICloudFromCatalog:
		return ErrInDoubt
	case kind != models.ICloudUploaded:
		return errors.New("Apple Music doesn't say what the old version is, so it wasn't deleted yet")
	}
	if _, err := l.CarryOver(ctx, oldID, newID, uploadedWith); err != nil {
		return err
	}
	// Everywhere, because the other mode depends on a setting of the account, and could
	// leave the old version in the library.
	if _, err := l.cloud.DeleteTracks(ctx, []uint32{old.CloudID}, cloudlibrary.DeleteEverywhere); err != nil {
		return friendly(err)
	}
	return l.Refresh(ctx)
}

// CarryOver makes the edits in the new track that the user made in the old one after the upload.
// uploadedWith is what the old track said when the new one was made from it. It goes by the
// last list, and returns the new track as it is now.
func (l *Library) CarryOver(ctx context.Context, oldID, newID string, uploadedWith models.ICloudTags) (models.ICloudTrack, error) {
	old, replacement := l.item(oldID), l.item(newID)
	if replacement == nil {
		return models.ICloudTrack{}, ErrNotListed
	}
	track := toTrack(*replacement)
	if old == nil {
		return track, nil
	}
	late := lateEdits(uploadedWith, toTrack(*old).Tags, track.Tags)
	if late == (models.ICloudEdit{}) {
		return track, nil
	}
	if _, err := l.cloud.EditTracks(ctx, []cloudlibrary.TrackEdit{trackEdit(track.CloudID, late)}); err != nil {
		return track, friendly(err)
	}
	late.Apply(&track.Tags)
	return track, nil
}

// lateEdits returns what changed in the old track since then, except for the fields in which
// the new track differs on purpose.
func lateEdits(then, old, replacement models.ICloudTags) models.ICloudEdit {
	return models.ICloudEdit{
		Title:       lateEdit(then.Title, old.Title, replacement.Title),
		Artist:      lateEdit(then.Artist, old.Artist, replacement.Artist),
		Album:       lateEdit(then.Album, old.Album, replacement.Album),
		AlbumArtist: lateEdit(then.AlbumArtist, old.AlbumArtist, replacement.AlbumArtist),
		Genre:       lateEdit(then.Genre, old.Genre, replacement.Genre),
		Composer:    lateEdit(then.Composer, old.Composer, replacement.Composer),
		Year:        lateEdit(then.Year, old.Year, replacement.Year),
		TrackNumber: lateEdit(then.TrackNumber, old.TrackNumber, replacement.TrackNumber),
	}
}

func lateEdit[T comparable](then, old, replacement T) *T {
	if old == then || replacement != then {
		return nil
	}
	return &old
}

// SameLength leaves room for how encoders and Apple count, in milliseconds.
func SameLength(a, b int) bool { return a > 0 && b > 0 && max(a, b)-min(a, b) < 2000 }
