package library

import (
	"context"

	"leaks-manager/internal/models"
)

func (l *Library) CreateArtist(ctx context.Context, in models.CreateArtistInput) (models.Artist, error) {
	return models.Artist{}, errNotImplemented
}
