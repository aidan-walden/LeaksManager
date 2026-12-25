// Package icloud uploads songs to the user's iCloud Music Library through amcore-hiro-go,
// an unofficial Apple Music SDK. It needs no Music app, so it works on every platform.
package icloud

import (
	"cmp"
	"encoding/base64"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/SyngUp/amcore-hiro-go/cloudlibrary"

	"leaks-manager/internal/metadata"
)

// NewUpload describes the audio file at path, using its own tags and artwork. The upload
// protocol takes MP3, M4A and FLAC, but not OGG.
func NewUpload(path string) (cloudlibrary.UploadRequest, error) {
	audio, err := os.ReadFile(path)
	if err != nil {
		return cloudlibrary.UploadRequest{}, err
	}
	if strings.HasPrefix(string(audio[:min(4, len(audio))]), "OggS") {
		return cloudlibrary.UploadRequest{}, fmt.Errorf("%s: Apple Music doesn't accept OGG files", filepath.Base(path))
	}
	tags, err := metadata.Read(path)
	if err != nil {
		return cloudlibrary.UploadRequest{}, fmt.Errorf("read tags: %w", err)
	}

	name := filepath.Base(path)
	req := cloudlibrary.UploadRequest{
		Audio: audio,
		Metadata: cloudlibrary.UploadMetadata{
			Title:       cmp.Or(deref(tags.Title), strings.TrimSuffix(name, filepath.Ext(name))),
			Artist:      deref(tags.Artist),
			Album:       deref(tags.Album),
			Genre:       deref(tags.Genre),
			Year:        deref(tags.Year),
			TrackNumber: deref(tags.TrackNumber),
			DurationMS:  int(math.Round(deref(tags.Duration) * 1000)),
			Filename:    name,
		},
	}
	if tags.Artwork != nil {
		if req.Artwork, err = base64.StdEncoding.DecodeString(tags.Artwork.Data); err != nil {
			return cloudlibrary.UploadRequest{}, fmt.Errorf("read artwork: %w", err)
		}
	}
	return req, nil
}

func deref[T any](p *T) (v T) {
	if p != nil {
		v = *p
	}
	return v
}
