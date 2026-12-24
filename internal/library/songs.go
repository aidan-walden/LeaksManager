package library

import (
	"context"

	"leaks-manager/internal/models"
)

// GetSongReadable returns nil and no error when the song doesn't exist.
func (l *Library) GetSongReadable(ctx context.Context, songID int64) (*models.SongReadable, error) {
	return nil, errNotImplemented
}

func (l *Library) GetSongsReadable(ctx context.Context, limit, offset int) ([]models.SongReadable, error) {
	return nil, errNotImplemented
}

func (l *Library) GetSongsCount(ctx context.Context) (int, error) {
	return 0, errNotImplemented
}

// UpdateSong replaces the song's full state: an omitted album or track number is cleared.
// It returns nil and no error when the song doesn't exist.
func (l *Library) UpdateSong(ctx context.Context, in models.UpdateSongInput) (*models.SongReadable, error) {
	return nil, errNotImplemented
}

func (l *Library) DeleteSong(ctx context.Context, songID int64) error {
	return errNotImplemented
}
