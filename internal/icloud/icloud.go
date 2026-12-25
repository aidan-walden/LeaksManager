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
	"strings"
	"time"

	"github.com/SyngUp/amcore-hiro-go/cloudlibrary"

	"leaks-manager/internal/metadata"
)

// uploadTimeout ends an upload whose connection hangs. It leaves room for a large lossless
// file on a slow connection.
const uploadTimeout = 30 * time.Minute

// Cloud is what a Library needs from *cloudlibrary.Client.
type Cloud interface {
	ListTracks(ctx context.Context) ([]cloudlibrary.TrackItem, uint32, error)
	Upload(ctx context.Context, req cloudlibrary.UploadRequest) (*cloudlibrary.UploadResult, error)
	EditTracks(ctx context.Context, edits []cloudlibrary.TrackEdit) (uint32, error)
}

// Song is a song to put in the iCloud Music Library.
type Song struct {
	// ID is what an earlier Push returned, or "".
	ID string
	// InMusicApp says that AppleScript added this song before. Sync Library may have
	// uploaded it, so look for it by name.
	InMusicApp bool
	Path       string
	Tags       metadata.Tags
}

// Library is the user's iCloud Music Library during one sync.
type Library struct {
	cloud  Cloud
	tracks []cloudlibrary.TrackItem // as of the start of the sync
}

func OpenLibrary(ctx context.Context, cloud Cloud) (*Library, error) {
	tracks, _, err := cloud.ListTracks(ctx)
	if err != nil {
		return nil, friendly(err)
	}
	return &Library{cloud: cloud, tracks: tracks}, nil
}

// Push updates the song's track, or uploads the song if it has none. It returns the track's
// ID. The protocol can't change the artwork of an existing track.
func (l *Library) Push(ctx context.Context, song Song) (id string, added bool, err error) {
	if track := l.find(song); track != nil {
		if _, err := l.cloud.EditTracks(ctx, []cloudlibrary.TrackEdit{edit(track.CloudID, song.Tags)}); err != nil {
			return "", false, friendly(err)
		}
		return track.UniversalID, false, nil
	}

	req, err := newUpload(song)
	if err != nil {
		return "", false, err
	}
	ctx, cancel := context.WithTimeout(ctx, uploadTimeout)
	defer cancel()
	result, err := l.cloud.Upload(ctx, req)
	if partial, ok := errors.AsType[*cloudlibrary.PartialUploadError](err); ok && partial.AudioUploaded {
		// The song is there and only reading it back failed. Failing here would upload it
		// again on the next sync.
		return l.uploadedID(ctx, partial.CloudID), true, nil
	}
	if err != nil {
		return "", false, friendly(err)
	}
	return result.UniversalID, true, nil
}

// uploadedID returns "" if it can't find out.
func (l *Library) uploadedID(ctx context.Context, cloudID uint32) string {
	tracks, _, err := l.cloud.ListTracks(ctx)
	if err != nil {
		return ""
	}
	for _, track := range tracks {
		if track.CloudID == cloudID {
			return track.UniversalID
		}
	}
	return ""
}

// find returns the song's track, or nil. It looks by name only for songs that this app put
// in Apple Music before: otherwise it could rename an official release of the same song.
func (l *Library) find(song Song) *cloudlibrary.TrackItem {
	if song.ID != "" {
		for i, track := range l.tracks {
			if track.UniversalID == song.ID {
				return &l.tracks[i]
			}
		}
		return nil
	}
	if !song.InMusicApp {
		return nil
	}
	duration := durationMS(song.Path)
	for i, track := range l.tracks {
		if track.UniversalID != "" && track.Title == song.Tags.Title && track.Artist == song.Tags.Artist &&
			math.Abs(float64(track.DurationMS)-float64(duration)) < 2000 {
			return &l.tracks[i]
		}
	}
	return nil
}

// newUpload refuses OGG, which the protocol has no format for.
func newUpload(song Song) (cloudlibrary.UploadRequest, error) {
	name := filepath.Base(song.Path)
	audio, err := os.ReadFile(song.Path)
	if err != nil {
		return cloudlibrary.UploadRequest{}, err
	}
	if strings.HasPrefix(string(audio[:min(4, len(audio))]), "OggS") {
		return cloudlibrary.UploadRequest{}, errors.New("Apple Music doesn't accept OGG files")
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
	return req, nil
}

// edit leaves out unknown values, so the track keeps what it has. The album is always sent,
// so that a song that left an album leaves it in Apple Music too.
func edit(cloudID uint32, tags metadata.Tags) cloudlibrary.TrackEdit {
	return cloudlibrary.TrackEdit{
		CloudID:     cloudID,
		Title:       &tags.Title,
		Artist:      &tags.Artist,
		Album:       &tags.Album,
		AlbumArtist: known(tags.AlbumArtist),
		Genre:       known(tags.Genre),
		Composer:    known(tags.Producers),
		Year:        known(uint16(tags.Year)),
		TrackNumber: known(uint16(tags.TrackNumber)),
		TrackCount:  known(uint16(tags.TrackTotal)),
	}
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
