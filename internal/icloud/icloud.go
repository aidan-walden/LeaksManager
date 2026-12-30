// Package icloud uploads songs to the user's iCloud Music Library, and reads it, through
// amcore-hiro-go, an unofficial Apple Music SDK. It needs no Music app, so it works on every platform.
package icloud

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/SyngUp/amcore-hiro-go/cloudlibrary"

	"leaks-manager/internal/metadata"
	"leaks-manager/internal/models"
)

// uploadTimeout ends an upload whose connection hangs. It leaves room for a large lossless
// file on a slow connection.
const uploadTimeout = 30 * time.Minute

// ErrMissing means that a song's track isn't in the library any more.
var ErrMissing = errors.New("Apple Music no longer lists this song, so it wasn't uploaded again")

// Cloud is what a Library needs from *cloudlibrary.Client.
type Cloud interface {
	ListTracks(ctx context.Context) ([]cloudlibrary.TrackItem, uint32, error)
	Upload(ctx context.Context, req cloudlibrary.UploadRequest) (*cloudlibrary.UploadResult, error)
	EditTracks(ctx context.Context, edits []cloudlibrary.TrackEdit) (uint32, error)
	DeleteTracks(ctx context.Context, cloudIDs []uint32, mode cloudlibrary.DeleteMode) (uint32, error)
}

// Song is a song to put in the iCloud Music Library.
type Song struct {
	// ID is the song's track, or "".
	ID string
	// Known says that the sync to the app has seen the track in this account. If it is gone
	// now, the user deleted it, and Push fails with ErrMissing.
	Known bool
	// Edit has the only fields to send for an existing track. nil sends all of them.
	Edit *models.ICloudEdit
	// InMusicApp says that AppleScript added this song before. Sync Library may have
	// uploaded it, so look for it by name.
	InMusicApp bool
	// EarlierMS has the lengths of the files that the song had before. Its track can have one
	// of those.
	EarlierMS []int
	// Taken reports whether another song has a track, and whether the two have the same audio and
	// can share it. Any other track with the song's name goes first.
	Taken func(id string) (taken, shared bool, err error)
	Path  string
	Tags  metadata.Tags
	// BeforeUpload runs only if the song has no track, right before it gets one.
	BeforeUpload func() error
}

// Library is the user's iCloud Music Library during one sync.
type Library struct {
	account string
	cloud   Cloud
	tracks  []cloudlibrary.TrackItem // as of the last Refresh
	listed  time.Time                // when that was, or zero if there can be a new track since
	reader  Reader                   // only for replacing tracks
}

// OpenLibrary loads the library. account is its Account.Key.
func OpenLibrary(ctx context.Context, account string, cloud Cloud) (*Library, error) {
	l := &Library{account: account, cloud: cloud}
	if err := l.Refresh(ctx); err != nil {
		return nil, err
	}
	return l, nil
}

// Refresh loads the list of tracks again.
func (l *Library) Refresh(ctx context.Context) error {
	began := time.Now()
	tracks, _, err := l.cloud.ListTracks(ctx)
	if err != nil {
		return friendly(err)
	}
	l.tracks, l.listed = tracks, began
	return nil
}

// RefreshOlder does nothing if the list is younger than that, and this app didn't add or delete a
// track since.
func (l *Library) RefreshOlder(ctx context.Context, age time.Duration) error {
	if time.Since(l.listed) < age {
		return nil
	}
	return l.Refresh(ctx)
}

// Account is Account.Key for the account that this library belongs to.
func (l *Library) Account() string { return l.account }

// Tracks returns the tracks that have an ID, as of the last Refresh.
func (l *Library) Tracks() []models.ICloudTrack {
	return ToChanges(cloudlibrary.TrackDelta{Tracks: l.tracks}).Tracks
}

// Push updates the song's track, or uploads the song if it has none. It returns the track as
// it is now, without an ID if that couldn't be found out. After an error other than an
// *UploadFailure, nobody knows whether an upload arrived. The protocol can't change the artwork of
// an existing track.
func (l *Library) Push(ctx context.Context, song Song) (track models.ICloudTrack, added bool, err error) {
	found, err := l.find(song)
	if err != nil {
		return track, false, err
	}
	if found != nil {
		track, edit := toTrack(*found), song.Edit
		if edit == nil {
			edit = fullEdit(song.Tags)
		}
		request := trackEdit(track.CloudID, *edit)
		if !song.Known {
			request.TrackCount = known(uint16(song.Tags.TrackTotal))
		}
		if request == (cloudlibrary.TrackEdit{CloudID: track.CloudID}) {
			return track, false, nil
		}
		if err := l.edit(ctx, request); err != nil {
			return models.ICloudTrack{}, false, err
		}
		edit.Apply(&track.Tags)
		return track, false, nil
	}
	if song.Known {
		return models.ICloudTrack{}, false, ErrMissing
	}

	req, err := newUpload(song)
	if err != nil {
		return models.ICloudTrack{}, false, err
	}
	if song.BeforeUpload != nil {
		if err := song.BeforeUpload(); err != nil {
			return models.ICloudTrack{}, false, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, uploadTimeout)
	defer cancel()
	l.listed = time.Time{}
	result, err := l.cloud.Upload(l.keepListed(ctx, false), req)
	if partial, ok := errors.AsType[*cloudlibrary.PartialUploadError](err); ok && partial.AudioUploaded {
		// The song is there and only reading it back failed. Failing here would upload it
		// again on the next sync.
		return l.uploaded(ctx, partial.CloudID), true, nil
	}
	if err != nil {
		return models.ICloudTrack{}, false, uploadError(err)
	}
	tags := song.Tags
	return models.ICloudTrack{ID: result.UniversalID, CloudID: result.CloudID, DurationMS: req.Metadata.DurationMS,
		Tags: models.ICloudTags{Title: tags.Title, Artist: tags.Artist, Album: tags.Album, AlbumArtist: tags.AlbumArtist,
			Genre: tags.Genre, Composer: tags.Producers, Year: tags.Year, TrackNumber: tags.TrackNumber}}, true, nil
}

// uploaded returns a zero track if it can't find out.
func (l *Library) uploaded(ctx context.Context, cloudID uint32) models.ICloudTrack {
	tracks, _, err := l.cloud.ListTracks(ctx)
	if err != nil {
		return models.ICloudTrack{}
	}
	for _, track := range tracks {
		if track.CloudID == cloudID {
			return toTrack(track)
		}
	}
	return models.ICloudTrack{}
}

// find returns the song's track, or nil. It looks by name only for songs that this app put
// in Apple Music before: otherwise it could rename an official release of the same song. A song
// that got other audio never shares a track with another one, because it needs its own.
func (l *Library) find(song Song) (*cloudlibrary.TrackItem, error) {
	if song.ID != "" {
		for i, track := range l.tracks {
			if track.UniversalID == song.ID {
				return &l.tracks[i], nil
			}
		}
		return nil, nil
	}
	if !song.InMusicApp {
		return nil, nil
	}
	durations := append([]int{durationMS(song.Path)}, song.EarlierMS...)
	var shared *cloudlibrary.TrackItem
	for i, track := range l.tracks {
		if track.UniversalID == "" || track.Title != song.Tags.Title || track.Artist != song.Tags.Artist ||
			!slices.ContainsFunc(durations, func(ms int) bool { return math.Abs(float64(track.DurationMS)-float64(ms)) < 2000 }) {
			continue
		}
		if song.Taken != nil {
			if taken, same, err := song.Taken(track.UniversalID); err != nil {
				return nil, err
			} else if taken {
				if shared == nil && same && len(song.EarlierMS) == 0 {
					shared = &l.tracks[i]
				}
				continue
			}
		}
		return &l.tracks[i], nil
	}
	return shared, nil
}

// edit changes a track, also in the list, which would otherwise have old values.
func (l *Library) edit(ctx context.Context, e cloudlibrary.TrackEdit) error {
	if _, err := l.cloud.EditTracks(ctx, []cloudlibrary.TrackEdit{e}); err != nil {
		l.listed = time.Time{} // Apple can have it anyway.
		return friendly(err)
	}
	if i := slices.IndexFunc(l.tracks, func(t cloudlibrary.TrackItem) bool { return t.CloudID == e.CloudID }); i >= 0 {
		t := &l.tracks[i]
		set(&t.Title, e.Title)
		set(&t.Artist, e.Artist)
		set(&t.Album, e.Album)
		set(&t.AlbumArtist, e.AlbumArtist)
		set(&t.Genre, e.Genre)
		set(&t.Composer, e.Composer)
		set(&t.Year, e.Year)
		set(&t.TrackNumber, e.TrackNumber)
		set(&t.TrackCount, e.TrackCount)
		set(&t.Rating, e.Rating)
	}
	return nil
}

func set[T any](field, value *T) {
	if value != nil {
		*field = *value
	}
}

// newUpload refuses the formats that the protocol doesn't have.
func newUpload(song Song) (cloudlibrary.UploadRequest, error) {
	name := filepath.Base(song.Path)
	audio, err := os.ReadFile(song.Path)
	if err != nil {
		return cloudlibrary.UploadRequest{}, err
	}
	if strings.HasPrefix(string(audio[:min(4, len(audio))]), "OggS") {
		return cloudlibrary.UploadRequest{}, errors.New("Apple Music doesn't accept OGG files")
	}
	if !uploadable(audio) {
		return cloudlibrary.UploadRequest{}, ErrFormat
	}
	tags := song.Tags
	req := cloudlibrary.UploadRequest{
		Audio: audio,
		Metadata: cloudlibrary.UploadMetadata{
			Title:       tags.Title,
			Artist:      tags.Artist,
			AlbumArtist: tags.AlbumArtist,
			Album:       tags.Album,
			Genre:       tags.Genre,
			Composer:    tags.Producers,
			Year:        tags.Year,
			TrackNumber: tags.TrackNumber,
			TrackCount:  tags.TrackTotal,
			DurationMS:  durationMS(song.Path),
			Filename:    name,
		},
	}
	if tags.Cover != nil {
		req.Artwork = tags.Cover.Data
	}
	describeMP3(&req, song.Path)
	return req, nil
}

// fullEdit is for a track that nobody knows the last edits of. It leaves out unknown values, so
// the track keeps what it has. The album is always sent, so that a song that left an album
// leaves it in Apple Music too.
func fullEdit(tags metadata.Tags) *models.ICloudEdit {
	return &models.ICloudEdit{
		Title:       &tags.Title,
		Artist:      &tags.Artist,
		Album:       &tags.Album,
		AlbumArtist: known(tags.AlbumArtist),
		Genre:       known(tags.Genre),
		Composer:    known(tags.Producers),
		Year:        known(tags.Year),
		TrackNumber: known(tags.TrackNumber),
	}
}

// trackEdit sends a zero value as such, which clears the field.
func trackEdit(cloudID uint32, edit models.ICloudEdit) cloudlibrary.TrackEdit {
	return cloudlibrary.TrackEdit{
		CloudID:     cloudID,
		Title:       edit.Title,
		Artist:      edit.Artist,
		Album:       edit.Album,
		AlbumArtist: edit.AlbumArtist,
		Genre:       edit.Genre,
		Composer:    edit.Composer,
		Year:        short(edit.Year),
		TrackNumber: short(edit.TrackNumber),
	}
}

func short(v *int) *uint16 {
	if v == nil {
		return nil
	}
	return new(uint16(*v))
}

func known[T comparable](v T) *T {
	var zero T
	if v == zero {
		return nil
	}
	return &v
}

// durationMS returns 0 if the duration can't be read.
func durationMS(path string) int {
	meta, err := metadata.Read(path)
	if err != nil || meta.Duration == nil {
		return 0
	}
	return int(math.Round(*meta.Duration * 1000))
}

// friendly rewrites the SDK errors that the user can do something about.
func friendly(err error) error {
	for _, known := range knownErrors {
		if errors.Is(err, known.err) {
			return known.shown
		}
	}
	return fmt.Errorf("Apple Music: %s", strings.TrimPrefix(cmp.Or(err.Error(), "unknown error"), "amcore: "))
}
