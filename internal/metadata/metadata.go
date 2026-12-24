// Package metadata reads and writes tags in audio files. It knows nothing about the
// database: internal/library decides which tags a song should carry.
package metadata

import (
	"errors"

	_ "go.senan.xyz/taglib"

	"leaks-manager/internal/models"
)

var errNotImplemented = errors.New("metadata: not implemented")

type Image struct {
	Data     []byte
	MimeType string
}

// Tags is what Write puts in a file. A zero field leaves the file's existing tag alone,
// because that tag may be the only copy of the value.
type Tags struct {
	Title       string
	Artist      string
	AlbumArtist string
	Album       string
	Genre       string
	Producers   string // TCOM in ID3, ©wrt in MP4, PRODUCER in Vorbis comments
	Year        int
	TrackNumber int
	TrackTotal  int
	Cover       *Image

	// ClearAlbumTags makes a zero Album, Genre, TrackNumber, TrackTotal or Cover remove
	// the file's tag instead. It is for a song whose album was deleted.
	ClearAlbumTags bool
}

// Read extracts tags and duration from an audio file. A missing value is nil.
func Read(fullPath string) (models.ExtractedMetadata, error) {
	return models.ExtractedMetadata{}, errNotImplemented
}

// Write merges tags into the file without re-encoding the audio. It replaces the file
// atomically: on failure the original is unchanged and no temporary file is left behind.
func Write(fullPath string, tags Tags) error {
	return errNotImplemented
}
