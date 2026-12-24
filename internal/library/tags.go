package library

import (
	"context"

	"leaks-manager/internal/models"
)

// EffectiveAlbumName is the album name that a song's tags and its Apple Music track carry.
func (l *Library) EffectiveAlbumName(ctx context.Context, song models.SongReadable) (string, error) {
	return "", errNotImplemented
}

// WriteSongTags writes the song's tags to its file and returns any failure as an error.
func (l *Library) WriteSongTags(ctx context.Context, songID int64) error {
	return errNotImplemented
}

// WriteSongMetadata is WriteSongTags for the renderer: a failure is in the result.
func (l *Library) WriteSongMetadata(ctx context.Context, songID int64) models.SongProcessingResult {
	return models.SongProcessingResult{SongID: songID, Error: errNotImplemented.Error()}
}

func (l *Library) WriteAlbumMetadata(ctx context.Context, albumID int64) (models.BatchResult, error) {
	return models.BatchResult{}, errNotImplemented
}

func (l *Library) WriteProducerMetadata(ctx context.Context, producerID int64) (models.BatchResult, error) {
	return models.BatchResult{}, errNotImplemented
}

// DeleteAlbum deletes an album, then clears its tags from its former songs' files.
func (l *Library) DeleteAlbum(ctx context.Context, albumID int64) (models.BatchResult, error) {
	return models.BatchResult{}, errNotImplemented
}
